package httpapi

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	"lensadata/backend/internal/catalog"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

func (s *Server) handleListClassifications(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if !authz.Can(user.Subject, "metadata:read", nil) && len(s.readableDomains(user)) == 0 {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:read")
		return
	}
	// Compatibility: expose the system sensitivity/pii tag groups in the legacy
	// classifications shape so existing approval/inline-edit flows keep working.
	ctx := r.Context()
	sens, _ := s.pool.Queries.ListTags(ctx, sqlcdb.ListTagsParams{GroupSlug: pgtype.Text{String: "sensitivity", Valid: true}})
	pii, _ := s.pool.Queries.ListTags(ctx, sqlcdb.ListTagsParams{GroupSlug: pgtype.Text{String: "pii", Valid: true}})
	out := make([]map[string]any, 0, len(sens)+len(pii))
	addTag := func(t sqlcdb.ListTagsRow) {
		code, ok := catalog.TagFqnToClassificationCode(t.Fqn)
		if !ok {
			return
		}
		sev := 0
		if cls, cerr := s.pool.Queries.GetClassificationByCode(ctx, code); cerr == nil {
			sev = int(cls.Severity)
		}
		out = append(out, map[string]any{
			"id": uuidString(t.ID), "code": code, "name": t.Name,
			"description": t.Description, "severity": sev, "color_key": t.ColorKey,
		})
	}
	for _, t := range sens {
		addTag(t)
	}
	for _, t := range pii {
		addTag(t)
	}
	WriteJSON(w, http.StatusOK, map[string]any{"classifications": out})
}

// applyClassificationAdd adds a manual classification and (for severity >= 2)
// propagates it idempotently downstream; manual rows are never overwritten.
func (s *Server) applyClassificationAdd(ctx context.Context, tx pgx.Tx, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, cls sqlcdb.Classification, actor uuid.UUID) error {
	const source = "manual"
	createdBy := pgUUID(actor)
	_, err := q.InsertAssetClassification(ctx, sqlcdb.InsertAssetClassificationParams{
		AssetID: assetID, ColumnName: pgtype.Text{String: columnName, Valid: columnName != ""},
		ClassificationID: cls.ID, Source: source, PropagatedFromAssetID: pgtype.UUID{}, CreatedBy: createdBy,
	})
	if err != nil {
		return err
	}
	if terr := catalog.SyncTagForClassification(ctx, q, assetID, columnName, cls.Code, source, pgtype.UUID{}, createdBy); terr != nil {
		return terr
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		ActorID:      &actor,
		Action:       "classification.added",
		ResourceType: "catalog_asset",
		ResourceID:   uuid.UUID(assetID.Bytes).String(),
		After:        map[string]any{"classification_code": cls.Code, "column_name": columnName, "source": source},
		Metadata:     map[string]any{"asset_id": uuid.UUID(assetID.Bytes).String(), "classification_code": cls.Code, "column_name": columnName, "source": source},
	})
	if cls.Severity < 2 {
		return nil
	}
	if err := s.propagateClassification(ctx, q, assetID, columnName, cls); err != nil {
		return err
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		ActorID:      &actor,
		Action:       "classification.propagated",
		ResourceType: "catalog_asset",
		ResourceID:   uuid.UUID(assetID.Bytes).String(),
		After:        map[string]any{"classification_code": cls.Code, "column_name": columnName},
		Metadata:     map[string]any{"asset_id": uuid.UUID(assetID.Bytes).String(), "classification_code": cls.Code, "column_name": columnName},
	})
	s.reconcilePiiGapsTx(ctx, tx, "classification_added")
	return nil
}

func (s *Server) reconcilePiiGapsTx(ctx context.Context, tx pgx.Tx, trigger string) {
	if tx == nil {
		return
	}
	if res, err := catalog.ReconcilePiiPolicyGaps(ctx, tx, nil); err == nil && len(res.NewlyOpened) > 0 && s.piiGapAlertEnqueue != nil && s.cfg != nil && s.cfg.AlertWebhookURL != "" {
		_, _ = s.piiGapAlertEnqueue(ctx, tx, jobs.PiiGapAlertArgs{
			Trigger: trigger,
			Gaps:    res.NewlyOpened,
		})
	}
}

func (s *Server) propagateClassification(ctx context.Context, q *sqlcdb.Queries, fromAsset pgtype.UUID, columnName string, cls sqlcdb.Classification) error {
	if columnName != "" {
		pairs, err := q.DownstreamColumnPairs(ctx, sqlcdb.DownstreamColumnPairsParams{AssetID: fromAsset, ColumnName: columnName})
		if err != nil {
			return err
		}
		for _, p := range pairs {
			if p.AssetID.Bytes == fromAsset.Bytes && p.ColumnName == columnName {
				continue
			}
			if err := s.addPropagatedIfNoManual(ctx, q, p.AssetID, p.ColumnName, cls, fromAsset); err != nil {
				return err
			}
		}
		return nil
	}
	targets, err := q.DownstreamAssetIDs(ctx, fromAsset)
	if err != nil {
		return err
	}
	for _, t := range targets {
		if t.Bytes == fromAsset.Bytes {
			continue
		}
		if err := s.addPropagatedIfNoManual(ctx, q, t, "", cls, fromAsset); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) addPropagatedIfNoManual(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, cls sqlcdb.Classification, fromAsset pgtype.UUID) error {
	hasManual, err := q.HasManualClassification(ctx, sqlcdb.HasManualClassificationParams{
		AssetID: assetID, ColumnName: columnName, ClassificationID: cls.ID,
	})
	if err != nil {
		return err
	}
	if hasManual {
		return nil
	}
	_, err = q.InsertAssetClassification(ctx, sqlcdb.InsertAssetClassificationParams{
		AssetID: assetID, ColumnName: pgtype.Text{String: columnName, Valid: columnName != ""},
		ClassificationID: cls.ID, Source: "propagated",
		PropagatedFromAssetID: fromAsset, CreatedBy: pgtype.UUID{},
	})
	if err != nil {
		return err
	}
	if hasManualTag, terr := catalog.HasManualTagForClassification(ctx, q, assetID, columnName, cls.Code); terr == nil && !hasManualTag {
		if serr := catalog.SyncTagForClassification(ctx, q, assetID, columnName, cls.Code, "propagated", fromAsset, pgtype.UUID{}); serr != nil {
			return serr
		}
	}
	return nil
}

func (s *Server) applyClassificationRemove(ctx context.Context, tx pgx.Tx, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, cls sqlcdb.Classification) error {
	rows, err := q.DeleteManualAssetClassification(ctx, sqlcdb.DeleteManualAssetClassificationParams{
		AssetID: assetID, ColumnName: columnName, ClassificationID: cls.ID,
	})
	if err != nil {
		return err
	}
	if rows > 0 {
		if terr := catalog.DeleteManualTagForClassification(ctx, q, assetID, columnName, cls.Code); terr != nil {
			return terr
		}
		if _, rerr := catalog.ReconcileAfterManualRemoved(ctx, tx, assetID, columnName, cls.ID, cls.Code); rerr != nil {
			return rerr
		}
		s.reconcilePiiGapsTx(ctx, tx, "classification_removed")
	}
	return nil
}
