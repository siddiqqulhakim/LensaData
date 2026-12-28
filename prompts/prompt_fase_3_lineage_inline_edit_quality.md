Bangun **Fase 3 — `sqlglot` Lineage, React Flow Impact Analysis, Inline Asset Editing, PII Propagation Reconciliation & Data Quality Basics** di repositori `LensaData` (`C:\Users\msid9228\IdeaProjects\LensaData`).

> **Prasyarat wajib:** Baca `MEMORY.md` terlebih dahulu (status: Fase 0 + 1A + 1A+ + 2 selesai). Patuhi semua konvensi & gotcha yang ada (`sqlc.yaml` di `backend/db/`, salin identik `api/ingestion-schema.json` → `backend/internal/httpapi/schema/ingestion-schema.json` untuk `//go:embed`, `api/openapi.yaml` → `cd frontend && npm run generate:api`, palet `src/lib/badges.ts`, `sqlc.arg(lim)/off`, `:execrows` untuk `ON CONFLICT DO NOTHING`, default-deny RBAC, dan verifikasi penuh di Docker).
>
> **Batasan lingkup (JANGAN dibangun di Fase 3):** Snowflake live connector, Ingestion Management UI penuh, Data Marketplace / Access Request, maupun OIDC.

## 1. Perbaikan Posisi Pencarian di Menu Discover (`frontend/src/pages/discover.tsx`)
- Rapikan layout **Discover** agar **kotak pencarian utama** berada di posisi paling jelas dan natural: langsung di bawah header halaman (`Discover`), satu baris sejajar dengan tombol/dropdown filter utama (`Domain`, `Type`, `Run Status`, `Tag`, `Certification`/`PII`) dalam toolbar kompak dan konsisten dengan dark/light mode.
- Pastikan lebar kotak pencarian proporsional (`flex-1 min-w-[260px]`), *sticky* atau mudah dijangkau tanpa menabrak kartu summary, serta mendukung *debounce* / Enter dan sinkronisasi query param URL (`?q=...`).

## 2. Ekstraksi Table & Column-Level Lineage dengan `sqlglot` (`worker/`)
1. Tambahkan dependency **`sqlglot`** di `worker/pyproject.toml` (lalu perbarui `uv.lock` di build Docker).
2. Buat/upgrade modul ekstraksi SQL di `worker/src/metadata_worker/sql_lineage.py` menggunakan **`sqlglot`** (termasuk `sqlglot.lineage` dan `parse_one`) untuk menggantikan parser regex/manual sebelumnya:
   - Dukungan dialek dinamis dari `--platform` / `manifest.metadata.adapter_type` (mis. `snowflake`, `postgres`, `bigquery`, `duckdb`, default `None`/generic).
   - Tangani **CTE, alias tabel, `SELECT *`, `JOIN`, `UNION`, subquery di `FROM`, ekspresi kolom, dan nama tabel lintas schema** (`db.schema.table`).
   - Kembalikan baik **table-level edges** maupun **column-level edges** dengan klasifikasi `transform`: `Direct` | `Derived` | `SQL`.
3. **Dukungan Query History (format netral/JSONL) selain artefak dbt:**
   - Di `dbt_parser.py`, tetap ekstrak dari `manifest.json` (`compiled_code` atau fallback `target/compiled/...`) + `column.meta.source_column`.
   - Tambahkan modul `worker/src/metadata_worker/query_history_parser.py` dan subcommand CLI:
     `python -m metadata_worker ingest-queries --file <path.jsonl> [--platform snowflake]`
     Format tiap baris JSONL: `{query_id, query_text, dialect?, executed_at?, default_database?, default_schema?, target_asset_key?}` (plus fixture kecil di `worker/tests/fixtures/query_history.jsonl` berisi contoh `CREATE TABLE AS SELECT`, `INSERT INTO ... SELECT`, dan `MERGE` multi-schema + subquery).
   - Perbaiki potensi kehilangan `column_edges` multi-batch: urutkan aset secara topologis (`source/seed → model staging → mart`) sebelum di-chunk, atau kirim `column_edges` pada batch akhir setelah semua aset terkirim.

## 3. Visualisasi Lineage Interaktif dengan React Flow (`@xyflow/react`) + Impact Analysis
1. Instal **`@xyflow/react`** (dan **`elkjs`** atau layout dagre ringan) di `frontend/package.json`.
2. Migrasikan / ganti kanvas lineage custom di `frontend/src/components/lineage-explorer.tsx` ke **React Flow (`@xyflow/react`)** dengan tampilan profesional (light & dark mode):
   - Custom Node Card per tabel/aset menampilkan: badge tipe (`src/lib/badges.ts`), nama aset, domain, badge **`PII`** / `certification_status`, dan daftar kolom yang dapat di-*expand* untuk melihat koneksi **column-level lineage** (handle kiri = input, handle kanan = output).
   - Kontrol interaktif: **Zoom/Pan/Fit View/MiniMap/Controls**, filter arah (**Upstream / All / Downstream**), selector kedalaman (**1, 2, 3, 5, 10**), toggle **Column Lineage**, dan pencarian node/kolom.
   - **Klik node/kolom** menyorot jalur hulu & hilir yang terhubung dan membuka panel detail samping (*Reads from*, *Feeds into*, tombol buka `/discover/assets/:id`).
3. **Aktifkan menu sidebar `Lineage` (`/lineage`)** (bukan placeholder lagi):
   - Sediakan pemilih aset fokus (*searchable dropdown*) + tombol **Impact Analysis**.
4. **Fitur Impact Analysis (Backend + Frontend):**
   - Endpoint baru **`GET /api/v1/catalog/assets/{id}/impact?depth=1..10&column=<optional>`** (dilindungi `metadata:read` sesuai domain scope):
     - Gunakan query **`WITH RECURSIVE`** pada `lineage_edges` (level tabel) dan `lineage_column_edges` (bila `column` diisi).
     - Kembalikan ringkasan dampak terstruktur: `total_downstream_assets`, `by_domain[]`, `by_asset_type[]`, `pii_impacted_count`, `verified_impacted_count`, `max_depth`, dan daftar `impacted_assets[]` (`asset_id`, `asset_key`, `name`, `domain_slug`, `level`, `certification_status`, `has_pii`, `matched_columns[]`).
   - Tampilkan ringkasan **Impact Analysis** langsung di tab Lineage `/discover/assets/:id` dan halaman `/lineage` (kartu angka dampak + badge peringatan bila perubahan menyentuh aset `verified` atau `PII`).

## 4. Propagasi Tag PII Otomatis (Saat Ingest Lineage Baru & Perubahan Governance)
Perkuat mekanisme propagasi `severity >= 2` yang sudah ada di Fase 2:
- **Saat `POST /api/v1/ingestion/events` menambahkan `lineage_edges` atau `lineage_column_edges` baru:** jalankan helper rekonsiliasi idempotent (dalam transaksi yang sama atau lewat **River job** `reconcile_pii_propagation`) sehingga aset/kolom hilir baru otomatis mewarisi klasifikasi `pii`/`restricted`/`confidential` (`source='propagated'`, `propagated_from_asset_id`) tanpa menimpa klasifikasi `manual`.
- **Saat klasifikasi `manual` di hulu dihapus:** bersihkan entri `propagated` turunan yang tidak lagi memiliki sumber hulu aktif (jangan menyentuh `manual` lain atau `propagated` yang masih punya jalur hulu lain).
- Catat setiap propagasi/pembersihan di `audit_logs` (`classification.propagated` / `classification.propagation_removed`).

## 5. Inline Editing Langsung di Field Aset (Tanpa Popup Modal!)
Ubah UX perubahan metadata aset di `/discover/assets/:id` agar **tidak lagi memakai tombol/menu terpisah yang membuka popup**:
1. **Field editable langsung (inline)** di halaman detail aset (header + tab Columns + tab Governance):
   - **Deskripsi aset** & **deskripsi kolom** (click/edit textarea langsung).
   - **Tags** (chip input langsung: ketik + Enter / klik × untuk hapus).
   - **Owner** & **Steward** (dropdown user inline).
   - **Tier** (`tier_1` / `tier_2` / `tier_3` / none) & **Certification Status** (`none` / `verified` / `deprecated`).
   - **Classifications** (toggle/chip multi-select inline untuk `public`/`internal`/`confidential`/`restricted`/`pii`, tetap membedakan badge `manual` vs `propagated`).
   - **Linked Glossary Terms** (search/pick inline untuk tambah atau klik × untuk lepas).
   - Untuk user yang tidak punya izin edit (`viewer`/`norole`), field otomatis tampil **read-only**.
2. **Action Bar Kontekstual "Simpan Perubahan":**
   - Selama ada perubahan (*dirty state*), tampilkan bar mengambang/sticky di bawah (atau atas) halaman: *"X perubahan belum disimpan"*, tombol **Batal**, dan tombol **Simpan Perubahan**.
   - Bila ada perubahan yang menyangkut aset yang sedang punya tiket approval *pending*, tampilkan badge info kecil di samping field terkait.
3. **Aturan Role: Direct Save vs Approval Workflow (Server-Side, Bukan Hanya UI!):**
   - Tambahkan endpoint **`POST /api/v1/catalog/assets/{id}/edits`** (menerima batch patch `{description?, tags?, tier?, certification_status?, owner_user_id?, steward_user_id?, classifications_add?, classifications_remove?, columns?: [{name, description?, tags?}], glossary_add?, glossary_remove?, reason?}` + `base_version` atau `updated_at` untuk cegah *lost update*!).
   - Backend menentukan mode simpan secara **authoritative** berdasarkan role/permission user:
     - **Direct Save (`mode: "applied"`):** hanya untuk user dengan **`admin` global** (atau permission baru `metadata:direct_save` bila Anda tambahkan ke seed `admin`). Perubahan langsung diterapkan dalam satu transaksi DB, memicu propagasi PII bila klasifikasi berubah, dan menulis `audit_logs` (`action = "asset.direct_edit"`).
     - **Approval Required (`mode: "pending_approval"`):** untuk role lain yang punya `metadata:write` di domain aset (mis. `data_engineer`, `custodian`, `data_steward`, `data_owner`). Sistem membuat tiket `approval_requests` (2-tahap `data_steward` → `data_owner`, mendukung tipe baru `asset_metadata_edit` sehingga satu tombol **Simpan Perubahan** membungkus seluruh perubahan dalam 1 tiket bersih!), mengembalikan `{mode: "pending_approval", approval_request_id}`.
   - Return info `can_direct_save: boolean` di `GET /api/v1/catalog/assets/{id}` agar tombol UI bisa menampilkan label akurat: **`Simpan Perubahan`** (direct save) atau **`Simpan & Ajukan Approval`**.
   - Terapkan `base_updated_at` / versi agar dua editor bersamaan tidak saling menimpa (`409 conflict`).

## 6. Data Profiling & Quality Assertions Dasar (Skema Ringan + Menu `/quality`)
Tambahkan fondasi **Quality** ringan agar menu sidebar `Quality` mulai berfungsi:
1. Migrasi `backend/db/migrations/00007_fase3_quality_and_edits.sql`:
   - `asset_profiles`: `id UUID PK`, `asset_id REFERENCES catalog_assets(id) ON DELETE CASCADE`, `row_count BIGINT`, `size_bytes BIGINT NULL`, `column_stats JSONB`, `profiled_at TIMESTAMPTZ`.
   - `quality_assertions`: `id UUID PK`, `asset_id REFERENCES catalog_assets(id) ON DELETE CASCADE`, `column_name TEXT NULL`, `assertion_type TEXT` (`freshness` | `row_count_min` | `not_null` | `unique` | `schema_drift` | `custom`), `name TEXT`, `config JSONB`, `status TEXT` (`pass` | `fail` | `warn` | `unknown`), `last_result JSONB`, `last_run_at TIMESTAMPTZ NULL`, `created_by UUID NULL`, `created_at`.
   - Perbarui constraint/check `approval_requests.request_type` (bila ada) untuk mendukung `asset_metadata_edit`, serta kolom `edit_version INT NOT NULL DEFAULT 1` pada `catalog_assets` (untuk optimistic locking inline edit).
2. Integrasi dbt `test` di `dbt_parser.py` (opsional ringan dari `manifest.json` + `run_results.json`): bila ada node `resource_type == 'test'` yang menempel ke model/kolom, simpan ke `quality_assertions` (atau kirim lewat ingestion facet opsional).
3. Endpoint read/write dasar:
   - `GET /api/v1/quality/assertions` (filter `domain`, `status`, `asset_id`, scoped by `metadata:read`)
   - `GET /api/v1/quality/summary` (`total`, `pass`, `fail`, `warn`, `unknown`, `pass_rate_pct`)
   - `POST /api/v1/quality/assertions` (`metadata:write` di domain aset)
4. **Aktifkan menu `/quality`**: ringkasan *pass rate*, filter status/domain, tabel daftar assertions, dan tampilkan indikator singkat status kualitas pada halaman detail aset.

## 7. Kontrak & Verifikasi Penuh di Docker (Exit Criteria)
1. Sinkronkan `api/ingestion-schema.json` (+ copy embed Go), `api/openapi.yaml`, `sqlc generate`, dan `frontend: npm run generate:api`.
2. `docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build` berjalan bersih: migrasi `00007` sukses, semua container *healthy*.
3. **Backend tests** (`internal/integration/`):
   - `GET /api/v1/catalog/assets/{id}/impact` (level tabel & level kolom, domain scoping RBAC, jumlah `pii_impacted_count`).
   - Rekonsiliasi propagasi PII otomatis saat ingest `lineage_edges` baru dan pembersihan `propagated` saat `manual` hulu dihapus.
   - `POST /api/v1/catalog/assets/{id}/edits`: `admin@` langsung tersimpan (`mode: applied` + `audit_logs`); `engineer@` masuk antrean approval (`mode: pending_approval`, lalu di-approve `steward@` → `owner@` sampai ter-apply!); `viewer@`/`norole@` → `403`; stale `edit_version` → `409`.
   - Endpoint `/quality/assertions` & `/quality/summary` scoped by domain.
4. **Worker tests (`pytest`):**
   - `sql_lineage.py` berbasis **`sqlglot`**: uji CTE, alias, `JOIN`, `UNION`, subquery `FROM`, dan disambiguasi schema ganda.
   - `query_history_parser.py`: uji `query_history.jsonl` (CTAS/INSERT/MERGE) menghasilkan table & column edges valid terhadap `api/ingestion-schema.json`.
   - Uji urutan topologis multi-batch sehingga `column_edges` tidak hilang.
5. **Frontend checks:** `npm run lint`, `npx tsc --noEmit`, dan `npm run build` sukses tanpa error.
6. **Smoke UI manual:** cek posisi search bar di `/discover`, buka `/lineage` (React Flow + Impact Analysis), uji edit inline di `/discover/assets/:id` sebagai `admin@` (langsung tersimpan) dan `engineer@` (muncul tombol *Simpan & Ajukan Approval* → masuk `/approvals`), serta buka `/quality`.
7. Perbarui **`MEMORY.md`** (§1, §13, dan bagian `FASE 3`) serta **`README.md`**.
