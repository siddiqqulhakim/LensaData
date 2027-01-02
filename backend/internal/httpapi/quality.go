package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/catalog"
	sqlcdb "lensadata/backend/internal/db"
)

// qualityFilter is the shared set of filters for list + summary endpoints.
type qualityFilter struct {
	DomainSlug pgtype.Text
	Service    pgtype.Text
	Status     pgtype.Text
	Dimension  pgtype.Text
	Severity   pgtype.Text
	Blocking   pgtype.Bool
	Level      pgtype.Text
	Q          pgtype.Text
	AssetID    pgtype.UUID
	Lim        int
	Off        int
}

func parseQualityFilter(r *http.Request) (qualityFilter, error) {
	q := r.URL.Query()
	f := qualityFilter{Lim: 25}
	for _, key := range []string{"limit", "page_size"} {
		if v := q.Get(key); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 1 {
				f.Lim = min(n, 200)
			}
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			f.Off = n
		}
	}
	if v := q.Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			f.Off = (n - 1) * f.Lim
		}
	}
	text := func(key string) pgtype.Text {
		v := strings.TrimSpace(q.Get(key))
		return pgtype.Text{String: v, Valid: v != ""}
	}
	f.DomainSlug = text("domain")
	f.Service = pgtype.Text{String: strings.ToLower(strings.TrimSpace(q.Get("service"))), Valid: strings.TrimSpace(q.Get("service")) != ""}
	f.Status = text("status")
	f.Dimension = text("dimension")
	f.Severity = text("severity")
	f.Level = text("level")
	f.Q = text("q")
	if v := strings.ToLower(strings.TrimSpace(q.Get("blocking"))); v == "true" || v == "false" {
		f.Blocking = pgtype.Bool{Bool: v == "true", Valid: true}
	}
	if v := strings.TrimSpace(q.Get("asset_id")); v != "" {
		if id, err := uuid.Parse(v); err == nil {
			f.AssetID = pgUUID(id)
		}
	}
	return f, nil
}

// resolveQualityFQN maps ?fqn= to asset_id (case-insensitive) when asset_id is absent.
func (s *Server) resolveQualityFQN(r *http.Request, f *qualityFilter) bool {
	if f.AssetID.Valid {
		return true
	}
	fqn := strings.TrimSpace(r.URL.Query().Get("fqn"))
	if fqn == "" {
		return true
	}
	row, err := s.pool.Queries.GetCatalogAssetByFQN(r.Context(), strings.ToLower(fqn))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false
		}
		return true
	}
	f.AssetID = row.ID
	return true
}

func (f qualityFilter) listParams(scope catalogScope) sqlcdb.ListQualityAssertionsParams {
	return sqlcdb.ListQualityAssertionsParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
		Lim: int32(f.Lim), Off: int32(f.Off),
	}
}

func (f qualityFilter) countParams(scope catalogScope) sqlcdb.CountQualityAssertionsParams {
	return sqlcdb.CountQualityAssertionsParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
	}
}

func (f qualityFilter) summaryParams(scope catalogScope) sqlcdb.QualitySummaryParams {
	return sqlcdb.QualitySummaryParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
	}
}

func (f qualityFilter) dimensionParams(scope catalogScope) sqlcdb.QualitySummaryByDimensionParams {
	return sqlcdb.QualitySummaryByDimensionParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
	}
}

func (f qualityFilter) blockingParams(scope catalogScope) sqlcdb.QualityBlockingCountParams {
	return sqlcdb.QualityBlockingCountParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Level: f.Level, Q: f.Q,
	}
}

func qualityAssertionDTO(row sqlcdb.ListQualityAssertionsRow) map[string]any {
	return map[string]any{
		"id": uuidString(row.ID), "asset_id": uuidString(row.AssetID),
		"asset_key": row.AssetKey, "asset_name": row.AssetName,
		"domain_slug": nullableText(row.DomainSlug),
		"column_name": nullableText(row.ColumnName),
		"assertion_type": row.AssertionType, "name": row.Name,
		"config": rawOrEmptyObject(row.Config), "status": row.Status,
		"last_result": rawOrEmptyObject(row.LastResult),
		"last_run_at": nullableTime(row.LastRunAt),
		"created_at":  row.CreatedAt.Time.UTC().Format(time.RFC3339),
		"dimension":   nullableText(row.Dimension),
		"severity":    nullableText(row.Severity),
		"blocking":    nullableBool(row.Blocking),
		"threshold_pct": nullableFloat(row.ThresholdPct),
		"level":       nullableText(row.Level),
		"dbt_unique_id":      nullableText(row.DbtUniqueID),
		"attached_node":      nullableText(row.AttachedNode),
		"alias":              nullableText(row.Alias),
		"original_file_path": nullableText(row.OriginalFilePath),
		"fail_calc":          nullableText(row.FailCalc),
		"warn_if":            nullableText(row.WarnIf),
		"error_if":           nullableText(row.ErrorIf),
		"filter":             nullableText(row.WhereClause),
		"where":              nullableText(row.WhereClause),
		"raw_code":           nullableText(row.RawCode),
		"compiled_code":      nullableText(row.CompiledCode),
		"tags":               nonNilStrings(row.Tags),
		"failures":           nullableInt(row.Failures),
		"execution_time":     nullableFloat(row.ExecutionTime),
		"message":            nullableText(row.Message),
		"source":             row.Source,
		"kwargs":             rawOrEmptyObject(row.Kwargs),
		"test_metadata":      rawOrEmptyObject(row.TestMetadata),
		"meta":               rawOrEmptyObject(row.Meta),
		"timing":             rawOrEmptyArray(row.Timing),
	}
}

func (s *Server) handleQualityAssertions(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "quality:read", "metadata:read")
	if !ok {
		return
	}
	f, err := parseQualityFilter(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(r.URL.Query().Get("fqn")) != "" && !f.AssetID.Valid {
		if !s.resolveQualityFQN(r, &f) {
			WriteJSON(w, http.StatusOK, map[string]any{"assertions": []any{}, "total": 0, "limit": f.Lim, "offset": f.Off, "page": 1, "page_size": f.Lim})
			return
		}
	}
	ctx := r.Context()
	rows, err := s.pool.Queries.ListQualityAssertions(ctx, f.listParams(scope))
	if err != nil {
		s.logger.Error("quality_list_failed", "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list quality assertions")
		return
	}
	total, _ := s.pool.Queries.CountQualityAssertions(ctx, f.countParams(scope))
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, qualityAssertionDTO(row))
	}
	page := 1
	if f.Lim > 0 {
		page = f.Off/f.Lim + 1
	}
	WriteJSON(w, http.StatusOK, map[string]any{"assertions": items, "total": total, "limit": f.Lim, "offset": f.Off, "page": page, "page_size": f.Lim})
}

func (s *Server) qualitySummaryResponse(r *http.Request, w http.ResponseWriter, scope catalogScope, f qualityFilter) {
	ctx := r.Context()
	rows, err := s.pool.Queries.QualitySummary(ctx, f.summaryParams(scope))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to compute quality summary")
		return
	}
	counts := map[string]int{"pass": 0, "fail": 0, "warn": 0, "error": 0, "skipped": 0, "not_run": 0, "unknown": 0}
	total := 0
	for _, row := range rows {
		if _, ok := counts[row.Status]; !ok {
			counts["unknown"] += int(row.Count)
		} else {
			counts[row.Status] += int(row.Count)
		}
		total += int(row.Count)
	}
	passRate := 0.0
	if total > 0 {
		passRate = float64(counts["pass"]) * 100.0 / float64(total)
	}
	dims, _ := s.pool.Queries.QualitySummaryByDimension(ctx, f.dimensionParams(scope))
	byDimension := make([]map[string]any, 0, len(dims))
	for _, d := range dims {
		byDimension = append(byDimension, map[string]any{"dimension": d.Dimension, "count": d.Count})
	}
	blocking, _ := s.pool.Queries.QualityBlockingCount(ctx, f.blockingParams(scope))
	avgRow, avgErr := s.pool.Queries.GetDqScoreAverageSummary(ctx, sqlcdb.GetDqScoreAverageSummaryParams{
		IncludeAll: scope.includeAll,
		DomainIds:  scope.domainIDs,
		DomainSlug: f.DomainSlug,
		Service:    f.Service,
		AssetID:    f.AssetID,
	})
	var dqScoreAvgPct *float64
	scoredAssetsTotal := 0
	if avgErr == nil {
		scoredAssetsTotal = int(avgRow.ScoredAssetsTotal)
		if avgRow.HasAvg {
			v := avgRow.AvgScorePct
			dqScoreAvgPct = &v
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"total": total, "pass": counts["pass"], "fail": counts["fail"], "warn": counts["warn"],
		"error": counts["error"], "skipped": counts["skipped"], "not_run": counts["not_run"],
		"unknown": counts["unknown"], "pass_rate_pct": passRate,
		"blocking_total": int(blocking), "by_dimension": byDimension,
		"dq_score_avg_pct": dqScoreAvgPct, "scored_assets_total": scoredAssetsTotal,
	})
}

func (s *Server) handleQualitySummary(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "quality:read", "metadata:read")
	if !ok {
		return
	}
	f, err := parseQualityFilter(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(r.URL.Query().Get("fqn")) != "" && !f.AssetID.Valid {
		if !s.resolveQualityFQN(r, &f) {
			WriteJSON(w, http.StatusOK, map[string]any{
				"total": 0, "pass": 0, "fail": 0, "warn": 0, "error": 0, "skipped": 0, "not_run": 0, "unknown": 0,
				"pass_rate_pct": 0, "blocking_total": 0, "by_dimension": []any{},
			})
			return
		}
	}
	s.qualitySummaryResponse(r, w, scope, f)
}

func (s *Server) handleQualitySummaryForAsset(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "quality:read", "metadata:read")
	if !ok {
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	asset, err := s.pool.Queries.GetCatalogAsset(r.Context(), pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return
	}
	if !scope.allows(asset.DomainID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "No metadata:read access to this asset's domain")
		return
	}
	f, _ := parseQualityFilter(r)
	f.AssetID = pgUUID(assetID)
	s.qualitySummaryResponse(r, w, scope, f)
}

type qualityAssertionCreateReq struct {
	AssetID       string         `json:"asset_id"`
	ColumnName    string         `json:"column_name"`
	AssertionType string         `json:"assertion_type"`
	Name          string         `json:"name"`
	Config        map[string]any `json:"config"`
	Status        string         `json:"status"`
	LastResult    map[string]any `json:"last_result"`
	Dimension     string         `json:"dimension"`
	Severity      string         `json:"severity"`
	Blocking      *bool          `json:"blocking"`
	ThresholdPct  *float64       `json:"threshold_pct"`
	Level         string         `json:"level"`
}

func (s *Server) handleQualityAssertionCreate(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	var req qualityAssertionCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	assetID, err := uuid.Parse(req.AssetID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid asset_id")
		return
	}
	atype := strings.TrimSpace(req.AssertionType)
	switch atype {
	case "freshness", "row_count_min", "not_null", "unique", "schema_drift", "custom":
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "assertion_type must be freshness|row_count_min|not_null|unique|schema_drift|custom")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name is required")
		return
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	switch status {
	case "pass", "fail", "warn", "error", "skipped", "not_run", "unknown":
	case "":
		status = "not_run"
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "status must be pass|fail|warn|error|skipped|not_run|unknown")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	asset, err := q.GetCatalogAssetEditVersion(ctx, pgUUID(assetID))
	if err != nil {
		WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
		return
	}
	if !asset.DomainID.Valid {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing quality:write in asset domain")
		return
	}
	domID := uuid.UUID(asset.DomainID.Bytes)
	if !authzCanAny(user, &domID, "quality:write", "metadata:write") {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing quality:write in asset domain")
		return
	}
	col := strings.TrimSpace(req.ColumnName)
	if col != "" {
		exists, cerr := q.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: col})
		if cerr != nil || !exists {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist on asset")
			return
		}
	}
	cfgJSON, _ := json.Marshal(nonNilMap(req.Config))
	resJSON, _ := json.Marshal(nonNilMap(req.LastResult))
	dimension := strings.ToLower(strings.TrimSpace(req.Dimension))
	severity := strings.ToLower(strings.TrimSpace(req.Severity))
	level := strings.ToLower(strings.TrimSpace(req.Level))
	if level == "" {
		if col != "" {
			level = "column"
		} else {
			level = "model"
		}
	}
	var blocking pgtype.Bool
	if req.Blocking != nil {
		blocking = pgtype.Bool{Bool: *req.Blocking, Valid: true}
	}
	var threshold pgtype.Float8
	if req.ThresholdPct != nil {
		threshold = pgtype.Float8{Float64: *req.ThresholdPct, Valid: true}
	}
	row, err := q.UpsertQualityAssertion(ctx, sqlcdb.UpsertQualityAssertionParams{
		AssetID: pgUUID(assetID), ColumnName: pgtype.Text{String: col, Valid: col != ""},
		AssertionType: atype, Name: req.Name, Config: cfgJSON, Status: status,
		LastResult: resJSON, CreatedBy: pgUUID(user.ID),
		Dimension: pgtype.Text{String: dimension, Valid: dimension != ""},
		Severity: pgtype.Text{String: severity, Valid: severity != ""},
		Blocking: blocking, ThresholdPct: threshold,
		Level:  pgtype.Text{String: level, Valid: level != ""},
		Source: "manual", Tags: []string{},
		Kwargs: []byte("{}"), TestMetadata: []byte("{}"), Meta: []byte("{}"), Timing: []byte("[]"),
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to save assertion")
		return
	}
	if _, dqErr := catalog.RecomputeDqCurrentScores(ctx, tx, []pgtype.UUID{pgUUID(assetID)}, "", "manual"); dqErr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to recompute DQ score")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "quality.assertion.created",
		ResourceType: "catalog_asset",
		ResourceID:   assetID.String(),
		After:        map[string]any{"assertion_id": uuidString(row.ID), "name": req.Name, "assertion_type": req.AssertionType},
		Metadata:     map[string]any{"asset_id": assetID.String(), "assertion_id": uuidString(row.ID), "name": req.Name},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{
		"id": uuidString(row.ID), "asset_id": assetID.String(), "column_name": col,
		"assertion_type": atype, "name": req.Name, "status": status,
	})
}
