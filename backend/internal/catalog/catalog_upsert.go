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

type resolvedService struct {
	id    pgtype.UUID
	name  string
	found bool
}

// batchCache holds per-batch in-memory lookup caches to avoid redundant
// DB round-trips inside ingestion loops.
type batchCache struct {
	assetIDs    map[string]pgtype.UUID
	assetMisses map[string]bool
	services    map[string]resolvedService
	dbtDomains  map[string]pgtype.UUID
	dbtOwners   map[string]pgtype.UUID
}

func newBatchCache() *batchCache {
	return &batchCache{
		assetIDs:    map[string]pgtype.UUID{},
		assetMisses: map[string]bool{},
		services:    map[string]resolvedService{},
		dbtDomains:  map[string]pgtype.UUID{},
		dbtOwners:   map[string]pgtype.UUID{},
	}
}

func (c *batchCache) putAssetID(key string, id pgtype.UUID) {
	if c == nil || key == "" || !id.Valid {
		return
	}
	k := strings.ToLower(strings.TrimSpace(key))
	c.assetIDs[k] = id
	delete(c.assetMisses, k)
}

func (c *batchCache) getAssetID(ctx context.Context, q *sqlcdb.Queries, key string) (pgtype.UUID, error) {
	k := strings.ToLower(strings.TrimSpace(key))
	if c != nil {
		if id, ok := c.assetIDs[k]; ok {
			return id, nil
		}
		if c.assetMisses[k] {
			return pgtype.UUID{}, pgx.ErrNoRows
		}
	}
	id, err := q.GetCatalogAssetIDByKey(ctx, k)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) && c != nil {
			c.assetMisses[k] = true
		}
		return pgtype.UUID{}, err
	}
	if c != nil {
		c.assetIDs[k] = id
	}
	return id, nil
}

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
func resolveDbtDomain(ctx context.Context, q *sqlcdb.Queries, cache *batchCache, dataDomain string) (pgtype.UUID, bool, error) {
	trimmed := strings.TrimSpace(dataDomain)
	if trimmed == "" {
		return pgtype.UUID{}, false, nil
	}
	cacheKey := strings.ToLower(trimmed)
	if cache != nil {
		if id, ok := cache.dbtDomains[cacheKey]; ok {
			return id, true, nil
		}
	}
	dom, err := q.FindDomainBySlugOrName(ctx, trimmed)
	if err == nil {
		if cache != nil {
			cache.dbtDomains[cacheKey] = dom.ID
		}
		return dom.ID, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, false, err
	}
	slug := slugify(trimmed)
	// Slug may already exist under a different display name (e.g. existing seed domain).
	if slug != cacheKey {
		if existing, serr := q.FindDomainBySlugOrName(ctx, slug); serr == nil {
			if cache != nil {
				cache.dbtDomains[cacheKey] = existing.ID
			}
			return existing.ID, true, nil
		}
	}
	created, cerr := q.CreateDynamicDomain(ctx, sqlcdb.CreateDynamicDomainParams{
		Slug: slug, Name: trimmed, Description: "Auto-created from dbt meta.data_domain",
	})
	if cerr != nil {
		return pgtype.UUID{}, false, cerr
	}
	if cache != nil {
		cache.dbtDomains[cacheKey] = created.ID
	}
	return created.ID, true, nil
}

// resolveDbtOwner resolves meta.data_owner (case-insensitive by email or display name),
// auto-creating an inactive placeholder user when missing.
func resolveDbtOwner(ctx context.Context, q *sqlcdb.Queries, cache *batchCache, dataOwner string) (pgtype.UUID, bool, error) {
	trimmed := strings.TrimSpace(dataOwner)
	if trimmed == "" {
		return pgtype.UUID{}, false, nil
	}
	cacheKey := strings.ToLower(trimmed)
	if cache != nil {
		if id, ok := cache.dbtOwners[cacheKey]; ok {
			return id, true, nil
		}
	}
	u, err := q.FindUserByEmailOrName(ctx, trimmed)
	if err == nil {
		if cache != nil {
			cache.dbtOwners[cacheKey] = u.ID
		}
		return u.ID, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, false, err
	}
	emailLocal := nonAlnumRe.ReplaceAllString(cacheKey, "_")
	emailLocal = strings.Trim(emailLocal, "_")
	if emailLocal == "" {
		emailLocal = "owner"
	}
	email := emailLocal + "@placeholder.local"
	if strings.Contains(trimmed, "@") {
		email = cacheKey
	}
	created, cerr := q.CreatePlaceholderUser(ctx, sqlcdb.CreatePlaceholderUserParams{
		Email: email, DisplayName: trimmed,
	})
	if cerr != nil {
		return pgtype.UUID{}, false, cerr
	}
	if cache != nil {
		cache.dbtOwners[cacheKey] = created.ID
	}
	return created.ID, true, nil
}

// syncDbtGovernance applies dbt meta.data_domain and meta.data_owner to the asset,
// auto-creating domains/placeholder owners, without overwriting manual overrides.
func syncDbtGovernance(ctx context.Context, q *sqlcdb.Queries, cache *batchCache, assetID pgtype.UUID, meta map[string]any) error {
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
		domID, _, err := resolveDbtDomain(ctx, q, cache, dataDomain)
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
		ownerID, _, err := resolveDbtOwner(ctx, q, cache, dataOwner)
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
func resolveServiceForFQN(ctx context.Context, q *sqlcdb.Queries, cache *batchCache, explicitService, fqnPrefix string) (pgtype.UUID, string, bool, error) {
	exp := strings.ToLower(strings.TrimSpace(explicitService))
	pref := strings.ToLower(strings.TrimSpace(fqnPrefix))
	cacheKey := exp + "|" + pref
	if cache != nil {
		if hit, ok := cache.services[cacheKey]; ok {
			return hit.id, hit.name, hit.found, nil
		}
	}
	store := func(res resolvedService) (pgtype.UUID, string, bool, error) {
		if cache != nil {
			cache.services[cacheKey] = res
		}
		return res.id, res.name, res.found, nil
	}
	for _, name := range []string{exp, pref} {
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
					return store(resolvedService{id: svc.ID, name: strings.ToLower(svc.Name), found: true})
				}
				return pgtype.UUID{}, "", false, terr
			}
			return store(resolvedService{id: target.ID, name: strings.ToLower(target.Name), found: true})
		}
		return store(resolvedService{id: svc.ID, name: strings.ToLower(svc.Name), found: true})
	}
	return store(resolvedService{})
}

func splitKey(key string) [4]string {
	parts := strings.SplitN(key, ".", 4)
	var out [4]string
	for i := 0; i < len(parts) && i < 4; i++ {
		out[i] = parts[i]
	}
	return out
}

func upsertAsset(ctx context.Context, q *sqlcdb.Queries, cache *batchCache, a DbtAsset, explicitService string, resolveDomain func(string) (pgtype.UUID, error), origin string) (pgtype.UUID, string, error) {
	if strings.TrimSpace(origin) == "" {
		origin = "dbt"
	}
	key, err := normalizeKey(a.AssetKey)
	if err != nil {
		return pgtype.UUID{}, "", err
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
		return pgtype.UUID{}, "", err
	}

	meta := prepareMeta(a.Meta, a.RunStatus, a.CatalogStats, a.CatalogComment)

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
	serviceID, resolvedSvc, foundSvc, serr := resolveServiceForFQN(ctx, q, cache, explicitService, seg[0])
	if serr != nil {
		return pgtype.UUID{}, "", serr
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
		DatabaseName:        strings.ToLower(databaseName),
		SchemaName:          strings.ToLower(schemaName),
		Name:                strings.ToLower(name),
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
		return pgtype.UUID{}, "", err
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
	return row.ID, key, nil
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

func prepareMeta(in map[string]any, rs *DbtRunStatus, catalogStats map[string]any, catalogComment string) []byte {
	meta := make(map[string]any, len(in)+1)
	for k, v := range in {
		meta[k] = v
	}
	var dbt map[string]any
	if existing, ok := meta["dbt"].(map[string]any); ok {
		dbt = make(map[string]any, len(existing)+3)
		for k, v := range existing {
			dbt[k] = v
		}
	} else {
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
	if catalogStats != nil {
		dbt["catalog_stats"] = catalogStats
	}
	if catalogComment != "" {
		dbt["catalog_comment"] = catalogComment
	}
	if len(dbt) > 0 {
		meta["dbt"] = dbt
	}
	b, _ := json.Marshal(meta)
	return b
}

// ListManualColumnLocks returns the lowercase column names whose description is locked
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

// loadExistingColumnsMap preloads all columns of an asset in a single query,
// keyed by lowercase column name.
func loadExistingColumnsMap(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID) map[string]sqlcdb.ListCatalogColumnsRow {
	rows, err := q.ListCatalogColumns(ctx, assetID)
	if err != nil || len(rows) == 0 {
		return map[string]sqlcdb.ListCatalogColumnsRow{}
	}
	out := make(map[string]sqlcdb.ListCatalogColumnsRow, len(rows))
	for _, r := range rows {
		out[strings.ToLower(r.Name)] = r
	}
	return out
}

func upsertColumn(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, c DbtColumn, lockedColumns []string, existingCols map[string]sqlcdb.ListCatalogColumnsRow) error {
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
	if existing, ok := existingCols[lowName]; ok {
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
		if len(c.Tags) > 0 {
			if _, uerr := q.UpdateColumnDescriptionTags(ctx, sqlcdb.UpdateColumnDescriptionTagsParams{
				Description: "", Tags: nonNilStrings(c.Tags), AssetID: assetID, Name: lowName,
			}); uerr != nil {
				return uerr
			}
			if terr := SyncDbtTags(ctx, q, assetID, existing.Name, c.Tags); terr != nil {
				return terr
			}
		}
		return nil
	}
	newID, err := q.UpsertCatalogColumn(ctx, sqlcdb.UpsertCatalogColumnParams{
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
	if existingCols != nil {
		existingCols[lowName] = sqlcdb.ListCatalogColumnsRow{ID: newID, Name: lowName, Description: c.Description}
	}
	if len(c.Tags) > 0 {
		if terr := SyncDbtTags(ctx, q, assetID, lowName, c.Tags); terr != nil {
			return terr
		}
	}
	return nil
}

func ensureAssetID(ctx context.Context, q *sqlcdb.Queries, cache *batchCache, key string, resolveDomain func(string) (pgtype.UUID, error), origin string) (pgtype.UUID, error) {
	id, err := cache.getAssetID(ctx, q, key)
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
	cache.putAssetID(key, stubID)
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

// ToUUID converts a google/uuid into a valid pgtype.UUID.
func ToUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
