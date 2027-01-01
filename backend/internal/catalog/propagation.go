package catalog

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

// ColumnRef identifies a target column for propagation.
type ColumnRef struct {
	AssetID pgtype.UUID
	Column  string
}

// ReconcileForEdges re-propagates upstream manual classifications (severity >= 2)
// to the newly-linked downstream assets/columns. Idempotent: propagated rows are
// inserted with ON CONFLICT DO NOTHING and never override manual rows.
func ReconcileForEdges(ctx context.Context, tx pgx.Tx, assetTargets []pgtype.UUID, columnTargets []ColumnRef) (added int, err error) {
	q := sqlcdb.New(tx)
	seenAsset := map[string]struct{}{}
	for _, target := range assetTargets {
		key := uuidStr(target)
		if _, ok := seenAsset[key]; ok {
			continue
		}
		seenAsset[key] = struct{}{}
		n, rerr := propagateTableLevel(ctx, q, target)
		if rerr != nil {
			return added, rerr
		}
		added += n
	}
	seenCol := map[string]struct{}{}
	for _, target := range columnTargets {
		if target.Column == "" {
			continue
		}
		key := uuidStr(target.AssetID) + "::" + target.Column
		if _, ok := seenCol[key]; ok {
			continue
		}
		seenCol[key] = struct{}{}
		n, rerr := propagateColumnLevel(ctx, q, target.AssetID, target.Column)
		if rerr != nil {
			return added, rerr
		}
		added += n
	}
	return added, nil
}

func propagateTableLevel(ctx context.Context, q *sqlcdb.Queries, target pgtype.UUID) (int, error) {
	ups, err := q.UpstreamAssetIDs(ctx, target)
	if err != nil || len(ups) == 0 {
		return 0, err
	}
	manuals, err := q.ListManualClassificationsByAssets(ctx, ups)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, m := range manuals {
		hasManual, herr := q.HasManualClassification(ctx, sqlcdb.HasManualClassificationParams{
			AssetID: target, ColumnName: "", ClassificationID: m.ClassificationID,
		})
		if herr != nil {
			return added, herr
		}
		if hasManual {
			continue
		}
		rows, ierr := q.InsertAssetClassification(ctx, sqlcdb.InsertAssetClassificationParams{
			AssetID: target, ColumnName: pgtype.Text{}, ClassificationID: m.ClassificationID,
			Source: "propagated", PropagatedFromAssetID: m.AssetID, CreatedBy: pgtype.UUID{},
		})
		if ierr != nil {
			return added, ierr
		}
		if rows > 0 {
			added++
			if hasManualTag, terr := HasManualTagForClassification(ctx, q, target, "", m.Code); terr == nil && !hasManualTag {
				_ = SyncTagForClassification(ctx, q, target, "", m.Code, "propagated", m.AssetID, pgtype.UUID{})
			}
			_, _ = q.InsertAuditLog(ctx, sqlcdb.InsertAuditLogParams{
				ActorUserID: pgtype.UUID{}, Action: "classification.propagated", ResourceType: "catalog_asset",
				ResourceID: pgtype.Text{String: uuidStr(target), Valid: true},
				Metadata:   auditMeta(map[string]any{"classification_code": m.Code, "column_name": "", "from_asset_id": uuidStr(m.AssetID)}),
			})
		}
	}
	return added, nil
}

func propagateColumnLevel(ctx context.Context, q *sqlcdb.Queries, target pgtype.UUID, columnName string) (int, error) {
	ups, err := q.UpstreamColumnPairs(ctx, sqlcdb.UpstreamColumnPairsParams{AssetID: target, ColumnName: columnName})
	if err != nil || len(ups) == 0 {
		return 0, nil
	}
	assetIDs := make([]pgtype.UUID, 0, len(ups))
	for _, u := range ups {
		assetIDs = append(assetIDs, u.AssetID)
	}
	manuals, err := q.ListManualClassificationsByAssets(ctx, assetIDs)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, m := range manuals {
		if !m.ColumnName.Valid || m.ColumnName.String == "" {
			continue
		}
		// Only propagate matching column lineage: manual column must match an upstream pair with the same column.
		matches := false
		for _, u := range ups {
			if u.AssetID.Bytes == m.AssetID.Bytes && u.ColumnName == m.ColumnName.String {
				matches = true
				break
			}
		}
		if !matches {
			continue
		}
		hasManual, herr := q.HasManualClassification(ctx, sqlcdb.HasManualClassificationParams{
			AssetID: target, ColumnName: columnName, ClassificationID: m.ClassificationID,
		})
		if herr != nil {
			return added, herr
		}
		if hasManual {
			continue
		}
		rows, ierr := q.InsertAssetClassification(ctx, sqlcdb.InsertAssetClassificationParams{
			AssetID: target, ColumnName: pgtype.Text{String: columnName, Valid: true}, ClassificationID: m.ClassificationID,
			Source: "propagated", PropagatedFromAssetID: m.AssetID, CreatedBy: pgtype.UUID{},
		})
		if ierr != nil {
			return added, ierr
		}
		if rows > 0 {
			added++
			if hasManualTag, terr := HasManualTagForClassification(ctx, q, target, columnName, m.Code); terr == nil && !hasManualTag {
				_ = SyncTagForClassification(ctx, q, target, columnName, m.Code, "propagated", m.AssetID, pgtype.UUID{})
			}
			_, _ = q.InsertAuditLog(ctx, sqlcdb.InsertAuditLogParams{
				ActorUserID: pgtype.UUID{}, Action: "classification.propagated", ResourceType: "catalog_asset",
				ResourceID: pgtype.Text{String: uuidStr(target), Valid: true},
				Metadata:   auditMeta(map[string]any{"classification_code": m.Code, "column_name": columnName, "from_asset_id": uuidStr(m.AssetID)}),
			})
		}
	}
	return added, nil
}

// ReconcileAfterManualRemoved removes propagated rows downstream of a removed manual
// classification that no longer have any active upstream manual source. Manual rows are
// never touched.
func ReconcileAfterManualRemoved(ctx context.Context, tx pgx.Tx, sourceAssetID pgtype.UUID, columnName string, classificationID pgtype.UUID, classificationCode string) (removed int, err error) {
	q := sqlcdb.New(tx)
	type targetRef struct {
		asset  pgtype.UUID
		column string
	}
	var targets []targetRef
	if columnName == "" {
		down, derr := q.DownstreamAssetIDs(ctx, sourceAssetID)
		if derr != nil {
			return 0, derr
		}
		for _, d := range down {
			targets = append(targets, targetRef{asset: d})
		}
	} else {
		down, derr := q.DownstreamColumnPairs(ctx, sqlcdb.DownstreamColumnPairsParams{AssetID: sourceAssetID, ColumnName: columnName})
		if derr != nil {
			return 0, derr
		}
		for _, d := range down {
			targets = append(targets, targetRef{asset: d.AssetID, column: d.ColumnName})
		}
	}
	for _, t := range targets {
		// Does an active manual source still exist upstream for this classification?
		stillSourced := false
		if t.column == "" {
			ups, uerr := q.UpstreamAssetIDs(ctx, t.asset)
			if uerr != nil {
				return removed, uerr
			}
			if len(ups) > 0 {
				manuals, merr := q.ListManualClassificationsByAssets(ctx, ups)
				if merr != nil {
					return removed, merr
				}
				for _, m := range manuals {
					if m.ClassificationID.Bytes == classificationID.Bytes {
						stillSourced = true
						break
					}
				}
			}
		} else {
			ups, uerr := q.UpstreamColumnPairs(ctx, sqlcdb.UpstreamColumnPairsParams{AssetID: t.asset, ColumnName: t.column})
			if uerr != nil {
				return removed, uerr
			}
			if len(ups) > 0 {
				assetIDs := make([]pgtype.UUID, 0, len(ups))
				for _, u := range ups {
					assetIDs = append(assetIDs, u.AssetID)
				}
				manuals, merr := q.ListManualClassificationsByAssets(ctx, assetIDs)
				if merr != nil {
					return removed, merr
				}
				for _, m := range manuals {
					if m.ClassificationID.Bytes != classificationID.Bytes || !m.ColumnName.Valid {
						continue
					}
					for _, u := range ups {
						if u.AssetID.Bytes == m.AssetID.Bytes && u.ColumnName == m.ColumnName.String {
							stillSourced = true
							break
						}
					}
					if stillSourced {
						break
					}
				}
			}
		}
		if stillSourced {
			continue
		}
		rows, derr := q.DeletePropagatedClassification(ctx, sqlcdb.DeletePropagatedClassificationParams{
			AssetID: t.asset, ColumnName: t.column, ClassificationID: classificationID,
		})
		if derr != nil {
			return removed, derr
		}
		if rows > 0 {
			removed += int(rows)
			_ = DeletePropagatedTagForClassification(ctx, q, t.asset, t.column, classificationCode)
			_, _ = q.InsertAuditLog(ctx, sqlcdb.InsertAuditLogParams{
				ActorUserID: pgtype.UUID{}, Action: "classification.propagation_removed", ResourceType: "catalog_asset",
				ResourceID: pgtype.Text{String: uuidStr(t.asset), Valid: true},
				Metadata:   auditMeta(map[string]any{"classification_code": classificationCode, "column_name": t.column, "from_asset_id": uuidStr(sourceAssetID)}),
			})
		}
	}
	return removed, nil
}

func auditMeta(m map[string]any) []byte {
	b, err := json.Marshal(m)
	if err != nil {
		return []byte("{}")
	}
	return b
}