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

// SnowflakeFacet is the structured Snowflake metadata payload carried in
// metadata.lensadata_snowflake.
type SnowflakeFacet struct {
	BatchIndex int              `json:"batch_index"`
	BatchTotal int              `json:"batch_total"`
	IsFinal    bool             `json:"is_final"`
	Finalize   bool             `json:"finalize"`
	ServiceID  string           `json:"service_id"`
	Service    string           `json:"service_name"`
	Scope      SnowflakeScope   `json:"scope"`
	Assets     []SnowflakeAsset `json:"assets"`
	Warnings   []string         `json:"warnings"`
}

// SnowflakeScope limits stale detection to the ingested databases/schemas.
type SnowflakeScope struct {
	Databases    []string `json:"databases"`
	Schemas      []string `json:"schemas"`
	IncludeViews bool     `json:"include_views"`
}

// SnowflakeAsset is one Snowflake table/view object with physical metadata.
type SnowflakeAsset struct {
	AssetKey      string              `json:"asset_key"`
	Database      string              `json:"database"`
	Schema        string              `json:"schema"`
	Name          string              `json:"name"`
	TableType     string              `json:"table_type"`
	AssetType     string              `json:"asset_type"`
	Description   string              `json:"description"`
	RowCount      *int64              `json:"row_count"`
	SizeBytes     *int64              `json:"bytes"`
	CreatedAt     string              `json:"created_at"`
	LastAlteredAt string              `json:"last_altered_at"`
	DDL           string              `json:"ddl"`
	Columns       []SnowflakeColumn   `json:"columns"`
	ObjectTags    []SnowflakeTagValue `json:"object_tags"`
	Owner         string              `json:"owner"`
	ClusteringKey string              `json:"clustering_key"`
	RetentionTime *int64              `json:"retention_time"`
	Comment       string              `json:"comment"`
}

// SnowflakeColumn carries physical column metadata from INFORMATION_SCHEMA.COLUMNS.
type SnowflakeColumn struct {
	Name           string  `json:"name"`
	OrdinalPosition *int   `json:"ordinal_position"`
	DataType       string  `json:"data_type"`
	IsNullable     *bool   `json:"is_nullable"`
	DefaultValue   string  `json:"default_value"`
	Comment        string  `json:"comment"`
	IsPrimaryKey   bool    `json:"is_primary_key"`
	IsForeignKey   bool    `json:"is_foreign_key"`
	ForeignKeyRef  *FKeyRef `json:"foreign_key_ref"`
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
	AssetsUpserted   int
	AssetsEnriched   int
	AssetsStale      int
	ColumnsUpserted  int
	TagsUpserted     int
	Warnings         []string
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
	prevAssets, prevEnriched, prevStale := 0, 0, 0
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
		if len(run.Warnings) > 0 {
			_ = json.Unmarshal(run.Warnings, &prevWarnings)
		}
	}

	// --- assets ---
	for _, a := range facet.Assets {
		upserted, enriched, colCount, tagCount, aerr := upsertSnowflakeAsset(ctx, q, serviceID, serviceName, defaultDomainID, runID, a)
		if aerr != nil {
			return SnowflakeIngestResult{}, fmt.Errorf("upsert snowflake asset %q: %w", a.AssetKey, aerr)
		}
		res.AssetsUpserted += upserted
		res.AssetsEnriched += enriched
		res.ColumnsUpserted += colCount
		res.TagsUpserted += tagCount
	}
	res.Warnings = append(res.Warnings, facet.Warnings...)
	_ = prevWarnings

	// --- stale detection / finalize ---
	if facet.Finalize || facet.IsFinal {
		stale, serr := markSnowflakeStale(ctx, q, serviceID, runID, facet.Scope)
		if serr != nil {
			return SnowflakeIngestResult{}, serr
		}
		res.AssetsStale = stale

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
			"assets_upserted": res.AssetsUpserted,
			"assets_enriched": res.AssetsEnriched,
			"assets_stale":    res.AssetsStale,
			"columns":         res.ColumnsUpserted,
			"object_tags":     res.TagsUpserted,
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
	if _, uerr := q.UpdateSnowflakeRunProgress(ctx, sqlcdb.UpdateSnowflakeRunProgressParams{
		Status:         updStatus,
		AssetsUpserted: int32(totalAssets),
		AssetsEnriched: int32(totalEnriched),
		AssetsStale:    int32(totalStale),
		Warnings:       mustJSON(allWarnings),
		Summary:        summaryJSON,
		ErrorMessage:   errorMessage,
		FinishedAt:     finishedAt,
		RunID:          runID,
	}); uerr != nil {
		return SnowflakeIngestResult{}, fmt.Errorf("update ingestion run: %w", uerr)
	}
	_ = run
	return res, nil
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

func upsertSnowflakeAsset(ctx context.Context, q *sqlcdb.Queries, serviceID pgtype.UUID, serviceName string, defaultDomainID pgtype.UUID, runID string, a SnowflakeAsset) (assets, enriched, columns, tags int, err error) {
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

	meta := map[string]any{
		"snowflake": map[string]any{
			"table_type":     strings.ToUpper(strings.TrimSpace(a.TableType)),
			"table_owner":    a.Owner,
			"clustering_key": a.ClusteringKey,
			"retention_time": a.RetentionTime,
			"comment":        a.Comment,
			"created_at":     a.CreatedAt,
			"last_altered":   a.LastAlteredAt,
		},
	}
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
		AssetKey:        key,
		Platform:        snowflakePlatform,
		ServiceName:     serviceName,
		ServiceID:       serviceID,
		DatabaseName:    database,
		SchemaName:      schemaName,
		Name:            name,
		AssetType:       assetType,
		TableType:       pgtype.Text{String: strings.ToUpper(strings.TrimSpace(a.TableType)), Valid: true},
		DomainID:        defaultDomainID,
		ManualOverrides: []string{},
		Description:     strings.TrimSpace(a.Description),
		Meta:            metaJSON,
		Ddl:             a.DDL,
		LastAlteredAt:   lastAltered,
		RunID:           pgtype.Text{String: runID, Valid: true},
	})
	if rerr != nil {
		return 0, 0, 0, 0, rerr
	}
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
		colMeta, _ := json.Marshal(map[string]any{
			"snowflake": map[string]any{
				"ordinal_position": c.OrdinalPosition,
				"is_nullable":      c.IsNullable,
				"default":          c.DefaultValue,
			},
		})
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
			// Column-level tags are stored as asset-level for simplicity in this phase;
			// tag name keeps the value attached.
			_, _ = q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
				AssetID:    upserted.ID,
				ColumnName: col,
				TagID:      tag.ID,
				Source:     snowflakeTagGroup,
			})
			tags++
		}
	}

	// --- governance: honor dbt domain/owner sync unless manual locks ---
	// Domain/owner is not modified here for Snowflake ingestion (contract: Snowflake
	// never touches domain_id, owner_user_id, steward_user_id, tier, certification).
	if len(a.ObjectTags) >= 0 {
		// keep explicit no-op comment for contract clarity
	}
	return assets, enriched, columns, tags, nil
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
	if at != "" && at != "table" && at != "source" {
		return at
	}
	tt := strings.ToUpper(strings.TrimSpace(tableType))
	switch {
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