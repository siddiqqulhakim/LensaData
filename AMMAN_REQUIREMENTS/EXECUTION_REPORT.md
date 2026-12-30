# LensaData AMMAN Requirements — Execution Report (Milestones M0–M3)

**Tanggal eksekusi:** 2026-12-30  
**Branch aktif:** `master`  
**Cakupan:** Milestone **M0, M1, M2, dan M3** (M4 SSO/OIDC & M5 RBAC Segregation sengaja ditunda sesuai instruksi).

---

## 1. Ringkasan Status & Commit per Milestone

| Milestone | Fokus Deliverable | Status | Commit Hash | Migrasi DB |
|---|---|---|---|---|
| **M0** | Semantic Views, Security Info (`grants`, `is_secure`, `owner_role`) & Policy Applied (`POLICY_REFERENCES`) | **DONE** | `514abfd` | `00021_semantic_views_and_security.sql` |
| **M1** | Safe Sample Data Preview (opt-in + defense-in-depth redaction) & Sample Queries (pushdown + CRUD) | **DONE** | `15f8a8d` | `00022_sample_data_and_queries.sql` |
| **M2** | Materialisasi `DQ_CURRENT_SCORE` (dari dbt + backfill) & Multi-Source Lineage Provenance (`edge_sources[]`) | **DONE** | `526b27e` | `00023_dq_current_score.sql` |
| **M3** | Snowflake Internal Marketplace Data Products (read-only storefront, 6 komponen, DTO aman, consumer mode) | **DONE** | `567abd3` | `00024_data_products_marketplace.sql` |
| **M4** | Snowflake SSO / OIDC Auth | **SKIPPED (Deferred)** | — | — |
| **M5** | RBAC Segregation 5 Persona | **SKIPPED (Deferred)** | — | — |

---

## 2. Daftar Migrasi yang Ditambahkan & Diterapkan

Seluruh migrasi dijalankan secara berurutan & idempotent melalui container `lensadata-migrate` (Goose) terhadap Postgres Docker (`paradedb/paradedb:0.28.4-pg17`) serta seluruh tabel baru telah terdaftar di `NukeAssetsTx` (`backend/internal/httpapi/nuke.go`) dan terverifikasi lewat `TestNukeAssetsTx_Rollback`:

1. **`backend/db/migrations/00021_semantic_views_and_security.sql`** *(Applied)*
   - Tabel baru: `asset_policies`, `asset_grants`.
   - Kolom baru: `catalog_assets.is_secure`, `catalog_assets.snowflake_owner_role`, `catalog_columns.is_masked`.
2. **`backend/db/migrations/00022_sample_data_and_queries.sql`** *(Applied)*
   - Tabel baru: `asset_sample_data`, `asset_sample_queries`.
3. **`backend/db/migrations/00023_dq_current_score.sql`** *(Applied)*
   - Tabel baru: `dq_current_score` + backfill otomatis dari `quality_assertions` existing (**412** baris ter-backfill untuk **90** aset dari **1.252** assertions dbt existing).
   - Skrip referensi opsional (tidak dieksekusi): `prompts/snowflake_dq_current_score.sql`.
4. **`backend/db/migrations/00024_data_products_marketplace.sql`** *(Applied)*
   - Tabel baru: `data_products` (termasuk indeks trgm & ParadeDB BM25), `data_product_assets`, `data_product_queries`.

---

## 3. Hasil Verification Gate Terakhir (Docker — Post-M3)

Semua gate dijalankan bersih di dalam Docker container terhadap stack aktif:

### 3.1 Python Worker (`lensadata-worker-test`)
- Perintah: `docker build -f worker/Dockerfile --target test -t lensadata-worker-test . && docker run --rm lensadata-worker-test`
- Hasil: **`100 passed in 10.47s`**
  - Seluruh test Fase 4D–4F (`snowflake_checkpoint.py`, `SNOWFLAKE.CORE.GET_LINEAGE`, `ACCESS_HISTORY` pushdown + watermarks) tetap lulus 100%.
  - Test baru yang ditambahkan & lulus: `test_m0_semantic_security.py`, `test_m1_sample_data.py`, `test_m2_dq_scores.py`, `test_m3_marketplace.py`.

### 3.2 Go Backend (`lensadata-backend-test` pada network `lensadata_default`)
- Perintah: `go vet ./... && go test -count=1 ./...`
- Hasil: **ALL PASS**
  - `ok lensadata/backend/internal/auth 0.004s`
  - `ok lensadata/backend/internal/authz 0.005s`
  - `ok lensadata/backend/internal/config 0.004s`
  - `ok lensadata/backend/internal/integration 8.665s` (termasuk `TestM0_SemanticViewSecurityAndPolicies`, `TestM1_SampleDataAndSampleQueries`, `TestM2_DqCurrentScoreAndLineageProvenance`, `TestM3_SnowflakeMarketplaceDataProducts`, `TestFase4F_HistoryWatermarks`, dan `TestNukeAssetsTx_Rollback`)
  - `ok lensadata/backend/internal/jobs 0.004s`
  - `ok lensadata/backend/internal/secrets 0.003s`

### 3.3 React Frontend (`lensadata-frontend-test`)
- Perintah: `npm run lint && npx tsc --noEmit && npm run build`
- Hasil: **PASS**
  - ESLint: **`0 errors`** (11 pre-existing `react-refresh/only-export-components` warnings)
  - TypeScript (`tsc --noEmit`): **0 errors**
  - Vite production build: **`✓ built in 4.20s`** (`1772 modules transformed`)
- Static guardrails:
  - Native `<select>` tags di `frontend/src`: **`0`** (seluruh dropdown memakai `SelectMenu`)
  - Penggunaan `dangerouslySetInnerHTML`: **`0`** (deskripsi listing dirender via `SafeMarkdown` React nodes)
  - Dual schema sync (`api/ingestion-schema.json` === `backend/internal/httpapi/schema/ingestion-schema.json`): **Identical SHA-256**

---

## 4. Validasi Live Snowflake (Read-Only)

Dilakukan validasi read-only melalui API LensaData terhadap akun Snowflake uji (`ce72134.ap-southeast-3.aws`, database `DEV_ENT_AMMAN_DATA`, service baru `sf_test_amman`, tanpa mengubah service `amman_snowflake` yang sudah ada dan tanpa mencetak kredensial maupun isi baris data):

1. **Test Connection & Capability Probes (`POST /api/v1/services/test`):**
   - Koneksi sukses (`Snowflake 10.44.109`, warehouse `COMPUTE_WH`).
   - Capability probes lulus: `constraints_accessible=true`, `get_ddl_accessible=true`, `tag_references_accessible=true`, `object_dependencies=true`, `semantic_views_accessible=true`, `policy_references_accessible=true`, `grants_accessible=true`, `internal_marketplace_accessible=true`.
2. **End-to-End Ingestion Run (`sf-9afcc97a-e574-4eca-a497-7a0212fcae89`, status `completed`, 57s):**
   - Seluruh 14 fase stateful selesai (`tables`, `semantic_views`, `columns`, `constraints_ddl`, `tags`, `policies`, `grants`, `sample_data`, `sample_queries`, `object_dependencies`, `marketplace_listings`, `extract`, `send`, `finalize`).
   - **M0:** 32 aset (termasuk 1 `SECURE VIEW`), 290 kolom, 18 tag, **4 policy refs** (`ROW_ACCESS_POLICY` pada `tbl_dp_f_operation_haul`, `MASKING_POLICY` pada `tbl_dp_f_operation_maintenance.cost`, serta `MASKING_POLICY` pada `tbl_dp_operator_employee.ah_name` & `employee_id`), dan **109 grants**.
   - **M1:** 20 aset ter-sample (dibatasi `sample_max_assets=20`, `sample_rows=5`) & 31 starter queries; verifikasi API `/sample-data` membuktikan redaction PII/masked berjalan otomatis (`tbl_dp_f_operation_maintenance` me-redact kolom `cost`; `tbl_dp_operator_employee` me-redact seluruh 11 kolom sensitif tanpa menarik data mentah; 100% nilai sensitif berstatus `[REDACTED]`).
   - **M2:** Backfill migrasi `00023` mematerialisasi **412** baris `dq_current_score` di **90** aset (`dq_score_avg_pct = 97.53%`); graf lineage live mengembalikan provenance gabungan `edge_sources: ["snowflake_ddl", "snowflake_dependency"]` beserta `lineage_meta.account_usage_latency_note`.
   - **M3:** Endpoint `/api/v1/marketplace/products` merespons `200 OK` untuk `admin@` maupun `norole@` (saat ini `0` produk karena belum ada Organizational Listing yang dipublikasikan pada akun uji tersebut, dan `fallback_tag_data_product=false` dihormati sesuai spesifikasi terkunci).

---

## 5. Daftar Verifikasi Manual yang Masih Perlu Dilakukan Manusia

1. **Snowflake Organizational Listings (M3 Live End-to-End):**
   - Publikasikan minimal 1 Organizational Listing (dengan Share + `manifest_yaml` berisi `usage_examples`, `categories`, `business_needs`) di Snowflake Internal Marketplace, lalu jalankan ulang ingestion pada service Snowflake untuk memverifikasi tampilan storefront `/marketplace` & `/marketplace/:slug/*` dengan data listing nyata (atau aktifkan secara eksplisit `fallback_tag_data_product=true` pada lingkungan trial single-account bila ingin menguji pengelompokan via Snowflake `TAG_DATA_PRODUCT`).
2. **Snowflake Semantic View (M0 Live End-to-End):**
   - Akun uji `DEV_ENT_AMMAN_DATA` mendukung `SHOW SEMANTIC VIEWS` (`semantic_views_accessible=true`), namun saat validasi belum terdapat objek `SEMANTIC VIEW` di dalamnya. Buat 1 `SEMANTIC VIEW` uji lalu re-ingest untuk memverifikasi panel struktur Semantic View & edge `snowflake_semantic_view` di UI.
3. **Verifikasi Visual UI (Light & Dark Mode):**
   - Buka `http://localhost:3000` dan inspeksi visual halaman baru/diperbarui:
     - `/table/:fqn/security`, `/table/:fqn/sample-data`, sub-tab `Sample Queries` di `/table/:fqn/sql`
     - `/quality` (tab `Current Scores (DQ_CURRENT_SCORE)` & `Assertions`) dan Governance Scorecard di `/dashboard`
     - `/table/:fqn/lineage` (provenance badges `edge_sources[]`, filter `All`/`dbt`/`Snowflake`, banner latency `ACCOUNT_USAGE`)
     - `/marketplace` & `/marketplace/:slug/*` (cek login sebagai `norole@lensadata.local` untuk memastikan `consumerMode` menyembunyikan tautan catalog dan tetap dapat melihat 6 komponen produk publik).
4. **Privilege Produksi Least-Privilege:**
   - Pada akun produksi, pastikan service role non-`ACCOUNTADMIN` memiliki `IMPORTED PRIVILEGES ON DATABASE SNOWFLAKE` (untuk `POLICY_REFERENCES`, `GRANTS_TO_ROLES`, `OBJECT_DEPENDENCIES`, `QUERY_HISTORY`, `ACCESS_HISTORY`) serta privilege read-only untuk `SHOW AVAILABLE LISTINGS` / `SHOW LISTINGS`.
5. **Milestone M4 & M5 (Ditunda):**
   - Jangan rilis ke produksi sebelum **M4 (Snowflake SSO / OIDC Auth)** dan **M5 (RBAC Segregation 5 Persona + `APP_ENV=production`)** dikerjakan dan diverifikasi.
