package catalog

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// PiiGapAlertItem summarizes a newly opened/reopened PII masking policy gap
// for optional asynchronous webhook notification.
type PiiGapAlertItem struct {
	GapID                string `json:"gap_id"`
	AssetID              string `json:"asset_id"`
	AssetFQN             string `json:"asset_fqn"`
	ColumnName           string `json:"column_name"`
	ClassificationCode   string `json:"classification_code"`
	ClassificationSource string `json:"classification_source"`
	SourceAssetFQN       string `json:"source_asset_fqn,omitempty"`
	GapType              string `json:"gap_type"`
	Severity             int    `json:"severity"`
}

// GapReconcileResult reports how many PII masking gaps were opened, reopened,
// or resolved during a reconciliation pass.
type GapReconcileResult struct {
	Opened      int               `json:"opened"`
	Reopened    int               `json:"reopened"`
	Resolved    int               `json:"resolved"`
	NewlyOpened []PiiGapAlertItem `json:"newly_opened,omitempty"`
}

// ReconcilePiiPolicyGaps inspects Snowflake assets (scoped to assetIDs when
// non-empty, or all Snowflake assets when nil/empty) and reconciles
// pii_policy_gaps against column-level PII classifications (severity >= 2),
// active Snowflake MASKING_POLICY records, and catalog_columns.is_masked.
func ReconcilePiiPolicyGaps(ctx context.Context, tx pgx.Tx, assetIDs []pgtype.UUID) (GapReconcileResult, error) {
	var res GapReconcileResult

	var scopeUUIDs []uuid.UUID
	scoped := len(assetIDs) > 0
	if scoped {
		seen := map[uuid.UUID]struct{}{}
		for _, id := range assetIDs {
			if !id.Valid {
				continue
			}
			u := uuid.UUID(id.Bytes)
			if _, ok := seen[u]; ok {
				continue
			}
			seen[u] = struct{}{}
			scopeUUIDs = append(scopeUUIDs, u)
		}
		if len(scopeUUIDs) == 0 {
			return res, nil
		}
	}

	// 1. Re-open any expired waivers within scope.
	reopenSQL := `
		UPDATE pii_policy_gaps g
		SET status = 'open',
		    resolved_at = NULL,
		    last_checked_at = now()
		FROM catalog_assets a
		WHERE g.asset_id = a.id
		  AND g.status = 'waived'
		  AND g.waived_until IS NOT NULL
		  AND g.waived_until <= now()
		  AND lower(a.platform) = 'snowflake'
		  AND ($1::bool = false OR g.asset_id = ANY($2::uuid[]))
	`
	if tag, err := tx.Exec(ctx, reopenSQL, scoped, scopeUUIDs); err != nil {
		return res, fmt.Errorf("reopen expired pii gap waivers: %w", err)
	} else {
		res.Reopened += int(tag.RowsAffected())
	}

	// 2. Find all currently unprotected column-level PII classifications on Snowflake assets in scope.
	// A column is protected if:
	//   - catalog_columns.is_masked = true, OR
	//   - an ACTIVE MASKING_POLICY in asset_policies references the column (as ref_column_name or in ref_arg_column_names).
	unprotectedSQL := `
		WITH pii_cols AS (
			SELECT DISTINCT ON (ac.asset_id, lower(trim(ac.column_name)), ac.classification_id)
				ac.asset_id,
				a.asset_key AS asset_fqn,
				lower(trim(ac.column_name)) AS col_name,
				ac.classification_id,
				c.code AS classification_code,
				ac.source AS classification_source,
				ac.propagated_from_asset_id AS source_asset_id,
				COALESCE(sa.asset_key, '') AS source_asset_fqn,
				c.severity
			FROM asset_classifications ac
			JOIN catalog_assets a ON a.id = ac.asset_id
			JOIN classifications c ON c.id = ac.classification_id
			LEFT JOIN catalog_assets sa ON sa.id = ac.propagated_from_asset_id
			WHERE lower(a.platform) = 'snowflake'
			  AND a.deleted_in_source_at IS NULL
			  AND COALESCE(a.meta->>'stub', 'false') <> 'true'
			  AND c.severity >= 2
			  AND ac.column_name IS NOT NULL
			  AND trim(ac.column_name) <> ''
			  AND ($1::bool = false OR ac.asset_id = ANY($2::uuid[]))
			ORDER BY ac.asset_id, lower(trim(ac.column_name)), ac.classification_id,
			         CASE ac.source WHEN 'manual' THEN 0 ELSE 1 END ASC
		),
		evaluated AS (
			SELECT
				p.*,
				(
					EXISTS (
						SELECT 1 FROM catalog_columns cc
						WHERE cc.asset_id = p.asset_id
						  AND lower(cc.name) = p.col_name
						  AND cc.is_masked = true
					)
					OR EXISTS (
						SELECT 1 FROM asset_policies ap
						WHERE ap.asset_id = p.asset_id
						  AND upper(ap.policy_kind) = 'MASKING_POLICY'
						  AND upper(ap.policy_status) = 'ACTIVE'
						  AND (
						      lower(COALESCE(ap.ref_column_name, '')) = p.col_name
						      OR EXISTS (
						          SELECT 1 FROM unnest(ap.ref_arg_column_names) arg
						          WHERE lower(arg) = p.col_name
						      )
						  )
					)
				) AS is_protected,
				EXISTS (
					SELECT 1 FROM asset_policies ap
					WHERE ap.asset_id = p.asset_id
					  AND upper(ap.policy_kind) = 'MASKING_POLICY'
					  AND upper(ap.policy_status) <> 'ACTIVE'
					  AND (
					      lower(COALESCE(ap.ref_column_name, '')) = p.col_name
					      OR EXISTS (
					          SELECT 1 FROM unnest(ap.ref_arg_column_names) arg
					          WHERE lower(arg) = p.col_name
					      )
					  )
				) AS has_inactive_masking
			FROM pii_cols p
		)
		SELECT
			asset_id, asset_fqn, col_name, classification_id, classification_code,
			classification_source, source_asset_id, source_asset_fqn, severity,
			CASE WHEN has_inactive_masking THEN 'inactive_masking_policy' ELSE 'missing_masking_policy' END AS gap_type
		FROM evaluated
		WHERE NOT is_protected
	`

	type gapCandidate struct {
		assetID              pgtype.UUID
		assetFQN             string
		colName              string
		classificationID     pgtype.UUID
		classificationCode   string
		classificationSource string
		sourceAssetID        pgtype.UUID
		sourceAssetFQN       string
		severity             int16
		gapType              string
	}

	rows, err := tx.Query(ctx, unprotectedSQL, scoped, scopeUUIDs)
	if err != nil {
		return res, fmt.Errorf("query unprotected pii columns: %w", err)
	}
	var candidates []gapCandidate
	for rows.Next() {
		var c gapCandidate
		if serr := rows.Scan(
			&c.assetID, &c.assetFQN, &c.colName, &c.classificationID, &c.classificationCode,
			&c.classificationSource, &c.sourceAssetID, &c.sourceAssetFQN, &c.severity, &c.gapType,
		); serr != nil {
			rows.Close()
			return res, fmt.Errorf("scan unprotected pii column: %w", serr)
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	activeKeys := map[string]struct{}{}
	for _, c := range candidates {
		activeKeys[gapKey(c.assetID, c.colName, c.classificationID)] = struct{}{}

		var gapID pgtype.UUID
		var prevStatus string
		var newStatus string
		upsertErr := tx.QueryRow(ctx, `
			INSERT INTO pii_policy_gaps (
				asset_id, column_name, classification_id, classification_source,
				source_asset_id, severity, gap_type, status, detected_at, last_checked_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'open', now(), now())
			ON CONFLICT (asset_id, lower(column_name), classification_id)
			DO UPDATE SET
				classification_source = EXCLUDED.classification_source,
				source_asset_id       = EXCLUDED.source_asset_id,
				severity              = EXCLUDED.severity,
				gap_type              = EXCLUDED.gap_type,
				status = CASE
					WHEN pii_policy_gaps.status = 'waived'
					     AND (pii_policy_gaps.waived_until IS NULL OR pii_policy_gaps.waived_until > now())
					     THEN 'waived'
					WHEN pii_policy_gaps.status = 'acknowledged'
					     THEN 'acknowledged'
					ELSE 'open'
				END,
				resolved_at = CASE
					WHEN pii_policy_gaps.status IN ('waived', 'acknowledged') THEN pii_policy_gaps.resolved_at
					ELSE NULL
				END,
				last_checked_at = now()
			RETURNING id,
				CASE WHEN xmax = 0 THEN '' ELSE 'existing' END AS prev_marker,
				status
		`,
			c.assetID, strings.ToLower(c.colName), c.classificationID, c.classificationSource,
			c.sourceAssetID, c.severity, c.gapType,
		).Scan(&gapID, &prevStatus, &newStatus)
		if upsertErr != nil {
			return res, fmt.Errorf("upsert pii policy gap: %w", upsertErr)
		}
		if prevStatus == "" && newStatus == "open" {
			res.Opened++
			res.NewlyOpened = append(res.NewlyOpened, PiiGapAlertItem{
				GapID:                uuidStr(gapID),
				AssetID:              uuidStr(c.assetID),
				AssetFQN:             c.assetFQN,
				ColumnName:           c.colName,
				ClassificationCode:   c.classificationCode,
				ClassificationSource: c.classificationSource,
				SourceAssetFQN:       c.sourceAssetFQN,
				GapType:              c.gapType,
				Severity:             int(c.severity),
			})
		}
	}

	// 3. Resolve existing open/acknowledged gaps in scope that are no longer unprotected.
	existingRows, err := tx.Query(ctx, `
		SELECT g.id, g.asset_id, lower(g.column_name), g.classification_id
		FROM pii_policy_gaps g
		JOIN catalog_assets a ON a.id = g.asset_id
		WHERE g.status IN ('open', 'acknowledged')
		  AND lower(a.platform) = 'snowflake'
		  AND ($1::bool = false OR g.asset_id = ANY($2::uuid[]))
	`, scoped, scopeUUIDs)
	if err != nil {
		return res, fmt.Errorf("list existing open pii gaps: %w", err)
	}
	var toResolve []uuid.UUID
	for existingRows.Next() {
		var gid, aid, cid pgtype.UUID
		var col string
		if serr := existingRows.Scan(&gid, &aid, &col, &cid); serr != nil {
			existingRows.Close()
			return res, fmt.Errorf("scan existing pii gap: %w", serr)
		}
		if _, stillUnprotected := activeKeys[gapKey(aid, col, cid)]; !stillUnprotected {
			toResolve = append(toResolve, uuid.UUID(gid.Bytes))
		}
	}
	existingRows.Close()
	if err := existingRows.Err(); err != nil {
		return res, err
	}

	if len(toResolve) > 0 {
		tag, rerr := tx.Exec(ctx, `
			UPDATE pii_policy_gaps
			SET status = 'resolved',
			    resolved_at = now(),
			    last_checked_at = now()
			WHERE id = ANY($1::uuid[])
		`, toResolve)
		if rerr != nil {
			return res, fmt.Errorf("resolve protected pii gaps: %w", rerr)
		}
		res.Resolved += int(tag.RowsAffected())
	}

	return res, nil
}

func gapKey(assetID pgtype.UUID, col string, classID pgtype.UUID) string {
	return uuidStr(assetID) + "|" + strings.ToLower(strings.TrimSpace(col)) + "|" + uuidStr(classID)
}
