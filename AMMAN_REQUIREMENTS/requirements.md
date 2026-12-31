# AMMAN Requirements — Gap Analysis & Detailed Milestone Plan

> Dokumen ini memetakan **10 kebutuhan stakeholder** terhadap kondisi aktual codebase
> **LensaData** (terverifikasi terhadap `README.md`, `MEMORY.md`, migrasi `00001–00020`,
> `backend/internal/httpapi/routes.go`, `backend/internal/httpapi/catalog.go`,
> `backend/internal/httpapi/governance.go`, `backend/internal/httpapi/fase3.go`,
> `backend/internal/httpapi/services.go`, `backend/db/migrations/00003_seed_rbac.sql`,
> `frontend/src/App.tsx`, `frontend/src/components/layout.tsx`,
> `frontend/src/pages/asset-detail.tsx`, `worker/src/metadata_worker/snowflake_extractor.py`,
> `worker/src/metadata_worker/snowflake_checkpoint.py`, serta
> `prompts/snowflake_enterprise_setup_lensadata (4).sql`).
>
> **Cakupan:** Seluruh gap — baik yang **belum ada** maupun yang masih **parsial** —
> dijabarkan hingga tingkat skema database, worker extractor, API/OpenAPI, frontend UI,
> keamanan, pengujian, dan Definition of Done (DoD).

---

## 1. Ringkasan Kebutuhan, Status Terverifikasi & Pemetaan Gap

### 1.1 Matriks 10 Kebutuhan Stakeholder

| # | Kebutuhan | Status Aktual | Yang Sudah Ada di Codebase | Gap yang Masih Terbuka (Penuh / Parsial) | Milestone |
|---|---|---|---|---|---|
| 1 | Snowflake Data Product Marketplace | **Belum ada** | Hanya metadata teks `meta->>'data_product'` untuk filter Explore (`00009`), plus tag `SCH_GOVERNANCE.TAG_DATA_PRODUCT` di skrip setup Snowflake. Route `/marketplace` dihapus di Fase 3.8. | Belum ada entitas/tabel Data Product, API Marketplace, katalog produk terkurasi, workflow publish, maupun UI `/marketplace`. | **M3** |
| 2 | Setiap Data Product memiliki: DQ metrics, data lineage, sample query, data definition, data dictionary, sample data | **Parsial (di level aset, bukan produk)** | Per-aset sudah ada dari **dbt ingestion**: deskripsi/definisi (`catalog_assets.description`), data dictionary kolom (`catalog_columns` + glossary), lineage (`lineage_edges` + `lineage_column_edges`), DQ test (`quality_assertions`), dan properti model (`meta.dbt`). | Belum ada agregasi per Data Product; DQ belum dimaterialisasi ke tabel **`DQ_CURRENT_SCORE`**; belum ada **sample query** (yang ada baru `raw_code`/`compiled_code`/DDL) dan belum ada **sample data**. | **M1, M2, M3** |
| 3 | Data Product Marketplace dapat diakses semua user | **Belum ada** | Semua user terautentikasi bisa hit `/api/v1/me` (default-deny untuk fitur lain). | Belum ada permission `marketplace:read`, belum ada route/endpoint publik internal bagi user login (termasuk `business_user`/`viewer`/user baru SSO), dan belum ada filter visibilitas (`public` vs `restricted`) serta proteksi PII. | **M3, M5** |
| 4 | Snowflake Catalog untuk semua objek (Tables, Views, Semantic View, Tags, Dynamic Tables) | **Parsial** | `snowflake_extractor.py` sudah mengekstrak `BASE TABLE`, `VIEW`, `MATERIALIZED VIEW`, `DYNAMIC TABLE` (`SHOW DYNAMIC TABLES`), constraints PK/FK, `GET_DDL`, dan object tags (`TAG_REFERENCES` + fallback `ACCOUNT_USAGE.TAG_REFERENCES`). | **Semantic View belum didukung** (ekstraksi, tipe aset, metadata dimensi/fakta/metric, relasi sumber, badge UI). *Gap tambahan opsional:* objek pendukung (Stage, Stream, Task, Procedure, Function, File Format, Sequence) belum diekstrak bila cakupan "all objects" diperluas. | **M0** |
| 5 | Snowflake Catalog memiliki: DQ metrics, lineage, sample query, data definition, data dictionary, sample data, Security Info, Policy Applied | **Parsial** | **DQ (dari dbt ingestion)**, definition, dictionary (kolom + PK/FK + tags + glossary), lineage (dbt + Snowflake), DDL, properti dbt (`meta.dbt`), dan profiling stats (`asset_profiles`) sudah ada. Di skrip setup Snowflake sudah tersedia `MP_MASK_*`, `RAP_BY_SITE`, `AP_MIN_GROUP_5`, dan `VW_SEC_EXECUTIVE_SUMMARY`. | Belum ada: **(a) Security Information** (grants/privileges, secure view flag, owner role Snowflake), **(b) Policy Applied** (Masking/Row Access/Aggregation/Projection/Tag-based policy dari `POLICY_REFERENCES`), **(c) Sample Query**, **(d) Sample Data**, dan **(e) materialisasi skor DQ dbt ke tabel `DQ_CURRENT_SCORE`**. | **M0, M1, M2** |
| 6 | Snowflake Catalog hanya dapat diakses Data Owner, Data Steward, Developers, dan Admin | **Belum terpenuhi (Parsial di RBAC)** | `catalogScopeFor` di `catalog.go` sudah membatasi akses berdasarkan permission `metadata:read` (global atau domain-scoped) dan default-deny untuk `norole@`. | Role **`viewer` masih memiliki `metadata:read` global** ([00003_seed_rbac.sql](file:///C:/Users/msid9228/IdeaProjects/LensaData/backend/db/migrations/00003_seed_rbac.sql)), sehingga Business User / Viewer tetap dapat mengakses seluruh `/api/v1/catalog/*`, `/explore`, dan `/table/:fqn/*`. | **M5** |
| 7 | Data Lineage di Snowflake | **Hampir selesai (Parsial ringan)** | Sudah lengkap sejak Fase 4B–4F (`00014`, `00018–00020`): **(1) DDL lineage (`sqlglot`)** untuk `VIEW`/`MATERIALIZED VIEW`/`DYNAMIC TABLE`, **(2) `OBJECT_DEPENDENCIES`**, **(3) `SNOWFLAKE.CORE.GET_LINEAGE`** (opt-in table + column, checkpointed, Fase 4E), **(4) `QUERY_HISTORY`** (schema-aware `sqlglot`, prefilter + `QUALIFY` dedupe `QUERY_PARAMETERIZED_HASH`, incremental watermark, folded ke parent run, Fase 4F), **(5) `ACCESS_HISTORY` native table + column lineage** (opt-in, stateful cursor + watermark, `transform=Native`, Fase 4F), serta tmp filtering (`_is_tmp_name`). | Gap parsial tersisa: **(a) lineage `SEMANTIC VIEW` → tabel sumber** (`snowflake_semantic_view`), **(b) fallback penanganan ramah `SECURE VIEW`** saat `GET_DDL` ditolak privilege, **(c) `edge_sources[]` array provenance** (saat ini `catalog.go` hanya menyimpan 1 winning `edge_source`) + filter sumber & tooltip latency `ACCOUNT_USAGE` di UI `lineage-flow.tsx`. | **M0, M2** |
| 8 | Data Quality Metrics disimpan di tabel `DQ_CURRENT_SCORE` | **Parsial (source dbt sudah jalan, tabel belum ada)** | **DQ ingestion dari dbt sudah aktif** dan mengisi `quality_assertions` (detail per test, dimensi, severity, status, `run_results`). Di skrip `prompts/snowflake_enterprise_setup_lensadata (4).sql` juga ada `DBT_TEST__AUDIT.DQ_MODEL_SCORES` (opsional/contoh) dan `SCH_ML_AI.SP_RUN_QUICK_DQ_CHECK()`. | Belum ada tabel **`DQ_CURRENT_SCORE`** (di Postgres, serta opsional mirror/view di Snowflake bila dibutuhkan konsumen SQL Snowflake). Skor terkini per aset & per dimensi masih dihitung on-the-fly dari `quality_assertions` dan belum dimaterialisasi otomatis saat dbt ingestion selesai. | **M2** |
| 9 | Login aplikasi menggunakan Snowflake SSO | **Belum ada** | Kolom `users.oidc_subject` sudah ada di DB; dev login fail-closed (`APP_ENV=development`); `/api/v1/auth/callback` terdaftar di `routes.go` namun selalu mengembalikan `404`. | Belum ada integrasi OIDC/SAML SSO (login redirect, callback token validation JWKS/PKCE, auto-provisioning default-deny, single logout, konfigurasi env, serta UI tombol SSO di `/login`). | **M4** |
| 10 | Segregasi akses Business User / Data Owner / Data Steward / Developers / Admin | **Sebagian besar (Parsial)** | Sistem RBAC data-driven sudah solid (`users`, `roles`, `permissions`, `role_permissions`, `user_role_bindings`), `authz.Can()` domain-scoped, anti-lockout admin global, dan aturan inline edit per role (`data_owner`/`admin` direct save vs `data_steward`/`data_engineer`/`custodian` approval). | Gap parsial tersisa: **(a) belum ada role/pemetaan `business_user`**, **(b) belum ada pemisahan permission `marketplace:read` vs `catalog:read`/`metadata:read`**, **(c) belum ada penamaan/konsolidasi jelas `developer` vs `data_engineer`/`custodian`**, **(d) sidebar & route guard frontend** belum memisahkan persona Business User vs Catalog, **(e) belum ada matriks test RBAC 5 persona × seluruh endpoint**. | **M5** |

### 1.2 Koreksi Fakta terhadap Draft Sebelumnya

Beberapa catatan di draft awal dokumen ini perlu diluruskan berdasarkan verifikasi kode aktual:

1. **Lineage native Snowflake sudah jauh lebih lengkap sejak Fase 4D–4F:** `snowflake_extractor.py` sudah memiliki `OBJECT_DEPENDENCIES` (`00014`), stateful async ingestion + checkpoint (`00018`), `SNOWFLAKE.CORE.GET_LINEAGE` + query-history folding + tmp cleanup (`00019`), serta `ACCESS_HISTORY` native column-level lineage + schema-aware `sqlglot` + prefilter/`QUALIFY` + incremental watermarks (`00020`). **Jangan bangun ulang `ACCESS_HISTORY` di M2!** Gap lineage tersisa hanyalah `SEMANTIC VIEW → source tables`, penanganan ramah `SECURE VIEW`, dan `edge_sources[]` multi-source provenance di API/UI.
2. **Prosedur `SP_RUN_QUICK_DQ_CHECK()` berada di schema `SCH_ML_AI`**, bukan `SCH_GOVERNANCE`, dan saat ini menulis ke tabel `DBT_TEST__AUDIT.DQ_MODEL_SCORES` (bukan `DQ_CURRENT_SCORE`).
3. **Skrip setup Snowflake sudah menyediakan objek keamanan** di `SCH_GOVERNANCE` (`TAG_DATA_PRODUCT`, `MP_MASK_PII_NAME`, `MP_MASK_EMPLOYEE_ID`, `MP_MASK_COST_AMOUNT`, `RAP_BY_SITE`, `AP_MIN_GROUP_5`) yang dapat langsung dipakai sebagai data uji nyata untuk M0 & M1.
4. **Migrasi existing sudah sampai `00020_lineage_history_watermarks.sql`** (`00018` stateful progress, `00019` tmp cleanup & legacy query_history run cleanup, `00020` lineage history watermarks), sehingga migrasi baru M0–M5 **WAJIB dimulai dari `00021` s.d. `00026`**.
5. **Pembagian sumber kebenaran (*Source of Truth*) dbt vs Snowflake:** sesuai arahan stakeholder, **Data Quality (DQ), lineage dbt, dan properti model** (`description`, `meta.dbt`, `data_domain`, `data_owner`, `data_product`, `raw_code`/`compiled_code`) **diisi lewat dbt ingestion** (sudah berjalan). **Snowflake ingestion** bersifat *melengkapi* (Zero Data Loss Merge): objek fisik (`TABLE`/`VIEW`/`DYNAMIC TABLE`/`SEMANTIC VIEW`), DDL, PK/FK, object tags, Security Info & Policy Applied, grants, sample data/queries, serta native lineage untuk objek non-dbt (`OBJECT_DEPENDENCIES`, `GET_LINEAGE`, `QUERY_HISTORY`, `ACCESS_HISTORY`, `SEMANTIC VIEW`).
6. **Eksekusi Snowflake sudah Async Stateful (`2h` timeout):** `SnowflakeIngestWorker` (`backend/internal/jobs/snowflake_ingest.go`) memulai run secara async (`202`) dan melakukan polling `/internal/ingest-status/{run_id}` dengan default `SNOWFLAKE_JOB_TIMEOUT=2h` serta checkpoint per fase di `worker/src/metadata_worker/snowflake_checkpoint.py`. Seluruh fase baru M0–M3 wajib terintegrasi ke checkpoint tersebut dan menjaga trailing `finalize: true` event di paling akhir.

---

## 2. Arsitektur Urutan Milestone & Dependensi

Sesuai prioritas pengiriman, seluruh fitur **Data, Catalog, DQ, Lineage, dan Marketplace (M0–M3)**
dikerjakan dan diuji lebih dulu menggunakan **dev-mode login + RBAC existing**, sehingga tim tidak
terblokir proses registrasi IdP / Snowflake SSO. **SSO/OIDC dan RBAC segregasi (M4–M5)** ditempatkan
sebagai **milestone penutup (hardening sebelum rilis produksi)**.

```mermaid
flowchart LR
    M0["M0: Semantic View & Security/Policy (#4, #5, #7)"]
    M1["M1: Sample Data & Sample Queries (#2, #5)"]
    M2["M2: DQ_CURRENT_SCORE & Lineage Hardening (#2, #5, #7, #8)"]
    M3["M3: Data Product Marketplace (#1, #2, #3)"]
    M4["M4: Snowflake SSO / OIDC Auth (#9)"]
    M5["M5: RBAC & Segregasi 5 Persona (#6, #10)"]

    M0 --> M1
    M0 --> M2
    M1 --> M3
    M2 --> M3
    M3 --> M4
    M4 --> M5
```

> **Guardrail agar pemindahan Auth & RBAC ke akhir tidak memicu refactor besar:**
> - **M0–M2** memakai guard existing (`metadata:read` / `metadata:write` / `admin:manage`).
> - **M3 (Marketplace)** sejak awal memisahkan DTO `MarketplaceProductDetail` dari `CatalogAssetDetail` (tidak pernah mengekspos `ddl`, `raw_code`, `grants`, internal warnings) dan memakai redaction PII pada Sample Data. Selama M3 belum masuk M5, endpoint `/api/v1/marketplace/*` cukup dijaga sesi login (`authMW.Require`), sehingga `viewer@`/`norole@` sudah dapat mengujinya langsung.
> - **Jangan rilis ke produksi** sebelum **M4 (SSO/OIDC)** dan **M5 (RBAC Segregation)** selesai serta `APP_ENV=production` diaktifkan.

| Milestone | Fokus | Kebutuhan Terkait | Migrasi DB | Estimasi (1 dev) |
|---|---|---|---|---|
| **M0** | Semantic View, Security Info & Policy Applied (**DONE**) | #4 (penuh), #5 (parsial), #7 (parsial) | `00021_semantic_views_and_security.sql` | 5–7 hari kerja |
| **M1** | Sample Data, Sample Queries & Safe Preview (**DONE**) | #2 (parsial), #5 (parsial) | `00022_sample_data_and_queries.sql` | 4–6 hari kerja |
| **M2** | `DQ_CURRENT_SCORE` (dari dbt) & Lineage Provenance Polish (**DONE**) | #2 (parsial), #5 (parsial), #7 (penuh), #8 (penuh) | `00023_dq_current_score.sql` | 2–4 hari kerja |
| **M3** | Snowflake Data Product Marketplace (**DONE**) | #1 (penuh), #2 (penuh), #3 (penuh) | `00024_data_products_marketplace.sql` | 6–8 hari kerja |
| **M4** | Snowflake SSO / OIDC Auth & Hardening Sesi (**DONE** — mock OIDC verified, live IdP runbook ready) | #9 (penuh) | `00025_auth_oidc_sessions.sql` | 4–6 hari kerja |
| **M5** | RBAC & Segregasi Akses 5 Persona + Audit *(Akhir)* | #6 (penuh), #10 (penuh) | `00026_rbac_marketplace_segregation.sql` | 3–5 hari kerja |
| **Total** | Seluruh gap penuh & parsial | #1–#10 | 6 migrasi (`00021–00026`) | **24–36 hari kerja** |

---

## 3. Milestone 0 — Snowflake Catalog Object Completeness: Semantic View, Security Info & Policy Applied (Kebutuhan #4, #5, #7 parsial)

### 3.1 Gap yang Ditutup
- **#4 Parsial:** `SEMANTIC VIEW` belum diekstrak, belum punya tipe aset, metadata terstruktur, maupun UI.
- **#5 Parsial:** Belum ada **Security Information** (owner role Snowflake, secure flag, grants/privileges) dan **Policy Applied** (Masking Policy, Row Access Policy, Aggregation Policy, Projection Policy, Tag-based masking policy).
- **#7 Parsial:** Lineage `SEMANTIC VIEW → source tables/views` belum ada; penanganan `SECURE VIEW` saat `GET_DDL` gagal perlu di-upgrade agar tidak terlihat error mentah.

### 3.2 Deliverable Teknis

#### A. Database (`00021_semantic_views_and_security.sql`)
- Tabel terstruktur untuk policy (agar mudah difilter/dicari lintas aset & diaudit, bukan hanya terkubur di JSONB):
  - `asset_policies`:
    - `id UUID PK`, `asset_id UUID FK → catalog_assets(id) ON DELETE CASCADE`
    - `policy_name TEXT`, `policy_db TEXT`, `policy_schema TEXT`, `policy_fqn TEXT`
    - `policy_kind TEXT` (`MASKING_POLICY|ROW_ACCESS_POLICY|AGGREGATION_POLICY|PROJECTION_POLICY|PRIVACY_POLICY|OTHER`)
    - `ref_column_name TEXT NULL` (NULL untuk table-level policy seperti Row Access/Aggregation)
    - `ref_arg_column_names TEXT[] NOT NULL DEFAULT '{}'`
    - `tag_name TEXT NULL`, `tag_value TEXT NULL`, `tag_db TEXT NULL`, `tag_schema TEXT NULL` (untuk tag-based policy)
    - `policy_status TEXT` (`ACTIVE|INACTIVE|UNKNOWN`)
    - `body_excerpt TEXT NULL` (opsional potongan definisi policy, max 8 KB)
    - `source TEXT NOT NULL DEFAULT 'snowflake'`, `last_seen_run_id TEXT NULL`, `updated_at TIMESTAMPTZ`
    - Unique index: `(asset_id, policy_fqn, policy_kind, COALESCE(ref_column_name, ''))`
    - Index: `(policy_kind)`, `(asset_id)`, `(policy_fqn)`
  - `asset_grants` (ringkasan privileges/security info per aset):
    - `id UUID PK`, `asset_id UUID FK → catalog_assets(id) ON DELETE CASCADE`
    - `grantee_name TEXT`, `grantee_type TEXT` (`ROLE|DATABASE_ROLE|USER`)
    - `privilege TEXT` (`SELECT|INSERT|UPDATE|DELETE|OWNERSHIP|REFERENCES|APPLY|...`)
    - `grant_option BOOLEAN`, `granted_by TEXT NULL`, `last_seen_run_id TEXT NULL`, `updated_at TIMESTAMPTZ`
    - Unique index: `(asset_id, grantee_name, grantee_type, privilege)`
- Tambah kolom di `catalog_assets`:
  - `is_secure BOOLEAN NOT NULL DEFAULT FALSE` (untuk `SECURE VIEW` / secure object).
  - `snowflake_owner_role TEXT NULL` (kolom `TABLE_OWNER` dari `INFORMATION_SCHEMA.TABLES`).
- Tambah kolom di `catalog_columns`:
  - `is_masked BOOLEAN NOT NULL DEFAULT FALSE` (denormalized flag cepat untuk badge UI & gate sample data di M1).
- Update `nuke.go` agar ikut mengosongkan `asset_policies` dan `asset_grants`.

#### B. Worker Extractor (`worker/src/metadata_worker/snowflake_extractor.py`)
1. **Toggle baru di `connection_config` (non-secret):**
   - `include_semantic_views: true`
   - `include_policies: true`
   - `include_grants: true`
   - `include_extended_objects: false` (opsional backlog: stage/stream/task/procedure/function/file_format).
2. **Ekstraksi Semantic Views:**
   - Per database dalam `databases_include`: jalankan `SHOW SEMANTIC VIEWS IN DATABASE <db>`. (Bila privilege/versi Snowflake tidak mendukung → catat warning terstruktur, jangan gagalkan seluruh run.)
   - Untuk setiap semantic view: ambil detail lewat `DESCRIBE SEMANTIC VIEW <fqn>` dan `GET_DDL('SEMANTIC VIEW', '<fqn>')` (best-effort).
   - Parse struktur ke `meta.snowflake.semantic_view`:
     - `logical_tables[]` (nama, base_table FQN, primary_key, synonyms)
     - `dimensions[]` (nama, expr, data_type, comment)
     - `facts[]` (nama, expr, data_type, comment)
     - `metrics[]` (nama, expr, comment, filter)
     - `relationships[]` (from_table, to_table, join_key)
     - `source_tables[]` (daftar FQN base tables/views)
   - Set `asset_type = 'semantic_view'`, `table_type = 'SEMANTIC VIEW'`.
   - Bangun **lineage edge** `source_table → semantic_view` dengan `edge_source = 'snowflake_semantic_view'`.
   - Kolom/item semantic view (dimensions, facts, metrics) dipetakan ke `catalog_columns` dengan `meta.semantic_role` (`dimension|fact|metric`) sehingga otomatis terindeks search & Data Dictionary.
3. **Ekstraksi Security Info & Policy Applied:**
   - Ambil `TABLE_OWNER`, `IS_TRANSIENT`, `IS_SECURE` (dari `SHOW VIEWS` kolom `is_secure` untuk mendeteksi `VW_SEC_EXECUTIVE_SUMMARY`, serta `INFORMATION_SCHEMA.TABLES`).
   - Query `SNOWFLAKE.ACCOUNT_USAGE.POLICY_REFERENCES` (difilter `REF_DATABASE_NAME IN (...)` dan `REF_ENTITY_DOMAIN IN ('TABLE','VIEW')`, fallback ke `TABLE(<db>.INFORMATION_SCHEMA.POLICY_REFERENCES(REF_ENTITY_NAME=>'<fqn>', REF_ENTITY_DOMAIN=>'TABLE'))` bila `ACCOUNT_USAGE` tidak dapat diakses).
   - Normalisasi policy kind: `MASKING_POLICY`, `ROW_ACCESS_POLICY`, `AGGREGATION_POLICY`, `PROJECTION_POLICY`, `PRIVACY_POLICY`; tangkap flag `TAG_DATABASE`/`TAG_NAME` untuk tag-based masking.
   - Tandai `is_masked=true` pada kolom yang punya `MASKING_POLICY` (langsung maupun via tag).
   - Query grants: `SHOW GRANTS ON <TABLE|VIEW|DYNAMIC TABLE|SEMANTIC VIEW> <fqn>` (atau `SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_ROLES` difilter `TABLE_CATALOG IN (...)`, jauh lebih cepat untuk akun besar; `SHOW GRANTS` hanya fallback terbatas).
   - Perbarui `test_connection()` agar memeriksa capability baru: `semantic_views_accessible`, `policy_references_accessible`, `grants_accessible`.
4. **Penanganan `SECURE VIEW`:**
   - Jika `GET_DDL` gagal karena `is_secure=true` (atau insufficient privilege pada secure view), catat level `info`/`warning` terkategori (`secure_view_ddl_restricted`), bukan error fatal, dan pastikan flag `is_secure=true` tetap tersimpan serta lineage diambil dari `OBJECT_DEPENDENCIES`.
5. **Kontrak Event (`api/ingestion-schema.json` + embed copy):**
   - Tambah `asset_type` enum `semantic_view`.
   - Tambah field opsional pada `snowflake_asset`: `is_secure`, `snowflake_owner_role`, `semantic_view`, `policies[]`, `grants[]`.
   - Pastikan chunking tetap di bawah 1 MiB (pecah `grants[]`/`policies[]` berlebih ke batch lanjutan bila perlu).
   - Catat fase baru di `runlog.py` dan progress checkpoint (`00018`).

#### C. Backend Ingestion & API
- `backend/internal/catalog/snowflake.go`:
  - Upsert `asset_policies` & `asset_grants` idempotent per snapshot aset (`DELETE` policy/grant untuk `asset_id` dengan `last_seen_run_id != run_id` di akhir snapshot agar policy yang dicabut di Snowflake ikut hilang — tidak stale).
  - Set `catalog_columns.is_masked = true` untuk kolom terdampak `MASKING_POLICY` (reset ke `false` jika policy dilepas).
  - Pertahankan zero-data-loss merge untuk `meta.dbt`, tags manual, dan manual overrides.
- `backend/internal/httpapi/catalog.go`:
  - `GET /api/v1/catalog/assets/{id}` & `/by-fqn/{fqn}` menyertakan blok `security`: `{is_secure, snowflake_owner_role, policies[], masking_policy_count, row_access_policy_count, aggregation_policy_count, grants_summary[]}` dan `semantic_view` (bila ada).
  - Tambah endpoint filter khusus (untuk audit keamanan): `GET /api/v1/catalog/assets?asset_type=semantic_view&has_policy=true&policy_kind=MASKING_POLICY&is_secure=true`.
  - Tambah endpoint `GET /api/v1/catalog/assets/{id}/security` (detail lengkap policies + grants + tag-based policies, scoped `metadata:read` dan diperketat ke `catalog:read` di M5).
  - Update `api/openapi.yaml` + regenerate `frontend/src/api/schema.d.ts`.

#### D. Frontend UI
- `frontend/src/lib/badges.ts`: tambah badge `semantic_view` (mis. indigo/cyan), `policy_kind` (Masking=amber, Row Access=rose, Aggregation=purple, Projection=sky), `Secure` badge (slate/amber lock icon), `Masked` badge di kolom.
- `frontend/src/pages/asset-detail.tsx`:
  - Tambah tab **`Security`** (urutan: `Schema | Data Quality | Profile | Properties | SQL | Lineage | Security`).
  - Isi tab `Security`: KPI ringkas (`Owner Role`, `Secure View`, jumlah `Masking`, `Row Access`, `Aggregation`, `Grants`), tabel **Policies Applied** (kolom, nama policy, jenis, source direct vs tag-based, argumen), dan tabel **Grants / Access Privileges** (searchable by role/privilege).
  - Pada tab **`Schema`**: tampilkan ikon/badge **`Masked`** di kolom yang memiliki `is_masked=true` (tooltip nama masking policy). Untuk `SEMANTIC VIEW`, tampilkan seksi khusus **Logical Tables, Dimensions, Facts, Metrics, & Relationships**.
  - Pada tab **`SQL`**: tampilkan notice informatif untuk `SECURE VIEW` jika DDL disembunyikan oleh Snowflake.
- `frontend/src/pages/discover.tsx`: tambah opsi filter Asset Type `Semantic View` dan filter `Policy Applied` (`Any policy`, `Masking Policy`, `Row Access Policy`, `Secure Only`).
- `frontend/src/components/ingestion/service-editor-drawer.tsx`: tambah toggle `Include Semantic Views`, `Include Policies`, `Include Grants` + item baru di capability checklist `Test Connection`.

#### E. Pengujian & DoD
- Worker pytest: parsing `SHOW SEMANTIC VIEWS` + `DESCRIBE SEMANTIC VIEW`, parsing `POLICY_REFERENCES` (direct & tag-based), parsing `GRANTS_TO_ROLES`, graceful warning bila `ACCOUNT_USAGE` / `SEMANTIC VIEW` tidak tersedia.
- Backend integration test: ingest `semantic_view` + `policies[]` + `grants[]` idempotent, policy yang dilepas terhapus saat re-ingest, `is_masked` terupdate, endpoint `/security` & filter `has_policy` berjalan.
- Live test Snowflake memakai `DEV_ENT_AMMAN_DATA` (`MP_MASK_PII_NAME` pada `AH_NAME`, `MP_MASK_EMPLOYEE_ID` pada `EMPLOYEE_ID`, `MP_MASK_COST_AMOUNT` pada `COST`, `RAP_BY_SITE` pada `SITE`, `AP_MIN_GROUP_5`, dan `VW_SEC_EXECUTIVE_SUMMARY` berstatus `is_secure=true`).

---

## 4. Milestone 1 — Sample Data, Sample Queries & Safe Preview Controls (Kebutuhan #2 parsial, #5 parsial)

### 4.1 Gap yang Ditutup
- **#2 & #5 Parsial:** Saat ini tidak ada fitur **sample data** (`SELECT ... LIMIT N` yang aman) maupun **sample query codes** (snippet query contoh siap pakai/populer, terpisah dari `raw_code`/`compiled_code`/DDL).

### 4.2 Deliverable Teknis

#### A. Database (`00022_sample_data_and_queries.sql`)
- `asset_sample_data`:
  - `asset_id UUID PK FK → catalog_assets(id) ON DELETE CASCADE`
  - `columns JSONB NOT NULL` (`[{name, data_type, is_masked, classification}]`)
  - `rows JSONB NOT NULL` (array of objects/arrays, maks ukuran terkompresi/dibatasi mis. 512 KB per aset)
  - `row_limit INT NOT NULL DEFAULT 10`
  - `row_count_sampled INT NOT NULL`
  - `redacted_columns TEXT[] NOT NULL DEFAULT '{}'` (kolom yang disensor/di-skip karena PII/policy)
  - `sampled_at TIMESTAMPTZ NOT NULL`, `run_id TEXT NULL`, `warnings TEXT[] NOT NULL DEFAULT '{}'`
- `asset_sample_queries`:
  - `id UUID PK`, `asset_id UUID FK → catalog_assets(id) ON DELETE CASCADE`
  - `title TEXT NOT NULL`, `description TEXT NULL`, `sql_text TEXT NOT NULL`, `language TEXT NOT NULL DEFAULT 'sql'`
  - `source TEXT NOT NULL` (`manual|query_history|auto_template`)
  - `execution_count INT NOT NULL DEFAULT 0` (untuk query dari `QUERY_HISTORY`)
  - `avg_duration_ms INT NULL`, `last_executed_at TIMESTAMPTZ NULL`
  - `is_public BOOLEAN NOT NULL DEFAULT FALSE` (aman ditampilkan ke Marketplace di M3)
  - `created_by UUID NULL FK → users(id)`, `created_at`, `updated_at`
  - Unique index untuk query otomatis: `(asset_id, source, md5(sql_text))`
- Update `nuke.go` agar ikut membersihkan `asset_sample_data` dan `asset_sample_queries`.

#### B. Worker Extractor (`snowflake_extractor.py`)
- Toggle baru di `connection_config`:
  - `include_sample_data: false` (opt-in eksplisit karena menyentuh data aktual!)
  - `sample_rows: 10` (rentang valid 1–50)
  - `sample_skip_pii_columns: true` (default aman)
  - `sample_timeout_seconds: 15`
  - `include_sample_queries: true`, `sample_queries_per_asset: 5`
- **Ekstraksi Sample Data yang Aman:**
  - Hanya untuk `BASE TABLE`, `VIEW`, `MATERIALIZED VIEW`, `DYNAMIC TABLE` (lewati `SEMANTIC VIEW` dan `is_secure` bila ditolak).
  - Query selalu eksplisit menyebut daftar kolom non-skip (bukan `SELECT *` membabi buta) dengan `LIMIT <sample_rows>` dan `STATEMENT_TIMEOUT_IN_SECONDS = <sample_timeout_seconds>`.
  - Kolom yang memiliki `is_masked=true` → nilai diambil lewat role ingestion (yang tunduk pada Snowflake Masking Policy) **ATAU** diganti `"[REDACTED - MASKED]"` bila `sample_skip_pii_columns=true` dan kolom terklasifikasi `pii`/`restricted`.
  - Truncate string panjang (mis. > 500 char) dan binary/variant besar agar JSON tetap ringan.
  - Tidak pernah log isi baris data ke `ingestion_run_logs` (hanya jumlah baris & durasi).
- **Ekstraksi Sample Queries:**
  - Dari `SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY` (filter `EXECUTION_STATUS='SUCCESS'`, `QUERY_TYPE='SELECT'`, singkirkan query metadata/internal `SHOW`/`DESCRIBE`/`INFORMATION_SCHEMA`/`TAG_REFERENCES` dan query yang memuat literal credential/token).
  - Dedupe berbasis normalisasi SQL (`QUERY_PARAMETERIZED_HASH` bila tersedia, atau hash SQL lowercase yang dinormalisasi whitespace).
  - Ambil top N query berdasarkan frekuensi eksekusi per aset.
  - Sediakan fallback **auto-generated starter query** (mis. `SELECT col1, col2 FROM DB.SCHEMA.TABLE LIMIT 100;`) bila query history tidak tersedia.
- Kontrak `api/ingestion-schema.json` (+ embed copy) ditambah opsional `sample_data` & `sample_queries[]` pada batch event (chunk terpisah agar < 1 MiB).

#### C. Backend API
- `GET /api/v1/catalog/assets/{id}/sample-data` (permission catalog; audit read `asset.sample_data_viewed`):
  - Menyembunyikan/memasking ulang kolom yang memiliki tag `pii.sensitive` / `sensitivity.restricted` untuk role yang tidak berwenang (defense in depth di layer API, bukan hanya saat ingest).
- `GET /api/v1/catalog/assets/{id}/sample-queries` (menggabungkan `manual`, `query_history`, `auto_template`).
- `POST /api/v1/catalog/assets/{id}/sample-queries`, `PATCH .../sample-queries/{qid}`, `DELETE .../sample-queries/{qid}` (permission `metadata:write` domain-scoped; mencatat audit log).
- Update `api/openapi.yaml` & `frontend/src/api/schema.d.ts`.

#### D. Frontend UI
- `frontend/src/pages/asset-detail.tsx`:
  - Tambah tab **`Sample Data`** (tabel horizontal scrollable, sticky header, indikator `Redacted` / `Masked by Snowflake Policy`, timestamp sampled, banner peringatan jika sampling dinonaktifkan/ditolak privilege, tombol Refresh/info ukuran sampel).
  - Pada tab **`SQL`**: tambah mode/sub-tab **`Sample Queries`** (kartu query dengan badge sumber `Curated` / `Popular in Snowflake` / `Starter`, tombol Copy SQL, jumlah eksekusi, rata-rata durasi, serta form CRUD inline untuk user dengan `metadata:write` dan toggle `Show in Marketplace`).
- `frontend/src/components/ingestion/service-editor-drawer.tsx`: kontrol opt-in `Include Sample Data`, input `Sample Rows (1–50)`, toggle `Redact PII / Restricted Columns`, toggle `Include Sample Queries`.

#### E. Keamanan & Edge Cases
- Potensi kebocoran data sensitif (PII/finansial): default `include_sample_data=false`, `sample_skip_pii_columns=true`, audit log setiap kali sample data dibuka, dan API-level redaction ganda.
- Potensi beban warehouse Snowflake: pakai `STATEMENT_TIMEOUT_IN_SECONDS`, skip tabel kosong (`row_count=0`), jalankan di akhir fase ingest dan hormati checkpoint progress.

#### F. Pengujian & DoD
- Worker test: sanitasi string panjang/binary/null, redaction kolom PII, filter query history (tanpa `SHOW`/`DESCRIBE`/metadata queries), dedupe query populer.
- Backend integration test: simpan & baca sample data, redaction PII saat diakses user terbatas, CRUD sample query + audit log.
- DoD: Sample Data dan Sample Queries tampil di detail aset dengan badge redaction/sumber yang jelas; tidak ada data baris yang bocor ke log; query history tidak mengandung query sistem/credential.

---

## 5. Milestone 2 — Data Quality `DQ_CURRENT_SCORE` (dari dbt Ingestion) & Snowflake Lineage Hardening (Kebutuhan #2, #5, #7, #8)

### 5.1 Gap yang Ditutup
- **#8 Parsial:** Ingestion DQ dari **dbt sudah berjalan** ke tabel `quality_assertions`, namun **tabel `DQ_CURRENT_SCORE` belum ada**; skor terkini per aset & per dimensi masih dihitung on-the-fly.
- **#2 & #5 Parsial:** Ringkasan skor DQ terkini dari `DQ_CURRENT_SCORE` belum dimaterialisasi dan belum menjadi sumber data siap pakai untuk Catalog & Marketplace.
- **#7 Parsial ringan:** Seluruh ekstraktor lineage Snowflake (`snowflake_ddl`, `OBJECT_DEPENDENCIES`, `GET_LINEAGE`, `QUERY_HISTORY` schema-aware + prefilter/`QUALIFY`, dan **`ACCESS_HISTORY` native column-level + watermark**) **sudah diimplementasikan di Fase 4B–4F**. Gap tersisa hanya: **(a) `edge_sources[]` multi-source provenance di API/UI** (saat ini `catalog.go` hanya menyimpan 1 winning `edge_source`), **(b) integrasi `snowflake_semantic_view` & `snowflake_get_lineage` di filter/badge provenance UI**, serta **(c) transparansi latency `ACCOUNT_USAGE`**.

### 5.2 Prinsip Sumber Kebenaran (dbt vs Snowflake)
- **dbt ingestion (source of truth utama):** mengisi `quality_assertions`, **`dq_current_score`** (dihitung & di-upsert otomatis setiap dbt ingestion selesai), `edge_source='dbt'` (table & column lineage), serta properti model (`description`, `meta.dbt`, `data_domain`, `data_owner`, `data_product`, `raw_code`/`compiled_code`).
- **Snowflake ingestion (komplementer):** melengkapi metadata objek fisik, DDL, PK/FK, object tags, Security/Policy, Sample Data/Queries, dan lineage native (`OBJECT_DEPENDENCIES`, `QUERY_HISTORY`, opsional `ACCESS_HISTORY`, `snowflake_semantic_view`) untuk objek yang **tidak dicakup dbt** — **tanpa menimpa** DQ, lineage dbt, maupun properti yang dimiliki dbt (Zero Data Loss Merge).

### 5.3 Deliverable Teknis

#### A. Tabel `DQ_CURRENT_SCORE` (Postgres Utama + Opsional Sinkronisasi Snowflake)
- **Migrasi Postgres (`00023_dq_current_score.sql`):**
  - Tabel **`dq_current_score`** (di schema `public`, huruf kecil standar Postgres sesuai kebutuhan tabel `DQ_CURRENT_SCORE`):
    - `id UUID PK`
    - `asset_id UUID NOT NULL FK → catalog_assets(id) ON DELETE CASCADE`
    - `asset_fqn TEXT NOT NULL` (normalized lowercase, sesuai `catalog_assets.asset_key`)
    - `data_product_code TEXT NULL` (diambil dari `catalog_assets.meta->>'data_product'` atau tag `TAG_DATA_PRODUCT`)
    - `dimension TEXT NOT NULL` (`completeness|uniqueness|validity|accuracy|freshness|consistency|timeliness|overall`)
    - `score_pct NUMERIC(5,2) NOT NULL` (0.00–100.00)
    - `status TEXT NOT NULL CHECK (status IN ('pass','warn','fail','error','not_run'))`
    - `tests_total INT NOT NULL DEFAULT 0`, `tests_passed INT NOT NULL DEFAULT 0`, `tests_failed INT NOT NULL DEFAULT 0`, `tests_warned INT NOT NULL DEFAULT 0`, `tests_error INT NOT NULL DEFAULT 0`, `tests_skipped INT NOT NULL DEFAULT 0`, `tests_not_run INT NOT NULL DEFAULT 0`
    - `run_id TEXT NULL` (merujuk `ingestion_runs.run_id` dbt yang menghasilkan skor)
    - `source_system TEXT NOT NULL DEFAULT 'dbt'` (`dbt|manual|snowflake_dq_table`)
    - `computed_at TIMESTAMPTZ NOT NULL`, `synced_at TIMESTAMPTZ NOT NULL DEFAULT now()`
    - Unique index: `(asset_id, dimension, source_system)`
    - Index: `(lower(asset_fqn))`, `(data_product_code)`, `(status)`, `(dimension)`
  - **Backfill langsung di migrasi / job startup:** hitung ulang seluruh `quality_assertions` dbt existing ke `dq_current_score` (per dimensi + baris `overall`) sehingga tabel langsung terisi tanpa menunggu upload dbt baru.
  - Update `nuke.go` agar ikut membersihkan `dq_current_score`.
- **Opsional (jika konsumen SQL di Snowflake juga perlu query `DQ_CURRENT_SCORE`):**
  - Sediakan skrip DDL/view referensi `prompts/snowflake_dq_current_score.sql` (mis. `DBT_TEST__AUDIT.DQ_CURRENT_SCORE` sebagai view skor terbaru di atas `DBT_TEST__AUDIT.DQ_MODEL_SCORES`, atau target publish opsional dari LensaData).
  - Toggle opsional `include_dq_scores: false` (default mati!) pada `snowflake_extractor.py` **hanya** jika suatu saat ada skor DQ tambahan di sisi Snowflake (mis. dari DMF atau `SP_RUN_QUICK_DQ_CHECK`) yang ingin ikut digabung dengan `source_system='snowflake_dq_table'`.

#### B. Materialisasi Otomatis saat dbt Ingestion (`backend/internal/catalog/ingest.go`)
- Pada batch final (`is_final=true`) di `IngestDbtBatch` (dan saat create/update manual assertion di `POST /api/v1/quality/assertions`):
  - Hitung & upsert `dq_current_score` **dalam transaksi yang sama** dari `quality_assertions` untuk setiap aset yang terpengaruh:
    - Satu baris per `dimension` (mis. `completeness`, `uniqueness`, `validity`, dst.)
    - Satu baris `dimension = 'overall'` (agregat seluruh assertion aset tersebut)
  - Rumus `score_pct`: `(tests_passed / NULLIF(tests_executed, 0)) * 100` (di mana `tests_executed = total - skipped - not_run`; jika semua `not_run`/`skipped`, `status='not_run'` dan `score_pct=0.00` atau `NULL` — dikonfirmasi di §10).
  - Penentuan `status`: `error` jika ada error → `fail` jika ada fail → `warn` jika ada warn → `not_run` jika belum ada test dijalankan → `pass`.
  - Hapus baris dimensi lama yang assertion-nya sudah dihapus dari dbt pada aset tersebut (agar `dq_current_score` selalu mencerminkan kondisi terkini).
  - Catat ringkasan `dq_scores_upserted` pada log/summary `ingestion_runs`.
- **Jamin properti & lineage dbt tidak tertimpa Snowflake:** verifikasi ulang kontrak Zero Data Loss Merge (`meta.dbt`, `quality_assertions`, `dq_current_score` dengan `source_system='dbt'`, `edge_source='dbt'`, dan `description`).

#### C. Snowflake Lineage Provenance & Hardening (#7 — Penuh)
- **Pertahankan implementasi Fase 4E & 4F (JANGAN bangun ulang):** `include_access_history` (`SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY` + cursor + watermark) dan `include_get_lineage` (`SNOWFLAKE.CORE.GET_LINEAGE`) sudah ada di `snowflake_extractor.py`, `api/ingestion-schema.json`, `catalog/snowflake.go`, dan `service-editor-drawer.tsx`. Cukup pastikan tetap lulus test dan terintegrasi ke provenance UI.
- **Fallback `SECURE VIEW`:** pastikan `OBJECT_DEPENDENCIES` tetap menyimpan edge masuk/keluar bagi secure view yang DDL-nya dibatasi.
- **Lineage Semantic View:** pastikan edge `source_table → semantic_view` (`edge_source='snowflake_semantic_view'`) dari M0 ikut muncul dalam recursive graph, `priority` map di `catalog.go`, dan impact analysis (`GET /api/v1/catalog/assets/{id}/impact`).
- **Provenance & Dedupe (`edge_sources[]`):**
  - Di query graph backend (`backend/internal/httpapi/catalog.go`), pertahankan dedupe 1 garis per `(from, to)` + `edge_source` pemenang prioritas tertinggi (`dbt 5 > snowflake_ddl 4 = snowflake_semantic_view 4 > snowflake_dependency 3 > query_history 2 = snowflake_access_history 2 > snowflake_get_lineage 1`), **dan** tambahkan array `edge_sources[]` (seluruh sumber unik yang mendukung pasangan tersebut) agar pengguna melihat seluruh sumber tanpa garis ganda.
  - Simpan metadata `lineage_meta` berisi daftar `sources_available[]` dan catatan latency `ACCOUNT_USAGE` (Snowflake memiliki jeda tipikal 45 menit – 3 jam).

#### D. Backend API & Frontend UI
- Endpoint baru:
  - `GET /api/v1/quality/scores` (filter: `domain`, `service`, `asset_id`, `fqn`, `data_product_code`, `dimension`, `status`, `source_system`, pagination).
  - `GET /api/v1/catalog/assets/{id}/dq-score` (skor `overall` + breakdown per `dimension` dari `dq_current_score`).
  - `GET /api/v1/quality/summary` diperkaya blok `dq_score_avg_pct` dari `dq_current_score`.
- Frontend:
  - `frontend/src/components/quality-explorer.tsx` & `pages/quality.tsx`: tambah tampilan/tab **DQ Scores (`DQ_CURRENT_SCORE`)** yang menampilkan skor terkini per aset, dimensi, badge sumber (`dbt` / `Manual` / opsional `Snowflake`), timestamp `computed_at`, dan filter data product.
  - `frontend/src/pages/asset-detail.tsx`: kartu ringkas skor `DQ_CURRENT_SCORE` di header & tab Data Quality.
  - `frontend/src/components/lineage-flow.tsx`: tampilkan **provenance badge** pada panel detail edge (`dbt`, `DDL`, `OBJECT_DEPENDENCIES`, `QUERY_HISTORY`, `ACCESS_HISTORY`, `Semantic View`), filter sumber lineage, dan tooltip info latency `ACCOUNT_USAGE`.
  - Update `frontend/src/pages/home.tsx` (scorecard) agar membaca rata-rata skor dari `dq_current_score`.

#### E. Pengujian & DoD
- Backend test:
  - Backfill migrasi `00023` mengisi `dq_current_score` dari `quality_assertions` existing.
  - Re-ingest dbt idempotent: memperbarui skor, `run_id`, dan `computed_at`, serta menghapus dimensi yang assertion-nya sudah hilang.
  - Perhitungan `overall` + per dimensi dan penanganan `not_run`/`skipped` akurat.
  - Filter API `/quality/scores` dan `/catalog/assets/{id}/dq-score` berjalan sesuai scope domain.
  - Re-ingest Snowflake tidak menimpa `dq_current_score` (`source_system='dbt'`), `edge_source='dbt'`, maupun `meta.dbt`.
- Worker test: parsing `ACCESS_HISTORY` JSON (`direct_objects_accessed`, `objects_modified`, `columns_modified`), graceful warning bila tidak tersedia.
- DoD: Tabel `dq_current_score` terisi otomatis setiap kali dbt ingestion berjalan; UI menampilkan skor & provenance lineage (`dbt` vs Snowflake); `SECURE VIEW` dan `SEMANTIC VIEW` tampil benar di graf lineage.

---

## 6. Milestone 3 — Snowflake Internal Marketplace (Data Products) (Kebutuhan #1, #2, #3)

### 6.1 Gap yang Ditutup
- **#1 Belum ada:** Tidak ada entitas, API, maupun UI Marketplace (route `/marketplace` sebelumnya dihapus di Fase 3.8). **Keputusan terkunci:** Data Product / Marketplace **HANYA boleh bersumber dari ingest Internal Marketplace / Organizational Listings Snowflake** (bukan manual CRUD produk di UI dan bukan auto-product dari dbt).
- **#2 Belum lengkap:** Informasi DQ, lineage, sample query, definisi, dictionary, dan sample data belum diagregasi per listing Snowflake.
- **#3 Belum ada:** Tidak ada halaman produk publik internal yang bisa diakses seluruh user login (termasuk Business User / user baru SSO tanpa role binding).

### 6.2 Deliverable Teknis

#### A. Database (`00024_data_products_marketplace.sql`)
- `data_products`: di-ingest dari Snowflake Internal Marketplace (`global_name` UNIQUE, `listing_name`, `slug`, `title`, `subtitle`, `description`, `state`, `distribution`, `owner_name`, `approver_contact`, `support_contact`, `share_name`, `domain_id`, `categories[]`, `business_needs[]`, `data_attributes` JSONB, `target_accounts` JSONB, `manifest` JSONB, `visibility`, `source_system` ∈ `snowflake_marketplace|snowflake_tag_fallback`, `published_on`, `source_updated_at`, `last_seen_run_id`, `deleted_in_source_at`). BM25 ParadeDB + trigram index.
- `data_product_assets` (many-to-many listing ↔ `catalog_assets` hasil resolusi `SHOW GRANTS TO SHARE` / `DESC SHARE`).
- `data_product_queries` (`usage_examples` resmi dari manifest listing Snowflake).
- Update `nuke.go` agar ikut membersihkan seluruh tabel `data_product*`.

#### B. Worker Extractor Snowflake Internal Marketplace (`snowflake_extractor.py`)
- Sumber resmi (read-only): `SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE` + `DESCRIBE AVAILABLE LISTING`, `SHOW LISTINGS` + `DESCRIBE LISTING`, `INFORMATION_SCHEMA.LISTINGS`, opsional `SNOWFLAKE.ORGANIZATION_USAGE.LISTINGS`, dan `SHOW GRANTS TO SHARE` / `DESC SHARE`.
- Toggle `fallback_tag_data_product` default **`false`** (hanya untuk akun trial tanpa Organizational Listings, murni dari tag Snowflake `TAG_DATA_PRODUCT`).
- Produk yang hilang/di-unpublish dari Snowflake ditandai stale (`deleted_in_source_at`), tidak di-hard-delete.
- Capability baru di `test_connection()`: `internal_marketplace_accessible`.

#### C. Backend API (Read-Only Storefront — Tanpa Manual CRUD)
| Method | Path | Auth (Saat M3 → Diperketat di M5) | Keterangan |
|---|---|---|---|
| GET | `/api/v1/marketplace/products` | sesi login → **`marketplace:read` / no-role (`public` only)** | List produk `PUBLISHED` + search BM25/ILIKE, filter `domain`, `category`, `dq_status`, `source_system`, pagination |
| GET | `/api/v1/marketplace/products/{slug}` | sesi login → **`marketplace:read` / no-role (`public` only)** | Detail agregat **6 komponen lengkap** dengan DTO terpisah `MarketplaceProductDetail` (tanpa `ddl`, `raw_code`, `compiled_code`, `grants`) |
| GET | `/api/v1/marketplace/products/{slug}/lineage` | sesi login → **`marketplace:read` / no-role (`public` only)** | Graf lineage konsumen (aman, tanpa metadata sensitif) |
| GET | `/api/v1/marketplace/products/{slug}/sample-data` | sesi login → **`marketplace:read` / no-role (`public` only)** | Sample data ter-redaksi per aset `primary` |

*(Tidak ada endpoint `POST/PATCH/DELETE /api/v1/data-products` manual — satu-satunya mutasi adalah pipeline ingestion Snowflake.)*

#### D. Kontrak 6 Komponen pada Detail Data Product
1. **Data Quality Metrics:** agregasi dari `dq_current_score` (M2, bersumber dari dbt) per seluruh aset anggota.
2. **Data Lineage:** ringkasan + graf React Flow (`lineage-flow.tsx`) mode konsumen.
3. **Sample Query Codes:** `usage_examples` resmi listing Snowflake + `asset_sample_queries` (`is_public=true`, M1).
4. **Data Definition:** `title`, `subtitle`, `description` (markdown ter-sanitasi anti-XSS), `business_needs`, `data_attributes`, kontak owner/approver/support.
5. **Data Dictionary:** gabungan `catalog_columns` aset anggota (tipe, deskripsi, PK, `is_masked`, glossary terms).
6. **Sample Data:** preview baris contoh dari `asset_sample_data` (M1) dengan redaction wajib kolom PII/`is_masked`/`restricted`.

#### E. Frontend UI
- `/marketplace` (read-only storefront synced from Snowflake Internal Marketplace) & `/marketplace/:slug/:tab` (`Overview | Assets | Data Dictionary | Sample Queries | Sample Data | DQ Metrics | Lineage`), tombol **"Open in Catalog"** hanya untuk user dengan akses catalog.
- Sidebar menampilkan **Marketplace** untuk semua user login; `CommandPalette` ikut mencari Data Products.

#### F. Pengujian & DoD
- Worker test: parsing `SHOW AVAILABLE LISTINGS` / `DESCRIBE LISTING` / `manifest` / `SHOW GRANTS TO SHARE`, fallback tag mati secara default.
- Backend integration test: ingest listing + stale detection, tidak ada CRUD manual (404/405), `norole@`/`viewer@` dapat melihat `PUBLISHED`+`public`, DTO bebas `ddl`/`raw_code`/`grants`, redaction PII aktif.
- Frontend lint/tsc/build bersih & verifikasi visual light/dark mode.

---

## 7. Milestone 4 — Snowflake SSO & OIDC Authentication *(Milestone Akhir #1)* (Kebutuhan #9)

### 7.1 Gap yang Ditutup
- Tidak ada login produksi (hanya dev login ketika `APP_ENV=development`).
- `GET /api/v1/auth/callback` di [routes.go](file:///C:/Users/msid9228/IdeaProjects/LensaData/backend/internal/httpapi/routes.go) masih mengembalikan `404`.
- Belum ada provisioning user otomatis dari IdP SSO dengan prinsip *default-deny*.
- Belum ada pemetaan klaim grup/role IdP (opsional) ke binding LensaData maupun dokumentasi konfigurasi SSO produksi.

### 7.2 Deliverable Teknis

#### A. Backend Konfigurasi (`backend/internal/config/config.go`)
Tambahkan variabel `.env` baru (didokumentasikan di `.env.example` & `README.md`):
- `AUTH_MODE` (`dev` | `oidc` | `both`; default `dev` saat `APP_ENV=development`, fail-closed wajib `oidc` saat `APP_ENV!=development`).
- `OIDC_PROVIDER_NAME` (label tombol UI, mis. `"Snowflake SSO"`).
- `OIDC_ISSUER` (discovery URL `/.well-known/openid-configuration`).
- `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`.
- `OIDC_REDIRECT_URI` (mis. `https://<host>/api/v1/auth/callback`).
- `OIDC_SCOPES` (default `openid profile email`).
- `OIDC_LOGOUT_URL` (opsional, untuk RP-initiated logout).
- `OIDC_EMAIL_CLAIM` (default `email`), `OIDC_NAME_CLAIM` (default `name`), `OIDC_GROUPS_CLAIM` (opsional, untuk sinkronisasi grup/role di M5).
- `OIDC_ALLOWED_DOMAINS` (opsional allowlist domain email, mis. `amman.co.id`).
- Validasi startup: jika `AUTH_MODE` mengandung `oidc`, fail-fast bila `OIDC_ISSUER`/`OIDC_CLIENT_ID`/`OIDC_REDIRECT_URI` kosong.

#### B. Database (`00025_auth_oidc_sessions.sql`)
- Tabel `auth_oauth_states` (atau cookie terenkripsi `HttpOnly` bertanda tangan HMAC dengan TTL 10 menit — direkomendasikan tabel singkat/cookie HMAC agar stateless lintas replica): menyimpan `state`, `nonce`, `code_verifier` (PKCE S256), `return_to` (validated relative path, anti open-redirect), `expires_at`.
- Tambah kolom di `users`: `last_login_at TIMESTAMPTZ NULL`, `auth_provider TEXT NOT NULL DEFAULT 'local'` (`local|oidc`), `idp_groups TEXT[] NOT NULL DEFAULT '{}'`.
- Index unik parsial `users(oidc_subject) WHERE oidc_subject IS NOT NULL`.
- Audit action baru: `auth.oidc_login`, `auth.oidc_login_failed`, `auth.oidc_provisioned`, `auth.logout`.

#### C. Backend HTTP API (`backend/internal/auth/oidc.go`, `backend/internal/httpapi/auth_oidc.go`)
- `GET /api/v1/auth/providers` (publik): mengembalikan `{dev_enabled, oidc_enabled, oidc_provider_name}` untuk merender `/login`.
- `GET /api/v1/auth/login` (saat `oidc` aktif):
  - Generate `state`, `nonce`, PKCE `code_verifier` + `code_challenge (S256)`.
  - Simpan di cookie `HttpOnly`/`SameSite=Lax` bertanda tangan (atau `auth_oauth_states`).
  - Redirect `302` ke authorization endpoint IdP.
  - Catatan kompatibilitas: pindahkan endpoint daftar user dev ke `GET /api/v1/auth/dev-users` (tetap fail-closed 404 di luar `development`) agar `GET /api/v1/auth/login` konsisten sebagai redirect SSO.
- `GET /api/v1/auth/callback`:
  - Validasi `state` (constant-time) dan ambil `nonce` + `code_verifier`.
  - Tukar `code` + `code_verifier` di token endpoint.
  - Validasi ID Token via JWKS (cache + refresh saat `kid` baru): signature, `iss`, `aud`, `exp`, `nbf`, `nonce`.
  - Cek `email_verified` (jika disediakan IdP) dan `OIDC_ALLOWED_DOMAINS`.
  - **User resolution / upsert** (transaksi):
    1. Cari by `oidc_subject`.
    2. Jika belum ada, cari by `lower(email)`. Bila ada user **placeholder** (`@placeholder.local`), **jangan auto-merge**; bila ada user aktif lokal/pra-provisioned tanpa `oidc_subject`, tautkan `oidc_subject` dan catat audit.
    3. Jika user belum ada → insert user baru (`is_active=true`, `auth_provider='oidc'`, **tanpa role binding** = default-deny untuk Catalog, tetap dapat akses Marketplace publik sesuai kebijakan M3/M5).
    4. Jika user `is_active=false` → tolak `403` (`user_inactive`) + audit `auth.oidc_login_failed`.
  - Set cookie sesi `lensadata_session` (HMAC-SHA256, `HttpOnly`, `SameSite=Lax`, `Secure` saat `COOKIE_SECURE=true`), update `last_login_at`, bersihkan cookie state, redirect ke `return_to` (default `/`).
- `POST /api/v1/auth/logout`: hapus cookie sesi, audit `auth.logout`, kembalikan `{ok: true, logout_url}` bila `OIDC_LOGOUT_URL` di-set.

#### D. Frontend (`frontend/src/pages/login.tsx`, `frontend/src/api/client.ts`)
- Panggil `GET /api/v1/auth/providers`.
- Tampilkan tombol utama **"Sign in with Snowflake SSO"** (label dari `oidc_provider_name`) → navigasi ke `/api/v1/auth/login?return_to=...`.
- Dev user picker hanya muncul jika `dev_enabled === true`.
- Tangani query error callback (mis. `?error=invalid_state|inactive_user|unauthorized_domain|token_invalid`) dengan pesan ramah tanpa membocorkan detail internal.
- Sinkronkan `api/openapi.yaml` dan regenerate `frontend/src/api/schema.d.ts`.

#### E. Keamanan & Edge Cases
- Anti-CSRF via `state`, anti-replay via `nonce`, anti-interception via PKCE S256.
- Anti open-redirect: validasi `return_to` wajib diawali `/` (bukan `//` atau URL absolut).
- Session rotation saat login; jangan pernah log `code`, `id_token`, `access_token`, atau `client_secret`.
- Pastikan Nginx (`frontend/nginx.conf`) meneruskan header `X-Forwarded-Proto` dan `Host` dengan benar untuk callback HTTPS.

#### F. Pengujian & DoD
- Unit test Go: PKCE generator, validator `return_to`, JWKS mock validator (expired, wrong `iss`, wrong `aud`, bad `nonce`, bad signature → ditolak).
- Integration test Go dengan mock OIDC server (`httptest`):
  - Flow login → callback sukses → cookie valid → `/api/v1/me` mengembalikan user baru tanpa binding (`permissions: []`).
  - User nonaktif (`is_active=false`) ditolak `403`.
  - `APP_ENV=production` → `/api/v1/auth/dev-login` dan `/api/v1/auth/dev-users` mengembalikan `404`.
  - State mismatch / replay → `401`/`400` dan tidak membuat sesi.
- Smoke test end-to-end terhadap IdP SSO sandbox (Entra ID / Okta yang federated ke Snowflake atau Snowflake OAuth).
- Dokumentasi runbook registrasi aplikasi di IdP & checklist `APP_ENV=production` di `README.md`.

### 7.3 Risiko & Keputusan
- Snowflake tidak berfungsi sebagai IdP OIDC umum untuk aplikasi eksternal tanpa konfigurasi khusus; **rekomendasi arsitektur:** integrasikan LensaData ke **IdP korporat (Entra ID / Okta / Keycloak) via OIDC** yang *sama* dengan yang memfederasi Snowflake SAML SSO. Jika klien secara ketat meminta *Snowflake OAuth Integration* (`SYSTEM$OAUTH` / External OAuth), bungkus sebagai adapter di `auth/oidc.go`.

---

## 8. Milestone 5 — RBAC & Segregasi Akses Lintas Persona *(Milestone Akhir #2 / Go-Live Gate)* (Kebutuhan #6, #10)

### 8.1 Gap yang Ditutup
- **#6 Belum terpenuhi:** Role `viewer` masih memiliki `metadata:read` global sehingga dapat membuka Snowflake Catalog (`/api/v1/catalog/*`, `/explore`, `/table/:fqn/*`).
- **#10 Parsial:** Belum ada pemetaan role `business_user`, belum ada pemisahan permission `marketplace:read` vs `catalog:read`, belum ada penyesuaian landing page/navigasi per persona, dan belum ada test matriks akses 5 persona.

### 8.2 Deliverable Teknis

#### A. Model Role & Permission (`00026_rbac_marketplace_segregation.sql`)
- Permission baru:
  - `marketplace:read` — melihat Data Product Marketplace (`PUBLISHED` + `public`/`internal`, read-only dari Snowflake Internal Marketplace).
  - `catalog:read` — mengakses Snowflake Catalog (`/explore`, `/table/:fqn/*`, `/domains`, `/quality`, `/glossary`, `/tags`, lineage teknis, security/policy, sample data catalog).
- *(Catatan: tidak ada permission `data_product:manage` manual karena Data Product hanya berasal dari ingestion Snowflake Internal Marketplace.)*
- Role baru / penyesuaian mapping (idempotent):

| Persona Stakeholder | Role DB LensaData | Scope Default | `marketplace:read` | `catalog:read` | `metadata:write` | `glossary:approve` | `ingestion:run` | `admin:manage` |
|---|---|---|---|---|---|---|---|---|
| **Business User** | `viewer` (label UI: *Business User*) | global / domain | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ |
| **Data Owner** | `data_owner` | domain | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ |
| **Data Steward** | `data_steward` | domain | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ |
| **Developers** | `data_engineer` (label UI: *Developer*) + `custodian` | domain / global | ✅ | ✅ | ✅ | ❌ | ✅ | ❌ |
| **Admin** | `admin` | global | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| *(User SSO baru tanpa role)* | *(no binding)* | — | ✅ (`public` saja) | ❌ (`403`) | ❌ (`403`) | ❌ (`403`) | ❌ (`403`) | ❌ (`403`) |

> Catatan: tidak ada hardcoded role-name bypass untuk `admin` — semua dicek lewat `authz.Can(user, permission, domainID)` sesuai arsitektur RBAC LensaData.

#### B. Enforcement Backend
- Audit **setiap** endpoint di `backend/internal/httpapi/routes.go`:
  - `/api/v1/marketplace/*` → `marketplace:read` atau user tanpa binding (khusus `PUBLISHED` + `visibility='public'`).
  - `/api/v1/catalog/*`, `/api/v1/quality/*`, `/api/v1/glossary/*`, `/api/v1/tag-groups/*`, `/api/v1/tags/*`, `/api/v1/approvals/*`, `/api/v1/services/*` (GET) → wajib **`catalog:read`** (menolak `viewer`/`norole` dengan `403 forbidden`).
  - `/api/v1/ingestion/*`, `/api/v1/services/*` (mutasi) → `ingestion:run` atau `admin:manage`.
  - `/api/v1/admin/*` → `admin:manage`.
- `GET /api/v1/me` diperluas dengan:
  - `capabilities: { can_access_marketplace, can_access_catalog, can_manage_ingestion, can_admin, default_route }`
  - `default_route`: `"/marketplace"` untuk Business User / tanpa catalog; `"/dashboard"` untuk role catalog.
- Catat `audit_logs` (`action = authz.access_denied`) dengan throttling/ringkas saat user mencoba mengakses route terlarang (`/catalog/*`, `/admin/*`).
- Optional SSO Group Mapping (dari M4): tabel `idp_group_role_mappings` (`idp_group`, `role_name`, `domain_id`) untuk sinkronisasi otomatis role saat login SSO (jika diminta tim IAM).

#### C. Enforcement Frontend
- `frontend/src/App.tsx`: bungkus route catalog (`/explore`, `/table/:fqn/:tab`, `/domains`, `/quality`, `/tags`, `/glossary`, `/approvals`, `/dashboard`) dengan `<RequirePermission permission="catalog:read">` → halaman `403 Forbidden` (dengan tombol kembali ke `/marketplace`).
- `frontend/src/components/layout.tsx`:
  - **Business User**: sidebar hanya menampilkan **Marketplace** (+ profil/logout & command palette yang ter-filter hanya produk Marketplace).
  - **Data Owner / Data Steward**: Marketplace, Dashboard, Explore, Domains, Data Quality, Glossary, Tags, Approvals (tanpa Settings/Users/Ingestion kecuali diberi izin).
  - **Developer (`data_engineer`/`custodian`)**: sama seperti Owner/Steward + **Settings → Ingestion**.
  - **Admin**: seluruh menu termasuk **Settings → Users / Application / Ingestion**.
- Update `frontend/src/pages/settings-users.tsx` agar menampilkan label persona ramah (`Business User` untuk `viewer`, `Developer` untuk `data_engineer`, `Custodian`, `Data Owner`, `Data Steward`, `Admin`) — tanpa menambah slug role baru dan tanpa permission `data_product:manage`.
- Guard route `/settings` (selain `/settings/users` dan `/settings/ingestion`) di `frontend/src/App.tsx` agar hanya bisa dibuka oleh persona berhak.
- Update `CommandPalette`: sembunyikan hasil catalog & glossary jika `can_access_catalog === false`.

#### D. Matriks Uji Segregasi Wajib (Automated Integration Test)

| Endpoint / Aksi | No Role (`norole@`) | Business User (`viewer@`) | Data Steward (`mining`) | Data Owner (`mining`) | Developer (`data_engineer`) | Admin |
|---|---|---|---|---|---|---|
| `GET /marketplace/products` (public) | **200** | **200** | 200 | 200 | 200 | 200 |
| `GET /marketplace/products/:restricted` | **403** | **403** | 200 (domain) / 403 | 200 (domain) / 403 | 200 | 200 |
| `GET /catalog/assets` | **403** | **403** | 200 (`mining` saja) | 200 (`mining` saja) | 200 | 200 |
| `GET /catalog/assets/:processing` | **403** | **403** | **403** | **403** | 200 | 200 |
| `GET /catalog/assets/:id/security` | **403** | **403** | 200 (domain) | 200 (domain) | 200 | 200 |
| `GET /catalog/assets/:id/sample-data` | **403** | **403** | 200 (domain) | 200 (domain) | 200 | 200 |
| `GET /quality/scores` | **403** | **403** | 200 (domain) | 200 (domain) | 200 | 200 |
| `POST /catalog/assets/:id/edits` | **403** | **403** | 200 (`pending_owner`) | 200 (`applied`) | 200 (`pending_owner`) | 200 (`applied`) |
| `POST /services/:id/run` & `/ingestion/runs/:id/retry` | **403** | **403** | **403** | **403** | **202** | **202** |
| `GET /ingestion/runs` & `.../progress` & `.../logs` | **403** | **403** | **403** | **403** | **200** | **200** |
| `GET /admin/users` / `POST /admin/nuke` | **403** | **403** | **403** | **403** | **403** | **200** |

*(Sesuai keputusan terkunci §10 #2 & #7: user SSO baru tanpa role binding langsung boleh melihat Marketplace `public`, sedangkan role `viewer` berlabel **Business User**.)*

#### E. DoD Milestone 5
- Seluruh sel matriks test di atas lulus di suite `backend/internal/integration/rbac_segregation_test.go` (termasuk pembaruan 7 file test lama yang memakai `viewer@lensadata.local`).
- `viewer@` (Business User) & `norole@` ditolak `403` di seluruh API catalog, quality, glossary, security, sample-data, ingestion, dan admin, tetapi dapat menggunakan `/marketplace` (`public`) dengan mulus.
- Navigasi sidebar, landing redirect, dan Command Palette berubah sesuai persona.
- Audit log mencatat percobaan akses terlarang dan seluruh perubahan role binding.

---

## 9. Gap Lintas-Milestone (Non-Fungsional & Konsistensi Repo)

Pastikan item kecil berikut ikut diselesaikan agar repo tetap konsisten di tiap milestone:

1. **Dokumentasi sinkron:** Perbarui `MEMORY.md` dan `README.md` untuk mencatat seluruh migrasi baru `00021–00026` (serta memastikan `00014`/`00018`/`00019`/`00020` terdokumentasi rapi).
2. **Kontrak tunggal:** Setiap perubahan REST API wajib memperbarui `api/openapi.yaml` lalu menjalankan `npm run generate:api` (`frontend/src/api/schema.d.ts`). Setiap perubahan payload ingest wajib memperbarui `api/ingestion-schema.json` **dan** salinan embed `backend/internal/httpapi/schema/ingestion-schema.json`.
3. **Timeout & Progress Ingest (Stateful Async — Fase 4D):** Karena M0–M3 menambah kueri (`POLICY_REFERENCES`, `GRANTS_TO_ROLES`, `SEMANTIC VIEWS`, `SAMPLE_DATA`, `SAMPLE_QUERIES`, `MARKETPLACE_LISTINGS`), seluruh fase baru wajib terdaftar di mekanisme stateful checkpoint (`worker/src/metadata_worker/snowflake_checkpoint.py`, `state.json`, dan `clear_run()`) serta tetap berjalan di bawah arsitektur async 202 + polling (`SNOWFLAKE_JOB_TIMEOUT`, default `2h`) dengan trailing `finalize: true` di paling akhir.
4. **Nuke Assets (`backend/internal/httpapi/nuke.go`):** Setiap tabel baru (`asset_policies`, `asset_grants`, `asset_sample_data`, `asset_sample_queries`, `dq_current_score`, `data_products*`, `auth_oauth_states`) wajib ditambahkan ke `NukeAssetsTx` dan test `TestNukeAssetsTx_Rollback`.
5. **Backward compatibility & Existing Tests:** Pastikan test integrasi lama (Fase 1A–4F) tetap lulus setelah `00026` (terutama 7 file test yang menggunakan `viewer@lensadata.local` untuk membaca catalog — perbarui ekspektasi test agar sesuai kebijakan baru `viewer` = Business User ditolak `403` di catalog).

---

## 10. Keputusan Stakeholder (TERKUNCI — 2026-12-30)

Seluruh keputusan di bawah sudah **dikonfirmasi** sehingga eksekusi M0–M5 dapat berjalan otonom tanpa `grill-me`:

| # | Keputusan | Keputusan Final (Terkunci) | Memengaruhi |
|---|---|---|---|
| 1 | **Arsitektur SSO** | Skip konfigurasi live IdP pada run otonom; siapkan interface OIDC/PKCE/JWKS + mock OIDC server test + runbook `sso_setup_runbook.md`. | M4 |
| 2 | **User SSO baru tanpa role binding** | Otomatis boleh melihat **Marketplace `public`** saja; Catalog, Quality, Glossary, Security, Sample Data, Ingestion, dan Admin tetap **`403 Forbidden`**. | M3, M4, M5 |
| 3 | **Sumber & lokasi `DQ_CURRENT_SCORE`** | Postgres **`dq_current_score`** dimaterialisasi otomatis dari **dbt ingestion** *(source of truth utama)* + backfill data existing. Reader DQ Snowflake (`include_dq_scores`) opsional dan default `false`. | M2 |
| 4 | **Cakupan "All Objects" Snowflake** | Fokus **Table, View, Materialized View, Dynamic Table, Semantic View, Tags, dan Policy**; objek Stage/Stream/Task/Procedure/Function tetap di backlog. | M0 |
| 5 | **Kebijakan Sample Data & PII** | **Opt-in** di UI service (`include_sample_data=false`), default **`10` baris** (`1–50`), dan **skip/redact** kolom PII, `restricted`, dan `is_masked` (`"[REDACTED]"`). | M1, M3 |
| 6 | **Definisi & Sumber Data Product** | **HANYA bersumber dari Snowflake Internal Marketplace** (`SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE`, `SHOW LISTINGS`, `DESCRIBE [AVAILABLE] LISTING`, `INFORMATION_SCHEMA.LISTINGS`, `SHOW GRANTS TO SHARE`). Tidak ada manual CRUD produk di UI dan tidak auto-product dari dbt; `fallback_tag_data_product` default `false`. | M3 |
| 7 | **Role `viewer` & `data_engineer`** | Ubah **`viewer`** setara **`Business User`** (Marketplace only, cabut `metadata:read`/`catalog:read`) dan beri label tampilan **`Developer`** pada **`data_engineer`** (tanpa mengubah slug DB). | M5 |
| 8 | **Ketersediaan edisi Snowflake** | Verifikasi runtime via capability probe di `Test Connection` (`semantic_views_accessible`, `policy_references_accessible`, `grants_accessible`, `internal_marketplace_accessible`); graceful warning bila tidak tersedia. | M0, M2, M3 |

---

## 11. Backlog Lanjutan (Di Luar 10 Kebutuhan Inti)

- **Access Request Workflow** untuk Data Product `visibility='restricted'` (pengguna Marketplace meminta akses → approval Owner/Steward → provisioning grant di Snowflake).
- **Extended Snowflake Objects**: Stage, Stream, Task, Stored Procedure, UDF/Function, File Format, Sequence.
- **DQ Score History & Trend Charts**: time-series (`dq_score_history` / `DBT_TEST__AUDIT.DQ_MODEL_SCORES`) untuk tren mingguan/bulanan.
- **Alerting & Notifikasi**: email/Teams/Slack saat skor `DQ_CURRENT_SCORE` turun di bawah threshold atau terjadi breaking schema change.
- **Live Query Execution Sandbox** (opsional) di Marketplace dengan warehouse terdedikasi & batas biaya/timeout ketat (menggantikan atau melengkapi sample data statis).
- **SCIM / Auto-Sync IdP Groups** untuk manajemen siklus hidup user & role otomatis dari Entra ID / Okta.
