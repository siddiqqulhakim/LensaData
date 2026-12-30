package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// SnowflakeFacet is the structured Snowflake metadata payload carried in
// metadata.lensadata_snowflake.
type SnowflakeFacet struct {
	BatchIndex       int                   `json:"batch_index"`
	BatchTotal       int                   `json:"batch_total"`
	IsFinal          bool                  `json:"is_final"`
	Finalize         bool                  `json:"finalize"`
	PoliciesIncluded bool                  `json:"policies_included"`
	GrantsIncluded   bool                  `json:"grants_included"`
	ServiceID        string                `json:"service_id"`
	Service          string                `json:"service_name"`
	Scope            SnowflakeScope        `json:"scope"`
	Assets           []SnowflakeAsset      `json:"assets"`
	Edges            []SnowflakeEdge       `json:"edges"`
	ColumnEdges      []SnowflakeColumnEdge `json:"column_edges"`
	DqScores                    []SnowflakeDqScore            `json:"dq_scores"`
	MarketplaceListingsIncluded bool                          `json:"marketplace_listings_included"`
	MarketplaceListings         []SnowflakeMarketplaceListing `json:"marketplace_listings"`
	Warnings                    []string                      `json:"warnings"`
}

// SnowflakeEdge is one table-level lineage edge from Snowflake DDL or OBJECT_DEPENDENCIES.
type SnowflakeEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	TargetAssetKey string `json:"target_asset_key"`
	EdgeSource     string `json:"edge_source"`
}

// SnowflakeColumnEdge is one column-level lineage edge from Snowflake DDL (sqlglot).
type SnowflakeColumnEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	SourceColumn   string `json:"source_column"`
	TargetAssetKey string `json:"target_asset_key"`
	TargetColumn   string `json:"target_column"`
	Transform      string `json:"transform"`
	EdgeSource     string `json:"edge_source"`
}

// SnowflakeScope limits stale detection to the ingested databases/schemas.
type SnowflakeScope struct {
	Databases    []string `json:"databases"`
	Schemas      []string `json:"schemas"`
	IncludeViews bool     `json:"include_views"`
}

// SnowflakeAsset is one Snowflake table/view/semantic_view object with physical metadata.
type SnowflakeAsset struct {
	AssetKey           string                 `json:"asset_key"`
	Database           string                 `json:"database"`
	Schema             string                 `json:"schema"`
	Name               string                 `json:"name"`
	TableType          string                 `json:"table_type"`
	AssetType          string                 `json:"asset_type"`
	Description        string                 `json:"description"`
	RowCount           *int64                 `json:"row_count"`
	SizeBytes          *int64                 `json:"bytes"`
	CreatedAt          string                 `json:"created_at"`
	LastAlteredAt      string                 `json:"last_altered_at"`
	DDL                string                 `json:"ddl"`
	Columns            []SnowflakeColumn      `json:"columns"`
	ObjectTags         []SnowflakeTagValue    `json:"object_tags"`
	Owner              string                 `json:"owner"`
	SnowflakeOwnerRole string                 `json:"snowflake_owner_role"`
	IsSecure           bool                   `json:"is_secure"`
	SemanticView       *SnowflakeSemanticView `json:"semantic_view,omitempty"`
	Policies           []SnowflakePolicyRef   `json:"policies"`
	Grants             []SnowflakeGrant       `json:"grants"`
	PoliciesIncluded      bool                   `json:"policies_included"`
	GrantsIncluded        bool                   `json:"grants_included"`
	SecurityOnly          bool                   `json:"security_only"`
	SampleData            *SnowflakeSampleData   `json:"sample_data,omitempty"`
	SampleQueries         []SnowflakeSampleQuery `json:"sample_queries"`
	SampleDataIncluded    bool                   `json:"sample_data_included"`
	SampleQueriesIncluded bool                   `json:"sample_queries_included"`
	ClusteringKey         string                 `json:"clustering_key"`
	RetentionTime         *int64                 `json:"retention_time"`
	Comment               string                 `json:"comment"`
}

// SnowflakeSampleData carries sampled preview rows and redaction metadata for one asset.
type SnowflakeSampleData struct {
	Columns         []map[string]any `json:"columns"`
	Rows            []map[string]any `json:"rows"`
	RowLimit        int              `json:"row_limit"`
	RowCountSampled int              `json:"row_count_sampled"`
	RedactedColumns []string         `json:"redacted_columns"`
	Warnings        []string         `json:"warnings"`
	SampledAt       string           `json:"sampled_at"`
}

// SnowflakeSampleQuery carries one auto-extracted or starter sample query for an asset.
type SnowflakeSampleQuery struct {
	Title          string `json:"title"`
	Description    string `json:"description"`
	SQLText        string `json:"sql_text"`
	Language       string `json:"language"`
	Source         string `json:"source"`
	ExecutionCount int    `json:"execution_count"`
	AvgDurationMs  *int   `json:"avg_duration_ms"`
	LastExecutedAt string `json:"last_executed_at"`
}

// SnowflakeSemanticView holds structured metadata for Snowflake SEMANTIC VIEW objects.
type SnowflakeSemanticView struct {
	LogicalTables []map[string]any `json:"logical_tables"`
	Dimensions    []map[string]any `json:"dimensions"`
	Facts         []map[string]any `json:"facts"`
	Metrics       []map[string]any `json:"metrics"`
	Relationships []map[string]any `json:"relationships"`
	SourceTables  []string         `json:"source_tables"`
}

// SnowflakePolicyRef is one Snowflake policy applied to an asset or column.
type SnowflakePolicyRef struct {
	PolicyName        string   `json:"policy_name"`
	PolicyDB          string   `json:"policy_db"`
	PolicySchema      string   `json:"policy_schema"`
	PolicyFQN         string   `json:"policy_fqn"`
	PolicyKind        string   `json:"policy_kind"`
	RefColumnName     string   `json:"ref_column_name"`
	RefArgColumnNames []string `json:"ref_arg_column_names"`
	TagDB             string   `json:"tag_db"`
	TagSchema         string   `json:"tag_schema"`
	TagName           string   `json:"tag_name"`
	TagValue          string   `json:"tag_value"`
	PolicyStatus      string   `json:"policy_status"`
	BodyExcerpt       string   `json:"body_excerpt"`
}

// SnowflakeGrant is one privilege grant on a Snowflake object.
type SnowflakeGrant struct {
	GranteeName string `json:"grantee_name"`
	GranteeType string `json:"grantee_type"`
	Privilege   string `json:"privilege"`
	GrantOption bool   `json:"grant_option"`
	GrantedBy   string `json:"granted_by"`
}

// SnowflakeColumn carries physical column metadata from INFORMATION_SCHEMA.COLUMNS.
type SnowflakeColumn struct {
	Name            string         `json:"name"`
	OrdinalPosition *int           `json:"ordinal_position"`
	DataType        string         `json:"data_type"`
	IsNullable      *bool          `json:"is_nullable"`
	DefaultValue    string         `json:"default_value"`
	Comment         string         `json:"comment"`
	IsPrimaryKey    bool           `json:"is_primary_key"`
	IsForeignKey    bool           `json:"is_foreign_key"`
	ForeignKeyRef   *FKeyRef       `json:"foreign_key_ref"`
	IsMasked        bool           `json:"is_masked"`
	Meta            map[string]any `json:"meta"`
}

// FKeyRef is the referenced table/column for a foreign key.
type FKeyRef struct {
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	Column   string `json:"column"`
}

// SnowflakeTagValue is one Snowflake object tag reference.
type SnowflakeTagValue struct {
	TagName    string `json:"tag_name"`
	TagValue   string `json:"tag_value"`
	Level      string `json:"level"`
	ColumnName string `json:"column_name"`
}

// SnowflakeIngestResult counts what a Snowflake batch changed and reports stale marks.
type SnowflakeIngestResult struct {
	AssetsUpserted        int
	AssetsEnriched        int
	AssetsStale           int
	ColumnsUpserted       int
	TagsUpserted          int
	PoliciesUpserted      int
	GrantsUpserted        int
	SampledAssets         int
	SampleQueriesUpserted       int
	DqScoresUpserted            int
	MarketplaceListingsUpserted int
	EdgesUpserted               int
	ColumnEdgesUpserted   int
	Warnings              []string
}

const (
	snowflakePlatform = "snowflake"
	snowflakeTagGroup = "snowflake"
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

	// --- assets ---
	for _, a := range facet.Assets {
		upserted, enriched, colCount, tagCount, polCount, grantCount, sampled, sqCount, aerr := upsertSnowflakeAsset(ctx, q, serviceID, serviceName, defaultDomainID, runID, a)
		if aerr != nil {
			return SnowflakeIngestResult{}, fmt.Errorf("upsert snowflake asset %q: %w", a.AssetKey, aerr)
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
	_ = prevWarnings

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
		if e, ce, perr := processSnowflakeEdges(ctx, q, serviceID, serviceName, defaultDomainID, runID, facet, addTarget); perr != nil {
			return SnowflakeIngestResult{}, perr
		} else {
			res.EdgesUpserted += e
			res.ColumnEdgesUpserted += ce
		}
		// Reconcile PII/sensitivity propagation for downstream targets touched by new edges.
		var colTargets []ColumnRef
		for _, ce := range facet.ColumnEdges {
			tgtKey := strings.ToLower(strings.TrimSpace(ce.TargetAssetKey))
			tgtID, terr := q.GetCatalogAssetIDByKeyLower(ctx, tgtKey)
			if terr != nil {
				continue
			}
			colName := strings.ToLower(strings.TrimSpace(ce.TargetColumn))
			if colName != "" {
				colTargets = append(colTargets, ColumnRef{AssetID: tgtID, Column: colName})
			}
		}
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

		// Persist progress; the following dbt batch shares the same ingestion_run row.
		status := "completed"
		if eventType == "FAIL" || eventType == "ABORT" {
			status = "failed"
		}
		_ = status
	}

	// --- run summary / status ---
	summaryJSON, _ := json.Marshal(map[string]any{
		"flash": map[string]any{
			"assets_upserted":       res.AssetsUpserted,
			"assets_enriched":       res.AssetsEnriched,
			"assets_stale":          res.AssetsStale,
			"columns":               res.ColumnsUpserted,
			"object_tags":           res.TagsUpserted,
			"policies_upserted":       res.PoliciesUpserted,
			"grants_upserted":         res.GrantsUpserted,
			"sampled_assets":          res.SampledAssets,
			"sample_queries_upserted": res.SampleQueriesUpserted,
			"edges_upserted":          res.EdgesUpserted,
			"column_edges_upserted": res.ColumnEdgesUpserted,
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
	_ = run
	return res, nil
}

// ensureSnowflakeEdgeAsset resolves a 4-segment lowercase FQN to an asset id, creating a
// stub asset when the referenced object is outside the ingested scope.
func ensureSnowflakeEdgeAsset(ctx context.Context, q *sqlcdb.Queries, key string, serviceID pgtype.UUID, serviceName string, defaultDomainID pgtype.UUID, runID string) (pgtype.UUID, error) {
	id, err := q.GetCatalogAssetIDByKeyLower(ctx, key)
	if err == nil {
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
	return q.UpsertSnowflakeStubAsset(ctx, sqlcdb.UpsertSnowflakeStubAssetParams{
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
}

// processSnowflakeEdges inserts Snowflake table and column lineage edges without
// touching edges from other sources (dbt/query_history), and reports each downstream
// target for PII propagation.
func processSnowflakeEdges(
	ctx context.Context,
	q *sqlcdb.Queries,
	serviceID pgtype.UUID,
	serviceName string,
	defaultDomainID pgtype.UUID,
	runID string,
	facet SnowflakeFacet,
	addTarget func(pgtype.UUID),
) (edgesInserted, colEdgesInserted int, err error) {
	for _, e := range facet.Edges {
		sourceKey := strings.ToLower(strings.TrimSpace(e.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(e.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) {
			return 0, 0, fmt.Errorf("invalid snowflake lineage asset key: %q -> %q", sourceKey, targetKey)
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
		sourceID, serr := ensureSnowflakeEdgeAsset(ctx, q, sourceKey, serviceID, serviceName, defaultDomainID, runID)
		if serr != nil {
			return 0, 0, fmt.Errorf("resolve lineage source %q: %w", sourceKey, serr)
		}
		targetID, terr := ensureSnowflakeEdgeAsset(ctx, q, targetKey, serviceID, serviceName, defaultDomainID, runID)
		if terr != nil {
			return 0, 0, fmt.Errorf("resolve lineage target %q: %w", targetKey, terr)
		}
		if _, ierr := q.InsertLineageEdge(ctx, sqlcdb.InsertLineageEdgeParams{
			SourceAssetID: sourceID,
			TargetAssetID: targetID,
			EdgeSource:    edgeSource,
		}); ierr != nil {
			return 0, 0, fmt.Errorf("insert snowflake lineage edge: %w", ierr)
		}
		edgesInserted++
		addTarget(targetID)
	}

	for _, ce := range facet.ColumnEdges {
		sourceKey := strings.ToLower(strings.TrimSpace(ce.SourceAssetKey))
		targetKey := strings.ToLower(strings.TrimSpace(ce.TargetAssetKey))
		if !assetKeyRe.MatchString(sourceKey) || !assetKeyRe.MatchString(targetKey) {
			return 0, 0, fmt.Errorf("invalid snowflake column lineage asset key: %q -> %q", sourceKey, targetKey)
		}
		if sourceKey == targetKey {
			continue
		}
		sourceID, serr := q.GetCatalogAssetIDByKeyLower(ctx, sourceKey)
		if serr != nil {
			if errors.Is(serr, pgx.ErrNoRows) {
				continue // column edges only between registered assets
			}
			return 0, 0, serr
		}
		targetID, terr := q.GetCatalogAssetIDByKeyLower(ctx, targetKey)
		if terr != nil {
			if errors.Is(terr, pgx.ErrNoRows) {
				continue
			}
			return 0, 0, terr
		}
		if stub, sterr := q.IsStubAsset(ctx, sourceID); sterr == nil && stub {
			continue
		}
		if stub, sterr := q.IsStubAsset(ctx, targetID); sterr == nil && stub {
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
			return 0, 0, fmt.Errorf("insert snowflake column lineage edge: %w", ierr)
		}
		colEdgesInserted++
		addTarget(targetID)
	}
	return edgesInserted, colEdgesInserted, nil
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

func upsertSnowflakeAsset(ctx context.Context, q *sqlcdb.Queries, serviceID pgtype.UUID, serviceName string, defaultDomainID pgtype.UUID, runID string, a SnowflakeAsset) (assets, enriched, columns, tags, policies, grants, sampled, sampleQueries int, err error) {
	name := strings.ToLower(strings.TrimSpace(a.Name))
	database := strings.ToLower(strings.TrimSpace(a.Database))
	schemaName := strings.ToLower(strings.TrimSpace(a.Schema))
	if name == "" || database == "" || schemaName == "" {
		key := strings.ToLower(strings.TrimSpace(a.AssetKey))
		seg := splitKey(key)
		if database == "" {
			database = seg[1]
		}
		if schemaName == "" {
			schemaName = seg[2]
		}
		if name == "" {
			name = seg[3]
		}
	}
	key := BuildAssetFQN(serviceName, database, schemaName, name)
	assetType := normalizeAssetType(a.AssetType, a.TableType)
	ownerRole := strings.TrimSpace(a.SnowflakeOwnerRole)
	if ownerRole == "" {
		ownerRole = strings.TrimSpace(a.Owner)
	}

	sfMeta := map[string]any{
		"table_type":     strings.ToUpper(strings.TrimSpace(a.TableType)),
		"table_owner":    ownerRole,
		"clustering_key": a.ClusteringKey,
		"retention_time": a.RetentionTime,
		"comment":        a.Comment,
		"created_at":     a.CreatedAt,
		"last_altered":   a.LastAlteredAt,
	}
	if a.SemanticView != nil {
		sfMeta["semantic_view"] = a.SemanticView
	}
	meta := map[string]any{"snowflake": sfMeta}
	metaJSON, _ := json.Marshal(meta)

	var lastAltered pgtype.Timestamptz
	if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(a.LastAlteredAt)); perr == nil {
		lastAltered = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
	}

	existing, gerr := q.GetCatalogAssetIDByKeyLower(ctx, key)
	// Determine enrichment before upsert (existing asset without snowflake origin that
	// already had dbt metadata = an asset enriched by Snowflake).
	preExisting := gerr == nil
	preOrigins := []string{}
	preStub := false
	if preExisting {
		if origins, oerr := q.GetCatalogAssetOriginsByID(ctx, existing); oerr == nil {
			preOrigins = origins
		}
		if isStub, serr := q.IsStubAsset(ctx, existing); serr == nil {
			preStub = isStub
		}
	}

	upserted, rerr := q.UpsertSnowflakeAsset(ctx, sqlcdb.UpsertSnowflakeAssetParams{
		AssetKey:           key,
		Platform:           snowflakePlatform,
		ServiceName:        serviceName,
		ServiceID:          serviceID,
		DatabaseName:       database,
		SchemaName:         schemaName,
		Name:               name,
		AssetType:          assetType,
		TableType:          pgtype.Text{String: strings.ToUpper(strings.TrimSpace(a.TableType)), Valid: strings.TrimSpace(a.TableType) != ""},
		DomainID:           defaultDomainID,
		ManualOverrides:    []string{},
		Description:        strings.TrimSpace(a.Description),
		Meta:               metaJSON,
		Ddl:                a.DDL,
		LastAlteredAt:      lastAltered,
		RunID:              pgtype.Text{String: runID, Valid: true},
		IsSecure:           a.IsSecure,
		SnowflakeOwnerRole: ownerRole,
		SecurityOnly:       a.SecurityOnly,
	})
	if rerr != nil {
		return 0, 0, 0, 0, 0, 0, 0, 0, rerr
	}
	if !a.SecurityOnly {
		assets = 1
		if preExisting && !preStub {
			hasSF := false
			for _, o := range preOrigins {
				if o == snowflakePlatform {
					hasSF = true
					break
				}
			}
			hasDbt := false
			for _, o := range preOrigins {
				if o == "dbt" {
					hasDbt = true
					break
				}
			}
			if hasDbt && !hasSF {
				enriched = 1
			}
		}
	}

	// Stats, columns, and tags are skipped on security_only follow-up batches.
	if !a.SecurityOnly {
		// Stats -> asset_profiles (only when non-nil).
		if a.RowCount != nil || a.SizeBytes != nil {
			var rc, sz pgtype.Int8
			if a.RowCount != nil {
				rc = pgtype.Int8{Int64: *a.RowCount, Valid: true}
			}
			if a.SizeBytes != nil {
				sz = pgtype.Int8{Int64: *a.SizeBytes, Valid: true}
			}
			_, _ = q.UpsertSnowflakeAssetProfile(ctx, sqlcdb.UpsertSnowflakeAssetProfileParams{
				AssetID: upserted.ID, RowCount: rc, SizeBytes: sz,
			})
		}

		// --- columns ---
		lockedCols, _ := ListManualColumnLocks(ctx, q, upserted.ID)
		pkCols := map[string]bool{}
		fkCols := map[string]*FKeyRef{}
		for _, c := range a.Columns {
			low := strings.ToLower(strings.TrimSpace(c.Name))
			if low == "" {
				continue
			}
			if c.IsPrimaryKey {
				pkCols[low] = true
			}
			if c.IsForeignKey && c.ForeignKeyRef != nil {
				fkCols[low] = c.ForeignKeyRef
			}
		}
		// Reset structural flags so a removed PK/FK in source is reflected for this snapshot.
		// (Safe: only flags owned by Snowflake.)
		for _, c := range a.Columns {
			low := strings.ToLower(strings.TrimSpace(c.Name))
			if low == "" {
				continue
			}
			var ord pgtype.Int4
			if c.OrdinalPosition != nil {
				ord = pgtype.Int4{Int32: int32(*c.OrdinalPosition), Valid: true}
			}
			var nullable pgtype.Bool
			if c.IsNullable != nil {
				nullable = pgtype.Bool{Bool: *c.IsNullable, Valid: true}
			}
			var fkJSON []byte
			if ref := fkCols[low]; ref != nil {
				fkJSON, _ = json.Marshal(ref)
			}
			colMetaObj := map[string]any{
				"snowflake": map[string]any{
					"ordinal_position": c.OrdinalPosition,
					"is_nullable":      c.IsNullable,
					"default":          c.DefaultValue,
				},
			}
			for mk, mv := range c.Meta {
				if mk != "snowflake" {
					colMetaObj[mk] = mv
				}
			}
			colMeta, _ := json.Marshal(colMetaObj)
			desc := strings.TrimSpace(c.Comment)
			existingCol, cerr := q.GetCatalogColumnByLowerName(ctx, sqlcdb.GetCatalogColumnByLowerNameParams{AssetID: upserted.ID, Name: low})
			if cerr == nil {
				// Overwrite comment only when existing description is empty (dbt non-empty wins).
				overwrite := strings.TrimSpace(existingCol.Description) == ""
				if _, uerr := q.UpdateSnowflakeColumn(ctx, sqlcdb.UpdateSnowflakeColumnParams{
					DataType:             c.DataType,
					OrdinalPosition:      ord,
					LockedColumns:        lockedCols,
					OverwriteDescription: overwrite,
					Description:          desc,
					Meta:                 colMeta,
					IsNullable:           nullable,
					DefaultValue:         c.DefaultValue,
					IsPrimaryKey:         pkCols[low],
					IsForeignKey:         fkCols[low] != nil,
					ForeignKeyRef:        fkJSON,
					ID:                   existingCol.ID,
				}); uerr == nil {
					columns++
				}
			} else {
				if _, ierr := q.InsertSnowflakeColumn(ctx, sqlcdb.InsertSnowflakeColumnParams{
					AssetID:         upserted.ID,
					Name:            low,
					OrdinalPosition: ord,
					DataType:        pgtype.Text{String: c.DataType, Valid: c.DataType != ""},
					LockedColumns:   lockedCols,
					Description:     desc,
					Meta:            colMeta,
					IsNullable:      nullable,
					DefaultValue:    pgtype.Text{String: c.DefaultValue, Valid: c.DefaultValue != ""},
					IsPrimaryKey:    pkCols[low],
					IsForeignKey:    fkCols[low] != nil,
					ForeignKeyRef:   fkJSON,
				}); ierr == nil {
					columns++
				}
			}
		}

		// --- Snowflake object tags -> snowflake tag group ---
		if len(a.ObjectTags) > 0 {
			// Replace previous Snowflake-sourced tags for this asset.
			_, _ = q.DeleteSnowflakeTagAssignmentsForAsset(ctx, upserted.ID)
			for _, ot := range a.ObjectTags {
				tagName := strings.TrimSpace(ot.TagName)
				if tagName == "" {
					continue
				}
				val := strings.TrimSpace(ot.TagValue)
				slugBase := TagSlug(tagName)
				if slugBase == "" {
					continue
				}
				slug := slugBase
				display := tagName
				if val != "" {
					display = fmt.Sprintf("%s=%s", tagName, val)
					if valSlug := TagSlug(val); valSlug != "" {
						slug = slugBase + "__" + valSlug
					}
				}
				tag, terr := q.UpsertSnowflakeTag(ctx, sqlcdb.UpsertSnowflakeTagParams{
					Slug: slug, Name: display, Description: "Snowflake object tag",
				})
				if terr != nil {
					continue
				}
				var col pgtype.Text
				if ot.Level == "COLUMN" && strings.TrimSpace(ot.ColumnName) != "" {
					col = pgtype.Text{String: strings.ToLower(strings.TrimSpace(ot.ColumnName)), Valid: true}
				}
				_, _ = q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
					AssetID:    upserted.ID,
					ColumnName: col,
					TagID:      tag.ID,
					Source:     snowflakeTagGroup,
				})
				tags++
			}
		}
	}

	// --- Policies Applied (Milestone 0) ---
	for _, pol := range a.Policies {
		pName := strings.TrimSpace(pol.PolicyName)
		pFQN := strings.ToLower(strings.TrimSpace(pol.PolicyFQN))
		if pName == "" || pFQN == "" {
			continue
		}
		pKind := normalizePolicyKind(pol.PolicyKind)
		argCols := lowerStrings(pol.RefArgColumnNames)
		if argCols == nil {
			argCols = []string{}
		}
		if _, perr := q.UpsertAssetPolicy(ctx, sqlcdb.UpsertAssetPolicyParams{
			AssetID:           upserted.ID,
			PolicyName:        pName,
			PolicyDb:          strings.TrimSpace(pol.PolicyDB),
			PolicySchema:      strings.TrimSpace(pol.PolicySchema),
			PolicyFqn:         pFQN,
			PolicyKind:        pKind,
			RefColumnName:     strings.ToLower(strings.TrimSpace(pol.RefColumnName)),
			RefArgColumnNames: argCols,
			TagDb:             strings.TrimSpace(pol.TagDB),
			TagSchema:         strings.TrimSpace(pol.TagSchema),
			TagName:           strings.TrimSpace(pol.TagName),
			TagValue:          strings.TrimSpace(pol.TagValue),
			PolicyStatus:      strings.TrimSpace(pol.PolicyStatus),
			BodyExcerpt:       strings.TrimSpace(pol.BodyExcerpt),
			Source:            snowflakePlatform,
			LastSeenRunID:     pgtype.Text{String: runID, Valid: true},
		}); perr != nil {
			return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert policy %q: %w", pFQN, perr)
		}
		policies++
	}
	if a.PoliciesIncluded {
		if _, derr := q.DeleteStaleAssetPolicies(ctx, sqlcdb.DeleteStaleAssetPoliciesParams{
			AssetID: upserted.ID,
			RunID:   runID,
		}); derr != nil {
			return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("delete stale policies: %w", derr)
		}
		_, _ = q.ResetColumnMaskedFlagsForAsset(ctx, upserted.ID)
		_, _ = q.MarkMaskedColumnsForAsset(ctx, upserted.ID)
	} else if len(a.Policies) > 0 {
		_, _ = q.MarkMaskedColumnsForAsset(ctx, upserted.ID)
	}

	// --- Security Grants (Milestone 0) ---
	for _, g := range a.Grants {
		grantee := strings.ToUpper(strings.TrimSpace(g.GranteeName))
		priv := strings.ToUpper(strings.TrimSpace(g.Privilege))
		if grantee == "" || priv == "" {
			continue
		}
		gType := normalizeGranteeType(g.GranteeType)
		if _, gerr := q.UpsertAssetGrant(ctx, sqlcdb.UpsertAssetGrantParams{
			AssetID:       upserted.ID,
			GranteeName:   grantee,
			GranteeType:   gType,
			Privilege:     priv,
			GrantOption:   g.GrantOption,
			GrantedBy:     strings.TrimSpace(g.GrantedBy),
			LastSeenRunID: pgtype.Text{String: runID, Valid: true},
		}); gerr != nil {
			return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert grant %q/%q: %w", grantee, priv, gerr)
		}
		grants++
	}
	if a.GrantsIncluded {
		if _, derr := q.DeleteStaleAssetGrants(ctx, sqlcdb.DeleteStaleAssetGrantsParams{
			AssetID: upserted.ID,
			RunID:   runID,
		}); derr != nil {
			return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("delete stale grants: %w", derr)
		}
	}

	// --- Sample Data (Milestone 1) ---
	if a.SampleDataIncluded && a.SampleData != nil {
		sd := a.SampleData
		colsVal := sd.Columns
		if colsVal == nil {
			colsVal = []map[string]any{}
		}
		rowsVal := sd.Rows
		if rowsVal == nil {
			rowsVal = []map[string]any{}
		}
		rowLim := sd.RowLimit
		if rowLim < 1 {
			rowLim = 10
		}
		if rowLim > 50 {
			rowLim = 50
		}
		redacted := lowerStrings(sd.RedactedColumns)
		if redacted == nil {
			redacted = []string{}
		}
		warns := sd.Warnings
		if warns == nil {
			warns = []string{}
		}
		var sampledAt pgtype.Timestamptz
		if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(sd.SampledAt)); perr == nil {
			sampledAt = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
		} else {
			sampledAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		}
		if _, serr := q.UpsertAssetSampleData(ctx, sqlcdb.UpsertAssetSampleDataParams{
			AssetID:         upserted.ID,
			Columns:         mustJSON(colsVal),
			Rows:            mustJSON(rowsVal),
			RowLimit:        int32(rowLim),
			RowCountSampled: int32(sd.RowCountSampled),
			RedactedColumns: redacted,
			Warnings:        warns,
			RunID:           runID,
			SampledAt:       sampledAt,
		}); serr != nil {
			return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert sample data: %w", serr)
		}
		sampled = 1
	}

	// --- Sample Queries (Milestone 1; never touches source='manual') ---
	if a.SampleQueriesIncluded {
		for _, sq := range a.SampleQueries {
			title := strings.TrimSpace(sq.Title)
			sqlText := strings.TrimSpace(sq.SQLText)
			src := strings.ToLower(strings.TrimSpace(sq.Source))
			if title == "" || sqlText == "" {
				continue
			}
			if src != "query_history" && src != "auto_template" {
				src = "query_history"
			}
			var avgMs pgtype.Int4
			if sq.AvgDurationMs != nil {
				avgMs = pgtype.Int4{Int32: int32(*sq.AvgDurationMs), Valid: true}
			}
			var lastExec pgtype.Timestamptz
			if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(sq.LastExecutedAt)); perr == nil {
				lastExec = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
			}
			if _, qerr := q.UpsertAutoSampleQuery(ctx, sqlcdb.UpsertAutoSampleQueryParams{
				AssetID:        upserted.ID,
				Title:          title,
				Description:    strings.TrimSpace(sq.Description),
				SqlText:        sqlText,
				Language:       strings.TrimSpace(sq.Language),
				Source:         src,
				ExecutionCount: int32(sq.ExecutionCount),
				AvgDurationMs:  avgMs,
				LastExecutedAt: lastExec,
				SqlHash:        NormalizeSQLHash(sqlText),
				LastSeenRunID:  pgtype.Text{String: runID, Valid: true},
			}); qerr != nil {
				return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("upsert sample query: %w", qerr)
			}
			sampleQueries++
		}
		if _, derr := q.DeleteStaleAutoSampleQueries(ctx, sqlcdb.DeleteStaleAutoSampleQueriesParams{
			AssetID: upserted.ID,
			RunID:   runID,
		}); derr != nil {
			return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, fmt.Errorf("delete stale sample queries: %w", derr)
		}
	}

	return assets, enriched, columns, tags, policies, grants, sampled, sampleQueries, nil
}

// NormalizeSQLHash computes a stable sha256 hex digest of whitespace-normalized lowercase SQL.
func NormalizeSQLHash(sqlText string) string {
	norm := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(sqlText)), " "))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

func normalizePolicyKind(kind string) string {
	switch strings.ToUpper(strings.TrimSpace(kind)) {
	case "MASKING_POLICY":
		return "MASKING_POLICY"
	case "ROW_ACCESS_POLICY":
		return "ROW_ACCESS_POLICY"
	case "AGGREGATION_POLICY":
		return "AGGREGATION_POLICY"
	case "PROJECTION_POLICY":
		return "PROJECTION_POLICY"
	case "PRIVACY_POLICY":
		return "PRIVACY_POLICY"
	default:
		return "OTHER"
	}
}

func normalizeGranteeType(gt string) string {
	switch strings.ToUpper(strings.TrimSpace(gt)) {
	case "ROLE", "DATABASE_ROLE", "USER", "SHARE":
		return strings.ToUpper(strings.TrimSpace(gt))
	case "":
		return "ROLE"
	default:
		return "OTHER"
	}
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

func lowerStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeAssetType(assetType, tableType string) string {
	at := strings.ToLower(strings.TrimSpace(assetType))
	if at == "semantic_view" {
		return "semantic_view"
	}
	if at != "" && at != "table" && at != "source" {
		return at
	}
	tt := strings.ToUpper(strings.TrimSpace(tableType))
	switch {
	case strings.Contains(tt, "SEMANTIC VIEW"):
		return "semantic_view"
	case strings.Contains(tt, "MATERIALIZED VIEW"):
		return "view"
	case strings.Contains(tt, "DYNAMIC TABLE"):
		return "table"
	case tt == "VIEW":
		return "view"
	case strings.Contains(tt, "EXTERNAL"):
		return "table"
	default:
		return "table"
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 {
		return []byte("[]")
	}
	return b
}