package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

var assetKeyRe = regexp.MustCompile(`^[a-z0-9_$-]+(\.[a-z0-9_$-]+){3}$`)

const (
	maxCodeBytes    = 8192
	maxMessageChars = 500
	defaultDomain   = "default"
	defaultPlatform = "unknown"
)

// DbtFacet is the structured dbt payload carried in metadata.lensadata_dbt.
type DbtFacet struct {
	BatchIndex        int                   `json:"batch_index"`
	BatchTotal        int                   `json:"batch_total"`
	IsFinal           bool                  `json:"is_final"`
	ServiceID         string                `json:"service_id"`
	Assets            []DbtAsset            `json:"assets"`
	Edges             []DbtEdge             `json:"edges"`
	ColumnEdges       []DbtColumnEdge       `json:"column_edges"`
	QualityAssertions []DbtQualityAssertion `json:"quality_assertions"`
}

type DbtQualityAssertion struct {
	AssetKey         string         `json:"asset_key"`
	ColumnName       string         `json:"column_name"`
	AssertionType    string         `json:"assertion_type"`
	Name             string         `json:"name"`
	Config           map[string]any `json:"config"`
	Status           string         `json:"status"`
	LastResult       map[string]any `json:"last_result"`
	LastRunAt        string         `json:"last_run_at"`
	Dimension        string         `json:"dimension"`
	Severity         string         `json:"severity"`
	Blocking         *bool          `json:"blocking"`
	ThresholdPct     *float64       `json:"threshold_pct"`
	Level            string         `json:"level"`
	DbtUniqueID      string         `json:"dbt_unique_id"`
	AttachedNode     string         `json:"attached_node"`
	Alias            string         `json:"alias"`
	OriginalFilePath string         `json:"original_file_path"`
	FailCalc         string         `json:"fail_calc"`
	WarnIf           string         `json:"warn_if"`
	ErrorIf          string         `json:"error_if"`
	WhereClause      string         `json:"where"`
	RawCode          string         `json:"raw_code"`
	CompiledCode     string         `json:"compiled_code"`
	Tags             []string       `json:"tags"`
	Failures         *int           `json:"failures"`
	ExecutionTime    *float64       `json:"execution_time"`
	Message          string         `json:"message"`
	Source           string         `json:"source"`
	Kwargs           map[string]any `json:"kwargs"`
	TestMetadata     map[string]any `json:"test_metadata"`
	Meta             map[string]any `json:"meta"`
	Timing           []any          `json:"timing"`
}

type DbtColumnEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	SourceColumn   string `json:"source_column"`
	TargetAssetKey string `json:"target_asset_key"`
	TargetColumn   string `json:"target_column"`
	Transform      string `json:"transform"`
}

type DbtAsset struct {
	AssetKey        string         `json:"asset_key"`
	Platform        string         `json:"platform"`
	Database        string         `json:"database"`
	Schema          string         `json:"schema"`
	Name            string         `json:"name"`
	AssetType       string         `json:"asset_type"`
	Description     string         `json:"description"`
	DomainSlug      string         `json:"domain_slug"`
	DbtUniqueID     string         `json:"dbt_unique_id"`
	Materialization string         `json:"materialization"`
	PackageName     string         `json:"package_name"`
	Tags            []string       `json:"tags"`
	Meta            map[string]any `json:"meta"`
	OwnerHint       string         `json:"owner_hint"`
	Columns         []DbtColumn    `json:"columns"`
	RunStatus       *DbtRunStatus  `json:"run_status"`
	CatalogStats    map[string]any `json:"catalog_stats"`
	CatalogComment  string         `json:"catalog_comment"`
}

type DbtColumn struct {
	Name            string         `json:"name"`
	OrdinalPosition *int           `json:"ordinal_position"`
	DataType        string         `json:"data_type"`
	Description     string         `json:"description"`
	Tags            []string       `json:"tags"`
	Meta            map[string]any `json:"meta"`
	Constraints     []any          `json:"constraints"`
	Quote           *bool          `json:"quote"`
}

type DbtRunStatus struct {
	Status      string   `json:"status"`
	DurationMs  *float64 `json:"duration_ms"`
	CompletedAt string   `json:"completed_at"`
	Message     string   `json:"message"`
}

type DbtEdge struct {
	SourceAssetKey string `json:"source_asset_key"`
	TargetAssetKey string `json:"target_asset_key"`
}

type batchSummary struct {
	Assets   int `json:"assets"`
	Edges    int `json:"edges"`
	DqScores int `json:"dq_scores,omitempty"`
}

type runSummary struct {
	Batches          map[string]batchSummary `json:"batches"`
	BatchTotal       int                     `json:"batch_total"`
	DqScoresUpserted int                     `json:"dq_scores_upserted,omitempty"`
}

// IngestResult counts what was processed in a single batch.
type IngestResult struct {
	AssetsUpserted      int
	EdgesUpserted       int
	ColumnEdgesUpserted int
	AssertionsUpserted  int
	DqScoresUpserted    int
}


var nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

// slugify turns a display name like "Equipment & Haulage Operations" into
// "equipment_haulage_operations".
func slugify(name string) string {
	s := nonAlnumRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "_")
	s = strings.Trim(s, "_")
	if s == "" {
		s = "domain"
	}
	return s
}

// resolveDbtDomain resolves meta.data_domain (case-insensitive by slug or name),
// auto-creating the domain when missing. Returns the domain id and a flag
// indicating it came from dbt meta.
func resolveDbtDomain(ctx context.Context, q *sqlcdb.Queries, dataDomain string) (pgtype.UUID, bool, error) {
	trimmed := strings.TrimSpace(dataDomain)
	if trimmed == "" {
		return pgtype.UUID{}, false, nil
	}
	dom, err := q.FindDomainBySlugOrName(ctx, trimmed)
	if err == nil {
		return dom.ID, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, false, err
	}
	slug := slugify(trimmed)
	// Slug may already exist under a different display name (e.g. existing seed domain).
	if slug != strings.ToLower(trimmed) {
		if existing, serr := q.FindDomainBySlugOrName(ctx, slug); serr == nil {
			return existing.ID, true, nil
		}
	}
	created, cerr := q.CreateDynamicDomain(ctx, sqlcdb.CreateDynamicDomainParams{
		Slug: slug, Name: trimmed, Description: "Auto-created from dbt meta.data_domain",
	})
	if cerr != nil {
		return pgtype.UUID{}, false, cerr
	}
	return created.ID, true, nil
}

// resolveDbtOwner resolves meta.data_owner (case-insensitive by email or display name),
// auto-creating an inactive placeholder user when missing.
func resolveDbtOwner(ctx context.Context, q *sqlcdb.Queries, dataOwner string) (pgtype.UUID, bool, error) {
	trimmed := strings.TrimSpace(dataOwner)
	if trimmed == "" {
		return pgtype.UUID{}, false, nil
	}
	u, err := q.FindUserByEmailOrName(ctx, trimmed)
	if err == nil {
		return u.ID, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, false, err
	}
	emailLocal := nonAlnumRe.ReplaceAllString(strings.ToLower(trimmed), "_")
	emailLocal = strings.Trim(emailLocal, "_")
	if emailLocal == "" {
		emailLocal = "owner"
	}
	email := emailLocal + "@placeholder.local"
	if strings.Contains(trimmed, "@") {
		email = strings.ToLower(trimmed)
	}
	created, cerr := q.CreatePlaceholderUser(ctx, sqlcdb.CreatePlaceholderUserParams{
		Email: email, DisplayName: trimmed,
	})
	if cerr != nil {
		return pgtype.UUID{}, false, cerr
	}
	return created.ID, true, nil
}

// syncDbtGovernance applies dbt meta.data_domain and meta.data_owner to the asset,
// auto-creating domains/placeholder owners, without overwriting manual overrides.
func syncDbtGovernance(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, meta map[string]any) error {
	raw := meta
	if m, ok := meta["meta"].(map[string]any); ok {
		// prefer explicit top-level keys, fallback to nested meta
		merged := map[string]any{}
		for k, v := range m {
			merged[k] = v
		}
		for k, v := range meta {
			merged[k] = v
		}
		raw = merged
	}
	asString := func(v any) string {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
		return ""
	}
	if dataDomain := asString(raw["data_domain"]); dataDomain != "" {
		domID, _, err := resolveDbtDomain(ctx, q, dataDomain)
		if err != nil {
			return err
		}
		if domID.Valid {
			if _, err := q.SyncDbtDomainGuarded(ctx, sqlcdb.SyncDbtDomainGuardedParams{DomainID: domID, AssetID: assetID}); err != nil {
				return err
			}
		}
	}
	if dataOwner := asString(raw["data_owner"]); dataOwner != "" {
		ownerID, _, err := resolveDbtOwner(ctx, q, dataOwner)
		if err != nil {
			return err
		}
		if ownerID.Valid {
			if _, err := q.SyncDbtOwnerGuarded(ctx, sqlcdb.SyncDbtOwnerGuardedParams{OwnerUserID: ownerID, AssetID: assetID}); err != nil {
				return err
			}
		}
	}
	return nil
}

// IngestDbtBatch upserts assets, columns, lineage edges and the ingestion run
// inside the caller's transaction. It is idempotent: re-running the same batch
// yields the same DB state.
func IngestDbtBatch(ctx context.Context, tx pgx.Tx, runID, producer, eventType string, facet DbtFacet) (IngestResult, error) {
	if strings.TrimSpace(runID) == "" {
		return IngestResult{}, errors.New("run_id is required for dbt ingestion")
	}
	q := sqlcdb.New(tx)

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
		run.ID = inserted.ID
		run.Summary = inserted.Summary
		run.Status = inserted.Status
		run.ServiceID = pgtype.UUID{}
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
	if strings.TrimSpace(facet.ServiceID) != "" {
		if sid, err := uuid.Parse(strings.TrimSpace(facet.ServiceID)); err == nil {
			svc, serr := q.GetServiceTarget(ctx, ToUUID(sid))
			if serr == nil {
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
		ServiceID: func() pgtype.UUID {
			if strings.TrimSpace(facet.ServiceID) != "" {
				if sid, err := uuid.Parse(strings.TrimSpace(facet.ServiceID)); err == nil {
					return ToUUID(sid)
				}
			}
			return pgtype.UUID{}
		}(),
		RunID: runID,
	})

	assetsProcessed := 0
	enrichedApplied := 0
	touchedAssetIDs := make([]pgtype.UUID, 0, len(facet.Assets)+len(facet.QualityAssertions))
	for _, a := range facet.Assets {
		id, err := upsertAsset(ctx, q, a, explicitService, resolveDomain, "dbt")
		if err != nil {
			return IngestResult{}, fmt.Errorf("upsert asset %q: %w", a.AssetKey, err)
		}
		touchedAssetIDs = append(touchedAssetIDs, id)
		// Count enriched assets: a dbt asset that existed with a Snowflake origin
		// (or already had Snowflake structural metadata) is enriched by this ingest.
		if existingOrigin, oerr := q.GetCatalogAssetOriginsByID(ctx, id); oerr == nil {
			hasSnowflake := false
			for _, o := range existingOrigin {
				if o == "snowflake" {
					hasSnowflake = true
					break
				}
			}
			if hasSnowflake {
				enrichedApplied++
			}
		}
		if err := syncDbtGovernance(ctx, q, id, a.Meta); err != nil {
			return IngestResult{}, fmt.Errorf("sync dbt governance %q: %w", a.AssetKey, err)
		}
		if len(a.Tags) > 0 {
			if err := SyncDbtTags(ctx, q, id, "", a.Tags); err != nil {
				return IngestResult{}, fmt.Errorf("sync dbt tags %q: %w", a.AssetKey, err)
			}
		}
		lockedCols, _ := q.ListManualColumnLocks(ctx, id)
		for _, c := range a.Columns {
			if err := upsertColumn(ctx, q, id, c, lockedCols); err != nil {
				return IngestResult{}, fmt.Errorf("upsert column %q on %q: %w", c.Name, a.AssetKey, err)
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
		sourceID, err := ensureAssetID(ctx, q, sourceKey, resolveDomain, "dbt")
		if err != nil {
			return IngestResult{}, err
		}
		targetID, err := ensureAssetID(ctx, q, targetKey, resolveDomain, "dbt")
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
		sourceID, serr := q.GetCatalogAssetIDByKey(ctx, sourceKey)
		if serr != nil {
			// Column edges only apply to registered assets; upstream may be a not-yet-ingested asset.
			if errors.Is(serr, pgx.ErrNoRows) {
				continue
			}
			return IngestResult{}, serr
		}
		targetID, terr := q.GetCatalogAssetIDByKey(ctx, targetKey)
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
		assetID, aerr := q.GetCatalogAssetIDByKey(ctx, strings.ToLower(strings.TrimSpace(qa.AssetKey)))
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

	return IngestResult{AssetsUpserted: assetsProcessed, EdgesUpserted: edgesProcessed, ColumnEdgesUpserted: columnEdgesProcessed, AssertionsUpserted: assertionsProcessed, DqScoresUpserted: dqScoresUpserted}, nil
}

func normalizeKey(key string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(key))
	if !assetKeyRe.MatchString(k) {
		return "", fmt.Errorf("invalid asset_key %q (expected <platform>.<database>.<schema>.<name>)", key)
	}
	return k, nil
}

// BuildAssetFQN builds the canonical full-lowercase 4-segment FQN
// `<service>.<database>.<schema>.<name>`.
func BuildAssetFQN(serviceName, database, schema, name string) string {
	seg := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	return seg(serviceName) + "." + seg(database) + "." + seg(schema) + "." + seg(name)
}

// resolveServiceForFQN resolves the service_id and the FQN service segment for an
// incoming asset. When the explicit service resolves to a dbt service with a
// target_service_id, the target warehouse service name is used as FQN prefix.
// Returns (serviceID, serviceName, found).
func resolveServiceForFQN(ctx context.Context, q *sqlcdb.Queries, explicitService string, fqnPrefix string) (pgtype.UUID, string, bool, error) {
	candidates := []string{strings.ToLower(strings.TrimSpace(explicitService)), strings.ToLower(strings.TrimSpace(fqnPrefix))}
	for _, name := range candidates {
		if name == "" {
			continue
		}
		svc, err := q.GetServiceByName(ctx, name)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return pgtype.UUID{}, "", false, err
		}
		if svc.TargetServiceID.Valid {
			target, terr := q.GetServiceTarget(ctx, svc.TargetServiceID)
			if terr != nil {
				if errors.Is(terr, pgx.ErrNoRows) {
					return svc.ID, strings.ToLower(svc.Name), true, nil
				}
				return pgtype.UUID{}, "", false, terr
			}
			return target.ID, strings.ToLower(target.Name), true, nil
		}
		return svc.ID, strings.ToLower(svc.Name), true, nil
	}
	return pgtype.UUID{}, "", false, nil
}

func splitKey(key string) [4]string {
	parts := strings.SplitN(key, ".", 4)
	var out [4]string
	for i := 0; i < len(parts) && i < 4; i++ {
		out[i] = parts[i]
	}
	return out
}

func upsertAsset(ctx context.Context, q *sqlcdb.Queries, a DbtAsset, explicitService string, resolveDomain func(string) (pgtype.UUID, error), origin string) (pgtype.UUID, error) {
	if strings.TrimSpace(origin) == "" {
		origin = "dbt"
	}
	key, err := normalizeKey(a.AssetKey)
	if err != nil {
		return pgtype.UUID{}, err
	}
	seg := splitKey(key)
	platform := strings.ToLower(strings.TrimSpace(a.Platform))
	if platform == "" {
		platform = seg[0]
	}
	if platform == "" {
		platform = defaultPlatform
	}
	databaseName := strings.TrimSpace(a.Database)
	if databaseName == "" {
		databaseName = seg[1]
	}
	schemaName := strings.TrimSpace(a.Schema)
	if schemaName == "" {
		schemaName = seg[2]
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = seg[3]
	}
	domainID, err := resolveDomain(a.DomainSlug)
	if err != nil {
		return pgtype.UUID{}, err
	}

	meta := prepareMeta(a.Meta, a.RunStatus)
	if a.CatalogStats != nil || a.CatalogComment != "" {
		var m map[string]any
		_ = json.Unmarshal(meta, &m)
		dbt, _ := m["dbt"].(map[string]any)
		if dbt == nil {
			dbt = map[string]any{}
		}
		if a.CatalogStats != nil {
			dbt["catalog_stats"] = a.CatalogStats
		}
		if a.CatalogComment != "" {
			dbt["catalog_comment"] = a.CatalogComment
		}
		m["dbt"] = dbt
		if b, err := json.Marshal(m); err == nil {
			meta = b
		}
	}

	var status pgtype.Text
	var durMs pgtype.Float8
	var runAt pgtype.Timestamptz
	if a.RunStatus != nil {
		status = pgtype.Text{String: strings.ToLower(strings.TrimSpace(a.RunStatus.Status)), Valid: a.RunStatus.Status != ""}
		if a.RunStatus.DurationMs != nil {
			durMs = pgtype.Float8{Float64: *a.RunStatus.DurationMs, Valid: true}
		}
		if t, err := time.Parse(time.RFC3339Nano, a.RunStatus.CompletedAt); err == nil {
			runAt = pgtype.Timestamptz{Time: t.UTC(), Valid: true}
		}
	}

	serviceName := seg[0]
	domainSource := "default"
	if dd, ok := a.Meta["data_domain"].(string); ok && strings.TrimSpace(dd) != "" {
		domainSource = "dbt"
	}
	// Resolve the registry service: when the dbt service has a target warehouse
	// service, the FQN uses the target service name (full lowercase).
	serviceID, resolvedSvc, foundSvc, serr := resolveServiceForFQN(ctx, q, explicitService, seg[0])
	if serr != nil {
		return pgtype.UUID{}, serr
	}
	if foundSvc {
		serviceName = resolvedSvc
		key = BuildAssetFQN(serviceName, seg[1], seg[2], seg[3])
	}
	row, err := q.UpsertCatalogAsset(ctx, sqlcdb.UpsertCatalogAssetParams{
		AssetKey:            key,
		Platform:            platform,
		ServiceName:         serviceName,
		ServiceID:           serviceID,
		DatabaseName:        databaseName,
		SchemaName:          schemaName,
		Name:                name,
		AssetType:           a.AssetType,
		DomainID:            domainID,
		DomainSource:        domainSource,
		ManualOverrides:     []string{},
		Description:         a.Description,
		SourceOrigin:        []string{origin},
		DbtUniqueID:         pgtype.Text{String: a.DbtUniqueID, Valid: a.DbtUniqueID != ""},
		Materialization:     pgtype.Text{String: a.Materialization, Valid: a.Materialization != ""},
		PackageName:         pgtype.Text{String: a.PackageName, Valid: a.PackageName != ""},
		Tags:                nonNilStrings(a.Tags),
		Meta:                meta,
		OwnerHint:           pgtype.Text{String: a.OwnerHint, Valid: a.OwnerHint != ""},
		LatestRunStatus:     status,
		LatestRunDurationMs: durMs,
		LatestRunAt:         runAt,
	})
	if err != nil {
		return pgtype.UUID{}, err
	}
	if len(a.CatalogStats) > 0 {
		rowCount, sizeBytes := catalogProfileStats(a.CatalogStats)
		if rowCount.Valid || sizeBytes.Valid {
			statsJSON, _ := json.Marshal(a.CatalogStats)
			_, _ = q.UpsertAssetProfile(ctx, sqlcdb.UpsertAssetProfileParams{
				AssetID: row.ID, RowCount: rowCount, SizeBytes: sizeBytes, ColumnStats: statsJSON,
			})
		}
	}
	return row.ID, nil
}

// catalogProfileStats extracts row_count and bytes from catalog.json stats entries.
func catalogProfileStats(stats map[string]any) (pgtype.Int8, pgtype.Int8) {
	var rowCount, sizeBytes pgtype.Int8
	for _, key := range []string{"row_count", "rows"} {
		if v, ok := stats[key]; ok {
			if n, ok := numericStatValue(v); ok {
				rowCount = pgtype.Int8{Int64: n, Valid: true}
				break
			}
		}
	}
	for _, key := range []string{"bytes", "size_bytes"} {
		if v, ok := stats[key]; ok {
			if n, ok := numericStatValue(v); ok {
				sizeBytes = pgtype.Int8{Int64: n, Valid: true}
				break
			}
		}
	}
	return rowCount, sizeBytes
}

func numericStatValue(v any) (int64, bool) {
	if v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case int64:
		return t, true
	case int:
		return int64(t), true
	case map[string]any:
		if inner, ok := t["value"]; ok {
			return numericStatValue(inner)
		}
	}
	return 0, false
}

func prepareMeta(in map[string]any, rs *DbtRunStatus) []byte {
	meta := map[string]any{}
	for k, v := range in {
		meta[k] = v
	}
	dbt, _ := meta["dbt"].(map[string]any)
	if dbt == nil {
		dbt = map[string]any{}
	}
	// Defensive truncation of optional code fields (worker already truncates).
	for _, key := range []string{"raw_code", "compiled_code"} {
		if s, ok := dbt[key].(string); ok && len(s) > maxCodeBytes {
			dbt[key] = s[:maxCodeBytes]
		}
	}
	if rs != nil {
		msg := rs.Message
		if len(msg) > maxMessageChars {
			msg = msg[:maxMessageChars]
		}
		dbt["latest_run_message"] = msg
	}
	if len(dbt) > 0 {
		meta["dbt"] = dbt
	}
	b, _ := json.Marshal(meta)
	return b
}

// ManualColumnLocks returns the lowercase column names whose description is locked
// by a manual edit (manual_overrides entries prefixed with "column_description:").
func ListManualColumnLocks(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID) ([]string, error) {
	locks, err := q.ListManualColumnLocks(ctx, assetID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(locks))
	for _, l := range locks {
		out = append(out, strings.ToLower(l))
	}
	return out, nil
}

func upsertColumn(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, c DbtColumn, lockedColumns []string) error {
	meta := c.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	metaJSON, _ := json.Marshal(meta)

	var ord pgtype.Int4
	if c.OrdinalPosition != nil {
		ord = pgtype.Int4{Int32: int32(*c.OrdinalPosition), Valid: true}
	}
	lowName := strings.ToLower(strings.TrimSpace(c.Name))
	if existing, gerr := q.GetCatalogColumnByLowerName(ctx, sqlcdb.GetCatalogColumnByLowerNameParams{AssetID: assetID, Name: lowName}); gerr == nil {
		// Existing column (matched case-insensitively): preserve Snowflake physical type
		// when dbt has none, never overwrite a locked/manual or non-empty description.
		desc := c.Description
		overwrite := false
		// dbt description has priority over Snowflake COMMENT when non-empty.
		if strings.TrimSpace(desc) != "" {
			overwrite = true
		}
		for _, lk := range lockedColumns {
			if lk == lowName {
				overwrite = false
				desc = ""
				break
			}
		}
		// If locked, do not touch description; UpdateSnowflakeColumn respects locked_columns.
		if _, uerr := q.UpdateSnowflakeColumn(ctx, sqlcdb.UpdateSnowflakeColumnParams{
			DataType:             c.DataType,
			OrdinalPosition:      ord,
			LockedColumns:        lockedColumns,
			OverwriteDescription: overwrite,
			Description:          desc,
			Meta:                 metaJSON,
			IsNullable:           pgtype.Bool{},
			DefaultValue:         "",
			IsPrimaryKey:         false,
			IsForeignKey:         false,
			ForeignKeyRef:        nil,
			ID:                   existing.ID,
		}); uerr != nil {
			return uerr
		}
		// Union legacy tags through the existing column update query (empty description keeps existing).
		if _, uerr := q.UpdateColumnDescriptionTags(ctx, sqlcdb.UpdateColumnDescriptionTagsParams{
			Description: "", Tags: nonNilStrings(c.Tags), AssetID: assetID, Name: lowName,
		}); uerr != nil {
			return uerr
		}
		if len(c.Tags) > 0 {
			if terr := SyncDbtTags(ctx, q, assetID, existing.Name, c.Tags); terr != nil {
				return terr
			}
		}
		return nil
	}
	_, err := q.UpsertCatalogColumn(ctx, sqlcdb.UpsertCatalogColumnParams{
		AssetID:         assetID,
		Name:            lowName,
		OrdinalPosition: ord,
		DataType:        pgtype.Text{String: c.DataType, Valid: c.DataType != ""},
		LockedColumns:   lockedColumns,
		Description:     c.Description,
		Tags:            nonNilStrings(c.Tags),
		Meta:            metaJSON,
	})
	if err != nil {
		return err
	}
	if len(c.Tags) > 0 {
		if terr := SyncDbtTags(ctx, q, assetID, lowName, c.Tags); terr != nil {
			return terr
		}
	}
	return nil
}

func ensureAssetID(ctx context.Context, q *sqlcdb.Queries, key string, resolveDomain func(string) (pgtype.UUID, error), origin string) (pgtype.UUID, error) {
	id, err := q.GetCatalogAssetIDByKey(ctx, key)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, err
	}
	seg := splitKey(key)
	domainID, derr := resolveDomain(defaultDomain)
	if derr != nil {
		return pgtype.UUID{}, derr
	}
	if strings.TrimSpace(origin) == "" {
		origin = "dbt"
	}
	stubID, serr := q.UpsertStubAsset(ctx, sqlcdb.UpsertStubAssetParams{
		AssetKey:     key,
		Platform:     defaultPlatform,
		ServiceName:  seg[0],
		DatabaseName: seg[1],
		SchemaName:   seg[2],
		Name:         seg[3],
		DomainID:     domainID,
		SourceOrigin: []string{origin},
	})
	if serr != nil {
		return pgtype.UUID{}, fmt.Errorf("upsert stub asset %q: %w", key, serr)
	}
	return stubID, nil
}

func nonNilMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	return in
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// UUID helpers exported for handlers.
func ToUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
func FromUUID(id pgtype.UUID) uuid.UUID { return uuid.UUID(id.Bytes) }
