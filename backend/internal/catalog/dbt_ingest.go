package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

// IngestDbtBatch upserts assets, columns, lineage edges and the ingestion run
// inside the caller's transaction. It is idempotent: re-running the same batch
// yields the same DB state.
func IngestDbtBatch(ctx context.Context, tx pgx.Tx, runID, producer, eventType string, facet DbtFacet) (IngestResult, error) {
	if strings.TrimSpace(runID) == "" {
		return IngestResult{}, errors.New("run_id is required for dbt ingestion")
	}
	q := sqlcdb.New(tx)
	cache := newBatchCache()

	domainIDs := map[string]pgtype.UUID{}
	resolveDomain := func(slug string) (pgtype.UUID, error) {
		key := strings.ToLower(strings.TrimSpace(slug))
		if key == "" {
			key = defaultDomain
		}
		if id, ok := domainIDs[key]; ok {
			return id, nil
		}
		dom, err := q.GetActiveDomainBySlug(ctx, key)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				if key != defaultDomain {
					dom, err = q.GetActiveDomainBySlug(ctx, defaultDomain)
					if err == nil {
						domainIDs[key] = dom.ID
						return dom.ID, nil
					}
				}
				if errors.Is(err, pgx.ErrNoRows) && key == defaultDomain {
					// After a nuke the domains table may be empty; auto-create the fallback domain.
					if created, cerr := q.CreateDynamicDomain(ctx, sqlcdb.CreateDynamicDomainParams{
						Slug: defaultDomain, Name: "Default Domain", Description: "Fallback domain (auto-created)",
					}); cerr == nil {
						domainIDs[key] = created.ID
						return created.ID, nil
					}
				}
				return pgtype.UUID{}, fmt.Errorf("domain %q not found (active)", defaultDomain)
			}
			return pgtype.UUID{}, err
		}
		domainIDs[key] = dom.ID
		return dom.ID, nil
	}

	// --- ingestion_runs (one row per run_id, batch-indexed summary) ---
	run, err := q.GetIngestionRunForUpdate(ctx, runID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return IngestResult{}, fmt.Errorf("get ingestion run: %w", err)
		}
		initial, _ := json.Marshal(runSummary{Batches: map[string]batchSummary{}, BatchTotal: facet.BatchTotal})
		inserted, ierr := q.InsertIngestionRun(ctx, sqlcdb.InsertIngestionRunParams{
			SourceType: "dbt",
			RunID:      runID,
			Producer:   producer,
			Status:     "running",
			Summary:    initial,
		})
		if ierr != nil {
			return IngestResult{}, fmt.Errorf("insert ingestion run: %w", ierr)
		}
		run = sqlcdb.GetIngestionRunForUpdateRow{
			ID:        inserted.ID,
			Summary:   inserted.Summary,
			Status:    inserted.Status,
			ServiceID: pgtype.UUID{},
		}
	}

	summary := runSummary{Batches: map[string]batchSummary{}}
	if len(run.Summary) > 0 {
		_ = json.Unmarshal(run.Summary, &summary)
	}
	if summary.Batches == nil {
		summary.Batches = map[string]batchSummary{}
	}
	if facet.BatchTotal > 0 {
		summary.BatchTotal = facet.BatchTotal
	}

	// --- assets + columns ---
	// Service registry resolution: facet.service_id -> service name used as FQN prefix.
	explicitService := ""
	var facetServiceUUID pgtype.UUID
	if strings.TrimSpace(facet.ServiceID) != "" {
		if sid, err := uuid.Parse(strings.TrimSpace(facet.ServiceID)); err == nil {
			facetServiceUUID = ToUUID(sid)
			if svc, serr := q.GetServiceTarget(ctx, facetServiceUUID); serr == nil {
				if svc.TargetServiceName.Valid {
					explicitService = strings.ToLower(svc.TargetServiceName.String)
				} else {
					explicitService = strings.ToLower(svc.Name)
				}
			}
		}
	}
	// Time-scoped run key for re-ingest idempotency (e.g. dbt-<invocation_id>).
	_, _ = q.UpdateIngestionRunServiceAndTime(ctx, sqlcdb.UpdateIngestionRunServiceAndTimeParams{
		ServiceID: facetServiceUUID,
		RunID:     runID,
	})

	assetsProcessed := 0
	touchedAssetIDs := make([]pgtype.UUID, 0, len(facet.Assets)+len(facet.QualityAssertions))
	for _, a := range facet.Assets {
		id, resolvedKey, err := upsertAsset(ctx, q, cache, a, explicitService, resolveDomain, "dbt")
		if err != nil {
			return IngestResult{}, fmt.Errorf("upsert asset %q: %w", a.AssetKey, err)
		}
		cache.putAssetID(resolvedKey, id)
		touchedAssetIDs = append(touchedAssetIDs, id)
		if err := syncDbtGovernance(ctx, q, cache, id, a.Meta); err != nil {
			return IngestResult{}, fmt.Errorf("sync dbt governance %q: %w", a.AssetKey, err)
		}
		if len(a.Tags) > 0 {
			if err := SyncDbtTags(ctx, q, id, "", a.Tags); err != nil {
				return IngestResult{}, fmt.Errorf("sync dbt tags %q: %w", a.AssetKey, err)
			}
		}
		if len(a.Columns) > 0 {
			lockedCols, _ := q.ListManualColumnLocks(ctx, id)
			existingCols := loadExistingColumnsMap(ctx, q, id)
			for _, c := range a.Columns {
				if err := upsertColumn(ctx, q, id, c, lockedCols, existingCols); err != nil {
					return IngestResult{}, fmt.Errorf("upsert column %q on %q: %w", c.Name, a.AssetKey, err)
				}
			}
		}
		assetsProcessed++
	}

	// --- lineage edges (stub upstream when not yet registered) ---
	edgesProcessed := 0
	for _, e := range facet.Edges {
		sourceKey := strings.ToLower(strings.TrimSpace(e.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(e.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) {
			return IngestResult{}, fmt.Errorf("invalid lineage asset key: %q -> %q", sourceKey, targetKey)
		}
		sourceID, err := ensureAssetID(ctx, q, cache, sourceKey, resolveDomain, "dbt")
		if err != nil {
			return IngestResult{}, err
		}
		targetID, err := ensureAssetID(ctx, q, cache, targetKey, resolveDomain, "dbt")
		if err != nil {
			return IngestResult{}, err
		}
		if sourceID == targetID {
			continue
		}
		if _, err := q.InsertLineageEdge(ctx, sqlcdb.InsertLineageEdgeParams{
			SourceAssetID: sourceID,
			TargetAssetID: targetID,
			EdgeSource:    "dbt",
		}); err != nil {
			return IngestResult{}, fmt.Errorf("insert lineage edge: %w", err)
		}
		edgesProcessed++
	}

	// --- column lineage edges (only between registered assets that have columns) ---
	columnEdgesProcessed := 0
	for _, ce := range facet.ColumnEdges {
		sourceKey := strings.ToLower(strings.TrimSpace(ce.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(ce.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) {
			return IngestResult{}, fmt.Errorf("invalid column lineage asset key: %q -> %q", sourceKey, targetKey)
		}
		if sourceKey == targetKey {
			continue
		}
		sourceID, serr := cache.getAssetID(ctx, q, sourceKey)
		if serr != nil {
			// Column edges only apply to registered assets; upstream may be a not-yet-ingested asset.
			if errors.Is(serr, pgx.ErrNoRows) {
				continue
			}
			return IngestResult{}, serr
		}
		targetID, terr := cache.getAssetID(ctx, q, targetKey)
		if terr != nil {
			if errors.Is(terr, pgx.ErrNoRows) {
				continue
			}
			return IngestResult{}, terr
		}
		transform := strings.TrimSpace(ce.Transform)
		if transform == "" {
			transform = "Direct"
		}
		if _, err := q.InsertLineageColumnEdge(ctx, sqlcdb.InsertLineageColumnEdgeParams{
			FromAssetID: sourceID,
			FromColumn:  strings.TrimSpace(ce.SourceColumn),
			ToAssetID:   targetID,
			ToColumn:    strings.TrimSpace(ce.TargetColumn),
			EdgeSource:  "dbt",
			Transform:   transform,
		}); err != nil {
			return IngestResult{}, fmt.Errorf("insert column lineage edge: %w", err)
		}
		columnEdgesProcessed++
	}

	// --- quality assertions from dbt tests ---
	assertionsProcessed := 0
	for _, qa := range facet.QualityAssertions {
		assetID, aerr := cache.getAssetID(ctx, q, qa.AssetKey)
		if aerr != nil {
			if errors.Is(aerr, pgx.ErrNoRows) {
				continue
			}
			return IngestResult{}, fmt.Errorf("lookup assertion asset: %w", aerr)
		}
		cfgJSON, _ := json.Marshal(nonNilMap(qa.Config))
		resJSON, _ := json.Marshal(nonNilMap(qa.LastResult))
		var lastRun pgtype.Timestamptz
		if t, perr := time.Parse(time.RFC3339Nano, qa.LastRunAt); perr == nil {
			lastRun = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
		}
		status := strings.ToLower(strings.TrimSpace(qa.Status))
		switch status {
		case "pass", "fail", "warn", "error", "skipped", "not_run", "unknown":
		default:
			status = "not_run"
		}
		atype := strings.TrimSpace(qa.AssertionType)
		if atype == "" {
			atype = "custom"
		}
		kwargsJSON, _ := json.Marshal(nonNilMap(qa.Kwargs))
		metaJSON, _ := json.Marshal(nonNilMap(qa.Meta))
		tmJSON, _ := json.Marshal(nonNilMap(qa.TestMetadata))
		timingJSON, _ := json.Marshal(qa.Timing)
		if len(timingJSON) == 0 || string(timingJSON) == "null" {
			timingJSON = []byte("[]")
		}
		var blocking pgtype.Bool
		if qa.Blocking != nil {
			blocking = pgtype.Bool{Bool: *qa.Blocking, Valid: true}
		}
		var threshold pgtype.Float8
		if qa.ThresholdPct != nil {
			threshold = pgtype.Float8{Float64: *qa.ThresholdPct, Valid: true}
		}
		var failures pgtype.Int4
		if qa.Failures != nil {
			failures = pgtype.Int4{Int32: int32(*qa.Failures), Valid: true}
		}
		var execTime pgtype.Float8
		if qa.ExecutionTime != nil {
			execTime = pgtype.Float8{Float64: *qa.ExecutionTime, Valid: true}
		}
		level := strings.ToLower(strings.TrimSpace(qa.Level))
		if level == "" {
			if strings.TrimSpace(qa.ColumnName) != "" {
				level = "column"
			} else {
				level = "model"
			}
		}
		source := strings.ToLower(strings.TrimSpace(qa.Source))
		if source == "" {
			source = "dbt"
		}
		if _, aerr := q.UpsertQualityAssertion(ctx, sqlcdb.UpsertQualityAssertionParams{
			AssetID:          assetID,
			ColumnName:       pgtype.Text{String: strings.TrimSpace(qa.ColumnName), Valid: strings.TrimSpace(qa.ColumnName) != ""},
			AssertionType:    atype,
			Name:             qa.Name,
			Config:           cfgJSON,
			Status:           status,
			LastResult:       resJSON,
			LastRunAt:        lastRun,
			CreatedBy:        pgtype.UUID{},
			Dimension:        pgtype.Text{String: strings.TrimSpace(qa.Dimension), Valid: strings.TrimSpace(qa.Dimension) != ""},
			Severity:         pgtype.Text{String: strings.ToLower(strings.TrimSpace(qa.Severity)), Valid: strings.TrimSpace(qa.Severity) != ""},
			Blocking:         blocking,
			ThresholdPct:     threshold,
			Level:            pgtype.Text{String: level, Valid: level != ""},
			DbtUniqueID:      pgtype.Text{String: strings.TrimSpace(qa.DbtUniqueID), Valid: strings.TrimSpace(qa.DbtUniqueID) != ""},
			AttachedNode:     pgtype.Text{String: strings.TrimSpace(qa.AttachedNode), Valid: strings.TrimSpace(qa.AttachedNode) != ""},
			Alias:            pgtype.Text{String: strings.TrimSpace(qa.Alias), Valid: strings.TrimSpace(qa.Alias) != ""},
			OriginalFilePath: pgtype.Text{String: strings.TrimSpace(qa.OriginalFilePath), Valid: strings.TrimSpace(qa.OriginalFilePath) != ""},
			FailCalc:         pgtype.Text{String: strings.TrimSpace(qa.FailCalc), Valid: strings.TrimSpace(qa.FailCalc) != ""},
			WarnIf:           pgtype.Text{String: strings.TrimSpace(qa.WarnIf), Valid: strings.TrimSpace(qa.WarnIf) != ""},
			ErrorIf:          pgtype.Text{String: strings.TrimSpace(qa.ErrorIf), Valid: strings.TrimSpace(qa.ErrorIf) != ""},
			WhereClause:      pgtype.Text{String: strings.TrimSpace(qa.WhereClause), Valid: strings.TrimSpace(qa.WhereClause) != ""},
			RawCode:          pgtype.Text{String: qa.RawCode, Valid: qa.RawCode != ""},
			CompiledCode:     pgtype.Text{String: qa.CompiledCode, Valid: qa.CompiledCode != ""},
			Tags:             nonNilStrings(qa.Tags),
			Failures:         failures,
			ExecutionTime:    execTime,
			Message:          pgtype.Text{String: qa.Message, Valid: qa.Message != ""},
			Source:           source,
			Kwargs:           kwargsJSON,
			TestMetadata:     tmJSON,
			Meta:             metaJSON,
			Timing:           timingJSON,
		}); aerr != nil {
			return IngestResult{}, fmt.Errorf("upsert quality assertion: %w", aerr)
		}
		touchedAssetIDs = append(touchedAssetIDs, assetID)
		assertionsProcessed++
	}

	// --- materialize DQ_CURRENT_SCORE (idempotent across chunked dbt batches) ---
	dqScoresUpserted := 0
	if len(touchedAssetIDs) > 0 {
		n, dqErr := RecomputeDqCurrentScores(ctx, tx, touchedAssetIDs, runID, "dbt")
		if dqErr != nil {
			return IngestResult{}, fmt.Errorf("recompute dq_current_score: %w", dqErr)
		}
		dqScoresUpserted = n
	}

	// --- finalize run summary ---
	summary.Batches[strconv.Itoa(facet.BatchIndex)] = batchSummary{Assets: assetsProcessed, Edges: edgesProcessed, DqScores: dqScoresUpserted}
	totalAssets, totalEdges, totalDqScores := 0, 0, 0
	for _, b := range summary.Batches {
		totalAssets += b.Assets
		totalEdges += b.Edges
		totalDqScores += b.DqScores
	}
	summary.DqScoresUpserted = totalDqScores

	status := "running"
	var finishedAt pgtype.Timestamptz
	if facet.IsFinal {
		status = "completed"
		if eventType == "FAIL" || eventType == "ABORT" {
			status = "failed"
		}
		finishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	summaryJSON, _ := json.Marshal(summary)
	if _, err := q.UpdateIngestionRun(ctx, sqlcdb.UpdateIngestionRunParams{
		Status:         status,
		AssetsUpserted: int32(totalAssets),
		EdgesUpserted:  int32(totalEdges),
		Summary:        summaryJSON,
		FinishedAt:     finishedAt,
		ID:             run.ID,
	}); err != nil {
		return IngestResult{}, fmt.Errorf("update ingestion run: %w", err)
	}

	return IngestResult{
		AssetsUpserted:      assetsProcessed,
		EdgesUpserted:       edgesProcessed,
		ColumnEdgesUpserted: columnEdgesProcessed,
		AssertionsUpserted:  assertionsProcessed,
		DqScoresUpserted:    dqScoresUpserted,
	}, nil
}
