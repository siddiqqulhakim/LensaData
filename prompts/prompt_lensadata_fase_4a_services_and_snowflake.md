# Prompt Eksekusi LensaData — Fase 4A: Service Registry, Enhanced Ingestion UI & Core Snowflake Ingestion

> **Mode eksekusi langsung.** Semua path file, nomor migrasi, pattern River job, dan konvensi repo sudah diverifikasi terhadap `siddiqqulhakim/LensaData` (latest migration: `00012_unified_tags_and_groups.sql`). Implementasikan seluruh spesifikasi di bawah secara lengkap dan rapi.

## Keputusan Arsitektur Final (Wajib Dipatuhi)
1. **Tidak ada kolom `environment` (`dev` / `stg` / `prod`)** pada tabel `services` maupun FQN — karena perbedaan environment sudah diwakili oleh nama database yang berbeda.
2. **Auth Snowflake mendukung dua metode di dev maupun prod:**
   - **`key_pair`** (RSA private key + optional passphrase)
   - **`password`** (username + password)
   - **Secret wajib lewat `.env` reference** (contoh: `password_env`, `private_key_env`, `private_key_path_env`, `private_key_passphrase_env`) agar aman di repo & produksi — **tidak boleh** mengembalikan nilai password/private key di response API mana pun.
3. **FQN wajib full lowercase (`<service>.<database>.<schema>.<name>`)** di semua tempat: DB, API, dbt worker, dan Snowflake worker — sehingga lookup, URL, dan enrichment selalu cocok 100% tanpa sensitivitas huruf besar/kecil.
4. **Zero Data Loss Merge Contract (Snowflake × dbt × Manual):**
   - Menjalankan ingestion Snowflake **tidak boleh** menghapus deskripsi dbt, `raw_code`/`compiled_code`, `meta` (`data_product`, `data_domain`, `data_owner`, `source_system`, `dq_filter`), lineage dbt, DQ assertions, maupun edit manual Steward/Admin.
   - Menjalankan ingestion dbt **tidak boleh** menghapus `row_count`, `size_bytes`, `last_altered`, `DDL`, PK/FK, atau Snowflake `OBJECT_TAGS`.

---

## Tahap 1 — Database Migration `backend/db/migrations/00013_services_and_snowflake_ingestion.sql`

Buat migration goose idempotent:

### 1.1 Tabel `services`
```sql
CREATE TABLE IF NOT EXISTS services (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,               -- lowercase slug, regex: ^[a-z0-9_$-]+$
    display_name TEXT NOT NULL,
    platform TEXT NOT NULL,                  -- 'snowflake' | 'dbt' | 'postgres' | 'bigquery' | 'duckdb' | 'spark'
    description TEXT NOT NULL DEFAULT '',
    target_service_id UUID NULL REFERENCES services(id) ON DELETE RESTRICT,
    -- Untuk enrichment source (mis. dbt), target_service_id menunjuk ke warehouse service (mis. amman_snowflake).
    -- Kosong/NULL untuk warehouse service (mis. snowflake).
    connection_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- Menyimpan config non-secret + NAMA env var secret (BUKAN nilai password/key plaintext).
    -- Contoh Snowflake:
    -- {
    --   "account": "abc123.ap-southeast-3.aws",
    --   "username": "LENSADATA_SVC",
    --   "role": "LENSADATA_READER",
    --   "warehouse": "COMPUTE_WH",
    --   "auth_type": "password" | "key_pair",
    --   "password_env": "SNOWFLAKE_AMMAN_PASSWORD",
    --   "private_key_env": "SNOWFLAKE_AMMAN_PRIVATE_KEY",
    --   "private_key_path_env": "SNOWFLAKE_AMMAN_PRIVATE_KEY_PATH",
    --   "private_key_passphrase_env": "SNOWFLAKE_AMMAN_PRIVATE_KEY_PASSPHRASE",
    --   "databases_include": ["DEV_ENT_AMMAN_DATA"],
    --   "schemas_exclude": ["INFORMATION_SCHEMA"],
    --   "tables_exclude": [],
    --   "include_views": true,
    --   "include_ddl": true,
    --   "include_constraints": true,
    --   "include_object_tags": true
    -- }
    is_enabled BOOLEAN NOT NULL DEFAULT true,
    last_tested_at TIMESTAMPTZ NULL,
    last_test_status TEXT NULL,              -- 'ok' | 'error'
    last_test_message TEXT NULL,
    last_run_at TIMESTAMPTZ NULL,
    last_run_status TEXT NULL,               -- 'running' | 'succeeded' | 'partial' | 'failed'
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_services_platform ON services (platform);
CREATE INDEX IF NOT EXISTS idx_services_target_service ON services (target_service_id);
```

### 1.2 Perluas `ingestion_runs` & `catalog_assets` / `catalog_columns`
```sql
ALTER TABLE ingestion_runs
    ADD COLUMN IF NOT EXISTS service_id UUID NULL REFERENCES services(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS assets_enriched INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS assets_stale INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS warnings JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS error_message TEXT NULL,
    ADD COLUMN IF NOT EXISTS triggered_by UUID NULL REFERENCES users(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_ingestion_runs_service_id ON ingestion_runs (service_id);

ALTER TABLE catalog_assets
    ADD COLUMN IF NOT EXISTS service_id UUID NULL REFERENCES services(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS service_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS table_type TEXT NULL,                 -- TABLE | VIEW | MATERIALIZED VIEW | DYNAMIC TABLE | EXTERNAL TABLE
    ADD COLUMN IF NOT EXISTS ddl TEXT NULL,
    ADD COLUMN IF NOT EXISTS last_altered_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS deleted_in_source_at TIMESTAMPTZ NULL,-- soft-delete / stale marker
    ADD COLUMN IF NOT EXISTS manual_overrides TEXT[] NOT NULL DEFAULT '{}'; -- field yang dikunci oleh edit manual UI

CREATE INDEX IF NOT EXISTS idx_catalog_assets_service_id ON catalog_assets (service_id);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_service_name ON catalog_assets (service_name);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_stale ON catalog_assets (deleted_in_source_at);

ALTER TABLE catalog_columns
    ADD COLUMN IF NOT EXISTS is_nullable BOOLEAN NULL,
    ADD COLUMN IF NOT EXISTS default_value TEXT NULL,
    ADD COLUMN IF NOT EXISTS is_primary_key BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS is_foreign_key BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS foreign_key_ref JSONB NULL;           -- { "database": "...", "schema": "...", "table": "...", "column": "..." }
```

### 1.3 Backfill & Normalisasi Full Lowercase FQN
1. Seed/backfill `services` dari `service_name` (atau prefix segmen pertama `asset_key`) yang sudah ada di `catalog_assets` (`ON CONFLICT (name) DO NOTHING`).
   - Pastikan tidak ada duplikat jika ada `asset_key` yang masih mengandung huruf besar.
2. Normalisasi `catalog_assets.asset_key`, `service_name`, `database_name`, `schema_name`, dan `name` menjadi **`LOWER(...)`** (aman dijalankan karena unique index case-insensitive sudah aktif dari migrasi sebelumnya; jika ada konflik saat lowercase, tangani secara deterministik dan log warning di komentar migrasi).
3. Hubungkan `catalog_assets.service_id` ke `services.id` yang cocok.
4. `-- +goose Down`: drop kolom baru dan tabel `services` secara aman.

---

## Tahap 2 — Safe Merge / Enrichment Contract (Backend Ingestion Engine)

Update handler ingest (`POST /api/v1/ingestion/events` dan helper di `backend/internal/catalog/`):

### 2.1 Aturan Normalisasi FQN
- Semua segmen dibentuk dengan helper tunggal:
  ```go
  func BuildAssetFQN(serviceName, database, schema, name string) string
  ```
  yang melakukan `strings.ToLower(strings.TrimSpace(...))` pada keempat segmen dan menggabungkannya dengan `.`.
- Jika event berasal dari **dbt** dan memiliki `service_id` yang punya `target_service_id`, **gunakan `target_service.name`** untuk segmen `<service>` (bukan nama service dbt!).
- Untuk `catalog_columns.name`: simpan atau cocokkan secara **case-insensitive** (`LOWER(name)`) sehingga kolom Snowflake (`EQUIPMENT_ID`) dan dbt (`equipment_id` / `EQUIPMENT_ID`) **tidak pernah menjadi 2 kolom duplikat**.

### 2.2 Matrix Merge per Field (Wajib!)
Saat upsert `catalog_assets`:
- **`source_origin`**: lakukan array union unik (`['dbt', 'snowflake']`), jangan replace.
- **`deleted_in_source_at`**: set kembali ke `NULL` jika asset ditemukan lagi di source.
- **`description`**:
  - Manual override (`'description' = ANY(manual_overrides)`) → **jangan ubah**.
  - Incoming **kosong (`""`)** → **jangan timpa** nilai existing.
  - Incoming dari **dbt** → boleh mengisi jika kosong atau sumber sebelumnya bukan `manual`.
  - Incoming dari **Snowflake** → hanya mengisi jika existing kosong (`""`).
- **`table_type`, `ddl`, `last_altered_at`**: dikelola Snowflake (jangan dikosongkan oleh dbt).
- **`materialization`, `dbt_unique_id`, `package_name`, `latest_run_status`, `latest_run_duration_ms`, `latest_run_at`**: dikelola dbt (jangan dikosongkan oleh Snowflake).
- **`meta`**: lakukan **deep/shallow merge per top-level namespace** (`meta.dbt`, `meta.snowflake`, `meta.catalog`, `meta.custom`) — jangan `meta = EXCLUDED.meta` penuh!
- **`domain_id`, `owner_user_id`, `steward_user_id`, `tier`, `certification_status`**: jangan pernah disentuh oleh Snowflake ingestion; untuk dbt tetap hormati `manual_overrides`.
- **`asset_profiles`** (`row_count`, `size_bytes`, `profiled_at`, `column_stats`): update jika payload menyediakan stats non-null (Snowflake metadata stats dapat mengisi/memperbarui angka `row_count`/`bytes` terbaru).
- **Columns (`catalog_columns`)**:
  - Merge per `LOWER(name)`.
  - Snowflake mengelola: `data_type` (fisik), `ordinal_position`, `is_nullable`, `default_value`, `is_primary_key`, `is_foreign_key`, `foreign_key_ref`.
  - dbt mengelola: `description` (prioritas di atas Snowflake `COMMENT` jika non-empty), `meta.dbt`, dan tag `source='dbt'`.
  - Manual edit mengelola: `description` (jika locked) dan tag `source='manual'`.
- **Tags (`tag_assignments`)**:
  - Snowflake `OBJECT_TAGS` masuk ke group system baru **`snowflake`** (seed di `00013` atau upsert otomatis, `mutually_exclusive = false`, `source = 'snowflake'`).
  - dbt tags tetap masuk ke group `dbt` (`source = 'dbt'`).
  - Jangan pernah menghapus tag dengan `source = 'manual'`.
- **Soft-delete (Stale Detection):**
  - Pada akhir Snowflake full run untuk suatu `service_id` + scope database/schema yang di-ingest: aset milik `service_id` tersebut di dalam scope yang **tidak** muncul pada run ini ditandai `deleted_in_source_at = now()` (catatkan jumlahnya di `ingestion_runs.assets_stale`). Jangan hard-delete!

---

## Tahap 3 — Backend API Services & Trigger Job (`backend/internal/httpapi/`)

Daftarkan di `backend/internal/httpapi/routes.go` (di dalam `authMW.Require`, permission `ingestion:run` atau `admin:manage` untuk mutasi, `metadata:read` untuk read list/status):

- `GET /api/v1/services` — list semua service (filter `platform`, `q`), termasuk `target_service_name`, `asset_count`, `last_run_status`, `last_run_at`. **Masking:** jangan pernah mengembalikan nilai secret (hanya nama env var).
- `GET /api/v1/services/{id}` — detail service + status env var (boolean `secret_configured: true/false` per env var yang direferensikan — cek `os.Getenv` **tanpa** mengirim nilainya!).
- `POST /api/v1/services` — create service (`name` lowercase regex `^[a-z0-9_$-]+$`, `display_name`, `platform`, `description`, `target_service_id`, `connection_config`, `is_enabled`). Validasi: jika `platform == 'dbt'`, `target_service_id` boleh diisi (arahkan ke service warehouse); jika `platform == 'snowflake'`, `account`, `username`, dan `auth_type` (`password` | `key_pair`) wajib ada.
- `PATCH /api/v1/services/{id}` — update metadata/config service.
- `DELETE /api/v1/services/{id}` — block (`409 Conflict`) jika masih direferensikan sebagai `target_service_id` oleh service lain. Hapus service tanpa menghapus asset (asset `service_id` menjadi `NULL`, atau kembalikan opsi info jelas di UI).
- `POST /api/v1/services/{id}/test` — panggil worker `POST /internal/test-snowflake` (validasi koneksi + cek ketersediaan privilege `INFORMATION_SCHEMA`, `GET_DDL`, `SHOW PRIMARY KEYS`, `ACCOUNT_USAGE.TAG_REFERENCES`). Simpan hasil ke `last_tested_at`, `last_test_status`, `last_test_message`.
- `POST /api/v1/services/{id}/run` — buat row `ingestion_runs` (`status='running'`, `service_id`) lalu enqueue River job baru **`snowflake_ingest`** (`backend/internal/jobs/`).
- `GET /api/v1/ingestion/runs` — dukung filter query `service_id`, `platform`, `status`, pagination (`limit`/`offset`); kembalikan `assets_upserted`, `assets_enriched`, `assets_stale`, `edges_upserted`, `warnings`, `error_message`, `summary`.
- Update `POST /api/v1/ingestion/dbt/upload`: terima optional `service_id` (dan jika diisi, resolve `service_name` dari `target_service` jika ada, lalu fallback ke `service.name` / lowercase input).

Update `api/openapi.yaml` + `api/ingestion-schema.json` (dan embedded copy `backend/internal/httpapi/schema/ingestion-schema.json`), lalu jalankan `cd frontend && npm run generate:api`.

---

## Tahap 4 — Python Worker Snowflake Extractor (`worker/`)

### 4.1 Dependencies (`worker/pyproject.toml`)
Tambahkan:
- `snowflake-connector-python>=3.12.0`
- `cryptography>=43.0.0` (untuk load RSA private key pada `auth_type = "key_pair"`)

### 4.2 Module Baru: `worker/src/metadata_worker/snowflake_extractor.py`
1. **Auth Helper (`build_connection(cfg)`):**
   - Baca kredensial dari `os.environ` berdasarkan nama env var di `connection_config`:
     - Jika `auth_type == "password"`: ambil `os.environ[cfg["password_env"]]`.
     - Jika `auth_type == "key_pair"`: baca private key dari `os.environ[cfg["private_key_env"]]` (multiline PEM atau base64-encoded PEM) **atau** dari file `os.environ[cfg["private_key_path_env"]]`, decrypt dengan `os.environ.get(cfg.get("private_key_passphrase_env", ""))` jika ada, lalu konversi ke DER bytes untuk `private_key=...`.
   - Jika env var yang direferensikan kosong/tidak ditemukan → lempar error yang jelas menyebut **nama env var** (bukan isinya).
2. **`test_connection(cfg)`:**
   - Jalankan `SELECT CURRENT_USER(), CURRENT_ROLE(), CURRENT_WAREHOUSE(), CURRENT_VERSION()`.
   - Probe akses opsional secara graceful (try/except per item):
     - `databases` (`SHOW DATABASES` / cek `databases_include`)
     - `tag_references` (akses `SNOWFLAKE.ACCOUNT_USAGE.TAG_REFERENCES`)
   - Kembalikan `{ ok: bool, message: str, capabilities: { version, role, warehouse, databases_found, tag_references_accessible } }`.
3. **`extract_metadata(cfg)` (streaming / batched < 1 MiB per POST ke backend):**
   - Iterasi database sesuai `databases_include` (atau semua database non-system jika kosong).
   - Terapkan filter `schemas_exclude` / `tables_exclude` (dukung wildcard glob/regex sederhana).
   - Query `INFORMATION_SCHEMA.TABLES` → `table_type`, `row_count`, `bytes`, `created`, `last_altered`, `comment`, `table_owner`, `clustering_key`, `retention_time`.
   - Query `INFORMATION_SCHEMA.COLUMNS` → `column_name`, `ordinal_position`, `data_type`, `is_nullable`, `column_default`, `comment`.
   - Jika `include_constraints`: `SHOW PRIMARY KEYS IN DATABASE ...` & `SHOW IMPORTED KEYS IN DATABASE ...` (graceful warning jika gagal).
   - Jika `include_ddl`: `SELECT GET_DDL('TABLE'|'VIEW', ...)` per objek (graceful skip jika permission denied atau timeout).
   - Jika `include_object_tags`: query `SNOWFLAKE.ACCOUNT_USAGE.TAG_REFERENCES` (filtered by database; graceful warning jika role belum punya akses `IMPORTED PRIVILEGES ON DATABASE SNOWFLAKE`).
   - Emit asset payload berformat **full lowercase FQN** ke `POST /api/v1/ingestion/events` dalam chunk `< 1 MiB`.
   - Akhiri dengan marker `finalize` / daftar FQN yang ditemukan agar backend bisa menandai `deleted_in_source_at` untuk objek yang hilang di dalam scope.

### 4.3 Internal Server (`worker/src/metadata_worker/internal_server.py`)
Tambahkan 2 endpoint internal (memakai service auth yang sama dengan `/internal/ingest-dbt`):
- `POST /internal/test-snowflake`
- `POST /internal/ingest-snowflake`

---

## Tahap 5 — Redesign Menu `/settings/ingestion` (`frontend/src/pages/ingestion.tsx`)

Ubah halaman menjadi gaya **DataHub / OpenMetadata** dengan 2 tab bersih (`Services` | `Runs`) + pertahankan tombol upload dbt yang mulus:
1. **Tab `Services`:**
   - Header dengan tombol **`+ Add Service`**.
   - Kartu/tabel daftar service:
     - Icon/badge platform (`Snowflake`, `dbt`), `Display Name` + `name` (mono), `Target Service` (untuk dbt, mis. `→ amman_snowflake`), `Status` (`enabled` / `disabled`), jumlah asset, `Last Test` badge (`ok` / `error`), `Last Run` status & waktu.
     - Aksi per baris: **`Test Connection`** (untuk Snowflake), **`Run Now`** (untuk Snowflake) / **`Upload Artifacts`** (untuk dbt), **`Edit`**, **`Delete`**.
2. **Modal/Drawer `+ Add Service` / `Edit Service`:**
   - Langkah 1: pilih kartu connector (`Snowflake` atau `dbt`).
   - Langkah 2 (Form `Snowflake`):
     - `Name` (lowercase slug), `Display Name`, `Description`.
     - `Account`, `Username`, `Role`, `Warehouse`.
     - `Auth Type` (via `SelectMenu`): `Password (via .env)` atau `Key-Pair RSA (via .env)`.
       - Input hanya berisi **nama env var** (mis. `SNOWFLAKE_AMMAN_PASSWORD` atau `SNOWFLAKE_AMMAN_PRIVATE_KEY`), disertai helper status badge `Configured` / `Missing` dari API saat edit.
     - `Databases Include` (comma/chip list), `Schemas Exclude`, `Tables Exclude`.
     - Toggle opsional: `Include Views`, `Include DDL`, `Include PK/FK Constraints`, `Include Object Tags`.
     - Tombol `Test Connection` + `Save Service`.
   - Langkah 2 (Form `dbt`):
     - `Name` (mis. `dbt_amman_platform`), `Display Name`, `Description`.
     - **`Target Service` (via `SearchableCombobox`)**: pilih service warehouse yang sudah terdaftar (mis. `amman_snowflake`).
3. **Upload dbt Artifacts (terintegrasi):**
   - Pilih service dbt (atau tetap tampil form upload cepat dengan `Target Service` dropdown terisi otomatis dari daftar `services`).
4. **Tab `Runs`:**
   - Filter by `Service` (`SearchableCombobox`) dan `Status` (`SelectMenu`).
   - Tabel run history: `Service`, `Source`, `Status`, `Upserted`, `Enriched`, `Stale`, `Edges`, `Started / Duration`, dan expandable row/drawer untuk `warnings` & `error_message`.

### Tambahan kecil di `frontend/src/pages/asset-detail.tsx`
- Tampilkan badge halus **`PK`** / **`FK`** (tooltip referensi FK) di sebelah nama kolom di tab `Schema` bila `is_primary_key` / `is_foreign_key` bernilai `true`.
- Tampilkan badge **`Stale`** (amber) di header asset jika `deleted_in_source_at != null`.
- Di tab `SQL`: jika `raw_code` (dbt) tidak ada tetapi `ddl` (Snowflake) tersedia, otomatis tampilkan **`DDL (Snowflake)`** sebagai default tab di code viewer.

---

## Tahap 6 — Verifikasi Wajib
1. **Backend tests:**
   - Migration `00013` up (idempotent) + normalisasi lowercase FQN + seed `services` dari row lama.
   - Test CRUD `/api/v1/services` (termasuk block delete jika dipakai sebagai `target_service_id`, masking secret env).
   - **Test merge contract (krusial!):**
     - dbt ingest dulu → Snowflake ingest menyusul → deskripsi dbt, `raw_code`, `meta`, DQ tests, dan `domain_id`/`owner_user_id` **tetap utuh**; `row_count`, `table_type`, `ddl`, `is_primary_key`, dan Snowflake object tags **masuk ke asset yang sama** (tidak duplikat!).
     - Snowflake ingest dulu → dbt ingest menyusul → `ddl` & stats Snowflake **tetap utuh**; deskripsi & code dbt memperkaya asset yang sama.
     - Manual override Steward di UI **tidak tertimpa** oleh Snowflake maupun dbt.
     - Asset yang hilang dari scope Snowflake run ditandai `deleted_in_source_at` (tidak di-hard-delete).
2. **Worker tests (`pytest`):**
   - Unit test `snowflake_extractor.py` (mock cursor/connection) untuk `password` auth, `key_pair` auth, env var missing error (tanpa membocorkan value), lowercase FQN builder, filter include/exclude, chunking `< 1 MiB`, dan graceful skip saat `ACCOUNT_USAGE` / `GET_DDL` tidak punya izin.
3. **Frontend & Smoke Test:**
   - Grep check: `rg "<select" frontend/src` harus tetap **0 hasil**.
   - `cd frontend && npm run generate:api && npm run lint && npm run typecheck && npm run build`.
   - Smoke test Playwright: `/settings/ingestion` (Add Service Snowflake & dbt dengan `Target Service` dropdown, tab `Runs`), `/table/:fqn/schema` (badge `PK`/`FK`), dan `/table/:fqn/sql` (tampilan `DDL` Snowflake).
4. Update `README.md` (dokumentasi env vars Snowflake password & key-pair) dan `MEMORY.md`.
