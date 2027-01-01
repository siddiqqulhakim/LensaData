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

// QueriesFacet is the structured query-history payload carried in metadata.lensadata_queries.
type QueriesFacet struct {
	BatchIndex int            `json:"batch_index"`
	BatchTotal int            `json:"batch_total"`
	IsFinal    bool           `json:"is_final"`
	Queries    []QueryLineage `json:"queries"`
}

type QueryLineage struct {
	QueryID        string           `json:"query_id"`
	Dialect        string           `json:"dialect"`
	ExecutedAt     string           `json:"executed_at"`
	TargetAssetKey string           `json:"target_asset_key"`
	TargetAsset    QueryTargetAsset `json:"target_asset"`
	TableEdges     []DbtEdge        `json:"table_edges"`
	ColumnEdges    []DbtColumnEdge  `json:"column_edges"`
}

type QueryTargetAsset struct {
	AssetKey    string             `json:"asset_key"`
	Platform    string             `json:"platform"`
	Database    string             `json:"database"`
	Schema      string             `json:"schema"`
	Name        string             `json:"name"`
	AssetType   string             `json:"asset_type"`
	Description string             `json:"description"`
	DomainSlug  string             `json:"domain_slug"`
	Columns     []QueryAssetColumn `json:"columns"`
}

type QueryAssetColumn struct {
	Name     string `json:"name"`
	DataType string `json:"data_type"`
}

// IngestQueriesBatch upserts target assets (as table/view), lineage edges and column edges
// derived from query history. It also records an ingestion_run with source_type 'query_history'.
func IngestQueriesBatch(ctx context.Context, tx pgx.Tx, runID, producer, eventType string, facet QueriesFacet) (IngestResult, error) {
	q := sqlcdb.New(tx)
	res := IngestResult{}
	cache := newBatchCache()

	domainCache := map[string]pgtype.UUID{}
	resolveDomain := func(slug string) (pgtype.UUID, error) {
		key := strings.ToLower(strings.TrimSpace(slug))
		if key == "" {
			key = defaultDomain
		}
		if id, ok := domainCache[key]; ok {
			return id, nil
		}
		id, err := resolveDomainID(ctx, q, key)
		if err != nil {
			return pgtype.UUID{}, err
		}
		domainCache[key] = id
		return id, nil
	}

	uploaded := 0
	edges := 0
	colEdges := 0
	for _, ql := range facet.Queries {
		targetKey, err := normalizeKey(ql.TargetAssetKey)
		if err != nil {
			if ql.TargetAsset.AssetKey == "" {
				continue
			}
			targetKey, err = normalizeKey(ql.TargetAsset.AssetKey)
			if err != nil {
				return IngestResult{}, err
			}
		}
		ta := ql.TargetAsset
		seg := splitKey(targetKey)
		platform := strings.ToLower(strings.TrimSpace(ta.Platform))
		if platform == "" {
			platform = seg[0]
		}
		databaseName := strings.TrimSpace(ta.Database)
		if databaseName == "" {
			databaseName = seg[1]
		}
		schemaName := strings.TrimSpace(ta.Schema)
		if schemaName == "" {
			schemaName = seg[2]
		}
		name := strings.TrimSpace(ta.Name)
		if name == "" {
			name = seg[3]
		}
		assetType := strings.TrimSpace(ta.AssetType)
		if assetType == "" {
			assetType = "table"
		}
		domainSlug := strings.TrimSpace(ta.DomainSlug)
		if domainSlug == "" {
			domainSlug = defaultDomain
		}
		domainID, derr := resolveDomain(domainSlug)
		if derr != nil {
			return IngestResult{}, derr
		}
		cols := make([]DbtColumn, 0, len(ta.Columns))
		for _, c := range ta.Columns {
			cols = append(cols, DbtColumn{Name: c.Name, DataType: c.DataType})
		}
		a := DbtAsset{
			AssetKey:    targetKey,
			Platform:    platform,
			Database:    databaseName,
			Schema:      schemaName,
			Name:        name,
			AssetType:   assetType,
			Description: ta.Description,
			DomainSlug:  domainSlug,
			Columns:     cols,
			Tags:        []string{},
		}
		assetID, resolvedKey, aerr := upsertAsset(ctx, q, cache, a, "", func(string) (pgtype.UUID, error) { return domainID, nil }, platform)
		if aerr != nil {
			return IngestResult{}, fmt.Errorf("upsert query target %q: %w", targetKey, aerr)
		}
		cache.putAssetID(resolvedKey, assetID)
		if len(cols) > 0 {
			lockedCols, _ := q.ListManualColumnLocks(ctx, assetID)
			existingCols := loadExistingColumnsMap(ctx, q, assetID)
			for _, c := range cols {
				if cerr := upsertColumn(ctx, q, assetID, c, lockedCols, existingCols); cerr != nil {
					return IngestResult{}, cerr
				}
			}
		}
		uploaded++

		for _, e := range ql.TableEdges {
			skey, serr := normalizeKey(e.SourceAssetKey)
			if serr != nil {
				return IngestResult{}, serr
			}
			tkey, terr := normalizeKey(e.TargetAssetKey)
			if terr != nil {
				return IngestResult{}, terr
			}
			srcID, err := cache.getAssetID(ctx, q, skey)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					// Stub upstream asset for query-history edges.
					sseg := splitKey(skey)
					dID, derr := resolveDomain(defaultDomain)
					if derr != nil {
						return IngestResult{}, derr
					}
					srcID, err = q.UpsertStubAsset(ctx, sqlcdb.UpsertStubAssetParams{
						AssetKey: skey, Platform: defaultPlatform, ServiceName: sseg[0], DatabaseName: sseg[1], SchemaName: sseg[2], Name: sseg[3], DomainID: dID,
						SourceOrigin: []string{platform},
					})
					if err != nil {
						return IngestResult{}, err
					}
					cache.putAssetID(skey, srcID)
				} else {
					return IngestResult{}, err
				}
			}
			tgtID, err := cache.getAssetID(ctx, q, tkey)
			if err != nil {
				return IngestResult{}, err
			}
			if _, err := q.InsertLineageEdge(ctx, sqlcdb.InsertLineageEdgeParams{
				SourceAssetID: srcID, TargetAssetID: tgtID, EdgeSource: "query_history",
			}); err != nil {
				return IngestResult{}, err
			}
			edges++
		}
		for _, ce := range ql.ColumnEdges {
			skey, serr := normalizeKey(ce.SourceAssetKey)
			if serr != nil {
				return IngestResult{}, serr
			}
			tkey, terr := normalizeKey(ce.TargetAssetKey)
			if terr != nil {
				return IngestResult{}, terr
			}
			srcID, err := cache.getAssetID(ctx, q, skey)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				return IngestResult{}, err
			}
			tgtID, err := cache.getAssetID(ctx, q, tkey)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				return IngestResult{}, err
			}
			tr := strings.TrimSpace(ce.Transform)
			if tr == "" {
				tr = "SQL"
			}
			if _, err := q.InsertLineageColumnEdge(ctx, sqlcdb.InsertLineageColumnEdgeParams{
				FromAssetID: srcID, FromColumn: strings.TrimSpace(ce.SourceColumn),
				ToAssetID: tgtID, ToColumn: strings.TrimSpace(ce.TargetColumn),
				EdgeSource: "query_history", Transform: tr,
			}); err != nil {
				return IngestResult{}, err
			}
			colEdges++
		}
	}

	// Fold query-history counters into the parent run (same run_id). A standalone
	// query-history event (e.g. CLI ingest-queries) creates its own row; when a
	// Snowflake run row exists we only bump its counters/summary and never touch
	// its status or finished_at (the finalize batch owns those).
	summary, _ := json.Marshal(map[string]any{"queries": len(facet.Queries), "batch_index": facet.BatchIndex})
	run, err := q.GetIngestionRunForUpdate(ctx, runID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return IngestResult{}, err
		}
		inserted, ierr := q.InsertIngestionRun(ctx, sqlcdb.InsertIngestionRunParams{
			SourceType: "query_history", RunID: runID, Producer: producer, Status: "completed", Summary: summary,
		})
		if ierr != nil {
			return IngestResult{}, ierr
		}
		run = sqlcdb.GetIngestionRunForUpdateRow{
			ID:      inserted.ID,
			Summary: inserted.Summary,
			Status:  inserted.Status,
		}
	} else if run.SourceType == "query_history" {
		if _, err := q.UpdateIngestionRun(ctx, sqlcdb.UpdateIngestionRunParams{
			Status: "completed", AssetsUpserted: int32(uploaded), EdgesUpserted: int32(edges),
			Summary: summary, FinishedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, ID: run.ID,
		}); err != nil {
			return IngestResult{}, err
		}
	} else {
		// Parent Snowflake run: accumulate counters and query-history stats only.
		qhStat, _ := json.Marshal(map[string]any{
			"queries": len(facet.Queries), "batch_index": facet.BatchIndex,
			"edges": edges, "column_edges": colEdges,
		})
		if _, err := q.AddQueryHistoryRunCounters(ctx, sqlcdb.AddQueryHistoryRunCountersParams{
			EdgesInc: int32(edges), ColumnEdgesInc: int32(colEdges), QueryHistory: qhStat, RunID: runID,
		}); err != nil {
			return IngestResult{}, err
		}
	}
	_ = eventType
	res.AssetsUpserted = uploaded
	res.EdgesUpserted = edges
	res.ColumnEdgesUpserted = colEdges
	return res, nil
}

func resolveDomainID(ctx context.Context, q *sqlcdb.Queries, slug string) (pgtype.UUID, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		key = defaultDomain
	}
	dom, err := q.GetActiveDomainBySlug(ctx, key)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) && key != defaultDomain {
			dom, err = q.GetActiveDomainBySlug(ctx, defaultDomain)
		}
		if err != nil && errors.Is(err, pgx.ErrNoRows) && key == defaultDomain {
			// After a nuke the domains table may be empty; auto-create the fallback
			// domain so ingestion still works cleanly.
			created, cerr := q.CreateDynamicDomain(ctx, sqlcdb.CreateDynamicDomainParams{
				Slug: defaultDomain, Name: "Default Domain", Description: "Fallback domain (auto-created)",
			})
			if cerr == nil {
				return created.ID, nil
			}
			err = cerr
		}
		if err != nil {
			return pgtype.UUID{}, fmt.Errorf("domain %q not found: %w", key, err)
		}
	}
	return dom.ID, nil
}

// uuidStr helper used in logs/audit.
func uuidStr(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
