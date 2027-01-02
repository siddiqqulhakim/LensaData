package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

const (
	EmbedEntityAll          = "all"
	EmbedEntityAssets       = "catalog_assets"
	EmbedEntityColumns      = "catalog_columns"
	EmbedEntityGlossary     = "business_glossary_terms"
	EmbedEntityTags         = "tags"
	defaultEmbedBatchSize   = 64
	defaultEmbedScanPage    = 256
	defaultEmbedHTTPTimeout = 45 * time.Second
)

// EmbedSyncArgs requests asynchronous local vector embedding generation for one
// or more entity types. When EntityIDs is non-empty, only those IDs are checked.
// When EntityIDs is empty and FullBackfill is false, only unembedded or stale
// rows (embedding IS NULL OR updated_at > embedded_at) are processed.
// When FullBackfill is true, all rows are scanned and unchanged hashes are skipped.
type EmbedSyncArgs struct {
	EntityType   string   `json:"entity_type"`
	EntityIDs    []string `json:"entity_ids,omitempty"`
	FullBackfill bool     `json:"full_backfill,omitempty"`
}

func (EmbedSyncArgs) Kind() string { return "embed_sync" }

func (EmbedSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 3,
	}
}

// EmbedSyncWorker calls the local ingestion-worker POST /internal/embed endpoint
// and persists 384-dim vectors + SHA-256 text hashes into ParadeDB/pgvector.
type EmbedSyncWorker struct {
	river.WorkerDefaults[EmbedSyncArgs]
	Pool       *pgxpool.Pool
	WorkerURL  string
	Token      string
	Enabled    bool
	BatchSize  int
	HTTPClient *http.Client
	Logger     *slog.Logger
}

func (w *EmbedSyncWorker) Timeout(*river.Job[EmbedSyncArgs]) time.Duration {
	return 30 * time.Minute
}

var errEmbeddingUnavailable = errors.New("embedding service unavailable")

type embedCandidate struct {
	ID           uuid.UUID
	Canonical    string
	TextHash     string
	ExistingHash string
	HasEmbedding bool
}

// FilterChangedCandidates returns only candidates whose canonical text hash
// differs from the stored hash or whose embedding is currently NULL.
func FilterChangedCandidates(candidates []embedCandidate) []embedCandidate {
	out := make([]embedCandidate, 0, len(candidates))
	for _, c := range candidates {
		if c.HasEmbedding && c.ExistingHash != "" && c.ExistingHash == c.TextHash {
			continue
		}
		if strings.TrimSpace(c.Canonical) == "" {
			continue
		}
		out = append(out, c)
	}
	return out
}

// HashCanonicalText computes a deterministic SHA-256 hex digest of normalized text.
func HashCanonicalText(text string) string {
	norm := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// FormatVectorLiteral formats a float32 slice as a pgvector text literal "[x,y,...]".
func FormatVectorLiteral(vec []float32) string {
	if len(vec) == 0 {
		return "[]"
	}
	var b strings.Builder
	b.Grow(len(vec) * 10)
	b.WriteByte('[')
	for i, v := range vec {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(v), 'g', 7, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// BuildAssetEmbedText builds the canonical embedding text for a catalog_asset.
func BuildAssetEmbedText(name, fqn, assetType, domainName, description string, topColumns, tags []string) string {
	parts := make([]string, 0, 8)
	if v := strings.TrimSpace(name); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(fqn); v != "" && !strings.EqualFold(v, name) {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(assetType); v != "" {
		parts = append(parts, "type: "+v)
	}
	if v := strings.TrimSpace(domainName); v != "" {
		parts = append(parts, "domain: "+v)
	}
	if v := strings.TrimSpace(description); v != "" {
		parts = append(parts, v)
	}
	if len(topColumns) > 0 {
		if len(topColumns) > 40 {
			topColumns = topColumns[:40]
		}
		parts = append(parts, "columns: "+strings.Join(topColumns, ", "))
	}
	if len(tags) > 0 {
		parts = append(parts, "tags: "+strings.Join(tags, ", "))
	}
	return strings.Join(parts, " | ")
}

// BuildColumnEmbedText builds the canonical embedding text for a catalog_column.
func BuildColumnEmbedText(colName, dataType, description, assetName string) string {
	parts := make([]string, 0, 4)
	if v := strings.TrimSpace(colName); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(dataType); v != "" {
		parts = append(parts, "type: "+v)
	}
	if v := strings.TrimSpace(description); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(assetName); v != "" {
		parts = append(parts, "table: "+v)
	}
	return strings.Join(parts, " | ")
}

// BuildGlossaryEmbedText builds the canonical embedding text for a business_glossary_term.
func BuildGlossaryEmbedText(name, definition string, synonyms []string, domainName string) string {
	parts := make([]string, 0, 4)
	if v := strings.TrimSpace(name); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(definition); v != "" {
		parts = append(parts, v)
	}
	if len(synonyms) > 0 {
		parts = append(parts, "synonyms: "+strings.Join(synonyms, ", "))
	}
	if v := strings.TrimSpace(domainName); v != "" {
		parts = append(parts, "domain: "+v)
	}
	return strings.Join(parts, " | ")
}

// BuildTagEmbedText builds the canonical embedding text for a tag.
func BuildTagEmbedText(groupName, name, description string) string {
	parts := make([]string, 0, 3)
	if v := strings.TrimSpace(groupName); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(name); v != "" {
		parts = append(parts, v)
	}
	if v := strings.TrimSpace(description); v != "" {
		parts = append(parts, v)
	}
	return strings.Join(parts, " | ")
}

func (w *EmbedSyncWorker) Work(ctx context.Context, job *river.Job[EmbedSyncArgs]) error {
	if !w.Enabled || w.Pool == nil || strings.TrimSpace(w.WorkerURL) == "" {
		return nil
	}
	entityType := strings.ToLower(strings.TrimSpace(job.Args.EntityType))
	if entityType == "" || entityType == EmbedEntityAll {
		// Prioritize high-value catalog tables first; catalog_columns last (can have tens of thousands of rows).
		order := []string{EmbedEntityAssets, EmbedEntityGlossary, EmbedEntityTags, EmbedEntityColumns}
		for _, et := range order {
			if err := w.syncEntityType(ctx, et, nil, job.Args.FullBackfill); err != nil {
				if errors.Is(err, errEmbeddingUnavailable) {
					if w.Logger != nil {
						w.Logger.Info("embed_sync_skipped_unavailable", "entity_type", et)
					}
					return nil
				}
				return err
			}
		}
		return nil
	}

	ids := make([]uuid.UUID, 0, len(job.Args.EntityIDs))
	for _, raw := range job.Args.EntityIDs {
		if parsed, err := uuid.Parse(strings.TrimSpace(raw)); err == nil {
			ids = append(ids, parsed)
		}
	}
	err := w.syncEntityType(ctx, entityType, ids, job.Args.FullBackfill)
	if errors.Is(err, errEmbeddingUnavailable) {
		if w.Logger != nil {
			w.Logger.Info("embed_sync_skipped_unavailable", "entity_type", entityType)
		}
		return nil
	}
	return err
}

func (w *EmbedSyncWorker) syncEntityType(ctx context.Context, entityType string, ids []uuid.UUID, fullBackfill bool) error {
	switch entityType {
	case EmbedEntityAssets:
		return w.syncPaged(ctx, entityType, ids, fullBackfill, w.fetchAssetCandidates)
	case EmbedEntityColumns:
		return w.syncPaged(ctx, entityType, ids, fullBackfill, w.fetchColumnCandidates)
	case EmbedEntityGlossary:
		return w.syncPaged(ctx, entityType, ids, fullBackfill, w.fetchGlossaryCandidates)
	case EmbedEntityTags:
		return w.syncPaged(ctx, entityType, ids, fullBackfill, w.fetchTagCandidates)
	default:
		return nil
	}
}

type candidateFetcher func(ctx context.Context, ids []uuid.UUID, fullBackfill bool, afterID uuid.UUID, limit int) ([]embedCandidate, error)

func (w *EmbedSyncWorker) syncPaged(ctx context.Context, tableName string, ids []uuid.UUID, fullBackfill bool, fetch candidateFetcher) error {
	batchSize := w.BatchSize
	if batchSize <= 0 || batchSize > 128 {
		batchSize = defaultEmbedBatchSize
	}

	var afterID uuid.UUID
	totalEmbedded := 0
	totalSkipped := 0

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := fetch(ctx, ids, fullBackfill, afterID, defaultEmbedScanPage)
		if err != nil {
			return fmt.Errorf("fetch %s candidates: %w", tableName, err)
		}
		if len(rows) == 0 {
			break
		}
		afterID = rows[len(rows)-1].ID

		changed := FilterChangedCandidates(rows)
		totalSkipped += len(rows) - len(changed)

		for start := 0; start < len(changed); start += batchSize {
			end := min(start+batchSize, len(changed))
			chunk := changed[start:end]
			texts := make([]string, len(chunk))
			for i, c := range chunk {
				texts[i] = c.Canonical
			}
			vectors, err := w.callEmbedAPI(ctx, texts, "passage")
			if err != nil {
				return err
			}
			if len(vectors) != len(chunk) {
				return fmt.Errorf("embed response length mismatch: got %d, want %d", len(vectors), len(chunk))
			}
			for i, c := range chunk {
				vecLit := FormatVectorLiteral(vectors[i])
				if err := w.persistEmbedding(ctx, tableName, c.ID, vecLit, c.TextHash); err != nil {
					return fmt.Errorf("persist %s embedding %s: %w", tableName, c.ID, err)
				}
			}
			totalEmbedded += len(chunk)
		}

		// When syncing explicit IDs, a single fetch covers them all.
		if len(ids) > 0 || len(rows) < defaultEmbedScanPage {
			break
		}
	}

	if w.Logger != nil && (totalEmbedded > 0 || fullBackfill) {
		w.Logger.Info("embed_sync_completed",
			"entity_type", tableName,
			"embedded", totalEmbedded,
			"skipped", totalSkipped,
			"full_backfill", fullBackfill,
		)
	}
	return nil
}

func (w *EmbedSyncWorker) persistEmbedding(ctx context.Context, tableName string, id uuid.UUID, vecLit, textHash string) error {
	var query string
	switch tableName {
	case EmbedEntityAssets:
		query = `UPDATE catalog_assets SET embedding = $1::vector, embedding_text_hash = $2, embedded_at = now() WHERE id = $3`
	case EmbedEntityColumns:
		query = `UPDATE catalog_columns SET embedding = $1::vector, embedding_text_hash = $2, embedded_at = now() WHERE id = $3`
	case EmbedEntityGlossary:
		query = `UPDATE business_glossary_terms SET embedding = $1::vector, embedding_text_hash = $2, embedded_at = now() WHERE id = $3`
	case EmbedEntityTags:
		query = `UPDATE tags SET embedding = $1::vector, embedding_text_hash = $2, embedded_at = now() WHERE id = $3`
	default:
		return fmt.Errorf("unsupported embed table: %s", tableName)
	}
	_, err := w.Pool.Exec(ctx, query, vecLit, textHash, id)
	return err
}

func (w *EmbedSyncWorker) callEmbedAPI(ctx context.Context, texts []string, mode string) ([][]float32, error) {
	body, err := json.Marshal(map[string]any{
		"texts": texts,
		"mode":  mode,
	})
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(w.WorkerURL, "/") + "/internal/embed"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if w.Token != "" {
		req.Header.Set("Authorization", "Bearer "+w.Token)
	}
	client := w.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultEmbedHTTPTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed http request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusServiceUnavailable {
		return nil, errEmbeddingUnavailable
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("embed worker returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Model   string      `json:"model"`
		Dim     int         `json:"dim"`
		Vectors [][]float32 `json:"vectors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode embed response: %w", err)
	}
	return parsed.Vectors, nil
}

func (w *EmbedSyncWorker) fetchAssetCandidates(ctx context.Context, ids []uuid.UUID, fullBackfill bool, afterID uuid.UUID, limit int) ([]embedCandidate, error) {
	const baseSelect = `
		SELECT a.id, a.name, a.asset_key, a.asset_type, COALESCE(d.name, '') AS domain_name,
		       a.description,
		       COALESCE((
		           SELECT array_agg(c.name ORDER BY c.ordinal_position ASC NULLS LAST, c.name ASC)
		           FROM (SELECT name, ordinal_position FROM catalog_columns WHERE asset_id = a.id ORDER BY ordinal_position ASC NULLS LAST, name ASC LIMIT 40) c
		       ), '{}'::text[]) AS top_cols,
		       COALESCE((
		           SELECT array_agg(DISTINCT tval) FROM (
		               SELECT unnest(a.tags) AS tval
		               UNION
		               SELECT tg.name AS tval FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id WHERE ta.asset_id = a.id
		           ) s WHERE tval <> ''
		       ), '{}'::text[]) AS all_tags,
		       COALESCE(a.embedding_text_hash, '') AS existing_hash,
		       (a.embedding IS NOT NULL) AS has_embedding
		FROM catalog_assets a
		LEFT JOIN domains d ON d.id = a.domain_id`

	var (
		query string
		args  []any
	)
	switch {
	case len(ids) > 0:
		query = baseSelect + ` WHERE a.id = ANY($1::uuid[]) ORDER BY a.id ASC`
		args = []any{ids}
	case fullBackfill:
		query = baseSelect + ` WHERE a.id > $1::uuid ORDER BY a.id ASC LIMIT $2`
		args = []any{afterID, limit}
	default:
		query = baseSelect + ` WHERE a.id > $1::uuid AND (a.embedding IS NULL OR a.updated_at > COALESCE(a.embedded_at, '1970-01-01'::timestamptz)) ORDER BY a.id ASC LIMIT $2`
		args = []any{afterID, limit}
	}

	rows, err := w.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []embedCandidate
	for rows.Next() {
		var (
			id                                           uuid.UUID
			name, fqn, assetType, domainName, desc, hash string
			topCols, tags                                []string
			hasEmb                                       bool
		)
		if err := rows.Scan(&id, &name, &fqn, &assetType, &domainName, &desc, &topCols, &tags, &hash, &hasEmb); err != nil {
			return nil, err
		}
		canonical := BuildAssetEmbedText(name, fqn, assetType, domainName, desc, topCols, tags)
		out = append(out, embedCandidate{
			ID:           id,
			Canonical:    canonical,
			TextHash:     HashCanonicalText(canonical),
			ExistingHash: hash,
			HasEmbedding: hasEmb,
		})
	}
	return out, rows.Err()
}

func (w *EmbedSyncWorker) fetchColumnCandidates(ctx context.Context, ids []uuid.UUID, fullBackfill bool, afterID uuid.UUID, limit int) ([]embedCandidate, error) {
	const baseSelect = `
		SELECT c.id, c.name, COALESCE(c.data_type, ''), c.description, a.name AS asset_name,
		       COALESCE(c.embedding_text_hash, '') AS existing_hash,
		       (c.embedding IS NOT NULL) AS has_embedding
		FROM catalog_columns c
		JOIN catalog_assets a ON a.id = c.asset_id`

	var (
		query string
		args  []any
	)
	switch {
	case len(ids) > 0:
		// Accept either column IDs or parent asset IDs.
		query = baseSelect + ` WHERE c.id = ANY($1::uuid[]) OR c.asset_id = ANY($1::uuid[]) ORDER BY c.id ASC`
		args = []any{ids}
	case fullBackfill:
		query = baseSelect + ` WHERE c.id > $1::uuid ORDER BY c.id ASC LIMIT $2`
		args = []any{afterID, limit}
	default:
		query = baseSelect + ` WHERE c.id > $1::uuid AND (c.embedding IS NULL OR c.updated_at > COALESCE(c.embedded_at, '1970-01-01'::timestamptz)) ORDER BY c.id ASC LIMIT $2`
		args = []any{afterID, limit}
	}

	rows, err := w.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []embedCandidate
	for rows.Next() {
		var (
			id                                    uuid.UUID
			colName, dataType, desc, assetName, h string
			hasEmb                                bool
		)
		if err := rows.Scan(&id, &colName, &dataType, &desc, &assetName, &h, &hasEmb); err != nil {
			return nil, err
		}
		canonical := BuildColumnEmbedText(colName, dataType, desc, assetName)
		out = append(out, embedCandidate{
			ID:           id,
			Canonical:    canonical,
			TextHash:     HashCanonicalText(canonical),
			ExistingHash: h,
			HasEmbedding: hasEmb,
		})
	}
	return out, rows.Err()
}

func (w *EmbedSyncWorker) fetchGlossaryCandidates(ctx context.Context, ids []uuid.UUID, fullBackfill bool, afterID uuid.UUID, limit int) ([]embedCandidate, error) {
	const baseSelect = `
		SELECT t.id, t.name, t.definition, COALESCE(t.synonyms, '{}'::text[]), COALESCE(d.name, '') AS domain_name,
		       COALESCE(t.embedding_text_hash, '') AS existing_hash,
		       (t.embedding IS NOT NULL) AS has_embedding
		FROM business_glossary_terms t
		LEFT JOIN domains d ON d.id = t.domain_id`

	var (
		query string
		args  []any
	)
	switch {
	case len(ids) > 0:
		query = baseSelect + ` WHERE t.id = ANY($1::uuid[]) ORDER BY t.id ASC`
		args = []any{ids}
	case fullBackfill:
		query = baseSelect + ` WHERE t.id > $1::uuid ORDER BY t.id ASC LIMIT $2`
		args = []any{afterID, limit}
	default:
		query = baseSelect + ` WHERE t.id > $1::uuid AND (t.embedding IS NULL OR t.updated_at > COALESCE(t.embedded_at, '1970-01-01'::timestamptz)) ORDER BY t.id ASC LIMIT $2`
		args = []any{afterID, limit}
	}

	rows, err := w.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []embedCandidate
	for rows.Next() {
		var (
			id                             uuid.UUID
			name, def, domainName, hashStr string
			synonyms                       []string
			hasEmb                         bool
		)
		if err := rows.Scan(&id, &name, &def, &synonyms, &domainName, &hashStr, &hasEmb); err != nil {
			return nil, err
		}
		canonical := BuildGlossaryEmbedText(name, def, synonyms, domainName)
		out = append(out, embedCandidate{
			ID:           id,
			Canonical:    canonical,
			TextHash:     HashCanonicalText(canonical),
			ExistingHash: hashStr,
			HasEmbedding: hasEmb,
		})
	}
	return out, rows.Err()
}

func (w *EmbedSyncWorker) fetchTagCandidates(ctx context.Context, ids []uuid.UUID, fullBackfill bool, afterID uuid.UUID, limit int) ([]embedCandidate, error) {
	const baseSelect = `
		SELECT t.id, COALESCE(g.name, '') AS group_name, t.name, t.description,
		       COALESCE(t.embedding_text_hash, '') AS existing_hash,
		       (t.embedding IS NOT NULL) AS has_embedding
		FROM tags t
		LEFT JOIN tag_groups g ON g.id = t.group_id`

	var (
		query string
		args  []any
	)
	switch {
	case len(ids) > 0:
		query = baseSelect + ` WHERE t.id = ANY($1::uuid[]) ORDER BY t.id ASC`
		args = []any{ids}
	case fullBackfill:
		query = baseSelect + ` WHERE t.id > $1::uuid ORDER BY t.id ASC LIMIT $2`
		args = []any{afterID, limit}
	default:
		query = baseSelect + ` WHERE t.id > $1::uuid AND (t.embedding IS NULL OR t.updated_at > COALESCE(t.embedded_at, '1970-01-01'::timestamptz)) ORDER BY t.id ASC LIMIT $2`
		args = []any{afterID, limit}
	}

	rows, err := w.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []embedCandidate
	for rows.Next() {
		var (
			id                              uuid.UUID
			groupName, name, desc, hashStr  string
			hasEmb                          bool
		)
		if err := rows.Scan(&id, &groupName, &name, &desc, &hashStr, &hasEmb); err != nil {
			return nil, err
		}
		canonical := BuildTagEmbedText(groupName, name, desc)
		out = append(out, embedCandidate{
			ID:           id,
			Canonical:    canonical,
			TextHash:     HashCanonicalText(canonical),
			ExistingHash: hashStr,
			HasEmbedding: hasEmb,
		})
	}
	return out, rows.Err()
}
