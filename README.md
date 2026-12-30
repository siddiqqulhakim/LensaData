# LensaData — Metadata Management & Data Governance

Platform internal **Metadata Management & Data Governance** dengan arsitektur **Control Plane (Go) + Ingestion Worker (Python) + Unified Database (ParadeDB/PostgreSQL 17)** di atas Docker Compose.

## Arsitektur

```
Browser
   │
   ▼
frontend (Nginx, :3000) ── /api/, /healthz, /readyz ──▶ api (Go chi, :8080)
                                                            │
               ┌────────────────────────────────────────────┼────────────────────┐
               ▼                                            ▼                    ▼
        postgres (ParadeDB pg17) ◀── river (job queue) ◀── job-worker     ingestion-worker
        pg_search · vector · pg_trgm     (Go River)         (Go)          (Python :8090)
               ▲
               └── migrate (goose 24 migrasi + River migrate + seed, exit 0)
```

| Service | Image | Peran |
|---|---|---|
| `postgres` | `paradedb/paradedb:0.28.4-pg17` | PostgreSQL 17 + `pg_search` (BM25), `vector`, `pg_trgm` |
| `migrate` | `lensadata-migrate` (Go) | Migrasi goose (`00001`–`00024`), migrasi River, seed idempotent, verifikasi ekstensi |
| `api` | `lensadata-api` (Go) | REST API v1, session cookie, RBAC, Catalog, Governance, Approvals, Quality, Marketplace, Services, River enqueue |
| `job-worker` | `lensadata-worker` (Go) | River worker (`ping`, `dbt_upload_ingest`, `snowflake_ingest` async polling) |
| `ingestion-worker` | `lensadata-ingestion-worker` (Python) | Parser & extractor dbt + Snowflake (metadata, DDL, tags, lineage, semantic views, policies/grants, sampling, DQ scores, marketplace listings) |
| `frontend` | `lensadata-frontend` (Nginx) | React 19 + TypeScript + Tailwind v4 (code-split static build) + reverse proxy (`client_max_body_size 105m`) |

## Prasyarat

- Docker Desktop / Docker Engine + Docker Compose v2.
- Tidak perlu memasang Go, Node.js, Python, atau `sqlc` di host untuk menjalankan stack.
- `make` opsional (semua target adalah wrapper `docker compose`).

## Menjalankan Semua Layanan

```bash
cp .env.example .env
docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
```

Atau lewat `Makefile` (Linux/macOS/WSL):

```bash
make env      # salin .env.example -> .env bila belum ada
make up       # docker compose up -d --build
make ps       # status service
make logs     # follow logs
make down     # hentikan stack (data tetap tersimpan)
make reset-db # hapus volume DB dan bangun ulang dari migrasi
make migrate  # jalankan ulang migrate (goose + River + seed, idempotent)
```

Setelah stack berjalan:
- **Frontend**: http://localhost:3000
- **API langsung (opsional)**: http://127.0.0.1:8080
- **Postgres**: `127.0.0.1:5432` (kredensial dari `.env`)

### Urutan Startup
1. `postgres` → healthcheck `pg_isready`
2. `migrate` → menunggu `postgres` healthy → goose (`00001`–`00024`) → River migrate → verifikasi `pg_search`, `vector`, `pg_trgm` → exit 0
3. `api` & `job-worker` → menunggu `migrate` `service_completed_successfully` (`api` healthcheck `/readyz`)
4. `ingestion-worker` → menunggu `api` healthy → self-check schema + cek `/healthz` → opsional auto-ingest dbt → internal HTTP server (`:8090`) + idle loop
5. `frontend` → menunggu `api` healthy

---

## Fitur Utama

### 1. Auth & RBAC (Default-Deny, Domain-Scoped)
- **Dev login fail-closed**: hanya aktif saat `APP_ENV=development` (exact match). Di environment lain `GET /api/v1/auth/login` dan `POST /api/v1/auth/dev-login` mengembalikan `404`. `GET /api/v1/auth/callback` mengembalikan `404` (OIDC belum diaktifkan).
- Cookie sesi `lensadata_session`: `HttpOnly`, `SameSite=Lax`, ditandatangani HMAC-SHA256 (`SESSION_SECRET`), `Secure` bila `COOKIE_SECURE=true`.
- **5 Permissions**: `metadata:read`, `metadata:write`, `glossary:approve`, `ingestion:run`, `admin:manage`.
- **6 Roles seed** (`00003_seed_rbac.sql`, data-driven):
  - `viewer`: `metadata:read`
  - `custodian`, `data_engineer`: `metadata:read`, `metadata:write`, `ingestion:run`
  - `data_steward`, `data_owner`: `metadata:read`, `metadata:write`, `glossary:approve`
  - `admin`: semua 5 permission (tanpa bypass hardcode)
- **Dev users seed**: `admin@`, `engineer@`, `custodian@`, `viewer@` (global); `steward@`, `owner@` (domain `mining`); `norole@lensadata.local` (tanpa binding — bukti default-deny).
- **Semantik `authz.Can(user, perm, domainID)`**: `domainID == nil` hanya menghitung binding global; `domainID != nil` adalah union binding global dan domain terkait.
- **User & Domain CRUD** (`/settings/users`, `/domains`): manajemen user (soft delete, anti-lockout admin global terakhir, anti-self-delete), role binding per domain/global, serta dynamic domain dengan default owner/steward (`inherited` vs `override`).

### 2. Catalog Explore, FQN Routing & Inline Editing
- **FQN kanonik 4 segmen full lowercase**: `<service>.<database>.<schema>.<name>`. Route UI: `/dashboard`, `/explore`, `/table/:fqn/{schema,quality,profile,properties,sql,lineage,security,sample-data}`.
- **Pencarian & Filter**: ParadeDB BM25 + ILIKE trigram lintas nama, FQN, deskripsi, nama/deskripsi kolom, dan tags; filter service, database, schema, domain, tipe aset (`model`, `source`, `seed`, `snapshot`, `table`, `view`, `semantic_view`), run status, certification, PII, security/policy, data product, dan unified tags.
- **Inline Edit** (`POST /api/v1/catalog/assets/{id}/edits`): edit deskripsi aset/kolom, owner/steward/tier/certification, unified tags, dan glossary terms langsung di halaman detail dengan optimistic locking (`base_edit_version`). `admin` global & `data_owner` domain → simpan langsung (`mode: applied`); `data_steward`/`data_engineer`/`custodian` → tiket approval `pending_owner`.
- **Manual Override Locks (`manual_overrides`)**: edit manual tidak tertimpa saat re-ingest Snowflake atau dbt; mengosongkan override membuka kembali kunci dan kembali mewarisi dari domain/source.

### 3. Governance, Business Glossary, Unified Tags & Approval Workflow
- **Business Glossary** (`/glossary`, `/glossary/:id`): pembuatan, usulan pembaruan/deprecate (dengan optimistic locking `base_version`), tautan ke aset atau kolom (inline di tab Schema), dan pencarian BM25.
- **Unified Tags & Tag Groups** (`/tags`): grup sistem (`sensitivity` exclusive, `pii` exclusive, `dbt`, `general`, `snowflake`) + grup custom, penegakan mutually-exclusive (`409` dengan opsi `replace_in_group`), dan sinkronisasi propagasi PII/sensitivity.
- **Approval 2-Tahap** (`/approvals`, `/approvals/:id`): Step 1 (`data_steward` global/domain atau `admin`) → Step 2 (`data_owner` global/domain atau `admin`), live diff, satu tiket aktif per `(target_id, request_type)`, audit log penuh.
- **Propagasi & Rekonsiliasi Klasifikasi**: klasifikasi `severity >= 2` (`confidential`, `restricted`, `pii`) dipropagasi otomatis ke downstream via `lineage_edges` & `lineage_column_edges` (`source='propagated'`, tidak menimpa `manual`) dan direkonsiliasi saat ingest lineage baru atau penghapusan klasifikasi hulu.
- **Governance Scorecard** (`/dashboard`): cakupan deskripsi, owner/steward efektif, aset terverifikasi, jumlah PII, avg DQ score, term disetujui, dan pending approvals (ter-scope `metadata:read`).

### 4. Multi-Source Lineage & Impact Analysis
- **React Flow Explorer** (tab **Lineage** pada detail aset & Marketplace): layout dagre, filter arah Upstream/All/Downstream, filter sumber (`All`/`dbt`/`Snowflake`), depth 1–10, toggle **Column lineage**, pencarian node/kolom, trace path, minimap, dan panel inspektor.
- **Impact Analysis** (`GET /api/v1/catalog/assets/{id}/impact?depth=&column=`): ringkasan downstream per domain/tipe, jumlah aset PII & terverifikasi terdampak.
- **Sumber Lineage & Prioritas**:
  1. `dbt` (5) — `manifest.json` + `sqlglot` column lineage
  2. `snowflake_ddl` & `snowflake_semantic_view` (4) — DDL views/dynamic tables & Semantic Views
  3. `snowflake_dependency` (3) — `OBJECT_DEPENDENCIES`
  4. `query_history` & `snowflake_access_history` (2) — `sqlglot` schema-aware parsing (dedupe `QUERY_PARAMETERIZED_HASH` + watermark) & `ACCESS_HISTORY` SQL Pushdown (`LATERAL FLATTEN`)
  5. `snowflake_get_lineage` (1) — opt-in `SNOWFLAKE.CORE.GET_LINEAGE` (table & optional column, thread-local pooled & checkpointed)

### 5. Data Quality & `DQ_CURRENT_SCORE`
- **Assertions & Summary** (`/quality` & tab **Data Quality**): metrik terfilter (`pass`/`fail`/`warn`/`error`/`skipped`/`not_run`/`blocking`), distribusi dimensi, pagination server-side, dan drawer inspeksi SQL/timing/metadata.
- **`DQ_CURRENT_SCORE`** (`GET /api/v1/quality/scores`, `GET /api/v1/catalog/assets/{id}/dq-score`): skor kualitas per aset & dimensi dihitung otomatis saat ingest dbt / pembuatan assertion manual, plus sinkronisasi opsional dari tabel Snowflake (`include_dq_scores`) tanpa menimpa skor dbt.

### 6. Service Registry & Ingestion (dbt + Snowflake)
- **Service Registry (`/settings/ingestion`)**: kelola service `snowflake`, `dbt`, dsb. (`target_service_id` mengikat dbt ke service warehouse target sehingga FQN menyatu tanpa duplikasi).
- **Kredensial Terenkripsi**: password, private key RSA (`.p8`/`.pem`), dan passphrase diinput di UI dan disimpan terenkripsi **AES-256-GCM** di `services.secrets_enc` (kunci diturunkan dari `SESSION_SECRET`), tidak pernah disimpan di `.env` atau dikembalikan oleh API.
- **Upload dbt via UI / CLI**: drawer **Upload Artifacts** (`POST /api/v1/ingestion/dbt/upload`, max 100 MiB) atau CLI `python -m metadata_worker ingest-dbt --dir <path>`. Mendukung `manifest.json` (wajib), `catalog.json`, `run_results.json`; auto-sync `meta.data_domain` & `meta.data_owner` (dengan placeholder user) serta profil statistik catalog.
- **Stateful Async Snowflake Ingestion**:
  - `POST /api/v1/services/{id}/run` mengantrekan job River `snowflake_ingest` (`409` jika sudah ada run aktif pada service yang sama); worker berjalan async (`202`) dengan polling status & batas timeout `SNOWFLAKE_JOB_TIMEOUT` (default `2h`).
  - Checkpoint per fase di shared volume `lensadata_uploads` (`tables`, `columns`, `constraints_ddl`, `tags`, `semantic_views`, `policies`, `grants`, `sample_data`, `sample_queries`, `object_dependencies`, `dq_scores`, `marketplace_listings`, `get_lineage`, `extract`, `access_history`, `query_history`, `send`) dengan dukungan **Resume Run** (`POST /api/v1/ingestion/runs/{run_id}/retry`).
  - Zero-data-loss merge antara Snowflake × dbt × manual overrides + soft stale detection (`deleted_in_source_at`).
  - Terstruktur log viewer (`GET /api/v1/ingestion/runs/{run_id}/logs`) dan live progress bar.

### 7. Semantic Views, Security, Sample Data & Internal Marketplace
- **Semantic Views & Security** (tab **Security**): `is_secure`, `snowflake_owner_role`, `asset_policies`, `asset_grants`, dan flag kolom `is_masked`.
- **Sample Data & Sample Queries** (tab **Sample Data** & sub-tab **Sample Queries** di SQL): opt-in `include_sample_data` dengan redaction berlapis (worker + backend untuk kolom `is_masked`, `pii.sensitive`, `sensitivity.restricted`) dan audit log `asset.sample_data_viewed`.
- **Snowflake Internal Marketplace** (`/marketplace`, `/marketplace/:slug`): katalog read-only Data Products yang di-ingest dari Organizational Listings Snowflake (`SHOW AVAILABLE LISTINGS` / `SHOW LISTINGS`), dapat diakses seluruh user login untuk produk `PUBLISHED` + `public`/`internal`, dengan 7 tab (`Overview`, `Assets`, `Data Dictionary`, `Sample Queries`, `Sample Data` teredaksi, `DQ Metrics`, `Lineage`).

### 8. Settings → Application: Nuke Assets (Admin)
- `POST /api/v1/admin/nuke` (`admin:manage`, body `{"confirm":"NUKE"}`) menghapus seluruh data operasional & konfigurasi dalam satu transaksi sambil mempertahankan admin aktif, role `admin`, dan binding global admin, serta membersihkan folder upload.

---

## Kontrak API & Struktur Direktori

- **`api/openapi.yaml`** — OpenAPI 3.1 (sumber kebenaran REST API). Regenerate tipe TypeScript:
  ```bash
  cd frontend && npm run generate:api
  ```
- **`api/ingestion-schema.json`** — JSON Schema 2020-12 payload ingestion (harus identik byte-per-byte dengan `backend/internal/httpapi/schema/ingestion-schema.json`; diverifikasi otomatis di CI).
- **sqlc** — regenerate Go DB layer setelah mengubah `backend/db/queries/*.sql`:
  ```bash
  cd backend/db && sqlc generate
  ```

```
api/                    openapi.yaml, ingestion-schema.json
backend/                Go: cmd/{api,worker,migrate}, db/{migrations,queries,sqlc.yaml},
                        internal/{auth,authz,catalog,config,database,db,httpapi,integration,jobs,secrets}
frontend/               React 19 + TS + Vite + Tailwind v4 + TanStack Query + React Router + React Flow
worker/                 Python 3.12 + uv + sqlglot + snowflake-connector-python
                        src/metadata_worker/{main,client,dbt_parser,sql_lineage,query_history_parser,
                        internal_server,runlog,snowflake_checkpoint,snowflake_extractor,snowflake/*}
deploy/                 docker-compose.yaml
.github/workflows/      ci.yml
.env.example · Makefile · .gitattributes · .gitignore · .dockerignore
```

---

## Pengujian (Automated Tests)

### Di dalam Docker (membutuhkan stack aktif untuk integration tests DB)
```bash
make test            # semua: backend + worker + frontend
make test-backend    # go vet + go test (unit + integration DB-backed)
make test-worker     # pytest
make test-frontend   # eslint + tsc --noEmit + vite build
```

### Lokal (opsional, di luar Docker)
```bash
# Backend unit tests
cd backend && go vet ./... && go test -count=1 ./internal/auth ./internal/authz ./internal/config ./internal/jobs ./internal/secrets

# Worker tests
cd worker && uv sync --extra dev && uv run pytest -q

# Frontend checks & dev server (proxy ke localhost:8080)
cd frontend && npm install && npm run lint && npx tsc --noEmit && npm run build
cd frontend && npm run dev
```

---

## Checklist Keamanan Sebelum Produksi

- [ ] **Ganti semua secret default** di `.env`: `POSTGRES_PASSWORD`, `SESSION_SECRET` (≥ 32 char acak; identik di `api` & `job-worker` karena menurunkan kunci enkripsi `services.secrets_enc`), `INGESTION_SERVICE_TOKEN`.
- [ ] **Matikan dev auth**: set `APP_ENV=production` (atau nilai selain `development`) agar dev login fail-closed (`404`).
- [ ] **Aktifkan OIDC/SSO asli** (Entra ID / Okta / Keycloak, Authorization Code + PKCE) sebelum produksi.
- [ ] Set `COOKIE_SECURE=true`, `INGESTION_DEBUG_SQL=0`, `LOG_LEVEL=info`, dan jalankan di balik TLS/HTTPS.
- [ ] Batasi akses port `postgres` (`127.0.0.1`) dan `api`; ekspos hanya reverse proxy.
- [ ] Simpan credential dan token di secret manager (bukan `.env` di repo) dan rotasi secara berkala.
- [ ] Hapus/nonaktifkan user seed dev di lingkungan produksi dan pastikan backup DB serta retensi `audit_logs` berjalan.
