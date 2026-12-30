# Prompt Eksekusi — LensaData Milestone 1: Sample Data, Sample Queries & Safe Preview Controls

> **Dokumen acuan:** `AMMAN_REQUIREMENTS/requirements.md` (§4 — Milestone 1).
> **Prasyarat:** Milestone 0 (`00021_semantic_views_and_security.sql`, `catalog_columns.is_masked`, `asset_policies`) sudah selesai dan lulus test.
> **Menutup kebutuhan:** **#2 (parsial: sample data & sample query)** dan **#5 (parsial: sample data & sample query)**.
>
> **Keputusan terkunci (tidak perlu ditanyakan ulang):**
> - Sampling data bersifat **opt-in** di UI service (`include_sample_data: false` default).
> - Default **`sample_rows: 10`** (rentang valid `1–50`), **`sample_include_views: false`** (default hanya `BASE TABLE` & `DYNAMIC TABLE` agar tidak memicu full-scan view mahal), dan **`sample_max_assets: 100`** (cap jumlah aset yang di-sample per run).
> - **`sample_skip_pii_columns: true`** (default aman): kolom yang memiliki `is_masked=true`, tag `pii.sensitive`, atau tag `sensitivity.restricted` (baik `manual` maupun `propagated`) **tidak diambil nilainya** — diganti placeholder `"[REDACTED]"`.
> - **Optimasi produksi AMMAN untuk Sample Queries:** akun produksi AMMAN punya >3,9 juta baris/30 hari di `QUERY_HISTORY`. Agregasi (`COUNT(*)`, `AVG(TOTAL_ELAPSED_TIME)`), dedupe (`QUALIFY ROW_NUMBER() OVER (PARTITION BY COALESCE(QUERY_PARAMETERIZED_HASH, MD5(QUERY_TEXT)) ...)`), dan `LIMIT` **WAJIB** dilakukan di SQL Snowflake (pola Fase 4F), jangan tarik mentah ke Python!
> - Jangan pernah mencetak isi baris data ke `ingestion_run_logs` atau log container.
> - Auth & RBAC masih memakai **dev-mode login + RBAC existing** (`metadata:read` / `metadata:write`).

---

## 1. Aturan Wajib & Konvensi Repo

1. **FQN 4 segmen full lowercase** dan **nama kolom lowercase penuh**.
2. **Kontrak schema sinkron 2 tempat:** ubah `api/ingestion-schema.json` lalu salin identik ke `backend/internal/httpapi/schema/ingestion-schema.json` (`//go:embed`).
3. **OpenAPI tunggal:** ubah `api/openapi.yaml` lalu jalankan `cd frontend && npm run generate:api` (`frontend/src/api/schema.d.ts`).
4. **sqlc:** ubah `backend/db/queries/*.sql` lalu jalankan `sqlc generate` dari `backend/db`. Gunakan explicit cast (`@param::jsonb`, `@param::text[]`, `@param::int`) dan hindari nama argumen `limit`/`offset` (pakai `lim`/`off`).
5. **No native `<select>`** di frontend — pakai `SelectMenu` dari `frontend/src/components/ui/pickers.tsx`.
6. **Zero Data Loss:** sample data & query otomatis tidak boleh menghapus `asset_sample_queries` dengan `source='manual'`, maupun data milik dbt (`meta.dbt`, `quality_assertions`, `edge_source='dbt'`).
7. **Nuke Assets:** tambahkan `asset_sample_data` dan `asset_sample_queries` ke `NukeAssetsTx` (`backend/internal/httpapi/nuke.go`) dan `TestNukeAssetsTx_Rollback`.
8. **Docker host Windows:** gunakan `docker compose -f deploy/docker-compose.yaml --env-file .env ...`. Jika `api` di-recreate, jalankan `docker compose -f deploy/docker-compose.yaml restart frontend`.
9. **Kredensial Snowflake:** baca dari `services.secrets_enc` (sudah didekripsi); jangan tambah env var secret baru dan jangan tulis secret/baris data ke log.

---

## 2. Database — Migrasi `00022_sample_data_and_queries.sql`

Buat `backend/db/migrations/00022_sample_data_and_queries.sql` (idempotent + `-- +goose Down`):

### 2.1 Tabel `asset_sample_data`
```sql
CREATE TABLE IF NOT EXISTS asset_sample_data (
    asset_id UUID PRIMARY KEY REFERENCES catalog_assets(id) ON DELETE CASCADE,
    columns JSONB NOT NULL DEFAULT '[]'::jsonb,
    rows JSONB NOT NULL DEFAULT '[]'::jsonb,
    row_limit INT NOT NULL DEFAULT 10,
    row_count_sampled INT NOT NULL DEFAULT 0,
    redacted_columns TEXT[] NOT NULL DEFAULT '{}',
    warnings TEXT[] NOT NULL DEFAULT '{}',
    run_id TEXT NULL,
    sampled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```
Struktur `columns`: `[{"name": "col", "data_type": "VARCHAR", "is_masked": false, "redacted": false, "redact_reason": ""}]`.
Struktur `rows`: array of objects `[{"col": "val", ...}]` (maksimal ~512 KB per aset).

### 2.2 Tabel `asset_sample_queries`
```sql
CREATE TABLE IF NOT EXISTS asset_sample_queries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    sql_text TEXT NOT NULL,
    language TEXT NOT NULL DEFAULT 'sql',
    source TEXT NOT NULL CHECK (source IN ('manual', 'query_history', 'auto_template')),
    execution_count INT NOT NULL DEFAULT 0,
    avg_duration_ms INT NULL,
    last_executed_at TIMESTAMPTZ NULL,
    is_public BOOLEAN NOT NULL DEFAULT false,
    sql_hash TEXT NOT NULL,
    last_seen_run_id TEXT NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_sample_queries_source_hash
    ON asset_sample_queries (asset_id, source, sql_hash);
CREATE INDEX IF NOT EXISTS idx_asset_sample_queries_asset_id
    ON asset_sample_queries (asset_id);
CREATE INDEX IF NOT EXISTS idx_asset_sample_queries_public
    ON asset_sample_queries (is_public) WHERE is_public = true;
```

---

## 3. Kontrak Ingestion (`api/ingestion-schema.json` + Embed Copy)

Tambahkan pada `$defs.snowflake_asset.properties`:
- `"sample_data": { "$ref": "#/$defs/snowflake_sample_data" }` (opsional)
- `"sample_queries": { "type": "array", "maxItems": 20, "items": { "$ref": "#/$defs/snowflake_sample_query" } }` (opsional)
- `"sample_data_included": { "type": "boolean" }`
- `"sample_queries_included": { "type": "boolean" }`

Definisikan:
- `snowflake_sample_data`: `columns[]`, `rows[]`, `row_limit` (1–50), `row_count_sampled`, `redacted_columns[]`, `warnings[]`, `sampled_at`.
- `snowflake_sample_query`: `title`, `description?`, `sql_text`, `language` (`"sql"`), `source` (`["query_history","auto_template"]`), `execution_count?`, `avg_duration_ms?`, `last_executed_at?`.

Salin persis `api/ingestion-schema.json` → `backend/internal/httpapi/schema/ingestion-schema.json`.

---

## 4. Worker Python (`worker/src/metadata_worker/snowflake_extractor.py`)

### 4.1 Toggle Konfigurasi Baru (`connection_config`)
- `include_sample_data` (default `False` — opt-in!)
- `sample_rows` (default `10`, clamp `1..50`)
- `sample_include_views` (default `False` — mencegah full scan pada complex view kecuali opt-in eksplisit)
- `sample_max_assets` (default `100`, clamp `1..1000` — batas atas jumlah objek yang di-sample per run)
- `sample_skip_pii_columns` (default `True`)
- `sample_timeout_seconds` (default `15`, clamp `5..60`)
- `include_sample_queries` (default `True`)
- `sample_queries_per_asset` (default `5`, clamp `1..20`)
- `sample_queries_sql_limit` (default `1000`, clamp `50..5000` — batas atas shape unik yang ditarik dari `QUERY_HISTORY`)

Daftarkan fase `"sample_data"` dan `"sample_queries"` pada `_run_ingest_snowflake_stateful` (`snowflake_extractor.py`) dengan `_mark(phase, **info)` + checkpoint di `snowflake_checkpoint.py` (`clear_run()` juga membersihkan file cache baru bila ada).

### 4.2 `_extract_sample_data(cur, cfg, objects, warnings)`
Hanya dijalankan bila `include_sample_data=True`:
1. Hanya proses objek bertipe `BASE TABLE`, `DYNAMIC TABLE` (dan `VIEW`/`MATERIALIZED VIEW` **hanya jika** `sample_include_views=True`). **Lewati** `SEMANTIC VIEW`, objek dengan `_is_tmp_name(name)`, objek dengan `row_count == 0`, dan objek `is_secure=True` bila query ditolak privilege (warning ramah). Hentikan setelah mencapai `sample_max_assets` (catat warning bila terpotong).
2. Tentukan daftar kolom sensitif per aset:
   - Kolom dengan `is_masked == True` (dari M0 `POLICY_REFERENCES`).
   - Kolom dengan `object_tags` bertema PII/sensitivity (mis. `PII`, `SENSITIVITY`, `CONFIDENTIAL`, `RESTRICTED`).
3. Bila `sample_skip_pii_columns=True`, **jangan ikutkan kolom sensitif di clause `SELECT`** — masukkan namanya ke `redacted_columns[]` dan pada setiap baris output isi nilai `"[REDACTED]"`.
4. Bangun query eksplisit:
   ```sql
   SELECT "COL_A", "COL_B" FROM "DB"."SCHEMA"."TABLE" LIMIT 10
   ```
   Set `ALTER SESSION SET STATEMENT_TIMEOUT_IN_SECONDS = <sample_timeout_seconds>` (dalam `try/except`, kembalikan setelah selesai bila perlu) dan gunakan cursor aman **tanpa** logging baris data!
5. Sanitasi nilai sebelum masuk JSON:
   - `datetime`/`date`/`Decimal` → ISO string / float/str aman.
   - `bytes`/`bytearray` → `f"<binary {len(v)} bytes>"`.
   - `str` > 500 char → potong + `"…[truncated]"`.
   - `dict`/`list` (`VARIANT`/`OBJECT`/`ARRAY`) → serialize string jika > 2 KB lalu potong.
   - Jika total JSON `rows` > 512 KB, pangkas jumlah baris dari belakang dan catat warning.
6. Set `obj["sample_data_included"] = True` dan `obj["sample_data"] = {...}`.
7. Log fase `phase_done(phase="sample_data", sampled=..., skipped=...)` — **TANPA** mencetak isi baris.

### 4.3 `_extract_sample_queries(cur, cfg, service_name, objects, warnings)`
Hanya dijalankan bila `include_sample_queries=True`:
1. Query `SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY` (lookback `query_history_lookback_hours`, default `24`):
   - **WAJIB agregasi + dedupe + LIMIT di SQL Snowflake** (skala AMMAN >3,9 juta baris/30 hari!):
     ```sql
     WITH filtered AS (
       SELECT
         COALESCE(TO_VARCHAR(QUERY_PARAMETERIZED_HASH), MD5(TRIM(QUERY_TEXT))) AS shape_hash,
         QUERY_TEXT,
         TOTAL_ELAPSED_TIME,
         START_TIME
       FROM SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY
       WHERE EXECUTION_STATUS = 'SUCCESS'
         AND QUERY_TYPE = 'SELECT'
         AND START_TIME >= DATEADD('hour', -<lookback>, CURRENT_TIMESTAMP())
         AND UPPER(DATABASE_NAME) IN (<inlined_escaped_upper_dbs>)
         AND QUERY_TEXT IS NOT NULL
         AND LENGTH(QUERY_TEXT) <= 8192
         AND NOT REGEXP_LIKE(UPPER(LTRIM(QUERY_TEXT)), '^(SHOW|DESCRIBE|DESC)\\s.*')
         AND UPPER(QUERY_TEXT) NOT LIKE '%INFORMATION_SCHEMA%'
         AND UPPER(QUERY_TEXT) NOT LIKE '%ACCOUNT_USAGE%'
         AND UPPER(QUERY_TEXT) NOT LIKE '%TAG_REFERENCES%'
         AND UPPER(QUERY_TEXT) NOT LIKE '%POLICY_REFERENCES%'
         AND UPPER(QUERY_TEXT) NOT LIKE '%GET_DDL%'
         AND UPPER(QUERY_TEXT) NOT LIKE '%SYSTEM$%'
     ),
     agg AS (
       SELECT
         shape_hash,
         COUNT(*) AS execution_count,
         ROUND(AVG(TOTAL_ELAPSED_TIME)) AS avg_duration_ms,
         MAX(START_TIME) AS last_executed_at
       FROM filtered
       GROUP BY shape_hash
     ),
     latest AS (
       SELECT shape_hash, QUERY_TEXT
       FROM filtered
       QUALIFY ROW_NUMBER() OVER (PARTITION BY shape_hash ORDER BY START_TIME DESC) = 1
     )
     SELECT l.QUERY_TEXT, a.execution_count, a.avg_duration_ms, a.last_executed_at
     FROM agg a
     JOIN latest l ON l.shape_hash = a.shape_hash
     ORDER BY a.execution_count DESC
     LIMIT <sample_queries_sql_limit>
     ```
   - **Penting (pelajaran Fase 4B):** inline seluruh literal (`<lookback>`, `<inlined_escaped_upper_dbs>`, `<sample_queries_sql_limit>`) — **jangan** campur `%` (`LIKE '%...%'`) dengan parameter `%s` pada `cur.execute()`!
   - Di Python, singkirkan query yang memuat pola secret (`password`, `secret`, `token`, `private_key`, `bearer `) secara case-insensitive dan query yang merujuk tabel tmp (`_is_tmp_name`).
   - Petakan query ke aset target (regex/`sqlglot` `extract_table_edges` best-effort), ambil top `sample_queries_per_asset` per aset berdasarkan `execution_count DESC`.
2. Untuk aset yang belum punya query dari `QUERY_HISTORY`, buat **1 fallback `auto_template`**:
   ```sql
   SELECT col_1, col_2, ...
   FROM DB.SCHEMA.TABLE
   LIMIT 100;
   ```
   (maks 10 kolom non-sensitive pertama, title `"Starter SELECT Query"`).
3. Potong `sql_text` > 4 KB. Set `obj["sample_queries_included"] = True` dan `obj["sample_queries"] = [...]`.
4. Log fase `phase_done(phase="sample_queries", assets_with_history=..., starter_generated=...)`.

### 4.4 Chunking (`build_snowflake_events`)
- Pecah event jika payload `sample_data` / `sample_queries` membuat chunk melebihi `750 KB` (`assets: []` atau stub minimal dengan `sample_data_included`/`sample_queries_included` yang akurat agar tidak menghapus field aset sebelumnya!).

---

## 5. Backend Go

### 5.1 Query `sqlc` (`backend/db/queries/sample_data.sql` — atau di `services.sql`)
- `UpsertAssetSampleData`
- `GetAssetSampleDataByAssetID`
- `UpsertAutoSampleQuery` (ON CONFLICT `(asset_id, source, sql_hash) DO UPDATE`, hanya untuk `source IN ('query_history','auto_template')`)
- `DeleteStaleAutoSampleQueries` (`DELETE FROM asset_sample_queries WHERE asset_id = @asset_id AND source = @source AND (last_seen_run_id IS NULL OR last_seen_run_id <> @run_id)` — **tidak pernah** menghapus `source='manual'`!)
- `ListAssetSampleQueriesByAssetID` (urut: `manual` dulu, lalu `query_history` by `execution_count DESC`, lalu `auto_template`)
- `ListPublicSampleQueriesByAssetIDs` (untuk dipakai Milestone 3 Marketplace)
- `CreateManualSampleQuery`, `UpdateManualSampleQuery`, `DeleteSampleQuery`
- `GetAssetSensitiveColumnNames` (kolom `is_masked=true` ATAU punya tag `pii.sensitive` / `sensitivity.restricted` di `tag_assignments` — **mencakup baik `source='manual'` maupun `source='propagated'`** — ATAU punya baris `asset_classifications` dengan kode `pii`/`restricted` baik `manual` maupun `propagated`!).

Jalankan `sqlc generate` dari `backend/db`.

### 5.2 Ingestion Service (`backend/internal/catalog/snowflake.go`)
- Simpan `sample_data` jika `asset.SampleDataIncluded && asset.SampleData != nil`.
- Simpan `sample_queries` jika `asset.SampleQueriesIncluded`: hitung `sql_hash = sha256(normalizeSQL(sql_text))`, upsert, lalu cleanup auto stale (pertahankan `source='manual'`).
- Tambahkan counter `SampledAssets`, `SampleQueriesUpserted` ke `SnowflakeIngestResult`.

### 5.3 HTTP API (`backend/internal/httpapi/sample_data.go`, `routes.go`, `nuke.go`)
1. `GET /api/v1/catalog/assets/{id}/sample-data` (guard `requireCatalogAccess` + `scope.allows(domainID)`):
   - **Defense-in-depth API-level redaction:** muat kolom sensitif via `GetAssetSensitiveColumnNames` (termasuk PII/restricted yang berasal dari `source='propagated'`!). Ganti nilai kolom tersebut dengan `"[REDACTED]"` dan tandai `redacted: true` di response — bahkan jika barisnya sempat terisi di DB.
   - Tulis `audit_logs` (`action = "asset.sample_data_viewed"`, `resource_type = "catalog_asset"`, `resource_id = assetID`, tanpa menyertakan nilai data).
   - Jika belum ada sample data, return `200 {"has_sample_data": false, "columns": [], "rows": [], "redacted_columns": []}`.
2. `GET /api/v1/catalog/assets/{id}/sample-queries` (guard `requireCatalogAccess` + `scope.allows`).
3. `POST /api/v1/catalog/assets/{id}/sample-queries` (guard `metadata:write` domain-scoped, set `source='manual'`, audit `asset.sample_query_created`).
4. `PATCH /api/v1/catalog/assets/{id}/sample-queries/{qid}` & `DELETE .../{qid}` (guard `metadata:write` domain-scoped, validasi kepemilikan `asset_id`, audit `asset.sample_query_updated` / `deleted`).
5. Perbarui `nuke.go` (`asset_sample_data`, `asset_sample_queries` sebelum `catalog_assets`).
6. Perbarui `api/openapi.yaml` + jalankan `cd frontend && npm run generate:api`.

---

## 6. Frontend React (`frontend/src/`)

1. **`frontend/src/api/client.ts`:** tambah `assetSampleData`, `assetSampleQueries`, `createSampleQuery`, `updateSampleQuery`, `deleteSampleQuery`.
2. **`frontend/src/pages/asset-detail.tsx`:**
   - Perluas `Tab` dan `TAB_KEYS`:
     `schema | quality | profile | properties | sql | lineage | security | sample-data`
   - **Tab `Sample Data` (baru):**
     - Header ringkas: timestamp `sampled_at` (relative + full tooltip), badge jumlah baris (`10 rows sampled`), dan daftar kolom yang di-redact bila `redacted_columns.length > 0`.
     - Tabel data scrollable horizontal (`overflow-x-auto`) dengan sticky column header; kolom redacted menampilkan ikon `EyeOff` + badge `Redacted` (atau `Masked`).
     - Empty state informatif jika sampling belum diaktifkan (`Enable "Include Sample Data" in Settings → Ingestion`).
   - **Tab `SQL`:**
     - Tambahkan sub-tab / section **`Sample Queries`** (terpisah jelas dari `Raw` / `Compiled` / `DDL (Snowflake)`).
     - Kartu query: badge sumber (`Curated`, `Popular`, `Starter`), badge `Public` (bila `is_public`), metadata `exec count` & `avg duration`, tombol `Copy SQL`, tombol `+ Add Query` / Edit / Delete (hanya bila user punya `metadata:write` pada domain aset), toggle `is_public` (`Show in Marketplace`).
3. **`frontend/src/components/ingestion/service-editor-drawer.tsx`:**
   - Tambah kontrol konfigurasi Snowflake:
     - Toggle `include_sample_data` (default `false`) dengan deskripsi risiko & privacy.
     - Input angka `sample_rows` (`1–50`, default `10`, disabled saat toggle off).
     - Toggle `sample_include_views` (default `false`, keterangan risiko full scan pada complex views).
     - Input angka `sample_max_assets` (`1–1000`, default `100`).
     - Toggle `sample_skip_pii_columns` (default `true`).
     - Input `sample_timeout_seconds` (`5–60`, default `15`).
     - Toggle `include_sample_queries` (default `true`).
     - Input `sample_queries_per_asset` (`1–20`, default `5`).

---

## 7. Pengujian & Verifikasi (Wajib Lulus)

1. **Worker (`pytest` di Docker):**
   - Redaction kolom `is_masked` & tag PII (`"[REDACTED]"`, masuk `redacted_columns`).
   - Sanitasi tipe data (Decimal, datetime, binary, string panjang, VARIANT besar) dan batas 512 KB.
   - Tidak ada isi baris yang muncul pada buffer `runlog`.
   - Filter `QUERY_HISTORY` (buang `SHOW`/`DESCRIBE`/`INFORMATION_SCHEMA`/query berpotensi secret), dedupe, `execution_count`, dan fallback `auto_template`.
   - Validasi payload terhadap `api/ingestion-schema.json`.
2. **Backend (`go vet ./... && go test -count=1 ./...` di Docker):**
   - Tambah `backend/internal/integration/m1_sample_data_test.go`:
     - Simpan & baca sample data; API-level redaction memasking kolom `is_masked` / `pii.sensitive` / `sensitivity.restricted`.
     - Audit `asset.sample_data_viewed` tercatat saat dibaca.
     - CRUD manual sample query + `source='manual'` bertahan setelah re-ingest `query_history`/`auto_template`.
     - RBAC domain scope (`403` lintas domain & `norole@`).
   - Verifikasi `TestNukeAssetsTx_Rollback` mencakup kedua tabel baru.
3. **Frontend (`npm run lint && npx tsc --noEmit && npm run build` di Docker):**
   - 0 error lint, 0 `<select` native baru, build sukses.
4. **Live test Snowflake (opsional bila aktif):** aktifkan `include_sample_data=true` sementara pada service dev, jalankan **Run Now**, pastikan `AH_NAME`/`EMPLOYEE_ID`/`COST` tampil `[REDACTED]` di `/table/.../sample-data` dan tidak muncul di log run.

---

## 8. Checklist DoD

- [ ] Migrasi `00022_sample_data_and_queries.sql` bersih (up/down).
- [ ] Query `QUERY_HISTORY` untuk sample queries memakai `GROUP BY` + `QUALIFY` + `LIMIT` di sisi Snowflake (tanpa `%s` params).
- [ ] API-level redaction mencakup kolom `is_masked` serta PII/restricted `manual` & `propagated`.
- [ ] `sqlc generate`, dual `ingestion-schema.json`, `openapi.yaml` + `schema.d.ts`, `nuke.go` sinkron.
- [ ] Seluruh test worker, backend, dan frontend lulus di Docker.
- [ ] UI tab `Sample Data`, sub-tab `Sample Queries`, dan toggle `ServiceEditorDrawer` terverifikasi (light & dark mode).
- [ ] Perbarui status M1 di `AMMAN_REQUIREMENTS/requirements.md` dan catat di `MEMORY.md`.
