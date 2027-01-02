package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

// IngestSnowflakeBatch merges a Snowflake metadata batch into the catalog inside
// the caller's transaction, honoring the zero-data-loss merge contract:
//   - Snowflake owns role/table_type/ddl/stats/physical columns/PK-FK/object tags
//   - dbt owns description-priority, meta.dbt, lineage, DQ, domain/owner (unless locked)
//   - manual edits in manual_overrides are never overwritten
//   - stale assets (not seen in the finalize run) are soft-marked, never deleted.
func IngestSnowflakeBatch(ctx context.Context, tx pgx.Tx, runID, producer, eventType string, facet SnowflakeFacet) (SnowflakeIngestResult, error) {
	if strings.TrimSpace(runID) == "" {
		return SnowflakeIngestResult{}, errors.New("run_id is required for snowflake ingestion")
	}
	q := sqlcdb.New(tx)
	res := SnowflakeIngestResult{Warnings: []string{}}

	serviceID, serviceName, okService, err := resolveSnowflakeService(ctx, q, facet.ServiceID, facet.Service)
	if err != nil {
		return SnowflakeIngestResult{}, err
	}
	if !okService {
		return SnowflakeIngestResult{}, fmt.Errorf("snowflake service %q not found", facet.Service)
	}
	defaultDomainID, derr := resolveDomainID(ctx, q, defaultDomain)
	if derr != nil {
		return SnowflakeIngestResult{}, derr
	}

	// --- ingestion run row (batches share one run_id; counters accumulate) ---
	prevAssets, prevEnriched, prevStale, prevEdges, prevColEdges := 0, 0, 0, 0, 0
	prevWarnings := []string{}
	run, err := q.GetIngestionRunForUpdate(ctx, runID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return SnowflakeIngestResult{}, fmt.Errorf("get ingestion run: %w", err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		_, ierr := q.InsertIngestionRun(ctx, sqlcdb.InsertIngestionRunParams{
			SourceType: "snowflake",
			RunID:      runID,
			Producer:   producer,
			Status:     "running",
			Summary:    []byte("{}"),
		})
		if ierr != nil {
			return SnowflakeIngestResult{}, fmt.Errorf("insert ingestion run: %w", ierr)
		}
	} else {
		prevAssets = int(run.AssetsUpserted)
		prevEnriched = int(run.AssetsEnriched)
		prevStale = int(run.AssetsStale)
		prevEdges = int(run.EdgesUpserted)
		prevColEdges = int(run.ColumnEdgesUpserted)
		if len(run.Warnings) > 0 {
			_ = json.Unmarshal(run.Warnings, &prevWarnings)
		}
	}

	// Ensure built-in system tag groups exist (self-heals DBs previously wiped by admin nuke).
	for _, a := range facet.Assets {
		if len(a.ObjectTags) > 0 {
			if err := q.EnsureSystemTagGroups(ctx); err != nil {
				return SnowflakeIngestResult{}, fmt.Errorf("ensure system tag groups: %w", err)
			}
			break
		}
	}

	// --- assets ---
	edgeCache := map[string]snowflakeEdgeAssetEntry{}
	for _, a := range facet.Assets {
		aid, resolvedKey, upserted, enriched, colCount, tagCount, polCount, grantCount, sampled, sqCount, aerr := upsertSnowflakeAsset(ctx, q, serviceID, serviceName, defaultDomainID, runID, a)
		if aerr != nil {
			return SnowflakeIngestResult{}, fmt.Errorf("upsert snowflake asset %q: %w", a.AssetKey, aerr)
		}
		if aid.Valid && resolvedKey != "" {
			edgeCache[resolvedKey] = snowflakeEdgeAssetEntry{id: aid, isStub: false, stubKnown: true}
		}
		res.AssetsUpserted += upserted
		res.AssetsEnriched += enriched
		res.ColumnsUpserted += colCount
		res.TagsUpserted += tagCount
		res.PoliciesUpserted += polCount
		res.GrantsUpserted += grantCount
		res.SampledAssets += sampled
		res.SampleQueriesUpserted += sqCount
	}
	res.Warnings = append(res.Warnings, facet.Warnings...)

	// --- optional external Snowflake DQ scores (opt-in default OFF; never overwrites dbt) ---
	if len(facet.DqScores) > 0 {
		dqN, dqErr := UpsertExternalDqScores(ctx, tx, runID, facet.DqScores)
		if dqErr != nil {
			return SnowflakeIngestResult{}, fmt.Errorf("upsert snowflake dq scores: %w", dqErr)
		}
		res.DqScoresUpserted += dqN
	}

	// --- Snowflake Internal Marketplace listings (Milestone 3) ---
	if len(facet.MarketplaceListings) > 0 {
		mpN, mpWarns, mpErr := UpsertSnowflakeMarketplaceListings(ctx, tx, serviceID, runID, facet.MarketplaceListings)
		if mpErr != nil {
			return SnowflakeIngestResult{}, fmt.Errorf("upsert snowflake marketplace listings: %w", mpErr)
		}
		res.MarketplaceListingsUpserted += mpN
		res.Warnings = append(res.Warnings, mpWarns...)
	}

	// --- lineage edges (snowflake_ddl / snowflake_dependency; never touches dbt edges) ---
	var propagateTargets []pgtype.UUID
	seenTarget := map[string]struct{}{}
	addTarget := func(id pgtype.UUID) {
		k := uuidStr(id)
		if _, ok := seenTarget[k]; !ok {
			seenTarget[k] = struct{}{}
			propagateTargets = append(propagateTargets, id)
		}
	}
	if len(facet.Edges) > 0 || len(facet.ColumnEdges) > 0 {
		e, ce, colTargets, perr := processSnowflakeEdges(ctx, q, serviceID, serviceName, defaultDomainID, runID, facet, edgeCache, addTarget)
		if perr != nil {
			return SnowflakeIngestResult{}, perr
		}
		res.EdgesUpserted += e
		res.ColumnEdgesUpserted += ce
		if len(propagateTargets) > 0 || len(colTargets) > 0 {
			if _, rerr := ReconcileForEdges(ctx, tx, propagateTargets, colTargets); rerr != nil {
				return SnowflakeIngestResult{}, fmt.Errorf("reconcile snowflake lineage: %w", rerr)
			}
		}
	}

	// --- stale detection / finalize ---
	if facet.Finalize || facet.IsFinal {
		stale, serr := markSnowflakeStale(ctx, q, serviceID, runID, facet.Scope)
		if serr != nil {
			return SnowflakeIngestResult{}, serr
		}
		res.AssetsStale = stale

		// Multi-batch safe cleanup for policies & grants across all assets seen in this run.
		if facet.PoliciesIncluded || facet.GrantsIncluded {
			seenIDs, lerr := q.ListSeenAssetIDsForServiceRun(ctx, sqlcdb.ListSeenAssetIDsForServiceRunParams{
				ServiceID: serviceID,
				RunID:     runID,
			})
			if lerr != nil {
				return SnowflakeIngestResult{}, fmt.Errorf("list seen assets for security cleanup: %w", lerr)
			}
			for _, aid := range seenIDs {
				if facet.PoliciesIncluded {
					if _, derr := q.DeleteStaleAssetPolicies(ctx, sqlcdb.DeleteStaleAssetPoliciesParams{
						AssetID: aid,
						RunID:   runID,
					}); derr != nil {
						return SnowflakeIngestResult{}, fmt.Errorf("delete stale asset policies: %w", derr)
					}
					_, _ = q.ResetColumnMaskedFlagsForAsset(ctx, aid)
					_, _ = q.MarkMaskedColumnsForAsset(ctx, aid)
				}
				if facet.GrantsIncluded {
					if _, derr := q.DeleteStaleAssetGrants(ctx, sqlcdb.DeleteStaleAssetGrantsParams{
						AssetID: aid,
						RunID:   runID,
					}); derr != nil {
						return SnowflakeIngestResult{}, fmt.Errorf("delete stale asset grants: %w", derr)
					}
				}
			}
		}

		// Soft-mark stale marketplace listings for this service when marketplace phase ran.
		if facet.MarketplaceListingsIncluded {
			if _, merr := q.MarkStaleDataProductsForService(ctx, sqlcdb.MarkStaleDataProductsForServiceParams{
				ServiceID: serviceID,
				RunID:     runID,
			}); merr != nil {
				return SnowflakeIngestResult{}, fmt.Errorf("mark stale data products: %w", merr)
			}
		}
	}

	// --- run summary / status ---
	summaryJSON, _ := json.Marshal(map[string]any{
		"flash": map[string]any{
			"assets_upserted":         res.AssetsUpserted,
			"assets_enriched":         res.AssetsEnriched,
			"assets_stale":            res.AssetsStale,
			"columns":                 res.ColumnsUpserted,
			"object_tags":             res.TagsUpserted,
			"policies_upserted":       res.PoliciesUpserted,
			"grants_upserted":         res.GrantsUpserted,
			"sampled_assets":          res.SampledAssets,
			"sample_queries_upserted": res.SampleQueriesUpserted,
			"edges_upserted":          res.EdgesUpserted,
			"column_edges_upserted":   res.ColumnEdgesUpserted,
		},
		"warnings": res.Warnings,
	})
	updStatus := "running"
	var finishedAt pgtype.Timestamptz
	errorMessage := pgtype.Text{}
	if facet.Finalize || facet.IsFinal {
		updStatus = "completed"
		if eventType == "FAIL" || eventType == "ABORT" {
			updStatus = "failed"
			errorMessage = pgtype.Text{String: "snowflake event " + eventType, Valid: true}
		}
		finishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	allWarnings := append(append([]string{}, prevWarnings...), res.Warnings...)
	totalAssets := prevAssets + res.AssetsUpserted
	totalEnriched := prevEnriched + res.AssetsEnriched
	totalStale := prevStale
	if res.AssetsStale > 0 {
		totalStale = res.AssetsStale
	}
	totalEdges := prevEdges + res.EdgesUpserted
	totalColEdges := prevColEdges + res.ColumnEdgesUpserted
	if _, uerr := q.UpdateSnowflakeRunProgress(ctx, sqlcdb.UpdateSnowflakeRunProgressParams{
		Status:              updStatus,
		AssetsUpserted:      int32(totalAssets),
		AssetsEnriched:      int32(totalEnriched),
		AssetsStale:         int32(totalStale),
		EdgesUpserted:       int32(totalEdges),
		ColumnEdgesUpserted: int32(totalColEdges),
		Warnings:            mustJSON(allWarnings),
		Summary:             summaryJSON,
		ErrorMessage:        errorMessage,
		FinishedAt:          finishedAt,
		RunID:               runID,
	}); uerr != nil {
		return SnowflakeIngestResult{}, fmt.Errorf("update ingestion run: %w", uerr)
	}
	return res, nil
}

type snowflakeEdgeAssetEntry struct {
	id        pgtype.UUID
	isStub    bool
	stubKnown bool
	missing   bool
}

// ensureSnowflakeEdgeAsset resolves a 4-segment lowercase FQN to an asset id, creating a
// stub asset when the referenced object is outside the ingested scope.
func ensureSnowflakeEdgeAsset(ctx context.Context, q *sqlcdb.Queries, cache map[string]snowflakeEdgeAssetEntry, key string, serviceID pgtype.UUID, serviceName string, defaultDomainID pgtype.UUID, runID string) (pgtype.UUID, error) {
	if entry, ok := cache[key]; ok && entry.id.Valid {
		return entry.id, nil
	}
	id, err := q.GetCatalogAssetIDByKey(ctx, key)
	if err == nil {
		cache[key] = snowflakeEdgeAssetEntry{id: id}
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, err
	}
	seg := splitKey(key)
	metaJSON, _ := json.Marshal(map[string]any{"stub": true})
	var svcID pgtype.UUID
	if seg[0] == strings.ToLower(serviceName) {
		svcID = serviceID
	}
	stubID, serr := q.UpsertSnowflakeStubAsset(ctx, sqlcdb.UpsertSnowflakeStubAssetParams{
		AssetKey:     key,
		Platform:     snowflakePlatform,
		ServiceName:  seg[0],
		ServiceID:    svcID,
		DatabaseName: seg[1],
		SchemaName:   seg[2],
		Name:         seg[3],
		DomainID:     defaultDomainID,
		Meta:         metaJSON,
		RunID:        pgtype.Text{String: runID, Valid: true},
	})
	if serr != nil {
		return pgtype.UUID{}, serr
	}
	cache[key] = snowflakeEdgeAssetEntry{id: stubID, isStub: true, stubKnown: true}
	return stubID, nil
}

// lookupNonStubAsset resolves a registered non-stub asset using the per-batch cache.
func lookupNonStubAsset(ctx context.Context, q *sqlcdb.Queries, cache map[string]snowflakeEdgeAssetEntry, key string) (pgtype.UUID, bool, error) {
	entry, ok := cache[key]
	if ok {
		if entry.missing {
			return pgtype.UUID{}, false, nil
		}
		if entry.id.Valid && entry.stubKnown {
			if entry.isStub {
				return pgtype.UUID{}, false, nil
			}
			return entry.id, true, nil
		}
	}
	if !entry.id.Valid {
		id, err := q.GetCatalogAssetIDByKey(ctx, key)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				cache[key] = snowflakeEdgeAssetEntry{missing: true}
				return pgtype.UUID{}, false, nil
			}
			return pgtype.UUID{}, false, err
		}
		entry.id = id
	}
	if !entry.stubKnown {
		if stub, sterr := q.IsStubAsset(ctx, entry.id); sterr == nil {
			entry.isStub = stub
			entry.stubKnown = true
		}
	}
	cache[key] = entry
	if entry.isStub {
		return pgtype.UUID{}, false, nil
	}
	return entry.id, true, nil
}

// processSnowflakeEdges inserts Snowflake table and column lineage edges without
// touching edges from other sources (dbt/query_history), reports each downstream
// target for PII propagation, and returns the column targets for reconciliation.
func processSnowflakeEdges(
	ctx context.Context,
	q *sqlcdb.Queries,
	serviceID pgtype.UUID,
	serviceName string,
	defaultDomainID pgtype.UUID,
	runID string,
	facet SnowflakeFacet,
	cache map[string]snowflakeEdgeAssetEntry,
	addTarget func(pgtype.UUID),
) (edgesInserted, colEdgesInserted int, colTargets []ColumnRef, err error) {
	for _, e := range facet.Edges {
		sourceKey := strings.ToLower(strings.TrimSpace(e.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(e.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) {
			return 0, 0, nil, fmt.Errorf("invalid snowflake lineage asset key: %q -> %q", sourceKey, targetKey)
		}
		if sourceKey == targetKey {
			continue
		}
		edgeSource := strings.TrimSpace(e.EdgeSource)
		switch edgeSource {
		case "snowflake_dependency", "snowflake_get_lineage", "snowflake_access_history", "snowflake_semantic_view", "query_history":
		default:
			edgeSource = "snowflake_ddl"
		}
		sourceID, serr := ensureSnowflakeEdgeAsset(ctx, q, cache, sourceKey, serviceID, serviceName, defaultDomainID, runID)
		if serr != nil {
			return 0, 0, nil, fmt.Errorf("resolve lineage source %q: %w", sourceKey, serr)
		}
		targetID, terr := ensureSnowflakeEdgeAsset(ctx, q, cache, targetKey, serviceID, serviceName, defaultDomainID, runID)
		if terr != nil {
			return 0, 0, nil, fmt.Errorf("resolve lineage target %q: %w", targetKey, terr)
		}
		if _, ierr := q.InsertLineageEdge(ctx, sqlcdb.InsertLineageEdgeParams{
			SourceAssetID: sourceID,
			TargetAssetID: targetID,
			EdgeSource:    edgeSource,
		}); ierr != nil {
			return 0, 0, nil, fmt.Errorf("insert snowflake lineage edge: %w", ierr)
		}
		edgesInserted++
		addTarget(targetID)
	}

	for _, ce := range facet.ColumnEdges {
		sourceKey := strings.ToLower(strings.TrimSpace(ce.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(ce.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) {
			return 0, 0, nil, fmt.Errorf("invalid snowflake column lineage asset key: %q -> %q", sourceKey, targetKey)
		}
		if sourceKey == targetKey {
			continue
		}
		sourceID, okSrc, serr := lookupNonStubAsset(ctx, q, cache, sourceKey)
		if serr != nil {
			return 0, 0, nil, serr
		}
		if !okSrc {
			continue
		}
		targetID, okTgt, terr := lookupNonStubAsset(ctx, q, cache, targetKey)
		if terr != nil {
			return 0, 0, nil, terr
		}
		if !okTgt {
			continue
		}
		transform := strings.TrimSpace(ce.Transform)
		if transform != "Direct" && transform != "Derived" && transform != "SQL" && transform != "Native" {
			transform = "SQL"
		}
		sourceCol := strings.ToLower(strings.TrimSpace(ce.SourceColumn))
		targetCol := strings.ToLower(strings.TrimSpace(ce.TargetColumn))
		if sourceCol == "" || targetCol == "" {
			continue
		}
		edgeSource := strings.TrimSpace(ce.EdgeSource)
		switch edgeSource {
		case "snowflake_ddl", "snowflake_dependency", "snowflake_get_lineage", "snowflake_access_history", "query_history":
		default:
			edgeSource = "snowflake_ddl"
		}
		if _, ierr := q.InsertLineageColumnEdge(ctx, sqlcdb.InsertLineageColumnEdgeParams{
			FromAssetID: sourceID,
			FromColumn:  sourceCol,
			ToAssetID:   targetID,
			ToColumn:    targetCol,
			EdgeSource:  edgeSource,
			Transform:   transform,
		}); ierr != nil {
			return 0, 0, nil, fmt.Errorf("insert snowflake column lineage edge: %w", ierr)
		}
		colEdgesInserted++
		addTarget(targetID)
		colTargets = append(colTargets, ColumnRef{AssetID: targetID, Column: targetCol})
	}
	return edgesInserted, colEdgesInserted, colTargets, nil
}

func resolveSnowflakeService(ctx context.Context, q *sqlcdb.Queries, serviceID, serviceName string) (pgtype.UUID, string, bool, error) {
	if strings.TrimSpace(serviceID) != "" {
		if sid, err := uuid.Parse(strings.TrimSpace(serviceID)); err == nil {
			svc, serr := q.GetServiceTarget(ctx, pgtype.UUID{Bytes: sid, Valid: true})
			if serr == nil {
				return svc.ID, strings.ToLower(svc.Name), true, nil
			}
			if !errors.Is(serr, pgx.ErrNoRows) {
				return pgtype.UUID{}, "", false, serr
			}
		}
	}
	name := strings.ToLower(strings.TrimSpace(serviceName))
	if name == "" {
		return pgtype.UUID{}, "", false, nil
	}
	svc, err := q.GetServiceByName(ctx, name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, "", false, nil
		}
		return pgtype.UUID{}, "", false, err
	}
	return svc.ID, strings.ToLower(svc.Name), true, nil
}

func markSnowflakeStale(ctx context.Context, q *sqlcdb.Queries, serviceID pgtype.UUID, runID string, scope SnowflakeScope) (int, error) {
	// Reset previously stale assets that were seen in this run.
	_, _ = q.ResetStaleForSeenRun(ctx, sqlcdb.ResetStaleForSeenRunParams{ServiceID: serviceID, RunID: runID})

	dbs := lowerStrings(scope.Databases)
	schemas := lowerStrings(scope.Schemas)
	rows, err := q.ListCatalogAssetsByServiceForStale(ctx, sqlcdb.ListCatalogAssetsByServiceForStaleParams{
		ServiceID: serviceID,
		RunID:     pgtype.Text{String: runID, Valid: true},
		Databases: dbs,
		Schemas:   schemas,
	})
	if err != nil {
		return 0, fmt.Errorf("list stale assets: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	// Avoid marking stub assets (never seen in Snowflake scope) as stale.
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	changed, err := q.MarkCatalogAssetsStale(ctx, ids)
	if err != nil {
		return 0, fmt.Errorf("mark stale assets: %w", err)
	}
	return int(changed), nil
}
