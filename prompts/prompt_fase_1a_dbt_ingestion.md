Bangun **Fase 1A — dbt Metadata Ingestion & Basic Catalog Discover** di repositori `LensaData` (`C:\Users\msid9228\IdeaProjects\LensaData`).

> **Prasyarat wajib:** Baca `../MEMORY.md` terlebih dahulu untuk memahami arsitektur, konvensi, path file, dan gotcha dari Fase 0. **JANGAN menyentuh Snowflake** pada fase ini, dan **JANGAN membangun fitur Glossary approval, Data Quality suite, atau Marketplace** (cukup ingestion dbt + penyimpanan katalog inti + lineage edges dasar + halaman Discover dasar).

## 1. Tujuan & Strategi Agar Aman Saat Snowflake Masuk Nanti
Walaupun Snowflake belum di-ingest, skema database dan kontrak ingestion **wajib dirancang agar urutan dbt-dulu → Snowflake-nanti tetap aman dan *mergeable***:
- Gunakan **canonical asset key** berbasis FQN yang dinormalisasi (`lowercase`): `<platform>.<database>.<schema>.<table>` (contoh: `snowflake.analytics.mart.fct_orders`), disimpan unik (`UNIQUE (asset_key)`).
- Pisahkan atau beri asal sumber (*source ownership / non-destructive upsert*):
  - **dbt** memiliki atribut: `dbt_unique_id`, `resource_type` (`model`/`seed`/`snapshot`/`source`), `description` (jika diisi), `materialization`, `package_name`, `tags`, `depends_on` (lineage edges), `latest_run_status`, `latest_run_time_ms`, dan `compiled_code`/`raw_code` (opsional, dibatasi ukuran).
  - Saat nanti **Snowflake** masuk di Fase 1B, Snowflake akan melakukan *upsert* ke `asset_key` yang sama untuk melengkapi tipe data fisik, ukuran byte, jumlah baris, dan *clustering/comments* **tanpa menimpa** atribut milik dbt (dan sebaliknya, re-ingest dbt tidak boleh menghapus atribut fisik milik sumber lain).
- Semua proses ingestion wajib **idempotent** (menjalankan file dbt yang sama berkali-kali menghasilkan state DB yang sama tanpa duplikasi baris).

## 2. Sumber Data dbt yang Di-ingest
Worker Python membaca 3 artefak standar dbt dari folder yang dikonfigurasi (mis. `DBT_ARTIFACTS_DIR`):
1. **`manifest.json`**:
   - Nodes (`resource_type` in `model`, `seed`, `snapshot`) dan `sources`.
   - Nama, `database`, `schema`, `alias`/`identifier`, `description`, `config.materialized`, `tags`, `meta`, `columns` (deskripsi & tags/meta per kolom), `depends_on.nodes` (upstream edges), dan `fqn` (untuk pemetaan domain bila cocok).
   - Petakan `domain_id` secara aman: jika ada `meta.lensadata_domain` / tag domain yang cocok dengan `domains.slug`, gunakan itu; jika tidak, fallback ke domain `default`.
2. **`catalog.json`** (opsional tapi direkomendasikan bila ada):
   - Tipe data kolom fisik (`type`), urutan kolom (`index`), komentar kolom/tabel (`comment`), serta statistik dasar (`metadata` / `stats` dari catalog.json) — disimpan terpisah atau sebagai fallback yang tidak menimpa deskripsi non-kosong dari `manifest.json`.
3. **`run_results.json`** (opsional bila ada):
   - Status eksekusi terakhir per `unique_id`: `status` (`success`/`error`/`skipped`/`fail`/`warn`), `execution_time`, `completed_at`, dan pesan error singkat (tanpa membocorkan credential).

Catatan: Jika `catalog.json` atau `run_results.json` tidak ada, worker **tetap boleh jalan** dengan hanya `manifest.json` dan mencatat peringatan ringan di log.

## 3. Perubahan Kontrak & API (`../api`)
1. **Perbarui `../api/ingestion-schema.json`** (dan salin identik ke `../backend/internal/httpapi/schema/ingestion-schema.json` karena `//go:embed`):
   - Pertahankan kompatibilitas ke belakang dengan event Fase 0.
   - Tambahkan dukungan facet metadata dbt yang terstruktur (mis. `lensadata_dbt_asset` / `schema` / `lineage` / `run_status`) pada `inputs`/`outputs` atau `metadata` agar backend Go bisa menyimpan aset, kolom, lineage edges, dan status run dengan validasi ketat.
2. **Perbarui `../api/openapi.yaml`**, lalu jalankan `cd frontend && npm run generate:api` agar `../frontend/src/api/schema.d.ts` tetap sinkron.

## 4. Skema Database Baru (`backend/db/migrations/00004_catalog_core.sql`)
Buat migrasi `goose` yang bersih dan *idempotent*:
1. **`ingestion_runs`**:
   - `id UUID PK`, `source_type TEXT` (`dbt`), `run_id TEXT`, `producer TEXT`, `status TEXT` (`running`/`completed`/`failed`), `assets_upserted INT`, `edges_upserted INT`, `summary JSONB`, `started_at`, `finished_at`.
2. **`catalog_assets`**:
   - `id UUID PK`, `asset_key TEXT UNIQUE NOT NULL` (canonical lowercase FQN), `platform TEXT NOT NULL` (mis. `snowflake`/`postgres`/dari manifest), `database_name TEXT`, `schema_name TEXT`, `name TEXT NOT NULL`, `asset_type TEXT NOT NULL` (`model`/`source`/`seed`/`snapshot`/`table`/`view`), `domain_id UUID REFERENCES domains(id)`, `description TEXT`, `source_origin TEXT[]` (contoh: `['dbt']`, nanti jadi `['dbt','snowflake']`), `dbt_unique_id TEXT`, `materialization TEXT`, `tags TEXT[]`, `meta JSONB`, `owner_hint TEXT`, `latest_run_status TEXT`, `latest_run_duration_ms DOUBLE PRECISION`, `latest_run_at TIMESTAMPTZ`, `search_tsv TSVECTOR` (atau index **ParadeDB `pg_search` BM25** pada kolom `name`, `description`, `asset_key`, `tags`), `created_at`, `updated_at`.
   - Tambahkan index pada `domain_id`, `platform`, `asset_type`, `dbt_unique_id`, dan index pencarian `pg_search` / `pg_trgm`.
3. **`catalog_columns`**:
   - `id UUID PK`, `asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE`, `name TEXT NOT NULL`, `ordinal_position INT`, `data_type TEXT`, `description TEXT`, `tags TEXT[]`, `meta JSONB`, `UNIQUE (asset_id, name)`.
4. **`lineage_edges`**:
   - `id UUID PK`, `source_asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE`, `target_asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE`, `edge_source TEXT NOT NULL` (`dbt`), `created_at`, `UNIQUE (source_asset_id, target_asset_id, edge_source)`.
   - **Wajib** buat index dua arah: `(source_asset_id)` dan `(target_asset_id)` agar query `WITH RECURSIVE` cepat untuk upstream & downstream.

> Setelah menambah migrasi dan query di `../backend/db/queries`, jalankan `sqlc generate` dari `backend/db` (ingat: cast `array_agg(...)` ke `::text[]` sesuai gotcha `MEMORY.md`).

## 5. Backend Go (`../backend/internal`)
1. **Handler `POST /api/v1/ingestion/events`** (autentikasi Bearer `INGESTION_SERVICE_TOKEN`):
   - Validasi payload terhadap JSON Schema embedded.
   - Dalam **satu transaksi `pgx`**:
     - Catat `audit_logs` (seperti Fase 0) dan `ingestion_runs`.
     - Upsert `catalog_assets` menggunakan `asset_key` (non-destructive merge: gunakan `COALESCE(NULLIF(EXCLUDED.description, ''), catalog_assets.description)` dan gabungkan `source_origin` unik).
     - Upsert `catalog_columns` per aset.
     - Upsert `lineage_edges` berdasarkan pasangan `source_asset_id` → `target_asset_id` (dan buat stub/placeholder asset bila upstream belum terdaftar agar urutan file tidak menyebabkan gagal ingest).
   - Return `202` dengan `{accepted: true, audit_log_id, assets_upserted, edges_upserted}`.
2. **Endpoint Read API (semua dilindungi RBAC `authz.Can(user, "metadata:read", domainID)` — default-deny tetap berlaku!):**
   - `GET /api/v1/catalog/assets`: pagination (`limit`, `offset`), pencarian teks (`q`, gunakan `pg_search` BM25 bila tersedia atau `ILIKE`/trigram fallback), filter `domain`, `asset_type`, `platform`, `run_status`, `tag`. **Penting:** hanya kembalikan aset dari domain yang boleh dibaca user (global `metadata:read` → semua domain; domain-scoped seperti `steward@`/`owner@` → hanya domain `mining`!).
   - `GET /api/v1/catalog/assets/{id}`: detail lengkap aset, daftar kolom terurut, `upstream[]` dan `downstream[]` (1 hop atau depth terbatas via `WITH RECURSIVE`), serta status run terakhir.
   - `GET /api/v1/catalog/summary`: ringkasan count aset per tipe, per domain, dan waktu ingest terakhir (hanya untuk domain yang user boleh baca).
   - Gunakan error envelope standar (`WriteError`) dan structured log `slog` dengan `request_id`.

## 6. Ingestion Worker Python (`../worker`)
1. Tambahkan parser modul baru: `worker/src/metadata_worker/dbt_parser.py`:
   - Parse `manifest.json`, `catalog.json` (opsional), dan `run_results.json` (opsional) → transform ke payload event sesuai `../api/ingestion-schema.json`.
   - Dukungan normalisasi `asset_key` lowercase `<platform>.<database>.<schema>.<name/alias>`.
   - Kirim secara *chunked/batch* melalui `client.py` jika jumlah node besar (hindari melewati batas body 1 MiB API!).
2. Tambahkan perintah CLI sederhana di `../worker/src/metadata_worker/main.py`:
   - `python -m metadata_worker ingest-dbt --dir <path_to_dbt_target> [--platform snowflake]`
   - Mode default daemon di Docker Compose tetap aman (tidak crash loop bila folder `DBT_ARTIFACTS_DIR` belum diisi).
3. Tambahkan **fixture dbt kecil tapi realistis** di `worker/tests/fixtures/dbt_target/` berisi `manifest.json`, `catalog.json`, dan `run_results.json` (mencakup minimal 1 `source`, 2 `model` berantai, 1 `seed`, deskripsi, tags, dan 1 kolom bernilai null/error di `run_results`) agar seluruh alur bisa diuji otomatis tanpa butuh akses warehouse.

## 7. Frontend (`../frontend`)
Aktifkan menu **`Discover`** (`/discover`) dan halaman detail aset (`/discover/assets/:id`):
- **Halaman `/discover`:**
  - Kotak pencarian (terhubung ke `?q=`), filter domain/tipe aset/`run_status`/tag, serta kartu ringkasan singkat dari `/api/v1/catalog/summary`.
  - Daftar/tabel aset menampilkan: nama, `asset_key`, domain, tipe (`model`/`source`/`seed`/`snapshot`), badge `source_origin` (`dbt`), jumlah kolom, dan badge `latest_run_status` (`success`/`error`/`warn`).
  - Hormati RBAC: jika user (`norole@`) tidak punya `metadata:read` di domain mana pun, tampilkan `403 Forbidden` yang jelas.
- **Halaman Detail Aset (`/discover/assets/:id`):**
  - Header metadata (FQN, platform, materialization, tags, deskripsi, status run terakhir & durasi).
  - Tab **Columns** (nama, tipe data fisik dari `catalog.json`, deskripsi dari `manifest.json`, tags).
  - Tab **Lineage** (daftar ringkas *Upstream* dan *Downstream* yang bisa diklik untuk berpindah ke aset terkait — graf visual interaktif `React Flow` disimpan untuk Fase 3).
- Gunakan tipe TypeScript hasil generate OpenAPI dan pertahankan gaya visual light/dark Fase 0.

## 8. Docker Compose & Verifikasi (Exit Criteria)
Perbarui `../deploy/docker-compose.yaml` (opsional *read-only bind mount* untuk folder dbt lokal bila env `DBT_ARTIFACTS_HOST_DIR` diset). Pastikan semua hal berikut **berhasil dijalankan dan diverifikasi di dalam Docker**:
1. Migrasi `00004_catalog_core.sql` berjalan bersih lewat service `migrate`.
2. **Backend tests** (`../backend/Dockerfile` target `test` pada network `lensadata_default`):
   - Test ingest payload dbt valid → `202`, cek `catalog_assets`, `catalog_columns`, `lineage_edges`, dan `ingestion_runs` terisi.
   - Test **idempotency**: ingest payload yang sama 2× tidak menduplikasi aset/kolom/edge.
   - Test **non-destructive merge**: ingest ulang tanpa deskripsi tidak menghapus deskripsi yang sudah ada.
   - Test **RBAC domain scoping** pada `GET /api/v1/catalog/assets`: `norole@` → `403`; `steward@` (mining) hanya melihat aset domain `mining`; `admin@`/`viewer@` (global) melihat semua.
3. **Worker tests** (`pytest` di container `../worker/Dockerfile` target `test`):
   - Validasi parser `manifest.json` + `catalog.json` + `run_results.json` terhadap `../api/ingestion-schema.json`.
   - Test kasus `catalog.json` & `run_results.json` tidak ada (tetap sukses dengan `manifest.json` saja).
   - Test *chunking* agar payload tetap di bawah batas 1 MiB.
4. **Frontend checks:** `npm run lint`, `npx tsc --noEmit`, dan `npm run build` sukses tanpa error.
5. **Smoke test end-to-end di Docker:** jalankan `ingest-dbt` memakai fixture ke API yang sedang berjalan → buka `http://localhost:3000/discover` → aset, kolom, status run, dan navigasi upstream/downstream muncul dengan benar.
6. Perbarui `../README.md` dengan cara menjalankan ingest dbt dari folder `target/` lokal menggunakan Docker (`docker compose ... exec`/`run`).
