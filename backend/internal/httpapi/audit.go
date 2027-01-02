package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/catalog"
	"lensadata/backend/internal/database"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

// AuditWriter adapts the sqlc queries to the ingestion store.
type AuditWriter struct {
	pool               *database.Pool
	piiGapAlertEnqueue func(ctx context.Context, tx pgx.Tx, args jobs.PiiGapAlertArgs) (int64, error)
	embedSyncEnqueue   func(ctx context.Context, tx pgx.Tx, args jobs.EmbedSyncArgs) (int64, error)
}

func NewAuditWriter(pool *database.Pool) *AuditWriter { return &AuditWriter{pool: pool} }

// SetPiiGapAlertEnqueue attaches an optional non-blocking webhook alerter for
// newly detected PII masking policy gaps during ingestion.
func (a *AuditWriter) SetPiiGapAlertEnqueue(fn func(ctx context.Context, tx pgx.Tx, args jobs.PiiGapAlertArgs) (int64, error)) {
	a.piiGapAlertEnqueue = fn
}

// SetEmbedSyncEnqueue attaches an optional async River enqueuer for local vector
// embeddings after ingestion batches upsert catalog assets/columns.
func (a *AuditWriter) SetEmbedSyncEnqueue(fn func(ctx context.Context, tx pgx.Tx, args jobs.EmbedSyncArgs) (int64, error)) {
	a.embedSyncEnqueue = fn
}

// AppendRunLog appends one entry to the run's execution log (best-effort).
func (a *AuditWriter) AppendRunLog(ctx context.Context, runID, level, logger, message string, extra map[string]any) {
	if runID == "" {
		return
	}
	if extra == nil {
		extra = map[string]any{}
	}
	extraJSON, err := json.Marshal(extra)
	if err != nil {
		extraJSON = []byte("{}")
	}
	_ = a.pool.Queries.InsertIngestionRunLog(ctx, sqlcdb.InsertIngestionRunLogParams{
		RunID: runID, Ts: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		Level: level, Logger: logger, Message: message, Extra: extraJSON,
	})
}

// ProcessEvent handles a validated ingestion event in one transaction:
//   - always records audit_logs
//   - when dbt != nil, upserts catalog assets/columns/edges/column-edges and the ingestion run
func (a *AuditWriter) ProcessEvent(ctx context.Context, resourceID string, payload json.RawMessage, dbt *catalog.DbtFacet, queries *catalog.QueriesFacet, snowflake *catalog.SnowflakeFacet, powerbi *catalog.PowerbiFacet, runID, producer, eventType string) (string, int, int, int, int, error) {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return "", 0, 0, 0, 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := sqlcdb.New(tx)
	auditRow, err := q.InsertAuditLog(ctx, sqlcdb.InsertAuditLogParams{
		ActorUserID:  pgtype.UUID{},
		Action:       "ingestion.event.received",
		ResourceType: "ingestion_event",
		ResourceID:   pgtype.Text{String: resourceID, Valid: resourceID != ""},
		Metadata:     payload,
	})
	if err != nil {
		return "", 0, 0, 0, 0, fmt.Errorf("insert audit log: %w", err)
	}

	assets, edges, colEdges, stale := 0, 0, 0, 0
	if snowflake != nil {
		res, err := catalog.IngestSnowflakeBatch(ctx, tx, runID, producer, eventType, *snowflake)
		if err != nil {
			return "", 0, 0, 0, 0, err
		}
		assets += res.AssetsUpserted
		edges += res.EdgesUpserted
		colEdges += res.ColumnEdgesUpserted
		stale += res.AssetsStale
	}
	if powerbi != nil {
		res, err := catalog.IngestPowerbiBatch(ctx, tx, runID, producer, eventType, *powerbi)
		if err != nil {
			return "", 0, 0, 0, 0, err
		}
		assets += res.AssetsUpserted
		edges += res.EdgesUpserted
		colEdges += res.ColumnEdgesUpserted
		stale += res.AssetsStale
	}
	if dbt != nil {
		res, err := catalog.IngestDbtBatch(ctx, tx, runID, producer, eventType, *dbt)
		if err != nil {
			return "", 0, 0, 0, 0, err
		}
		assets += res.AssetsUpserted
		edges += res.EdgesUpserted
		colEdges += res.ColumnEdgesUpserted

		// Reconcile PII propagation for targets touched by table/column lineage.
		targets, colTargets := collectDbtTargets(ctx, q, dbt)
		if len(targets) > 0 || len(colTargets) > 0 {
			if _, perr := catalog.ReconcileForEdges(ctx, tx, targets, colTargets); perr != nil {
				return "", 0, 0, 0, 0, perr
			}
		}
	}
	if queries != nil {
		res, err := catalog.IngestQueriesBatch(ctx, tx, runID, producer, eventType, *queries)
		if err != nil {
			return "", 0, 0, 0, 0, err
		}
		assets += res.AssetsUpserted
		edges += res.EdgesUpserted
		colEdges += res.ColumnEdgesUpserted
		qt, qc := collectQueryTargets(ctx, q, queries)
		if len(qt) > 0 || len(qc) > 0 {
			if _, perr := catalog.ReconcileForEdges(ctx, tx, qt, qc); perr != nil {
				return "", 0, 0, 0, 0, perr
			}
		}
	}

	// Reconcile PII masking policy gaps after ingestion/lineage updates.
	if snowflake != nil || dbt != nil || queries != nil {
		if gapRes, gerr := catalog.ReconcilePiiPolicyGaps(ctx, tx, nil); gerr == nil && len(gapRes.NewlyOpened) > 0 && a.piiGapAlertEnqueue != nil {
			trigger := "ingestion"
			switch {
			case snowflake != nil:
				trigger = "snowflake_ingest"
			case dbt != nil:
				trigger = "dbt_ingest"
			case queries != nil:
				trigger = "query_history_ingest"
			}
			_, _ = a.piiGapAlertEnqueue(ctx, tx, jobs.PiiGapAlertArgs{
				RunID:   runID,
				Trigger: trigger,
				Gaps:    gapRes.NewlyOpened,
			})
		}
	}

	// Trigger incremental local vector embedding sync when assets were upserted.
	if assets > 0 && a.embedSyncEnqueue != nil {
		_, _ = a.embedSyncEnqueue(ctx, tx, jobs.EmbedSyncArgs{
			EntityType:   jobs.EmbedEntityAssets,
			FullBackfill: false,
		})
		_, _ = a.embedSyncEnqueue(ctx, tx, jobs.EmbedSyncArgs{
			EntityType:   jobs.EmbedEntityColumns,
			FullBackfill: false,
		})
	}

	if err := tx.Commit(ctx); err != nil {
		return "", 0, 0, 0, 0, fmt.Errorf("commit tx: %w", err)
	}
	return uuid.UUID(auditRow.ID.Bytes).String(), assets, edges, colEdges, stale, nil
}
