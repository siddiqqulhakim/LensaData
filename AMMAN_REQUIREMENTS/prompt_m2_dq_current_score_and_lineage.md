# Prompt Eksekusi — LensaData Milestone 2: `DQ_CURRENT_SCORE` (dari dbt Ingestion) & Snowflake Lineage Hardening

> **Dokumen acuan:** `AMMAN_REQUIREMENTS/requirements.md` (§5 — Milestone 2).
> **Prasyarat:** Milestone 0 (`00021`) & Milestone 1 (`00022`) sudah selesai dan lulus test.
> **Menutup kebutuhan:** **#8 (penuh: tabel `DQ_CURRENT_SCORE`)**, **#7 (penuh: multi-source lineage provenance)**, serta **#2 & #5 (parsial: skor DQ terkini siap pakai)**.
>
> **Keputusan terkunci & fakta codebase (PENTING):**
> - **dbt ingestion adalah *source of truth* utama** untuk **Data Quality (`quality_assertions` → `dq_current_score`)**, **lineage dbt (`edge_source='dbt'`)**, dan **properti model** (`description`, `meta.dbt`, `data_domain`, `data_owner`, `data_product`).
> - Tabel **`dq_current_score` di Postgres** dimaterialisasi otomatis setiap kali dbt ingestion berjalan (beserta backfill untuk seluruh data `quality_assertions` dbt existing!).
> - Pembacaan skor DQ tambahan dari Snowflake (`include_dq_scores`) bersifat **opsional dan default `false`**.
> - **JANGAN bangun ulang `ACCESS_HISTORY` atau `GET_LINEAGE`!** Kedua ekstraktor tersebut **sudah selesai** di Fase 4E & 4F (`00019`, `00020`, `snowflake_extractor.py`, `api/ingestion-schema.json`, `service-editor-drawer.tsx`). Fokus lineage di M2 adalah menambah `edge_sources[]` provenance array, filter sumber & latency tooltip di UI, serta verifikasi `SECURE VIEW` + `SEMANTIC VIEW`.
> - Auth & RBAC masih memakai **dev-mode login + RBAC existing**.

---

## 1. Aturan Wajib & Konvensi Repo

1. **Zero Data Loss Merge Contract:** ingestion Snowflake **tidak boleh** menghapus atau menimpa `dq_current_score` dengan `source_system='dbt'`, `quality_assertions` milik dbt, `edge_source='dbt'`, maupun `meta.dbt`.
2. **Kontrak schema sinkron 2 tempat:** `api/ingestion-schema.json` dan `backend/internal/httpapi/schema/ingestion-schema.json`.
3. **OpenAPI tunggal:** perbarui `api/openapi.yaml` lalu jalankan `cd frontend && npm run generate:api`.
4. **sqlc:** jalankan `sqlc generate` dari `backend/db` setelah mengubah SQL query; gunakan cast eksplisit dan nama argumen `lim`/`off`.
5. **No native `<select>`** di frontend — gunakan `SelectMenu`.
6. **Nuke Assets:** tambahkan `dq_current_score` ke `NukeAssetsTx` (`backend/internal/httpapi/nuke.go`) dan `TestNukeAssetsTx_Rollback`.
7. **Docker host Windows:** gunakan `docker compose -f deploy/docker-compose.yaml --env-file .env ...` dan restart `frontend` setelah recreate `api`.

---

## 2. Database — Migrasi `00023_dq_current_score.sql`

Buat `backend/db/migrations/00023_dq_current_score.sql` (idempotent + `-- +goose Down`):

```sql
CREATE TABLE IF NOT EXISTS dq_current_score (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    asset_fqn TEXT NOT NULL,
    data_product_code TEXT NULL,
    dimension TEXT NOT NULL,
    score_pct NUMERIC(5,2) NULL,
    status TEXT NOT NULL CHECK (status IN ('pass', 'warn', 'fail', 'error', 'not_run')),
    tests_total INT NOT NULL DEFAULT 0,
    tests_passed INT NOT NULL DEFAULT 0,
    tests_failed INT NOT NULL DEFAULT 0,
    tests_warned INT NOT NULL DEFAULT 0,
    tests_error INT NOT NULL DEFAULT 0,
    tests_skipped INT NOT NULL DEFAULT 0,
    tests_not_run INT NOT NULL DEFAULT 0,
    run_id TEXT NULL,
    source_system TEXT NOT NULL DEFAULT 'dbt'
        CHECK (source_system IN ('dbt', 'manual', 'snowflake_dq_table')),
    computed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    synced_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_dq_current_score_key
    ON dq_current_score (asset_id, lower(dimension), source_system);
CREATE INDEX IF NOT EXISTS idx_dq_current_score_fqn
    ON dq_current_score (lower(asset_fqn));
CREATE INDEX IF NOT EXISTS idx_dq_current_score_product
    ON dq_current_score (lower(data_product_code)) WHERE data_product_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_dq_current_score_status
    ON dq_current_score (status);
CREATE INDEX IF NOT EXISTS idx_dq_current_score_dimension
    ON dq_current_score (lower(dimension));
```

### 2.1 Aturan Kalkulasi Skor (dipakai Backfill Migrasi & Go Service)
- Kelompokkan `quality_assertions` per `asset_id`:
  1. Per dimensi `lower(COALESCE(NULLIF(dimension, ''), 'general'))`
  2. Satu baris agregat **`dimension = 'overall'`** untuk seluruh assertion aset tersebut.
- Pisahkan `source_system`:
  - Assertion dengan `COALESCE(source, 'dbt') = 'dbt'` → `source_system = 'dbt'`.
  - Assertion manual (bila ada) → `source_system = 'manual'`.
- Hitung (perhatikan `quality_assertions.status` mengizinkan `'pass'|'fail'|'warn'|'error'|'skipped'|'not_run'|'unknown'`):
  - `tests_executed = tests_passed + tests_failed + tests_warned + tests_error`
  - Status `'unknown'` diperlakukan setara `'not_run'` (ikut dihitung ke `tests_not_run` / tidak masuk `tests_executed` sehingga tidak menurunkan pembagi `score_pct`).
  - `score_pct`: jika `tests_executed > 0`, `ROUND((tests_passed::numeric / tests_executed) * 100, 2)`; jika `tests_executed = 0`, `NULL`.
  - `status` (prioritas terburuk):
    1. `tests_error > 0` → `'error'`
    2. `tests_failed > 0` → `'fail'`
    3. `tests_warned > 0` → `'warn'`
    4. `tests_executed = 0` → `'not_run'`
    5. lainnya → `'pass'`
- `data_product_code`: ambil dari `NULLIF(a.meta->>'data_product', '')`.
- **Sertakan statement backfill SQL di migrasi `00023`** agar seluruh data `quality_assertions` dbt existing langsung terhitung ke `dq_current_score` saat migrasi berjalan.

### 2.2 Skrip Referensi Snowflake (Opsional, Tidak Wajib Eksekusi)
Buat file dokumentasi `prompts/snowflake_dq_current_score.sql` berisi contoh view `DBT_TEST__AUDIT.DQ_CURRENT_SCORE` di atas `DBT_TEST__AUDIT.DQ_MODEL_SCORES` (bila suatu saat konsumen SQL Snowflake juga membutuhkan view tersebut). **Jangan** jalankan ke akun Snowflake produksi secara otomatis.

---

## 3. Backend Go — Materialisasi Otomatis `dq_current_score`

### 3.1 Query `sqlc` (`backend/db/queries/dq_scores.sql`)
- `UpsertDqCurrentScore`
- `RecomputeDqCurrentScoreForAssets` (atau query `ListQualityAssertionAggregatesForAssets` + upsert & delete stale dimensions per aset dalam transaksi Go agar mudah di-unit-test).
- `DeleteStaleDqCurrentScoreDimensions` (`DELETE FROM dq_current_score WHERE asset_id = @asset_id AND source_system = @source_system AND NOT (lower(dimension) = ANY(@active_dims::text[]))`)
- `ListDqCurrentScores` + `CountDqCurrentScores` (RBAC domain-scoped; filter `domain`, `service`, `asset_id`, `fqn`, `data_product_code`, `dimension`, `status`, `source_system`, `q`, `lim`, `off`).
- `ListDqCurrentScoresForAsset` (`asset_id`, urut `'overall'` di paling atas lalu dimensi alfabetis).
- `GetDqScoreAverageSummary` (rata-rata `score_pct` dari baris `dimension='overall'`, jumlah aset `pass`/`warn`/`fail`/`error`/`not_run`, RBAC domain-scoped).

Jalankan `sqlc generate` dari `backend/db`.

### 3.2 Hook Materialisasi Otomatis
Buat helper `catalog.RecomputeDqCurrentScores(ctx, tx, assetIDs, runID, sourceSystem)`:
1. Panggil di **`backend/internal/catalog/ingest.go`** (`IngestDbtBatch`):
   > **KRITIS (Chunking dbt Fase 3.7):** `quality_assertions` **tidak** memiliki kolom `run_id`, dan batch `is_final=true` sering berupa metadata-only batch (`assets: []`) yang hanya membawa sisa potongan `quality_assertions`.
   > Oleh karena itu, kumpulkan `touchedAssetIDs` (seluruh `asset_id` unik yang `UpsertQualityAssertion`-nya dieksekusi di batch berjalan **plus** aset yang di-upsert di batch berjalan bila punya assertion) dan panggil `RecomputeDqCurrentScores(ctx, tx, touchedAssetIDs, runID, "dbt")` **pada setiap batch** yang mengubah `quality_assertions`! Karena fungsi ini mengagregasi langsung dari tabel `quality_assertions` secara idempotent dalam transaksi yang sama, pada saat batch `is_final=true` selesai 100% aset terdampak dari batch 0..N-1 dijamin sudah memiliki skor `overall` & per dimensi yang lengkap dan akurat.
2. Panggil juga di **`POST /api/v1/quality/assertions`** (`backend/internal/httpapi/fase3.go`, `handleQualityAssertionCreate`) dengan `sourceSystem = "manual"`.
3. Simpan `dq_scores_upserted` pada log/summary `ingestion_runs`.

### 3.3 Opsional Snowflake DQ Reader (Default Off)
- Pada `api/ingestion-schema.json` (+ embed copy) & `snowflake_extractor.py`, tambahkan toggle opsional `include_dq_scores` (default **`False`**) dan `dq_score_table` (default `""`).
- Hanya aktif bila user menyalakannya secara eksplisit. Bila aktif, baca tabel tersebut dengan graceful warning dan simpan dengan `source_system = 'snowflake_dq_table'` tanpa menimpa baris `source_system = 'dbt'`.

---

## 4. Snowflake Lineage Provenance & Hardening (`#7` — Penuh)

### 4.1 Pertahankan & Verifikasi Implementasi Fase 4E–4F (JANGAN Bangun Ulang)
- `SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY` (`include_access_history`, `fetch_access_history_rows`, `parse_access_history_rows`, stateful cursor, `services.access_history_watermark`, `edge_source="snowflake_access_history"`, `transform="Native"`) dan `SNOWFLAKE.CORE.GET_LINEAGE` (`include_get_lineage`, `edge_source="snowflake_get_lineage"`) **sudah terimplementasi penuh** di `snowflake_extractor.py`, `api/ingestion-schema.json`, `backend/internal/catalog/snowflake.go`, dan `service-editor-drawer.tsx`.
- **Jangan** menimpa atau menyederhanakan fase `access_history` / `get_lineage` tersebut; pastikan seluruh test worker (`test_snowflake_extractor.py`) dan backend (`TestFase4F_HistoryWatermarks`) tetap lulus 100%.

### 4.2 Verifikasi Fallback `SECURE VIEW` & Edge `SEMANTIC VIEW`
- Pastikan `extract_object_dependencies` menyimpan edge masuk/keluar `VW_SEC_EXECUTIVE_SUMMARY` (`is_secure=true`).
- Pastikan edge `source_table → semantic_view` (`edge_source='snowflake_semantic_view'`) dari M0 ikut dikembalikan pada query graph & `/impact`.

### 4.3 Dedupe & Multi-Source Provenance di Graph API (`backend/internal/httpapi/catalog.go`)
- Pada `buildLineageGraph` (`backend/internal/httpapi/catalog.go:832-879`):
  - Pertahankan `priority` map yang mencakup seluruh 7 sumber:
    `"dbt": 5, "snowflake_ddl": 4, "snowflake_semantic_view": 4, "snowflake_dependency": 3, "query_history": 2, "snowflake_access_history": 2, "snowflake_get_lineage": 1`.
  - Pertahankan dedupe 1 garis per `(from, to)` + `edge_source` pemenang prioritas tertinggi untuk backward compat, **DAN** tambahkan field **`edge_sources: []string`** pada `graphEdgeDTO` dan `graphColumnEdgeDTO` berisi seluruh sumber unik (terurut dari prioritas tertinggi) yang mendukung pasangan tersebut (contoh: `["dbt", "snowflake_ddl", "snowflake_dependency", "snowflake_access_history"]`).
  - Tambahkan field `lineage_meta: { sources_available: []string, account_usage_latency_note: string }` pada `lineageGraphDTO` (menjelaskan tipikal latency 45 menit – 3 jam untuk sumber `ACCOUNT_USAGE`: `snowflake_dependency`, `query_history`, `snowflake_access_history`).

---

## 5. HTTP API & OpenAPI

1. `GET /api/v1/quality/scores` (scoped `metadata:read`):
   - Filter: `domain`, `service`, `asset_id`, `fqn`, `data_product_code`, `dimension`, `status`, `source_system`, `q`, `page`, `page_size` (default 25, max 200).
   - Return `{items, total, page, page_size}`.
2. `GET /api/v1/catalog/assets/{id}/dq-score` (scoped `metadata:read` + domain):
   - Return `{asset_id, fqn, overall: {...} | null, by_dimension: [...], source_system_priority: "dbt"}`.
3. `GET /api/v1/quality/summary`:
   - Tambahkan field `dq_score_avg_pct` dan `scored_assets_total` dari `dq_current_score` (`dimension='overall'`).
4. Perbarui `api/openapi.yaml` + jalankan `cd frontend && npm run generate:api`.
5. Perbarui `nuke.go` untuk menghapus `dq_current_score` sebelum `catalog_assets`.

---

## 6. Frontend React (`frontend/src/`)

1. **`frontend/src/api/client.ts`:** tambah `qualityScores(params)` dan `assetDqScore(id)`.
2. **`frontend/src/pages/quality.tsx`:**
   - Tambahkan tab switcher **`Current Scores (DQ_CURRENT_SCORE)`** dan **`Assertions`** (default tetap ramah dan mudah diakses).
   - Tab `Current Scores`: KPI rata-rata skor (`dq_score_avg_pct`) + distribusi status aset (`pass/warn/fail/error/not_run`), filter domain/service/data product/dimension/status/source (`SelectMenu`), tabel `Asset | Data Product | Dimension | Score % | Status | Executed/Passed/Failed | Source | Computed At` dengan pagination server-side.
3. **`frontend/src/pages/asset-detail.tsx`:**
   - Pada header & tab `Data Quality`, tampilkan kartu ringkas skor `DQ_CURRENT_SCORE` (`overall` + chips skor per dimensi, badge sumber `dbt` / `Manual`).
4. **`frontend/src/components/lineage-flow.tsx`:**
   - Pada panel detail edge/node, tampilkan **provenance badges** dari `edge_sources[]` untuk seluruh 7 sumber (`dbt`, `DDL`, `Semantic View`, `OBJECT_DEPENDENCIES`, `QUERY_HISTORY`, `ACCESS_HISTORY`, `GET_LINEAGE`) menggunakan warna di `frontend/src/lib/badges.ts`.
   - Tambahkan filter chip sumber lineage (`All` / `dbt` / `Snowflake`) di toolbar graf.
   - Tampilkan tooltip/banner ringkas info latency `ACCOUNT_USAGE` (45 menit – 3 jam) dari `graph.lineage_meta` bila graf memuat sumber `snowflake_dependency` / `query_history` / `snowflake_access_history`.
5. **`frontend/src/pages/home.tsx`:** tampilkan kartu/bar rata-rata `DQ Score` dari `dq_current_score` di blok Governance Scorecard.
6. **`frontend/src/components/ingestion/service-editor-drawer.tsx`:** `include_access_history` dan `query_history_lookback_hours` **sudah ada dari Fase 4F** (jangan duplikasi!). Tambahkan **hanya** toggle opsional `include_dq_scores` (default `false`) + input `dq_score_table`.

---

## 7. Pengujian & Verifikasi (Wajib Lulus)

1. **Worker (`pytest` di Docker):**
   - Pastikan seluruh 80+ test eksisting (termasuk `ACCESS_HISTORY`, `GET_LINEAGE`, dan watermarks Fase 4E–4F) tetap lulus tanpa regresi.
   - Opsional `extract_dq_current_scores` (saat `include_dq_scores=True`) + validasi schema.
2. **Backend (`go vet ./... && go test -count=1 ./...` di Docker):**
   - Tambah `backend/internal/integration/m2_dq_score_and_lineage_test.go`:
     - Backfill & recompute `dq_current_score` dari dbt assertions (termasuk chunked multi-batch dengan batch final `assets: []` dan status `'unknown'`).
     - Akurasi `overall` + per dimensi, `not_run`/`skipped`/`unknown` tidak menurunkan pembagi `score_pct`, penghapusan dimensi lama saat assertion hilang.
     - Re-ingest Snowflake tidak menimpa `dq_current_score` (`source_system='dbt'`), `edge_source='dbt'`, dan `meta.dbt`.
     - Endpoint `/quality/scores` dan `/catalog/assets/{id}/dq-score` domain-scoped.
     - Graph dedupe menghasilkan 1 edge per `(from, to)` dengan `edge_source` pemenang prioritas tertinggi **dan** `edge_sources[]` gabungan (`["dbt", "snowflake_ddl", "snowflake_dependency", "snowflake_access_history", "snowflake_get_lineage"]`) serta `lineage_meta`.
   - Verifikasi `TestNukeAssetsTx_Rollback` mencakup `dq_current_score`.
3. **Frontend (`npm run lint && npx tsc --noEmit && npm run build` di Docker):**
   - 0 error lint, 0 `<select` native baru, build sukses.

---

## 8. Checklist DoD

- [ ] Migrasi `00023_dq_current_score.sql` berjalan bersih + mem-backfill data dbt existing.
- [ ] `sqlc generate`, dual `ingestion-schema.json`, `openapi.yaml` + `schema.d.ts`, `nuke.go` sinkron.
- [ ] Re-ingest dbt (termasuk multi-batch chunking) selalu memperbarui `dq_current_score` secara idempotent & transaksional.
- [ ] Implementasi stateful `ACCESS_HISTORY` & `GET_LINEAGE` Fase 4E–4F tetap utuh dan lulus test.
- [ ] Provenance badge `edge_sources[]` untuk semua 7 sumber lineage (`dbt` vs Snowflake) tampil jelas di `LineageFlowExplorer`.
- [ ] Semua test worker, backend, dan frontend lulus di Docker.
- [ ] Perbarui status M2 di `AMMAN_REQUIREMENTS/requirements.md` dan catat di `MEMORY.md`.
