package httpapi

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

const (
	defaultQueryEmbedTimeout   = 1500 * time.Millisecond
	defaultQueryEmbedCacheMax  = 500
	defaultQueryEmbedCacheTTL  = 10 * time.Minute
	defaultRRFK                = 60
	minHybridVectorSimilarity  = 0.45
	minSuggestionSimilarity    = 0.72
	defaultDuplicateSimilarity = 0.88
)

// --- In-memory LRU + TTL cache for query embeddings ---

type embedCacheEntry struct {
	key       string
	vec       []float32
	expiresAt time.Time
}

type queryEmbedCache struct {
	mu      sync.Mutex
	maxSize int
	ttl     time.Duration
	nowFn   func() time.Time
	items   map[string]*list.Element
	order   *list.List
}

func newQueryEmbedCache(maxSize int, ttl time.Duration) *queryEmbedCache {
	if maxSize <= 0 {
		maxSize = defaultQueryEmbedCacheMax
	}
	if ttl <= 0 {
		ttl = defaultQueryEmbedCacheTTL
	}
	return &queryEmbedCache{
		maxSize: maxSize,
		ttl:     ttl,
		nowFn:   time.Now,
		items:   make(map[string]*list.Element, maxSize),
		order:   list.New(),
	}
}

func (c *queryEmbedCache) Get(query string) ([]float32, bool) {
	key := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(query)), " "))
	if key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	ent := el.Value.(*embedCacheEntry)
	if c.nowFn().After(ent.expiresAt) {
		c.order.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.order.MoveToFront(el)
	out := make([]float32, len(ent.vec))
	copy(out, ent.vec)
	return out, true
}

func (c *queryEmbedCache) Set(query string, vec []float32) {
	key := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(query)), " "))
	if key == "" || len(vec) == 0 {
		return
	}
	copied := make([]float32, len(vec))
	copy(copied, vec)

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFn()
	if el, ok := c.items[key]; ok {
		ent := el.Value.(*embedCacheEntry)
		ent.vec = copied
		ent.expiresAt = now.Add(c.ttl)
		c.order.MoveToFront(el)
		return
	}
	for c.order.Len() >= c.maxSize {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.items, back.Value.(*embedCacheEntry).key)
	}
	el := c.order.PushFront(&embedCacheEntry{
		key:       key,
		vec:       copied,
		expiresAt: now.Add(c.ttl),
	})
	c.items[key] = el
}

// --- Reciprocal Rank Fusion (RRF) ---

// RRFResult holds a fused candidate ID and its Reciprocal Rank Fusion score.
type RRFResult struct {
	ID         string
	Score      float64
	BM25Rank   int
	VectorRank int
}

// FuseRRF combines lexical (BM25) ranks and semantic (vector) ranks using
// score = 0.5 / (k + bm25_rank) + 0.5 / (k + vector_rank).
// Ranks are 1-indexed; missing entries omit that component.
func FuseRRF(bm25Ranks map[string]int, vectorRanks map[string]int, k int) []RRFResult {
	if k <= 0 {
		k = defaultRRFK
	}
	ids := make(map[string]struct{}, len(bm25Ranks)+len(vectorRanks))
	for id := range bm25Ranks {
		ids[id] = struct{}{}
	}
	for id := range vectorRanks {
		ids[id] = struct{}{}
	}
	out := make([]RRFResult, 0, len(ids))
	for id := range ids {
		bRank := bm25Ranks[id]
		vRank := vectorRanks[id]
		var score float64
		if bRank > 0 {
			score += 0.5 / float64(k+bRank)
		}
		if vRank > 0 {
			score += 0.5 / float64(k+vRank)
		}
		out = append(out, RRFResult{
			ID:         id,
			Score:      score,
			BM25Rank:   bRank,
			VectorRank: vRank,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if math.Abs(out[i].Score-out[j].Score) > 1e-12 {
			return out[i].Score > out[j].Score
		}
		bestI := bestRank(out[i].BM25Rank, out[i].VectorRank)
		bestJ := bestRank(out[j].BM25Rank, out[j].VectorRank)
		if bestI != bestJ {
			return bestI < bestJ
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func bestRank(a, b int) int {
	switch {
	case a > 0 && b > 0:
		if a < b {
			return a
		}
		return b
	case a > 0:
		return a
	case b > 0:
		return b
	default:
		return math.MaxInt32
	}
}

// --- Query embedding client & async enqueue helpers ---

func (s *Server) vectorSearchEnabled() bool {
	return s.cfg != nil && s.cfg.VectorSearchEnabled
}

func (s *Server) enqueueEmbedAsync(ctx context.Context, entityType string, entityIDs []string, fullBackfill bool) {
	if !s.vectorSearchEnabled() || s.embedSyncEnqueue == nil {
		return
	}
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.embedSyncEnqueue(bgCtx, jobs.EmbedSyncArgs{
			EntityType:   entityType,
			EntityIDs:    entityIDs,
			FullBackfill: fullBackfill,
		}); err != nil && s.logger != nil {
			s.logger.Debug("embed_sync_enqueue_failed", "entity_type", entityType, "error", err)
		}
	}()
}

func (s *Server) embedQuery(ctx context.Context, query string) ([]float32, bool) {
	if !s.vectorSearchEnabled() || s.cfg == nil || strings.TrimSpace(s.cfg.IngestionWorkerURL) == "" {
		return nil, false
	}
	q := strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
	if q == "" {
		return nil, false
	}
	if s.embedCache != nil {
		if cached, ok := s.embedCache.Get(q); ok {
			return cached, true
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, defaultQueryEmbedTimeout)
	defer cancel()

	body, err := json.Marshal(map[string]any{
		"texts": []string{q},
		"mode":  "query",
	})
	if err != nil {
		return nil, false
	}
	endpoint := strings.TrimRight(s.cfg.IngestionWorkerURL, "/") + "/internal/embed"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.IngestionServiceToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.IngestionServiceToken)
	}
	client := s.httpClient
	if client == nil {
		client = &http.Client{Timeout: defaultQueryEmbedTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		if s.logger != nil {
			s.logger.Debug("query_embed_fallback_lexical", "error", err)
		}
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if s.logger != nil {
			s.logger.Debug("query_embed_non_200_fallback", "status", resp.StatusCode)
		}
		return nil, false
	}
	var parsed struct {
		Vectors [][]float32 `json:"vectors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || len(parsed.Vectors) == 0 || len(parsed.Vectors[0]) == 0 {
		return nil, false
	}
	vec := parsed.Vectors[0]
	if s.embedCache != nil {
		s.embedCache.Set(q, vec)
	}
	return vec, true
}

// --- Admin Embeddings Backfill & Status ---

type embeddingsBackfillReq struct {
	EntityType string `json:"entity_type"`
}

func (s *Server) handleAdminEmbeddingsBackfill(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if !s.vectorSearchEnabled() {
		WriteError(w, r, http.StatusServiceUnavailable, "vector_disabled", "Vector search is disabled via VECTOR_SEARCH_ENABLED=false")
		return
	}
	if s.embedSyncEnqueue == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "enqueuer_unavailable", "Background job enqueuer is not configured")
		return
	}
	var req embeddingsBackfillReq
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	entityType := strings.ToLower(strings.TrimSpace(req.EntityType))
	if entityType == "" {
		entityType = jobs.EmbedEntityAll
	}
	switch entityType {
	case jobs.EmbedEntityAll, jobs.EmbedEntityAssets, jobs.EmbedEntityColumns, jobs.EmbedEntityGlossary, jobs.EmbedEntityTags:
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "entity_type must be all|catalog_assets|catalog_columns|business_glossary_terms|tags")
		return
	}

	ctx := r.Context()
	// Prevent duplicate concurrent backfill jobs while one is already queued/running.
	var existingID int64
	if err := s.pool.QueryRow(ctx, `
		SELECT id FROM river_job
		WHERE kind = 'embed_sync' AND state IN ('available', 'running')
		ORDER BY id DESC LIMIT 1`).Scan(&existingID); err == nil && existingID > 0 {
		WriteError(w, r, http.StatusConflict, "conflict", fmt.Sprintf("An embeddings backfill job (#%d) is already active", existingID))
		return
	}

	jobID, err := s.embedSyncEnqueue(ctx, jobs.EmbedSyncArgs{
		EntityType:   entityType,
		FullBackfill: true,
	})
	if err != nil {
		s.logger.Error("embeddings_backfill_enqueue_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to enqueue embeddings backfill job")
		return
	}

	_ = RecordAudit(ctx, s.pool.Pool, AuditEntry{
		Actor:        user,
		Action:       "embeddings.backfill.triggered",
		ResourceType: "embeddings",
		ResourceID:   entityType,
		Metadata: map[string]any{
			"entity_type": entityType,
			"job_id":      jobID,
		},
	})

	WriteJSON(w, http.StatusAccepted, map[string]any{
		"accepted":    true,
		"job_id":      jobID,
		"entity_type": entityType,
	})
}

type embeddingEntityStatus struct {
	EntityType     string  `json:"entity_type"`
	Total          int     `json:"total"`
	Embedded       int     `json:"embedded"`
	CoveragePct    float64 `json:"coverage_pct"`
	LastEmbeddedAt *string `json:"last_embedded_at"`
}

type embeddingJobInfo struct {
	JobID       int64   `json:"job_id"`
	State       string  `json:"state"`
	EntityType  string  `json:"entity_type"`
	Attempt     int     `json:"attempt"`
	CreatedAt   string  `json:"created_at"`
	AttemptedAt *string `json:"attempted_at"`
	FinalizedAt *string `json:"finalized_at"`
	LastError   *string `json:"last_error"`
}

func (s *Server) queryLatestEmbedJob(ctx context.Context, activeOnly bool) *embeddingJobInfo {
	where := `WHERE kind = 'embed_sync'`
	if activeOnly {
		where += ` AND state IN ('available', 'running', 'scheduled', 'retryable')`
	}
	q := `
		SELECT id, state::text, COALESCE(args->>'entity_type', 'all'), attempt::int,
		       created_at, attempted_at, finalized_at,
		       CASE
		           WHEN errors IS NOT NULL AND array_length(errors, 1) > 0
		           THEN errors[array_length(errors, 1)]->>'error'
		           ELSE NULL
		       END AS last_error
		FROM river_job ` + where + `
		ORDER BY id DESC
		LIMIT 1`
	var (
		id, attempt               int64
		state, entityType         string
		createdAt                 pgtype.Timestamptz
		attemptedAt, finalizedAt  pgtype.Timestamptz
		lastErr                   pgtype.Text
	)
	if err := s.pool.QueryRow(ctx, q).Scan(&id, &state, &entityType, &attempt, &createdAt, &attemptedAt, &finalizedAt, &lastErr); err != nil {
		return nil
	}
	if entityType == "" {
		entityType = jobs.EmbedEntityAll
	}
	return &embeddingJobInfo{
		JobID:       id,
		State:       state,
		EntityType:  entityType,
		Attempt:     int(attempt),
		CreatedAt:   createdAt.Time.UTC().Format(time.RFC3339),
		AttemptedAt: nullableTime(attemptedAt),
		FinalizedAt: nullableTime(finalizedAt),
		LastError:   nullableText(lastErr),
	}
}

func (s *Server) handleAdminEmbeddingsStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type tableSpec struct {
		name  string
		query string
	}
	specs := []tableSpec{
		{jobs.EmbedEntityAssets, `SELECT count(*)::int, count(embedding)::int, max(embedded_at) FROM catalog_assets`},
		{jobs.EmbedEntityColumns, `SELECT count(*)::int, count(embedding)::int, max(embedded_at) FROM catalog_columns`},
		{jobs.EmbedEntityGlossary, `SELECT count(*)::int, count(embedding)::int, max(embedded_at) FROM business_glossary_terms`},
		{jobs.EmbedEntityTags, `SELECT count(*)::int, count(embedding)::int, max(embedded_at) FROM tags`},
	}

	entities := make([]embeddingEntityStatus, 0, len(specs))
	for _, spec := range specs {
		var total, embedded int
		var lastAt pgtype.Timestamptz
		if err := s.pool.QueryRow(ctx, spec.query).Scan(&total, &embedded, &lastAt); err != nil {
			s.logger.Error("embeddings_status_query_failed", "table", spec.name, "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load embeddings status")
			return
		}
		pct := 0.0
		if total > 0 {
			pct = math.Round((float64(embedded)/float64(total))*1000) / 10
		}
		entities = append(entities, embeddingEntityStatus{
			EntityType:     spec.name,
			Total:          total,
			Embedded:       embedded,
			CoveragePct:    pct,
			LastEmbeddedAt: nullableTime(lastAt),
		})
	}

	model := "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
	if s.cfg != nil && s.cfg.EmbeddingModel != "" {
		model = s.cfg.EmbeddingModel
	}
	activeJob := s.queryLatestEmbedJob(ctx, true)
	lastJob := s.queryLatestEmbedJob(ctx, false)
	WriteJSON(w, http.StatusOK, map[string]any{
		"enabled":    s.vectorSearchEnabled(),
		"model":      model,
		"entities":   entities,
		"active_job": activeJob,
		"last_job":   lastJob,
	})
}

// --- Feature 1: Hybrid Search for Catalog Assets (BM25 + pgvector via RRF) ---

func (s *Server) listCatalogAssetsRowsOnly(ctx context.Context, p sqlcdb.ListCatalogAssetsParams, ip sqlcdb.ListCatalogAssetsILikeParams) ([]sqlcdb.ListCatalogAssetsRow, error) {
	rows, err := s.pool.Queries.ListCatalogAssets(ctx, p)
	if err == nil {
		return rows, nil
	}
	ilikeRows, ierr := s.pool.Queries.ListCatalogAssetsILike(ctx, ip)
	if ierr != nil {
		return nil, ierr
	}
	out := make([]sqlcdb.ListCatalogAssetsRow, 0, len(ilikeRows))
	for _, r := range ilikeRows {
		out = append(out, sqlcdb.ListCatalogAssetsRow(r))
	}
	return out, nil
}

func (s *Server) searchCatalogAssetsHybrid(
	ctx context.Context,
	p sqlcdb.ListCatalogAssetsParams,
	ip sqlcdb.ListCatalogAssetsILikeParams,
	requestedMode string,
	lim, off int,
) ([]catalogAssetItem, int, string, bool, error) {
	qTrim := strings.TrimSpace(p.Q.String)
	if !p.Q.Valid || qTrim == "" || requestedMode == "lexical" || !s.vectorSearchEnabled() {
		return nil, 0, "lexical", false, nil
	}
	// Very short 1-2 character prefixes (e.g. while typing in Ctrl+K) are better served by instant lexical search.
	if len([]rune(qTrim)) < 3 && requestedMode != "semantic" {
		return nil, 0, "lexical", false, nil
	}

	candidateK := max(100, off+lim*2)
	if candidateK > 250 {
		candidateK = 250
	}

	// Run lexical BM25/ILIKE concurrently with query embedding + HNSW vector search for minimal tail latency.
	type bm25Res struct {
		rows []sqlcdb.ListCatalogAssetsRow
		err  error
	}
	var bm25Ch chan bm25Res
	if requestedMode != "semantic" {
		bm25Ch = make(chan bm25Res, 1)
		bm25Params := p
		bm25Params.Lim = int32(candidateK)
		bm25Params.Off = 0
		bm25Ilike := ip
		bm25Ilike.Lim = int32(candidateK)
		bm25Ilike.Off = 0
		go func() {
			rows, lerr := s.listCatalogAssetsRowsOnly(ctx, bm25Params, bm25Ilike)
			bm25Ch <- bm25Res{rows: rows, err: lerr}
		}()
	}

	queryVec, ok := s.embedQuery(ctx, qTrim)
	if !ok {
		return nil, 0, "lexical_fallback", false, nil
	}

	vecLit := jobs.FormatVectorLiteral(queryVec)
	vecIDs, vecScores, err := s.vectorSearchAssetIDs(ctx, p, vecLit, candidateK)
	if err != nil {
		s.logger.Debug("vector_search_assets_failed_fallback", "error", err)
		return nil, 0, "lexical_fallback", false, nil
	}
	if len(vecIDs) == 0 && requestedMode != "semantic" {
		// No vectors embedded yet — seamlessly fall back to BM25/ILIKE.
		return nil, 0, "lexical_fallback", false, nil
	}

	vectorRanks := make(map[string]int, len(vecIDs))
	for i, id := range vecIDs {
		vectorRanks[id] = i + 1
	}

	var orderedIDs []string
	var effectiveMode string

	if requestedMode == "semantic" {
		effectiveMode = "semantic"
		orderedIDs = vecIDs
	} else {
		effectiveMode = "hybrid"
		br := <-bm25Ch
		if br.err != nil {
			return nil, 0, "lexical_fallback", false, br.err
		}
		bm25Ranks := make(map[string]int, len(br.rows))
		for i, r := range br.rows {
			bm25Ranks[uuid.UUID(r.ID.Bytes).String()] = i + 1
		}
		fused := FuseRRF(bm25Ranks, vectorRanks, defaultRRFK)
		orderedIDs = make([]string, 0, len(fused))
		for _, f := range fused {
			orderedIDs = append(orderedIDs, f.ID)
		}
	}

	total := len(orderedIDs)
	if off >= total {
		return []catalogAssetItem{}, total, effectiveMode, true, nil
	}
	end := min(off+lim, total)
	pageIDs := orderedIDs[off:end]

	items, err := s.fetchCatalogAssetItemsByIDs(ctx, pageIDs, vecScores)
	if err != nil {
		return nil, 0, effectiveMode, false, err
	}
	return items, total, effectiveMode, true, nil
}

func (s *Server) vectorSearchAssetIDs(ctx context.Context, p sqlcdb.ListCatalogAssetsParams, vecLit string, limit int) ([]string, map[string]float64, error) {
	domainIDs := make([]uuid.UUID, 0, len(p.DomainIds))
	for _, d := range p.DomainIds {
		if d.Valid {
			domainIDs = append(domainIDs, uuid.UUID(d.Bytes))
		}
	}
	var piiPtr *bool
	if p.Pii.Valid {
		v := p.Pii.Bool
		piiPtr = &v
	}
	var hasPolicyPtr *bool
	if p.HasPolicy.Valid {
		v := p.HasPolicy.Bool
		hasPolicyPtr = &v
	}
	var isSecurePtr *bool
	if p.IsSecure.Valid {
		v := p.IsSecure.Bool
		isSecurePtr = &v
	}

	const q = `
		WITH ranked AS (
			SELECT a.id, (1 - (a.embedding <=> $1::vector))::float8 AS similarity
			FROM catalog_assets a
			LEFT JOIN domains d ON d.id = a.domain_id
			WHERE a.embedding IS NOT NULL
			  AND ($2::bool OR a.domain_id = ANY($3::uuid[]))
			  AND (cardinality($4::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY($4::text[]))
			  AND (cardinality($5::text[]) = 0 OR lower(a.asset_type) = ANY($5::text[]))
			  AND (cardinality($6::text[]) = 0
			       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY($6::text[])))
			       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY($6::text[])))
			  AND (cardinality($7::text[]) = 0 OR lower(a.service_name) = ANY($7::text[]))
			  AND (cardinality($8::text[]) = 0 OR lower(a.database_name) = ANY($8::text[]))
			  AND (cardinality($9::text[]) = 0 OR lower(a.schema_name) = ANY($9::text[]))
			  AND (cardinality($10::text[]) = 0
			       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY($10::text[])
			       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
			                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY($10::text[]) OR lower(dp.title) = ANY($10::text[]))))
			  AND (cardinality($11::text[]) = 0 OR lower(COALESCE(a.latest_run_status, '')) = ANY($11::text[]))
			  AND (cardinality($12::text[]) = 0
			       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS lt WHERE lower(lt) = ANY($12::text[]))
			       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
			                  WHERE ta.asset_id = a.id AND (lower(t.fqn) = ANY($12::text[]) OR lower(t.slug) = ANY($12::text[]))))
			  AND (cardinality($13::text[]) = 0 OR lower(a.certification_status) = ANY($13::text[]))
			  AND (cardinality($14::text[]) = 0 OR lower(COALESCE(a.tier, '')) = ANY($14::text[]))
			  AND (cardinality($15::text[]) = 0
			       OR (COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY($15::text[]))
			       OR ('unassigned' = ANY($15::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
			  AND (cardinality($16::text[]) = 0
			       OR EXISTS (SELECT 1 FROM asset_glossary_links agl JOIN business_glossary_terms gt ON gt.id = agl.term_id
			                  WHERE agl.asset_id = a.id AND (lower(gt.slug) = ANY($16::text[]) OR gt.id::text = ANY($16::text[]))))
			  AND ($17::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii')) = $17::bool)
			  AND ($18::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_policies ap WHERE ap.asset_id = a.id)) = $18::bool)
			  AND (cardinality($19::text[]) = 0 OR EXISTS (SELECT 1 FROM asset_policies ap WHERE ap.asset_id = a.id AND upper(ap.policy_kind) = ANY($19::text[])))
			  AND ($20::bool IS NULL OR a.is_secure = $20::bool)
			ORDER BY a.embedding <=> $1::vector ASC
			LIMIT $22
		)
		SELECT id, similarity FROM ranked WHERE similarity >= $21::float8`

	rows, err := s.pool.Query(ctx, q,
		vecLit, p.IncludeAll, domainIDs, p.DomainSlugs, p.AssetTypes, p.Platforms,
		p.Services, p.DatabaseNames, p.SchemaNames, p.DataProducts, p.RunStatuses,
		p.Tags, p.Certifications, p.Tiers, p.Owners, p.GlossaryTerms,
		piiPtr, hasPolicyPtr, p.PolicyKinds, isSecurePtr, minHybridVectorSimilarity, limit,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	ids := make([]string, 0)
	scores := make(map[string]float64)
	for rows.Next() {
		var id uuid.UUID
		var sim float64
		if err := rows.Scan(&id, &sim); err != nil {
			return nil, nil, err
		}
		idStr := id.String()
		ids = append(ids, idStr)
		scores[idStr] = math.Round(sim*1000) / 1000
	}
	return ids, scores, rows.Err()
}

func (s *Server) fetchCatalogAssetItemsByIDs(ctx context.Context, orderedIDs []string, vecScores map[string]float64) ([]catalogAssetItem, error) {
	if len(orderedIDs) == 0 {
		return []catalogAssetItem{}, nil
	}
	uuids := make([]uuid.UUID, 0, len(orderedIDs))
	for _, raw := range orderedIDs {
		if id, err := uuid.Parse(raw); err == nil {
			uuids = append(uuids, id)
		}
	}
	const q = `
		SELECT a.id, a.asset_key, a.name, a.platform, a.service_name, a.database_name, a.schema_name, a.asset_type,
		       a.domain_id, d.slug AS domain_slug, d.name AS domain_name, a.description, a.source_origin, a.tags,
		       a.materialization, a.latest_run_status, a.latest_run_duration_ms, a.latest_run_at,
		       (SELECT count(*) FROM catalog_columns c WHERE c.asset_id = a.id)::int AS column_count,
		       a.certification_status, a.tier,
		       (EXISTS(SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS(SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii'))::bool AS has_pii,
		       COALESCE(a.owner_user_id, d.default_owner_user_id) AS owner_user_id,
		       ou.display_name AS owner_name,
		       CASE WHEN a.owner_user_id IS NOT NULL THEN 'asset' WHEN d.default_owner_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS owner_source,
		       COALESCE(a.steward_user_id, d.default_steward_user_id) AS steward_user_id,
		       su.display_name AS steward_name,
		       CASE WHEN a.steward_user_id IS NOT NULL THEN 'asset' WHEN d.default_steward_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS steward_source,
		       a.is_secure,
		       (SELECT count(*) FROM asset_policies p WHERE p.asset_id = a.id)::int AS policy_count
		FROM catalog_assets a
		LEFT JOIN domains d ON d.id = a.domain_id
		LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
		LEFT JOIN users su ON su.id = COALESCE(a.steward_user_id, d.default_steward_user_id)
		WHERE a.id = ANY($1::uuid[])`

	rows, err := s.pool.Query(ctx, q, uuids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byID := make(map[string]catalogAssetItem, len(uuids))
	for rows.Next() {
		var r sqlcdb.ListCatalogAssetsRow
		if err := rows.Scan(
			&r.ID, &r.AssetKey, &r.Name, &r.Platform, &r.ServiceName, &r.DatabaseName, &r.SchemaName, &r.AssetType,
			&r.DomainID, &r.DomainSlug, &r.DomainName, &r.Description, &r.SourceOrigin, &r.Tags,
			&r.Materialization, &r.LatestRunStatus, &r.LatestRunDurationMs, &r.LatestRunAt,
			&r.ColumnCount, &r.CertificationStatus, &r.Tier, &r.HasPii,
			&r.OwnerUserID, &r.OwnerName, &r.OwnerSource,
			&r.StewardUserID, &r.StewardName, &r.StewardSource,
			&r.IsSecure, &r.PolicyCount,
		); err != nil {
			return nil, err
		}
		item := toCatalogAssetItem(r)
		if sim, ok := vecScores[item.ID]; ok {
			v := sim
			item.SimilarityScore = &v
		}
		byID[item.ID] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	items := make([]catalogAssetItem, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		if item, ok := byID[id]; ok {
			items = append(items, item)
		}
	}
	return items, nil
}

// --- Feature 2: Related / Similar Assets ---

type similarAssetItem struct {
	ID                  string  `json:"id"`
	AssetKey            string  `json:"asset_key"`
	FQN                 string  `json:"fqn"`
	Name                string  `json:"name"`
	AssetType           string  `json:"asset_type"`
	Platform            string  `json:"platform"`
	ServiceName         string  `json:"service_name"`
	DatabaseName        string  `json:"database_name"`
	SchemaName          string  `json:"schema_name"`
	DomainSlug          *string `json:"domain_slug"`
	DomainName          *string `json:"domain_name"`
	Description         string  `json:"description"`
	CertificationStatus string  `json:"certification_status"`
	SimilarityScore     float64 `json:"similarity_score"`
}

func (s *Server) handleCatalogAssetSimilar(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	limit := 5
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid limit")
			return
		}
		if n > 20 {
			n = 20
		}
		limit = n
	}

	ctx := r.Context()
	asset, err := s.pool.Queries.GetCatalogAsset(ctx, pgUUID(assetID))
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

	if !s.vectorSearchEnabled() {
		WriteJSON(w, http.StatusOK, map[string]any{
			"asset_id":     assetID.String(),
			"vector_ready": false,
			"items":        []similarAssetItem{},
		})
		return
	}

	var hasEmbedding bool
	if err := s.pool.QueryRow(ctx, `SELECT (embedding IS NOT NULL) FROM catalog_assets WHERE id = $1`, assetID).Scan(&hasEmbedding); err != nil || !hasEmbedding {
		WriteJSON(w, http.StatusOK, map[string]any{
			"asset_id":     assetID.String(),
			"vector_ready": false,
			"items":        []similarAssetItem{},
		})
		return
	}

	domainIDs := scopeDomainUUIDs(scope)
	const q = `
		WITH target AS (
			SELECT embedding FROM catalog_assets WHERE id = $1
		)
		SELECT a.id, a.asset_key, a.name, a.asset_type, a.platform, a.service_name,
		       a.database_name, a.schema_name, d.slug AS domain_slug, d.name AS domain_name,
		       a.description, a.certification_status,
		       (1 - (a.embedding <=> target.embedding))::float8 AS similarity
		FROM catalog_assets a
		CROSS JOIN target
		LEFT JOIN domains d ON d.id = a.domain_id
		WHERE a.id <> $1
		  AND a.embedding IS NOT NULL
		  AND ($2::bool OR a.domain_id = ANY($3::uuid[]))
		ORDER BY a.embedding <=> target.embedding ASC
		LIMIT $4`

	rows, err := s.pool.Query(ctx, q, assetID, scope.includeAll, domainIDs, limit)
	if err != nil {
		s.logger.Error("similar_assets_query_failed", "asset_id", assetID.String(), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to query similar assets")
		return
	}
	defer rows.Close()

	items := make([]similarAssetItem, 0, limit)
	for rows.Next() {
		var (
			id                             uuid.UUID
			assetKey, name, assetType      string
			platform, service, dbName, sch string
			domSlug, domName               pgtype.Text
			desc, cert                     string
			sim                            float64
		)
		if err := rows.Scan(&id, &assetKey, &name, &assetType, &platform, &service, &dbName, &sch, &domSlug, &domName, &desc, &cert, &sim); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to scan similar assets")
			return
		}
		items = append(items, similarAssetItem{
			ID:                  id.String(),
			AssetKey:            assetKey,
			FQN:                 assetKey,
			Name:                name,
			AssetType:           assetType,
			Platform:            platform,
			ServiceName:         service,
			DatabaseName:        dbName,
			SchemaName:          sch,
			DomainSlug:          nullableText(domSlug),
			DomainName:          nullableText(domName),
			Description:         desc,
			CertificationStatus: cert,
			SimilarityScore:     math.Round(sim*1000) / 1000,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"asset_id":     assetID.String(),
		"vector_ready": true,
		"items":        items,
	})
}

// --- Feature 3: Duplicate & Redundancy Radar ---

type duplicateAssetRef struct {
	ID           string  `json:"id"`
	AssetKey     string  `json:"asset_key"`
	Name         string  `json:"name"`
	AssetType    string  `json:"asset_type"`
	Platform     string  `json:"platform"`
	DatabaseName string  `json:"database_name"`
	SchemaName   string  `json:"schema_name"`
	DomainSlug   *string `json:"domain_slug"`
	DomainName   *string `json:"domain_name"`
	ColumnCount  int     `json:"column_count"`
}

type duplicatePairItem struct {
	Left               duplicateAssetRef `json:"left"`
	Right              duplicateAssetRef `json:"right"`
	SimilarityScore    float64           `json:"similarity_score"`
	ColumnOverlapRatio float64           `json:"column_overlap_ratio"`
	SharedColumnsCount int               `json:"shared_columns_count"`
	SameDomain         bool              `json:"same_domain"`
}

func (s *Server) handleGovernanceDuplicates(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	minSim := defaultDuplicateSimilarity
	if v := strings.TrimSpace(q.Get("min_similarity")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0.5 || f > 0.999 {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "min_similarity must be between 0.5 and 0.999")
			return
		}
		minSim = f
	}
	limit := 50
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid limit")
			return
		}
		if n > 200 {
			n = 200
		}
		limit = n
	}
	excludeLineage := true
	if v := strings.ToLower(strings.TrimSpace(q.Get("exclude_lineage"))); v == "false" || v == "0" {
		excludeLineage = false
	}
	crossDomainOnly := false
	if v := strings.ToLower(strings.TrimSpace(q.Get("cross_domain_only"))); v == "true" || v == "1" {
		crossDomainOnly = true
	}

	if !s.vectorSearchEnabled() {
		WriteJSON(w, http.StatusOK, map[string]any{
			"vector_ready":   false,
			"min_similarity": minSim,
			"total":          0,
			"pairs":          []duplicatePairItem{},
		})
		return
	}

	ctx := r.Context()
	domainIDs := scopeDomainUUIDs(scope)

	var embeddedCount int
	_ = s.pool.QueryRow(ctx, `SELECT count(*)::int FROM catalog_assets WHERE embedding IS NOT NULL AND ($1::bool OR domain_id = ANY($2::uuid[]))`, scope.includeAll, domainIDs).Scan(&embeddedCount)
	if embeddedCount < 2 {
		WriteJSON(w, http.StatusOK, map[string]any{
			"vector_ready":   embeddedCount > 0,
			"min_similarity": minSim,
			"total":          0,
			"pairs":          []duplicatePairItem{},
		})
		return
	}

	const sqlQuery = `
		WITH scoped AS (
			SELECT a.id, a.asset_key, a.name, a.asset_type, a.platform, a.database_name, a.schema_name,
			       a.domain_id, d.slug AS domain_slug, d.name AS domain_name, a.embedding
			FROM catalog_assets a
			LEFT JOIN domains d ON d.id = a.domain_id
			WHERE a.embedding IS NOT NULL
			  AND COALESCE((a.meta->>'stub')::bool, false) = false
			  AND ($1::bool OR a.domain_id = ANY($2::uuid[]))
		),
		pairs AS (
			SELECT a.id AS left_id, b.id AS right_id,
			       (1 - (a.embedding <=> b.embedding))::float8 AS similarity
			FROM scoped a
			JOIN LATERAL (
				SELECT s2.id, s2.embedding, s2.domain_id
				FROM scoped s2
				WHERE s2.id > a.id
				ORDER BY s2.embedding <=> a.embedding ASC
				LIMIT 5
			) b ON true
			WHERE (1 - (a.embedding <=> b.embedding)) >= $3::float8
			  AND (NOT $4::bool OR a.domain_id IS DISTINCT FROM b.domain_id)
			  AND (NOT $5::bool OR NOT EXISTS (
				  SELECT 1 FROM lineage_edges le
				  WHERE (le.source_asset_id = a.id AND le.target_asset_id = b.id)
				     OR (le.source_asset_id = b.id AND le.target_asset_id = a.id)
			  ))
			ORDER BY similarity DESC
			LIMIT $6
		)
		SELECT l.id, l.asset_key, l.name, l.asset_type, l.platform, l.database_name, l.schema_name, l.domain_slug, l.domain_name,
		       r.id, r.asset_key, r.name, r.asset_type, r.platform, r.database_name, r.schema_name, r.domain_slug, r.domain_name,
		       p.similarity,
		       (l.domain_id IS NOT DISTINCT FROM r.domain_id) AS same_domain,
		       (SELECT count(*)::int FROM catalog_columns c WHERE c.asset_id = l.id) AS left_col_cnt,
		       (SELECT count(*)::int FROM catalog_columns c WHERE c.asset_id = r.id) AS right_col_cnt,
		       (SELECT count(*)::int FROM (
		            SELECT lower(name) FROM catalog_columns WHERE asset_id = l.id
		            INTERSECT
		            SELECT lower(name) FROM catalog_columns WHERE asset_id = r.id
		       ) shared) AS shared_col_cnt
		FROM pairs p
		JOIN scoped l ON l.id = p.left_id
		JOIN scoped r ON r.id = p.right_id
		ORDER BY p.similarity DESC, l.asset_key ASC, r.asset_key ASC`

	rows, err := s.pool.Query(ctx, sqlQuery, scope.includeAll, domainIDs, minSim, crossDomainOnly, excludeLineage, limit)
	if err != nil {
		s.logger.Error("duplicates_query_failed", "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to scan duplicate candidates")
		return
	}
	defer rows.Close()

	pairs := make([]duplicatePairItem, 0)
	for rows.Next() {
		var (
			lid, rid                        uuid.UUID
			lKey, lName, lType, lPlat       string
			lDb, lSch                       string
			lDomSlug, lDomName              pgtype.Text
			rKey, rName, rType, rPlat       string
			rDb, rSch                       string
			rDomSlug, rDomName              pgtype.Text
			sim                             float64
			sameDomain                      bool
			leftCols, rightCols, sharedCols int
		)
		if err := rows.Scan(
			&lid, &lKey, &lName, &lType, &lPlat, &lDb, &lSch, &lDomSlug, &lDomName,
			&rid, &rKey, &rName, &rType, &rPlat, &rDb, &rSch, &rDomSlug, &rDomName,
			&sim, &sameDomain, &leftCols, &rightCols, &sharedCols,
		); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to scan duplicate pairs")
			return
		}
		unionCols := leftCols + rightCols - sharedCols
		overlap := 0.0
		if unionCols > 0 {
			overlap = math.Round((float64(sharedCols)/float64(unionCols))*1000) / 1000
		}
		pairs = append(pairs, duplicatePairItem{
			Left: duplicateAssetRef{
				ID: lid.String(), AssetKey: lKey, Name: lName, AssetType: lType, Platform: lPlat,
				DatabaseName: lDb, SchemaName: lSch, DomainSlug: nullableText(lDomSlug), DomainName: nullableText(lDomName),
				ColumnCount: leftCols,
			},
			Right: duplicateAssetRef{
				ID: rid.String(), AssetKey: rKey, Name: rName, AssetType: rType, Platform: rPlat,
				DatabaseName: rDb, SchemaName: rSch, DomainSlug: nullableText(rDomSlug), DomainName: nullableText(rDomName),
				ColumnCount: rightCols,
			},
			SimilarityScore:    math.Round(sim*1000) / 1000,
			ColumnOverlapRatio: overlap,
			SharedColumnsCount: sharedCols,
			SameDomain:         sameDomain,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"vector_ready":   true,
		"min_similarity": minSim,
		"total":          len(pairs),
		"pairs":          pairs,
	})
}

// --- Feature 4: Auto-Suggest Business Glossary & Tags ---

type suggestedGlossaryTerm struct {
	ID              string  `json:"id"`
	Slug            string  `json:"slug"`
	Name            string  `json:"name"`
	Definition      string  `json:"definition"`
	DomainSlug      string  `json:"domain_slug"`
	DomainName      string  `json:"domain_name"`
	Status          string  `json:"status"`
	SimilarityScore float64 `json:"similarity_score"`
}

type suggestedTag struct {
	ID              string  `json:"id"`
	FQN             string  `json:"fqn"`
	Name            string  `json:"name"`
	GroupSlug       string  `json:"group_slug"`
	GroupName       string  `json:"group_name"`
	ColorKey        string  `json:"color_key"`
	Description     string  `json:"description"`
	SimilarityScore float64 `json:"similarity_score"`
}

func (s *Server) handleCatalogAssetSuggestions(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}

	ctx := r.Context()
	asset, err := s.pool.Queries.GetCatalogAsset(ctx, pgUUID(assetID))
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

	if !s.vectorSearchEnabled() {
		WriteJSON(w, http.StatusOK, map[string]any{
			"asset_id":       assetID.String(),
			"vector_ready":   false,
			"glossary_terms": []suggestedGlossaryTerm{},
			"tags":           []suggestedTag{},
		})
		return
	}

	var hasEmbedding bool
	if err := s.pool.QueryRow(ctx, `SELECT (embedding IS NOT NULL) FROM catalog_assets WHERE id = $1`, assetID).Scan(&hasEmbedding); err != nil || !hasEmbedding {
		WriteJSON(w, http.StatusOK, map[string]any{
			"asset_id":       assetID.String(),
			"vector_ready":   false,
			"glossary_terms": []suggestedGlossaryTerm{},
			"tags":           []suggestedTag{},
		})
		return
	}

	domainIDs := scopeDomainUUIDs(scope)

	// Top-5 unlinked glossary terms within readable domains (similarity >= 0.72).
	const glossarySQL = `
		WITH target AS (SELECT embedding FROM catalog_assets WHERE id = $1)
		SELECT t.id, t.slug, t.name, t.definition, d.slug AS domain_slug, d.name AS domain_name, t.status,
		       (1 - (t.embedding <=> target.embedding))::float8 AS similarity
		FROM business_glossary_terms t
		CROSS JOIN target
		JOIN domains d ON d.id = t.domain_id
		WHERE t.embedding IS NOT NULL
		  AND t.status <> 'deprecated'
		  AND ($2::bool OR t.domain_id = ANY($3::uuid[]))
		  AND NOT EXISTS (
			  SELECT 1 FROM asset_glossary_links agl
			  WHERE agl.asset_id = $1 AND agl.term_id = t.id
		  )
		  AND (1 - (t.embedding <=> target.embedding)) >= $4::float8
		ORDER BY t.embedding <=> target.embedding ASC
		LIMIT 5`

	gRows, err := s.pool.Query(ctx, glossarySQL, assetID, scope.includeAll, domainIDs, minSuggestionSimilarity)
	if err != nil {
		s.logger.Error("suggest_glossary_failed", "asset_id", assetID.String(), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to suggest glossary terms")
		return
	}
	defer gRows.Close()

	glossaryOut := make([]suggestedGlossaryTerm, 0, 5)
	for gRows.Next() {
		var (
			id                                         uuid.UUID
			slug, name, def, domSlug, domName, status string
			sim                                        float64
		)
		if err := gRows.Scan(&id, &slug, &name, &def, &domSlug, &domName, &status, &sim); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to scan glossary suggestions")
			return
		}
		glossaryOut = append(glossaryOut, suggestedGlossaryTerm{
			ID:              id.String(),
			Slug:            slug,
			Name:            name,
			Definition:      def,
			DomainSlug:      domSlug,
			DomainName:      domName,
			Status:          status,
			SimilarityScore: math.Round(sim*1000) / 1000,
		})
	}

	// Top-5 unassigned tags (similarity >= 0.72).
	const tagsSQL = `
		WITH target AS (SELECT embedding FROM catalog_assets WHERE id = $1)
		SELECT tg.id, tg.fqn, tg.name, gp.slug AS group_slug, gp.name AS group_name, tg.color_key, tg.description,
		       (1 - (tg.embedding <=> target.embedding))::float8 AS similarity
		FROM tags tg
		CROSS JOIN target
		JOIN tag_groups gp ON gp.id = tg.group_id
		WHERE tg.embedding IS NOT NULL
		  AND NOT EXISTS (
			  SELECT 1 FROM tag_assignments ta
			  WHERE ta.asset_id = $1 AND ta.tag_id = tg.id AND (ta.column_name IS NULL OR ta.column_name = '')
		  )
		  AND (1 - (tg.embedding <=> target.embedding)) >= $2::float8
		ORDER BY tg.embedding <=> target.embedding ASC
		LIMIT 5`

	tRows, err := s.pool.Query(ctx, tagsSQL, assetID, minSuggestionSimilarity)
	if err != nil {
		s.logger.Error("suggest_tags_failed", "asset_id", assetID.String(), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to suggest tags")
		return
	}
	defer tRows.Close()

	tagsOut := make([]suggestedTag, 0, 5)
	for tRows.Next() {
		var (
			id                                                   uuid.UUID
			fqn, name, groupSlug, groupName, colorKey, desc      string
			sim                                                  float64
		)
		if err := tRows.Scan(&id, &fqn, &name, &groupSlug, &groupName, &colorKey, &desc, &sim); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to scan tag suggestions")
			return
		}
		tagsOut = append(tagsOut, suggestedTag{
			ID:              id.String(),
			FQN:             fqn,
			Name:            name,
			GroupSlug:       groupSlug,
			GroupName:       groupName,
			ColorKey:        colorKey,
			Description:     desc,
			SimilarityScore: math.Round(sim*1000) / 1000,
		})
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"asset_id":       assetID.String(),
		"vector_ready":   true,
		"glossary_terms": glossaryOut,
		"tags":           tagsOut,
	})
}

// --- Feature 5: Semantic Column Search (RRF Hybrid) ---

func (s *Server) searchCatalogColumnsHybrid(
	ctx context.Context,
	scope catalogScope,
	qText string,
	domains, platforms, dataProducts, owners, certs, tags []string,
	requestedMode string,
	lim, off int,
) ([]catalogColumnSearchItem, int, string, bool, error) {
	if qText == "" || requestedMode == "lexical" || !s.vectorSearchEnabled() {
		return nil, 0, "lexical", false, nil
	}
	if len([]rune(strings.TrimSpace(qText))) < 3 && requestedMode != "semantic" {
		return nil, 0, "lexical", false, nil
	}
	queryVec, ok := s.embedQuery(ctx, qText)
	if !ok {
		return nil, 0, "lexical_fallback", false, nil
	}

	vecLit := jobs.FormatVectorLiteral(queryVec)
	candidateK := max(100, off+lim*2)
	if candidateK > 250 {
		candidateK = 250
	}

	domainIDs := scopeDomainUUIDs(scope)
	const vecSQL = `
		WITH nn AS (
			SELECT c.id, c.asset_id, c.name, (1 - (c.embedding <=> $1::vector))::float8 AS similarity
			FROM catalog_columns c
			WHERE c.embedding IS NOT NULL
			ORDER BY c.embedding <=> $1::vector ASC
			LIMIT $11 * 4
		)
		SELECT nn.id, nn.similarity
		FROM nn
		JOIN catalog_assets a ON a.id = nn.asset_id
		LEFT JOIN domains d ON d.id = a.domain_id
		WHERE nn.similarity >= $10::float8
		  AND ($2::bool OR a.domain_id = ANY($3::uuid[]))
		  AND (cardinality($4::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY($4::text[]))
		  AND (cardinality($5::text[]) = 0
		       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY($5::text[])))
		       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY($5::text[])))
		  AND (cardinality($6::text[]) = 0
		       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY($6::text[])
		       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
		                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY($6::text[]) OR lower(dp.title) = ANY($6::text[]))))
		  AND (cardinality($7::text[]) = 0
		       OR COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY($7::text[])
		       OR ('unassigned' = ANY($7::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
		  AND (cardinality($8::text[]) = 0 OR lower(a.certification_status) = ANY($8::text[]))
		  AND (cardinality($9::text[]) = 0
		       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
		                  WHERE ta.asset_id = a.id AND (ta.column_name IS NULL OR lower(ta.column_name) = lower(nn.name))
		                    AND (lower(t.fqn) = ANY($9::text[]) OR lower(t.slug) = ANY($9::text[]))))
		ORDER BY nn.similarity DESC
		LIMIT $11`

	vRows, err := s.pool.Query(ctx, vecSQL, vecLit, scope.includeAll, domainIDs, domains, platforms, dataProducts, owners, certs, tags, minHybridVectorSimilarity, candidateK)
	if err != nil {
		s.logger.Debug("vector_search_columns_failed_fallback", "error", err)
		return nil, 0, "lexical_fallback", false, nil
	}
	defer vRows.Close()

	vecIDs := make([]string, 0)
	vecScores := make(map[string]float64)
	for vRows.Next() {
		var id uuid.UUID
		var sim float64
		if err := vRows.Scan(&id, &sim); err != nil {
			return nil, 0, "lexical_fallback", false, err
		}
		idStr := id.String()
		vecIDs = append(vecIDs, idStr)
		vecScores[idStr] = math.Round(sim*1000) / 1000
	}
	if err := vRows.Err(); err != nil {
		return nil, 0, "lexical_fallback", false, err
	}
	if len(vecIDs) == 0 && requestedMode != "semantic" {
		return nil, 0, "lexical_fallback", false, nil
	}

	vectorRanks := make(map[string]int, len(vecIDs))
	for i, id := range vecIDs {
		vectorRanks[id] = i + 1
	}

	var orderedIDs []string
	effectiveMode := "hybrid"
	if requestedMode == "semantic" {
		effectiveMode = "semantic"
		orderedIDs = vecIDs
	} else {
		lexRows, lerr := s.pool.Queries.SearchCatalogColumns(ctx, sqlcdb.SearchCatalogColumnsParams{
			IncludeAll:     scope.includeAll,
			DomainIds:      scope.domainIDs,
			Q:              textOrNull(qText),
			DomainSlugs:    domains,
			Platforms:      platforms,
			DataProducts:   dataProducts,
			Owners:         owners,
			Certifications: certs,
			Tags:           tags,
			Off:            0,
			Lim:            int32(candidateK),
		})
		if lerr != nil {
			return nil, 0, "lexical_fallback", false, lerr
		}
		lexRanks := make(map[string]int, len(lexRows))
		for i, r := range lexRows {
			lexRanks[uuid.UUID(r.ID.Bytes).String()] = i + 1
		}
		fused := FuseRRF(lexRanks, vectorRanks, defaultRRFK)
		orderedIDs = make([]string, 0, len(fused))
		for _, f := range fused {
			orderedIDs = append(orderedIDs, f.ID)
		}
	}

	total := len(orderedIDs)
	if off >= total {
		return []catalogColumnSearchItem{}, total, effectiveMode, true, nil
	}
	end := min(off+lim, total)
	pageIDs := orderedIDs[off:end]

	items, err := s.fetchCatalogColumnSearchItemsByIDs(ctx, pageIDs, vecScores)
	if err != nil {
		return nil, 0, effectiveMode, false, err
	}
	return items, total, effectiveMode, true, nil
}

func (s *Server) fetchCatalogColumnSearchItemsByIDs(ctx context.Context, orderedIDs []string, vecScores map[string]float64) ([]catalogColumnSearchItem, error) {
	if len(orderedIDs) == 0 {
		return []catalogColumnSearchItem{}, nil
	}
	uuids := make([]uuid.UUID, 0, len(orderedIDs))
	for _, raw := range orderedIDs {
		if id, err := uuid.Parse(raw); err == nil {
			uuids = append(uuids, id)
		}
	}
	const q = `
		SELECT c.id, c.name AS column_name, c.data_type, c.description AS column_description,
		       c.is_primary_key, c.is_foreign_key, c.is_masked,
		       a.id AS asset_id, a.asset_key, a.name AS asset_name, a.asset_type, a.platform,
		       a.service_name, a.database_name, a.schema_name,
		       d.slug AS domain_slug, d.name AS domain_name,
		       a.certification_status,
		       ou.display_name AS owner_name
		FROM catalog_columns c
		JOIN catalog_assets a ON a.id = c.asset_id
		LEFT JOIN domains d ON d.id = a.domain_id
		LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
		WHERE c.id = ANY($1::uuid[])`

	rows, err := s.pool.Query(ctx, q, uuids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byID := make(map[string]catalogColumnSearchItem, len(uuids))
	for rows.Next() {
		var row sqlcdb.SearchCatalogColumnsRow
		if err := rows.Scan(
			&row.ID, &row.ColumnName, &row.DataType, &row.ColumnDescription,
			&row.IsPrimaryKey, &row.IsForeignKey, &row.IsMasked,
			&row.AssetID, &row.AssetKey, &row.AssetName, &row.AssetType, &row.Platform,
			&row.ServiceName, &row.DatabaseName, &row.SchemaName,
			&row.DomainSlug, &row.DomainName,
			&row.CertificationStatus, &row.OwnerName,
		); err != nil {
			return nil, err
		}
		idStr := uuid.UUID(row.ID.Bytes).String()
		item := catalogColumnSearchItem{
			ID:                  idStr,
			ColumnName:          row.ColumnName,
			DataType:            nullableText(row.DataType),
			ColumnDescription:   row.ColumnDescription,
			IsPrimaryKey:        row.IsPrimaryKey,
			IsForeignKey:        row.IsForeignKey,
			IsMasked:            row.IsMasked,
			AssetID:             uuid.UUID(row.AssetID.Bytes).String(),
			AssetKey:            row.AssetKey,
			AssetName:           row.AssetName,
			AssetType:           row.AssetType,
			Platform:            row.Platform,
			ServiceName:         row.ServiceName,
			DatabaseName:        row.DatabaseName,
			SchemaName:          row.SchemaName,
			DomainSlug:          nullableText(row.DomainSlug),
			DomainName:          nullableText(row.DomainName),
			CertificationStatus: row.CertificationStatus,
			OwnerName:           nullableText(row.OwnerName),
		}
		if sim, ok := vecScores[idStr]; ok {
			v := sim
			item.SimilarityScore = &v
		}
		byID[idStr] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]catalogColumnSearchItem, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		if item, ok := byID[id]; ok {
			out = append(out, item)
		}
	}
	return out, nil
}

func scopeDomainUUIDs(scope catalogScope) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(scope.domainIDs))
	for _, d := range scope.domainIDs {
		if d.Valid {
			out = append(out, uuid.UUID(d.Bytes))
		}
	}
	return out
}

func parseSearchMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case "", "hybrid", "lexical", "semantic":
		return mode, nil
	default:
		return "", fmt.Errorf("invalid search_mode %q: must be hybrid, lexical, or semantic", raw)
	}
}
