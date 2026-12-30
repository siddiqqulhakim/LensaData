# LensaData — Metadata Management & Data Governance

Fondasi **Fase 0** platform internal Metadata Management & Data Governance dengan arsitektur
**Control Plane + Ingestion Worker + Unified Database**, semuanya berjalan di atas Docker Compose.

## Arsitektur Singkat

```
Browser
   │
   ▼
frontend (Nginx, port 3000) ── /api/, /healthz, /readyz ──▶ api (Go chi, :8080)
                                                               │
                 ┌─────────────────────────────────────────────┼───────────────────────┐
                 ▼                                             ▼                       ▼
          postgres (ParadeDB pg17) ◀── river (job queue) ◀── job-worker         ingestion-worker
          pg_search · vector · pg_trgm      (Go River)        (Python, idle loop + self-check)
                 ▲
                 └── migrate (goose + River migrate + seed, exit 0)
```

| Service | Image | Peran |
|---|---|---|
| `postgres` | `paradedb/paradedb:0.28.4-pg17` | PostgreSQL 17 + `pg_search`, `vector`, `pg_trgm` |
| `migrate` | `lensadata-migrate` (Go) | Migrasi goose, migrasi River, seed idempotent, verifikasi ekstensi |
| `api` | `lensadata-api` (Go) | REST API v1, session cookie, RBAC, enqueue River, ingestion endpoint |
| `job-worker` | `lensadata-worker` (Go) | River worker dan contoh job `ping` |
| `ingestion-worker` | `lensadata-ingestion-worker` (Python) | Skeleton worker: self-check kontrak + idle loop |
| `frontend` | `lensadata-frontend` (Nginx) | React 19 + Tailwind v4 (build statis) + reverse proxy |

## Prasyarat

- Docker Desktop / Docker Engine + Docker Compose v2
- Tidak perlu memasang Go, Node.js, Python, atau `goose` di host.
- `make` opsional (semua target menelepon `docker compose`).

## Menjalankan Semua Layanan

```bash
cp .env.example .env
docker compose -f deploy/docker-compose.yaml up -d --build
```

Atau lewat Makefile:

```bash
make env      # salin .env.example -> .env bila belum ada
make up       # docker compose up -d --build
make ps       # status service
make logs     # follow logs
make down     # hentikan stack (data tetap tersimpan)
make reset-db # hapus volume DB dan bangun ulang dari migrasi
make migrate  # jalankan ulang migrate (goose + River + seed, idempotent)
```

Setelah `make up`:

- Frontend: http://localhost:3000
- API langsung (opsional): http://localhost:8080 (127.0.0.1)
- Postgres: `127.0.0.1:5432` (user/password dari `.env`)

### Urutan startup

1. `postgres` healthcheck `pg_isready`
2. `migrate` menunggu `postgres` healthy → goose (3 migrasi) → River migrate → verifikasi `pg_search`, `vector`, `pg_trgm` → exit 0
3. `api` menunggu `migrate` `service_completed_successfully` → healthcheck `/readyz`
4. `job-worker` menunggu `migrate` sukses
5. `ingestion-worker` menunggu `api` healthy → self-check schema + cek `/healthz` → idle loop
6. `frontend` menunggu `api` healthy

## Data Seed (Idempotent)

Seed ada di `backend/db/migrations/00003_seed_rbac.sql`.

**Domains:** `mining` (Mining Operations), `processing` (Processing Plant), `ops` (Platform Operations), `default`.

**Permissions (5):** `metadata:read`, `metadata:write`, `glossary:approve`, `ingestion:run`, `admin:manage`.

**Roles (6, data-driven — bisa ditambah via SQL, permission diatur di `role_permissions`):**

| Role | Permissions |
|---|---|
| `viewer` | `metadata:read` |
| `custodian` | `metadata:read`, `metadata:write`, `ingestion:run` |
| `data_engineer` | `metadata:read`, `metadata:write`, `ingestion:run` |
| `data_steward` | `metadata:read`, `metadata:write`, `glossary:approve` |
| `data_owner` | `metadata:read`, `metadata:write`, `glossary:approve` |
| `admin` | semua 5 (termasuk `admin:manage`) |

**Dev users untuk login:**

| Email | Role | Scope |
|---|---|---|
| `admin@lensadata.local` | `admin` | global |
| `engineer@lensadata.local` | `data_engineer` | global |
| `custodian@lensadata.local` | `custodian` | global |
| `steward@lensadata.local` | `data_steward` | domain `mining` |
| `owner@lensadata.local` | `data_owner` | domain `mining` |
| `viewer@lensadata.local` | `viewer` | global |
| `norole@lensadata.local` | — (tidak ada binding) | default-deny |

### Default-deny & semantik RBAC

- User tanpa `user_role_bindings` punya **permission kosong**: tetap bisa login dan melihat `/me`,
  tetapi semua aksi sensitif (`/admin/*`, `/jobs/ping`) mengembalikan `403`.
- Tidak ada bypass hardcode untuk role `admin`; akses admin datang dari binding role `admin` yang memiliki
  permission `admin:manage`.
- `authz.Can(user, perm, domainID)`:
  - `domainID == nil` → hanya binding global (`domain_id IS NULL`) yang dihitung.
  - `domainID != nil` → binding global **atau** binding untuk domain tersebut (union).
- `GET /api/v1/me` mengembalikan `role_bindings` per domain **dan** `domain_permissions` (permission efektif per
  domain, dihitung di server dengan semantik `authz.Can`) untuk helper navigasi lintas-domain di UI.

## Login Dev (Fail-Closed)

Dev-mode local login **hanya aktif saat `APP_ENV=development`** (exact match).
Di environment lain (`production`, `staging`, `dev`, dsb.) `GET /api/v1/auth/login` dan
`POST /api/v1/auth/dev-login` mengembalikan `404`.

Langkah di UI:

1. Buka http://localhost:3000 → diarahkan ke `/login`.
2. Pilih salah satu user seed (mis. `admin@lensadata.local`).
3. Cookie sesi `HttpOnly`, `SameSite=Lax`, ditandatangani HMAC-SHA256 (`SESSION_SECRET`), `Secure` bila `COOKIE_SECURE=true`.
4. `GET /api/v1/auth/callback` mengembalikan `404` (OIDC belum diaktifkan di Fase 0).

## Menguji Job `ping` (End-to-End)

Lewat UI: login sebagai `admin@lensadata.local` (atau `engineer@` / `custodian@`), tekan **Test Ping Job** di
Dashboard. UI menampilkan `job_id`.

Lewat curl:

```bash
# 1) login (simpan cookie)
curl -s -c cookies.txt -X POST http://localhost:3000/api/v1/auth/dev-login \
  -H 'Content-Type: application/json' -d '{"email":"admin@lensadata.local"}'

# 2) enqueue ping
curl -s -b cookies.txt -X POST http://localhost:3000/api/v1/jobs/ping
# -> {"job_id":1,"status":"available","enqueued_at":"..."}

# 3) cek status job di tabel river_job
docker compose -f deploy/docker-compose.yaml exec postgres \
  psql -U lensadata -d lensadata -c "SELECT id, state, kind FROM river_job ORDER BY id DESC LIMIT 5;"
# -> completed

# 4) log worker
docker compose -f deploy/docker-compose.yaml logs job-worker | grep ping_job_executed
```

Alur: Browser → Nginx → Go API → River (`InsertTx` transaksional + audit log) → Postgres → Go Job Worker.

## Ingestion Endpoint & dbt Ingestion (Fase 1A)

`POST /api/v1/ingestion/events` dengan header `Authorization: Bearer $INGESTION_SERVICE_TOKEN`.
Payload divalidasi terhadap `api/ingestion-schema.json` (di-*embed* ke binary Go).
Event dengan `metadata.lensadata_dbt` (batch aset + edge dbt) juga meng-upsert
`catalog_assets`, `catalog_columns`, `lineage_edges`, dan `ingestion_runs` dalam satu transaksi.
Event Fase 0 tanpa facet tersebut tetap diterima seperti sebelumnya (hanya `audit_logs`).

```bash
curl -s -X POST http://localhost:3000/api/v1/ingestion/events \
  -H "Authorization: Bearer $INGESTION_SERVICE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "event_type": "COMPLETE",
    "event_time": "2026-01-01T00:00:00Z",
    "producer": "https://lensadata.local/ingestion-worker",
    "run_id": "run-001",
    "job": {"namespace": "mining", "name": "scan.bronze"},
    "outputs": [{"namespace": "mining", "name": "eqt"}],
    "metadata": {"row_count": 10}
  }'
# valid   -> 202 {"accepted":true,"audit_log_id":"...","assets_upserted":N,"edges_upserted":M}
# invalid -> 422 {"error":{"code":"validation_error","details":[...]}}
# token salah/kosong -> 401
```

### Menjalankan Ingest dbt dari folder `target/` lokal

Worker membaca `manifest.json` (wajib), `catalog.json` dan `run_results.json` (opsional) dari folder.

**1. Manual sekali jalan (disarankan untuk target lokal):**

```bash
# DBT_HOST_DIR = folder berisi manifest.json (mis. /path/ke/dbt/target)
docker compose -f deploy/docker-compose.yaml run --rm \
  -v "ABS_PATH_DBT_TARGET:/data/dbt:ro" \
  -e DBT_ARTIFACTS_DIR=/data/dbt \
  --entrypoint python lensadata-ingestion-worker:local \
  -m metadata_worker ingest-dbt --dir /data/dbt --platform snowflake
```

Output: `[chunk 1/N] accepted assets=X edges=Y audit=...`; exit code non-zero bila ada chunk gagal.
Gunakan `--dry-run` untuk melihat jumlah chunk tanpa mengirim. Chunking berbasis ukuran
(default 750 KB / maks 200 aset per event) agar selalu di bawah batas body API 1 MiB.
`run_id = dbt-<manifest.metadata.invocation_id>` sehingga re-ingest file yang sama idempotent.

**2. Auto-ingest saat container start (default compose):**

`.env`:
```
DBT_ARTIFACTS_HOST_DIR=../worker/tests/fixtures/dbt_target   # path relatif terhadap deploy/
DBT_AUTO_INGEST=true
DBT_PLATFORM=
```
`ingestion-worker` mem-mount folder itu ke `/data/dbt` (read-only) dan bila `DBT_AUTO_INGEST=true`
serta `manifest.json` ada, ingest dijalankan sekali saat start lalu masuk idle loop.
Untuk memakai dbt target asli: set `DBT_ARTIFACTS_HOST_DIR` ke path relatif dari folder `deploy/`
atau absolut, lalu `docker compose ... up -d --force-recreate ingestion-worker`.

### Aturan ingest katalog

- **Canonical asset key** lowercase `<platform>.<database>.<schema>.<name>` (UNIQUE).
- **Domain** ditentukan dari `meta.lensadata_domain` → tag yang cocok dengan `domains.slug` → fallback `default`.
- **Non-destructive merge**: deskripsi/tags/kolom yang sudah ada tidak dihapus oleh payload yang lebih kosong
  (`COALESCE(NULLIF(EXCLUDED.x,''), existing.x)`), `tags` dan `source_origin` di-union, `meta` digabung.
- **Idempotent**: ingest payload yang sama berkali-kali tidak menduplikasi aset/kolom/edge/run.
- **Stub**: upstream yang belum terdaftar dibuat sebagai aset `source` dengan `meta.stub=true`.
- **Status run**: status dbt dinormalisasi lowercase (`success`/`error`/`fail`/`warn`/`skipped`/`pass`),
  pesan error (≤500 char) di `meta.dbt.latest_run_message`, kode (≤8 KB) di `meta.dbt.raw_code`/`compiled_code`.
- **Column lineage**: worker menurunkan edge kolom dari compiled SQL model (parser best-effort: CTE, alias,
  `SELECT *` + EXCLUDE/REPLACE, UNION, ekspresi; fallback ke `target/compiled/<package>/<original_file_path>` bila
  `compiled_code` tidak ada) dan dari `column.meta.source_column` (`Direct`/`Derived`; parser = `SQL`).
  Disimpan di `lineage_column_edges` dan dikirim lewat `metadata.lensadata_dbt.column_edges[]`.
- **Lineage explorer**: tab Lineage di halaman detail aset menampilkan graf interaktif (gaya mata-platform) —
  layout berlapis, filter Upstream/All/Downstream, toggle **Column lineage** + cari kolom, trace path,
  pan/zoom (scroll; Ctrl/⌘ + scroll), Fit, drag node + Tidy, fullscreen, minimap, panel detail
  (Reads from / Feeds into / Attributes / Open in Data Catalog). Respons detail memuat `graph`:
  `{nodes[{id, asset_key, name, asset_type, level, columns[{name, data_type}]}], edges[{from,to}],
  column_edges[{from, from_column, to, to_column, transform}], truncated}` (cap 200 node, ter-scope RBAC).
- **Palet badge** (port dari mata-platform): `type` model=blue, source=purple, seed=green, snapshot=violet,
  table=amber, view=teal; `run_status` success/pass=green, error/fail=red, warn=yellow, skipped=gray; domain
  mining=amber, processing=teal, ops=violet, default=gray; source origin dbt=sky. Helper di `frontend/src/lib/badges.ts`.

## Catalog Read API (Fase 1A)

Semua endpoint dilindungi `metadata:read` dengan RBAC domain-scoped (default-deny):

| Method | Path | Keterangan |
|---|---|---|
| GET | `/api/v1/catalog/assets` | list + search `q` (BM25 ParadeDB + ILIKE substring), filter `domain`, `asset_type`, `platform`, `run_status`, `tag`; `limit` (default 25, max 100), `offset`, `sort` (asset_key/name/updated_at) |
| GET | `/api/v1/catalog/assets/{id}` | detail + `columns[]` + `upstream[]`/`downstream[]` + `graph{nodes,edges,column_edges}` (`?depth=1..10`, default 5) |
| GET | `/api/v1/catalog/summary` | `assets_total`, `by_type[]`, `by_domain[]`, `last_ingestion` (hanya domain yang boleh dibaca) |

- Global `metadata:read` (admin@, viewer@, engineer@, custodian@) → semua domain.
- Domain-scoped (steward@/owner@ di `mining`) → hanya domain `mining`; akses detail di luar domain → 403.
- Tanpa `metadata:read` di domain mana pun (norole@) → 403.

## Fase 2 — Data Governance & Approval Workflow

**Glossary** (`/glossary`, `/glossary/:id`):
- `GET /api/v1/glossary/terms` (search BM25 + ILIKE, filter domain/status), `GET /api/v1/glossary/terms/{id}` (links + pending approvals).
- `POST /api/v1/glossary/terms` (`metadata:write` di domain) → term `pending_approval` + tiket `glossary_create`.
- `POST /api/v1/glossary/terms/{id}/propose-update` (`base_version` wajib, no-op ditolak 422) & `propose-deprecate`.
- `POST /glossary/terms/{id}/links` & `DELETE .../links/{link_id}` (validasi kolom, 200 idempotent).

**Governance aset** (`/discover/assets/:id` tab **Governance**):
- `GET /api/v1/governance/classifications` (public/internal/confidential/restricted/pii), `GET /api/v1/governance/users`.
- `POST /api/v1/catalog/assets/{id}/governance-requests` → tiket `asset_certification` | `asset_ownership` | `classification_change`.
- Detail aset memuat `certification_status`, `tier`, `owner_name`, `steward_name`, `classifications[]` (manual/propagated), `glossary_terms[]`.

**Approval 2-tahap** (`/approvals`, `/approvals/:id`):
- Step 1 hanya role binding `data_steward` (global atau domain tiket) / `admin` global; Step 2 hanya `data_owner` (global/domain) / `admin` global.
- `GET /api/v1/approvals` (`status`, `domain`, `mine`, `actionable_only`), detail dengan langkah + diff live, `POST .../decision` (reject wajib comment), `POST .../cancel` (pembuat atau admin).
- Optimistic locking `base_version`; satu tiket aktif per `(target_id, request_type)` (409); semua aksi ditulis ke `audit_logs`.
- **Propagasi klasifikasi**: klasifikasi `severity >= 2` (confidential/restricted/pii) dipropagasi sinkron ke downstream via `lineage_edges` (aset) dan `lineage_column_edges` (kolom) dengan `source='propagated'`, `propagated_from_asset_id`; idempotent dan tidak menimpa `manual`.

**Scorecard** (`GET /api/v1/governance/scorecard`, blok di Dashboard): `assets_total`, `with_description_pct`, `with_owner_pct`, `with_steward_pct`, `verified_pct`, `pii_assets_count`, `approved_terms_count`, `pending_approvals_count` — scoped ke domain yang boleh dibaca (`metadata:read`), filter `?domain=`.

**Palet badge** baru di `frontend/src/lib/badges.ts`: `certificationBadgeClass`, `tierBadgeClass`, `classificationBadgeClassByCode`, `glossaryStatusBadgeClass`, `approvalStatusBadgeClass`, `stepStatusBadgeClass`.

## Fase 3 — `sqlglot` Lineage, React Flow Impact, Inline Edit, Rekonsiliasi PII & Quality

- **Worker `sqlglot`** (`sql_lineage.py`): table & column lineage berbasis `sqlglot.lineage`/`parse_one` (CTE, alias, JOIN, UNION, subquery FROM, multi-schema), transform `Direct`/`Derived`/`SQL`; pengurutan topologis aset agar `column_edges` tidak hilang lintas batch.
- **Query History** (`query_history_parser.py`): `python -m metadata_worker ingest-queries --file <path.jsonl> [--platform snowflake]`; fixture `worker/tests/fixtures/query_history.jsonl` (CTAS/INSERT/MERGE). Facet `metadata.lensadata_queries`.
- **React Flow Lineage** (`@xyflow/react` + `@dagrejs/dagre`): `/lineage` (pemilih aset + Impact Analysis) dan tab Lineage di `/discover/assets/:id`; node card (badge tipe/domain/PII/certification/tier), expand kolom, toggle Column lineage, filter arah Upstream/All/Downstream, depth 1/2/3/5/10, search node/kolom, trace path, panel detail, minimap/controls/fit.
- **Impact Analysis API**: `GET /api/v1/catalog/assets/{id}/impact?depth=1..10&column=<optional>` → `total_downstream_assets`, `by_domain[]`, `by_asset_type[]`, `pii_impacted_count`, `verified_impacted_count`, `max_depth`, `impacted_assets[]` (`matched_columns`).
- **Rekonsiliasi propagasi PII**: sinkron dalam transaksi saat ingest `lineage_edges`/`lineage_column_edges` baru (`classification.propagated`), dan pembersihan `propagated` saat klasifikasi manual hulu dihapus (`classification.propagation_removed`); tidak menimpa `manual`.
- **Inline Edit** di `/discover/assets/:id` (tanpa modal): deskripsi aset/kolom, tags chip, owner/steward/tier/certification, klasifikasi, linked glossary terms; action bar sticky "X perubahan belum disimpan" (Batal / Simpan Perubahan atau Simpan & Ajukan Approval). Endpoint `POST /api/v1/catalog/assets/{id}/edits` (`base_edit_version` wajib; stale → 409): **admin global → `mode: applied`** (langsung tersimpan + `audit_logs asset.direct_edit`), **role lain dengan `metadata:write` → `mode: pending_approval`** tiket `asset_metadata_edit` (2 tahap steward → owner). `GET` detail memuat `edit_version` & `can_direct_save`.
- **Quality basics**: migrasi `00007` (`asset_profiles`, `quality_assertions`, `catalog_assets.edit_version`), integrasi dbt test (`metadata.lensadata_dbt.quality_assertions[]` → upsert status), endpoint `GET/POST /api/v1/quality/assertions`, `GET /api/v1/quality/summary`, `GET /api/v1/catalog/assets/{id}/quality-summary`; halaman `/quality` (pass rate, filter domain/status, tabel) + badge DQ di detail aset.
- **Discover**: toolbar search sticky langsung di bawah header (`flex-1 min-w-[260px]`, debounce/Enter, `?q=`), satu baris dengan filter Domain/Type/Run Status/Certification/PII/Tag.

## Fase 3.6 — Dynamic Domains, Role Assignment, Inherited Owner/Steward & Ingestion Menu

- **Domain CRUD (admin, `admin:manage`)**: `GET/POST /api/v1/admin/domains`, `PATCH/DELETE /api/v1/admin/domains/{id}`. Slug `^[a-z0-9][a-z0-9_-]*$` (duplikat → 409), default owner/steward, `is_active` (domain `default` tidak bisa dinonaktifkan/dihapus), delete ditolak 409 jika masih direferensikan aset/glossary/approval/binding. Audit: `domain.created/updated/deleted`.
- **Role binding (admin)**: `POST /api/v1/admin/users/{id}/bindings` (`role_name`, `domain_id` null=global; duplikat 409, role/domain invalid 422), `DELETE /api/v1/admin/users/{id}/bindings/{binding_id}` dengan **anti-lockout**: binding `admin` global terakhir → 409. Audit: `role_binding.created/deleted`.
- **Worker domain dinamis**: `KNOWN_DOMAIN_SLUGS` dihapus; worker meneruskan kandidat slug lowercase (`meta.lensadata_domain` → tag → `default`), backend mencocokkan ke tabel `domains` (`is_active=TRUE`, fallback `default`).
- **Inherited owner/steward**: `catalog_assets.owner_user_id` tetap NULL bila tidak di-override; nilai efektif = `COALESCE(asset, domain.default_*)`. Response list/detail memuat `owner_user_id/owner_name/owner_source` (`asset`|`domain`|`none`) dan sama untuk steward; detail juga `explicit_owner_user_id`/`explicit_steward_user_id`. UI menampilkan label `(inherited from <domain>)` / `(override)`; inline edit mengosongkan override untuk kembali inherit. Scorecard `with_owner_pct`/`with_steward_pct` memakai nilai efektif.
- **Menu Ingestion (`/ingestion`)** — upload artefak dbt via UI (shared named volume `lensadata_uploads` mounted di `api`, `job-worker`, `ingestion-worker`):
  - `POST /api/v1/ingestion/dbt/upload` (multipart: `manifest` wajib, `catalog`/`run_results` opsional, `platform` opsional; 100 MiB cap; `ingestion:run`), simpan ke `/data/uploads/<run_id>/`, buat `ingestion_runs` (`queued`, `uploaded_by`), audit `ingestion.dbt.uploaded`, enqueue River job `dbt_upload_ingest` → 202 `{run_id, job_id, status}`. Nginx di frontend memakai `client_max_body_size 105m` agar upload multipart tidak ditolak `413` sebelum mencapai Go API.
  - `job-worker` memanggil `POST http://ingestion-worker:8090/internal/ingest-dbt` (Bearer `INGESTION_SERVICE_TOKEN`); `ingestion-worker` menjalankan parser dbt & mengirim event memakai `run_id` upload → status `completed`/`failed` + `error_message`; folder upload dibersihkan setelah selesai, dan kegagalan job di-*cancel* (tidak retry otomatis) karena folder sudah dihapus.
  - **Chunking aman untuk artefak besar**: `build_events` memecah `quality_assertions` (dan `column_edges` yang meluap) ke batch metadata-only tambahan dengan `run_id` yang sama sehingga tiap request tetap di bawah batas body API 1 MiB (target Amman: 100 aset + 1.250 assertion → 4 event, maks ~749 KB).
  - `GET /api/v1/ingestion/runs` (riwayat run, filter `source_type`/`status`) + tabel history di UI dengan polling 3 detik saat ada run `queued`/`running`.
- **Admin UI**: tab **Domains** (tabel + New/Edit/Deactivate/Delete), **Users** (Assign Role + revoke binding), **System & Diagnostics**, **Roles & Permissions**. Sidebar **Ingestion** tampil untuk user dengan `ingestion:run` atau `admin:manage`.

## Fase 3.8 — FQN Routing, User CRUD, Enriched Data Quality

### FQN & URL semantik
- Format FQN 4 segmen: `<service>.<database>.<schema>.<name>` (mis. `amman_snowflake.dev_ent_amman_data.sch_silver.tbl_x`). `platform` tetap kolom terpisah; `service_name` disimpan dan di-index di `catalog_assets`. Migrasi `00009` menulis ulang `asset_key` lama `snowflake.*` → `amman_snowflake.*`.
- Upload dbt menerima field opsional `service_name`; dari UI, upload dilakukan lewat drawer **Upload Artifacts** pada service dbt (mengirim `service_id`, prefix FQN mengikuti target service).
- API baru: `GET /api/v1/catalog/assets/by-fqn/{fqn}` (case-insensitive). List API menambah filter `service`, `database`, `schema`, `data_product`. Detail/list menyertakan `fqn` dan `service_name`.
- Route frontend: `/dashboard`, `/explore`, `/table/:fqn/schema|quality|properties|sql|lineage`, `/domains`, `/settings`, `/settings/users`, `/settings/ingestion`. Redirect legacy: `/discover` → `/explore`, `/discover/assets/:uuid` → `/table/:fqn/schema`, `/ingestion` → `/settings/ingestion`. Breadcrumb `Service > Database > Schema > Table` menaut ke `/explore?...`.
- Sidebar: Dashboard, Explore, Domains, Data Quality, Glossary, Approvals, Settings (sub: Users, Ingestion). Lineage/Admin/Marketplace dihapus dari sidebar (Lineage pindah ke tab aset).

### Manajemen User (`/settings/users`)
- CRUD admin (`admin:manage`): `GET /admin/users?q=&role=&status=&limit=&offset=` (total/limit/offset), `POST /admin/users`, `PATCH /admin/users/{id}`, `DELETE /admin/users/{id}`.
- `bindings[]` replace-on-write (duplikat role+scope → 422); email unik (409); DELETE = soft delete (`is_active=false` + cabut semua binding, email tidak bisa dipakai ulang); tolak self-delete & admin global terakhir (409). Audit `user.created/updated/deleted`.

### Data Quality & ingestion dbt diperkaya
- Manifest: `meta.dbt.project` (dbt_version, project_name, adapter_type, generated_at, invocation_id, dbt_schema_version), config model (materialized, incremental_strategy, unique_key, on_schema_change, full_refresh, cluster_by, transient, access, persist_docs, contract, post-hook), custom meta (`data_product`, `data_domain`, `data_owner`, `source_system`, `dq_filter` + seluruh raw meta), file info (fqn, relation_name, checksum, refs, sources, original/patch path). Kolom: `constraints`, `quote`.
- catalog.json: statistik (`row_count`, `bytes`, `last_modified`, ...) → `meta.dbt.catalog_stats` + upsert `asset_profiles`; komentar → `meta.dbt.catalog_comment`.
- Test dbt: field lengkap (dimension, severity, blocking, threshold_pct, level, dbt_unique_id, attached_node, alias, original_file_path, fail_calc, warn_if, error_if, where, raw_code, compiled_code, tags, failures, execution_time, message, kwargs, test_metadata, meta, timing). Status: `pass`/`fail`/`warn`/`error`/`skipped`; tanpa hasil run → `not_run` (UI "Not Run (Manifest Only)").
- Tabel `quality_assertions` diperluas (typed columns + JSONB kwargs/test_metadata/meta/timing). `GET /quality/assertions` mendukung `fqn`, `dimension`, `severity`, `blocking`, `level`, `status`, `q`; `GET /quality/summary` memuat `error`, `skipped`, `not_run`, `blocking_total`, `by_dimension[]`.
- UI `/table/:fqn/quality` dan `/quality`: summary cards clickable, distribusi dimensi, filter lengkap, tabel test, drawer detail (condition/filter/source_sql/violation_sql/raw_code/compiled_code + atribut).
- Properties tab: grup Model, dbt config, Custom meta, File & project info, Catalog stats, Profile. SQL tab default `raw_code`, toggle compiled hanya bila tersedia.

## Fase 3.9 — dbt Meta Governance Sync, Profile Tab, Quality UX & Inline Glossary

### Sinkronisasi `meta.data_domain` & `meta.data_owner`
- Migrasi `00010`: `catalog_assets.domain_source` (`default|dbt|manual`); auto-create domain dari `data_domain` (slug snake_case, mis. `Equipment & Haulage Operations` → `equipment_haulage_operations`, `name` = display name); auto-create placeholder user inactive (`<slug>@placeholder.local`, tanpa permission login) untuk `data_owner` tanpa match; backfill semua aset existing.
- Backend `syncDbtGovernance` per aset saat ingest: `SyncDbtDomain` hanya bila `domain_source <> 'manual'`; `SyncDbtOwner` hanya bila `meta.governance.owner_manual` bukan true (override manual via inline edit/approval menyetel penanda; mengosongkan owner menghapus penanda).
- `GET /api/v1/governance/users` menyertakan placeholder inactive (`is_active:false`); dropdown owner menampilkan label `(placeholder)`.
- Worker `_build_columns` mencocokkan nama kolom manifest/catalog case-insensitive (mencegah duplikat lowercase/UPPERCASE); migrasi `00011` membersihkan duplikat existing.

### Profile tab (`/table/:fqn/profile`)
- Urutan tab: `Schema | Data Quality | Profile | Properties | SQL | Lineage`. Properties hanya Model, dbt config, Custom meta, File & project info.
- `GET /catalog/assets/{id}/profile` menambah `has_stats`, `last_modified`, `catalog_stats`, `columns[]` (tipe/ordinal/deskripsi). UI: KPI cards (Row count ringkas+tooltip penuh, Table size, Last modified, Profiled at, Has Stats), tabel Column Stats, accordion `Raw catalog stats JSON` tertutup.

### Data Quality: filter-aware summary + pagination + drawer redesign
- `GET /quality/assertions` & `/quality/summary` memakai filter identik: `domain`, `service`, `asset_id`, `fqn`, `dimension`, `severity`, `blocking`, `level`, `status`, `q`; assertions mendukung `page`, `page_size` (default 25, max 200; alias `limit`), `offset`; response memuat `page`/`page_size`.
- Summary menghitung ulang semua metrik (`total/pass/fail/warn/error/skipped/not_run/blocking_total/pass_rate_pct/by_dimension[]`) dari set terfilter.
- UI quality explorer: Pass Rate ring + kartu status clickable (Total..Blocking), pill dimensi dengan progress bar, toolbar h-10 + Reset filters, pagination server-side (Showing X–Y of Z, page size 25/50/100), baris tabel clickable (tanpa kolom chevron), drawer dengan close `×`/Esc/backdrop, execution summary terformat (durasi `172 ms`/`1.25 s`), SQL viewer bertab + Copy, timing breakdown, dan satu accordion `Raw metadata (JSON)` tertutup.

### Toolbar & inline glossary
- Toolbar Glossary/Explore/Users/Quality diseragamkan (`h-10`, `gap-3`, padding simetris `p-4`; Glossary punya Reset filters).
- Glosarium kolom di tabel Schema bisa inline: chip term `×` untuk unlink dan `+ term` dropdown searchable per kolom; card Globe di right rail hanya asset-level terms. Fix backend `glossary_remove` kini mengirim `TermID` (sebelumnya tidak pernah menghapus).

## Kontrak API


- `api/openapi.yaml` — OpenAPI 3.1 (sumber kebenaran).
- `api/ingestion-schema.json` — JSON Schema 2020-12 payload ingestion.
- Tipe TypeScript di-generate dengan `openapi-typescript`:
  ```bash
  cd frontend && npm run generate:api
  ```
  File hasil: `frontend/src/api/schema.d.ts` (di-commit).

### Daftar Endpoint

| Method | Path | Auth | Keterangan |
|---|---|---|---|
| GET | `/healthz` | publik | liveness |
| GET | `/readyz` | publik | readiness (cek Postgres) |
| GET | `/api/v1/auth/login` | dev only | daftar user dev |
| POST | `/api/v1/auth/dev-login` | dev only | set cookie sesi |
| GET | `/api/v1/auth/callback` | — | 404 (OIDC nonaktif) |
| POST | `/api/v1/auth/logout` | publik | hapus cookie |
| GET | `/api/v1/me` | sesi | profil, roles, permissions, `role_bindings`, `domain_permissions` |
| GET | `/api/v1/admin/overview` | `admin:manage` | counts + 10 audit log terbaru |
| GET | `/api/v1/admin/users` | `admin:manage` | user + bindings |
| GET | `/api/v1/admin/roles` | `admin:manage` | role + permissions |
| GET | `/api/v1/admin/permissions` | `admin:manage` | daftar permission |
| POST | `/api/v1/jobs/ping` | `ingestion:run` | enqueue ping ke River |
| POST | `/api/v1/ingestion/events` | Bearer service token | validasi + catat ingestion event |

Error memakai envelope `{"error":{"code","message","request_id","details"}}`; setiap respons membawa `X-Request-ID`.

## Automated Tests (di dalam Docker)

Pastikan stack sudah up (`make up`), lalu:

```bash
make test            # semua: backend + worker + frontend
make test-backend    # go vet + go test (unit + integration DB-backed) di Docker
make test-worker     # pytest di Docker
make test-frontend   # eslint + tsc --noEmit + vite build di Docker
```

Cakupan test:

- `authz.Can()`: global role, domain-scoped role, default-deny, union global+domain, admin.
- Session signer: issue/verify, tampered, expired, wrong secret.
- Config `IsDev()` fail-closed.
- Middleware: `401` tanpa sesi, `403` kurang permission, `/me` untuk user tanpa role.
- Dev login fail-closed di luar `APP_ENV=development` (404).
- `/me` `role_bindings` + `domain_permissions`.
- River `ping`: enqueue lewat API dan verifikasi status `completed` di tabel `river_job`.
- Ingestion: service token (401), validasi schema (422), sukses (202 + `audit_logs`).
- Worker Python: validasi payload eksternal terhadap `api/ingestion-schema.json`.

## Pengembangan Lokal (opsional, di luar Docker)

```bash
# Frontend dev server (proxy ke localhost:8080)
cd frontend && npm install && npm run dev

# Worker tests
cd worker && uv sync --extra dev && uv run pytest -q

# Regenerate sqlc (setelah mengubah query di backend/db/queries)
cd backend && sqlc generate
```

Generation SQL: `sqlc` menghasilkan `backend/internal/db/*.go` (di-commit, jadi build Docker tidak membutuhkan sqlc).

## Struktur Direktori

```
api/                    openapi.yaml, ingestion-schema.json
backend/                Go: cmd/{api,worker,migrate}, db/{migrations,queries}, internal/{auth,authz,config,database,db,httpapi,jobs,integration}
frontend/               React 19 + TS + Vite + Tailwind v4 + TanStack Query + React Router
worker/                 Python 3.12 + uv + jsonschema + httpx (skeleton)
deploy/docker-compose.yaml
.github/workflows/ci.yml
.env.example · Makefile · .gitattributes · .gitignore
```

## Checklist Keamanan Sebelum Produksi

- [ ] **Ganti semua secret default** di `.env`: `POSTGRES_PASSWORD`, `SESSION_SECRET` (≥ 32 char acak), `INGESTION_SERVICE_TOKEN`.
- [ ] **Matikan dev auth**: set `APP_ENV=production` (atau nilai selain `development`). Dev login akan fail-closed (404).
- [ ] **Aktifkan OIDC/SSO asli** (Entra ID / Okta / Keycloak) dengan Authorization Code + PKCE sebelum produksi — belum diimplementasikan di Fase 0.
- [ ] Set `COOKIE_SECURE=true` dan jalankan di balik TLS/HTTPS.
- [ ] Batasi akses port `postgres` (127.0.0.1) dan `api`; ekspos hanya reverse proxy.
- [ ] Ganti `APP_ENV`, set `LOG_LEVEL=info`, dan review retensi log/audit.
- [ ] Rotasi credential ingestion worker dan simpan di secret manager (bukan `.env` di repo).
- [ ] Hapus/nonaktifkan user seed dev atau pastikan tidak ada di lingkungan produksi.
- [ ] Pastikan `audit_logs` tidak dapat diubah user aplikasi secara bebas dan backup DB berjalan.


## Settings → Application: Nuke Assets (admin)

`POST /api/v1/admin/nuke` (session + `admin:manage`, body `{"confirm":"NUKE"}`) wipes all
operational + configuration data in one transaction: `catalog_assets`, `catalog_columns`,
`lineage_edges`, `lineage_column_edges`, `quality_assertions`, `asset_profiles`,
`tag_assignments`, `tags`, `tag_groups`, `classifications`, `asset_classifications`,
`business_glossary_terms`, `asset_glossary_links`, `approval_requests`, `approval_steps`,
`services`, `ingestion_runs`, `ingestion_run_logs`, `audit_logs`, `river_job`, `domains`,
plus all other users/roles/bindings/permissions. Kept: the acting admin user, the `admin`
role with its permissions, and the global admin binding (minimal bootstrap so the UI stays
usable). Uploaded dbt artifact folders under `UPLOADS_DIR` are removed best-effort.

UI: **Settings → Application** tab shows a "Danger Zone" card with a **Nuke Assets** button;
the confirmation modal requires typing `NUKE` before the destructive button is enabled.
After a nuke the `default` domain is auto-created on demand by ingestion
(`resolveDomainID` / `IngestDbtBatch`), so ingestion keeps working on a clean catalog.

## Fase 4E — GET_LINEAGE (opt-in), Query-History Folding & tmp Cleanup

- **GET_LINEAGE (opt-in, expensive)**: `connection_config.include_get_lineage=true` calls `SNOWFLAKE.CORE.GET_LINEAGE(OBJECT_NAME => 'DB.SCHEMA.TABLE', OBJECT_DOMAIN => 'TABLE', DIRECTION => 'UPSTREAM'|'DOWNSTREAM', MAX_DISTANCE => N)` once per object inside `databases_include` (parallel workers, `get_lineage_workers` default 8). Only direct rows (`DISTANCE=1`) are stored (`snowflake_get_lineage`); out-of-scope endpoints, `MASKED` (`***`) and `__dbt_tmp`/`_tmp` names are dropped. `get_lineage_max_distance` defaults to 10. This is the source that captures MERGE/task/stream lineage that DDL/OBJECT_DEPENDENCIES miss. Toggle lives in the Service Editor with an explicit cost warning.
- **Column-level (separate, even more expensive toggle)**: `include_get_lineage_column=true` additionally calls GET_LINEAGE per column (`OBJECT_DOMAIN => 'COLUMN'`, `object_name` = `DB.SCHEMA.TABLE.COLUMN`), capped by `get_lineage_max_columns` (default 2000). Rows with both column names map to `lineage_column_edges` (`edge_source='snowflake_get_lineage'`, transform `SQL`); rows without columns are table-level only.
- **QUERY_HISTORY runs alongside GET_LINEAGE**: both are independent opt-in toggles; enabling GET_LINEAGE no longer disables query-history parsing (they are complementary: GET_LINEAGE covers MERGE/task/stream, query history adds parser column lineage).
- **GET_LINEAGE is checkpointed**: runs as a phase between `object_dependencies` and `extract`, saves `get_lineage.json` (cursor + edges) every 25 calls and resumes from `next_index`; progress reports `get_lineage_done/total` and edge counts. Capability probe (`get_lineage`) added to Test Connection.
- **Query-history folding**: query-history events from a Snowflake run now carry the parent `run_id`; `IngestQueriesBatch` accumulates `edges_upserted`/`column_edges_upserted` and `summary.query_history` into the parent run without creating separate `query_history` ingestion_runs rows and without touching its status (`finalize` still closes the run). The Runs tab hides legacy standalone `query_history` rows.
- **tmp filtering**: parser skips queries whose written or upstream table is `*__dbt_tmp`/`*_tmp`/`*_temp`/`*_bak_<n>`; GET_LINEAGE drops the same names. Migration `00019` deletes existing tmp assets (68 rows in dev) and their edges/columns/logs, and deletes legacy `source_type='query_history'` run rows.
- **edge_source priority**: `dbt (4) > snowflake_ddl (3) > snowflake_dependency (2) > snowflake_get_lineage (1) > query_history (1)`; badge label `Snowflake GET_LINEAGE` (fuchsia).

## Fase 4D — Stateful Async Snowflake Ingestion

- **Async job-worker**: `POST /internal/ingest-snowflake` now returns `202` immediately; the extraction runs in a background thread in `ingestion-worker` and `job-worker` polls `GET /internal/ingest-status/{run_id}` every 5s (HTTP client timeouts per request 30s; total job timeout `SNOWFLAKE_JOB_TIMEOUT`, default 2h). This removes the `context deadline exceeded` on long runs while the job stays bounded by River `Timeout`.
- **Checkpoint per run** (`<UPLOADS_DIR>/checkpoints/<run_id>/`, shared `lensadata_uploads` volume): `state.json` (phases/progress/query cursor), `objects.json`, `deps.json`, `extract.json`, `queries.jsonl`. Finished phases (`tables`, `columns`, `constraints_ddl`, `tags`, `object_dependencies`, `extract`, `query_history`, `send`) are skipped on resume (`SNOWFLAKE_STATEFUL=0` disables checkpoints).
- **QUERY_HISTORY** is bounded and resumable: default lookback 24h (`query_history_lookback_hours`, configurable 1–720h, default 24), max 1000 queries (`query_history_limit`, configurable up to 10000), 6h windows (`query_history_window_hours`), composite `(START_TIME, QUERY_ID)` cursor persisted after every page, sqlglot parsing in parallel (`query_history_parse_workers`, default 4). Query events are batched (`query_history_batch_size`, default 50 queries per event instead of 1).
- **Fase 4F — Query/ACCESS_HISTORY parity**:
  - **Dedupe by `QUERY_PARAMETERIZED_HASH`**: repeated SQL shapes are parsed once (latest occurrence kept) before applying the limit.
  - **Schema-aware parsing (optimized)**: query text is sliced to only referenced tables (`_subset_schema`), qualified once per query (`qualify(..., quote_identifiers=False)` + `build_scope`), and reused across target columns (`scope=root_scope, copy=False`), with `ProcessPoolExecutor(initializer=..., max_tasks_per_child=200)` and safety caps (`64 KB` SQL / `150` target columns). Supported statements: `CREATE TABLE AS SELECT`, `CREATE VIEW`, `INSERT`, `MERGE` (SET/INSERT), `UPDATE`.
  - **Prefilter + shape dedupe in Snowflake**: `QUERY_HISTORY` SQL drops `INSERT`/`UPDATE` without `SELECT`, drops `%__dbt_tmp%` and queries `> 64 KB`, excludes `COPY`/`UNLOAD` by default (`query_history_include_copy_unload`), and `QUALIFY ROW_NUMBER() OVER (PARTITION BY QUERY_PARAMETERIZED_HASH ...)` keeps one row per shape before data leaves Snowflake. `query_history_limit` counts unique shapes (default 1000, max 100000); cross-window shape dedupe runs in Python too.
  - **Partial watermark**: a limit-truncated run advances the watermark to the last processed query so the next **Run** continues from there; a completed run advances to `now`. `effective_history_start` resumes from a watermark newer than the lookback even when incremental is off.
  - **Incremental watermark**: `query_history_incremental=true` + `access_history_watermark`/`query_history_watermark` on the `services` row (migration `00020`); the watermark advances only when every window is consumed (a limit-truncated run re-reads the remainder).
  - **ACCESS_HISTORY SQL Pushdown native lineage** (opt-in `include_access_history`, Enterprise+): pushes `LATERAL FLATTEN` over `OBJECTS_MODIFIED[].columns[].directSources` and `baseSources` + `SELECT DISTINCT` + `INNER JOIN "<DB>".INFORMATION_SCHEMA.TABLES` into Snowflake (1 query for 30 days → ~11–30s, <100 MiB RAM), checkpointed to `access_history.json` and merged into `snowflake_access_history` table + column edges (`transform=Native`). Edge priority: `dbt 5 > snowflake_ddl 4 > snowflake_dependency 3 > query_history / snowflake_access_history 2 > snowflake_get_lineage 1`.
  - Service Editor exposes lookback hours, row limit, incremental toggle, and the ACCESS_HISTORY toggle.
- **Assets chunking unchanged** (700 KB / 150 assets); finalize is now emitted as a trailing empty `lensadata_snowflake` batch after query-history events so stale detection runs only once the whole run is ingested.
- **Single-flight per service**: `POST /api/v1/services/{id}/run` returns `409` while a run for that service is `queued`/`running`; body `{"resume":true}` continues the latest failed/partial run from its checkpoint. `POST /api/v1/ingestion/runs/{run_id}/retry` resumes a specific failed/partial run (same `run_id`, progress reset, audit `run.resumed`).
- **Progress API/UI**: `GET /api/v1/ingestion/runs/{run_id}/progress` (session, `ingestion:run`) and `progress` field on the run list; `POST /api/v1/ingestion/runs/{run_id}/progress` (service token) accepts phase progress + terminal `status`. Ingestion UI Runs tab shows a live phase/progress bar and a **Resume Run** action on failed/partial Snowflake runs; **Run Now** switches to the Runs tab.
- **Interrupted runs**: if the checkpoint says `running` but the worker process has no live task (restart/crash), the status poll reports `interrupted` and `job-worker` marks the run `failed` with a clear message so the user can resume.
- **Migration `00018`**: `ingestion_runs.progress JSONB`, `ingestion_runs.checkpoint_path TEXT`.

## Fase 4A — Service Registry, Enhanced Ingestion UI & Core Snowflake Ingestion

### Service Registry (`/api/v1/services`, UI `/settings/ingestion`)
- `services` table (migration `00013_services_and_snowflake_ingestion.sql`): `name` (lowercase slug `^[a-z0-9_$-]+$`), `display_name`, `platform` (`snowflake|dbt|postgres|bigquery|duckdb|spark`), `description`, `target_service_id` (dbt → warehouse service), `connection_config` JSONB, `is_enabled`, last test/run status.
- **No `environment` column**: environments are represented by distinct database names.
- Endpoints: `GET/POST /api/v1/services`, `GET/PATCH/DELETE /api/v1/services/{id}`, `POST .../test` (Snowflake live connection test), `POST .../run` (enqueues River `snowflake_ingest`). Reads need `metadata:read`; mutations need `ingestion:run` or `admin:manage`.
- **Credentials (typed in UI, encrypted at rest)**: password / private key / passphrase are entered in the Add/Edit Service drawer (password field, private key `.p8`/`.pem` upload, optional passphrase). They are sent in a separate `credentials` object, stored **AES-256-GCM encrypted** in `services.secrets_enc` (migration `00017`, key derived from `SESSION_SECRET`) and are **never** stored in `connection_config` nor returned by any API. `GET /services/{id}` returns `credentials_configured: {password, private_key, private_key_passphrase}` (existence only). On PATCH, blank credential fields keep the stored value. `connection_config` keeps only non-secret settings (account/username/role/warehouse/scope/toggles). Legacy `*_env` names are stripped on write and ignored.
- Delete blocked with `409` while another service references it as `target_service_id`; deleting leaves catalog assets intact (`service_id` set to NULL).

### Snowflake auth (password & key-pair) — typed credentials
No `.env` secret references anymore. Credentials are entered in the **Add/Edit Service** drawer and stored encrypted:
- **Password auth**: `auth_type: "password"` + `credentials: {"password": "..."}` (typed in the Password field, masked, never shown again after saving).
- **Key-pair auth**: `auth_type: "key_pair"` + `credentials: {"private_key": "<PEM or base64 PEM>", "private_key_passphrase": "..."}` — the drawer lets you upload the `.p8`/`.pem` file and type the optional passphrase.

Non-secret `connection_config` example:
```json
{
  "account": "ce72134.ap-southeast-3.aws",
  "username": "SVC_LENSADATA_INGEST",
  "role": "RL_INGESTION_LENSADATA",
  "warehouse": "WH_OPS_XS",
  "auth_type": "password",
  "databases_include": ["DEV_ENT_AMMAN_DATA"],
  "schemas_exclude": ["INFORMATION_SCHEMA"],
  "include_views": true, "include_ddl": true,
  "include_constraints": true, "include_object_tags": true
}
```
How secrets flow: API encrypts `credentials` with AES-256-GCM (key derived from `SESSION_SECRET`, migration `00017` `services.secrets_enc`). On Test Connection / Run Now, the API decrypts and forwards the credentials over the internal Docker network to the `ingestion-worker` (worker no longer reads credentials from env vars); the background River job stores only the encrypted blob and the job-worker decrypts it with the same `SESSION_SECRET`-derived key.

### FQN full lowercase & service resolution
- Canonical FQN `<service>.<database>.<schema>.<name>` is **full lowercase** everywhere (DB, API, dbt worker, Snowflake worker). Migration `00013` lowercases existing `asset_key`/`service_name`/`database_name`/`schema_name`/`name` and `catalog_columns.name`.
- When a dbt service has `target_service_id`, the FQN prefix uses the **target warehouse service name** (`BuildAssetFQN`); `POST /ingestion/dbt/upload` accepts optional `service_id` (resolved through `target_service`).
- Columns are matched case-insensitively (`lower(name)`); Snowflake uppercase columns and dbt lowercase columns never duplicate.

### Zero Data Loss Merge Contract (Snowflake × dbt × Manual)
- Snowflake-owned: `table_type`, `ddl`, `last_altered_at`, `asset_profiles` stats (`row_count`/`size_bytes`), physical columns (`data_type`, `ordinal_position`, `is_nullable`, `default_value`, `is_primary_key`, `is_foreign_key`, `foreign_key_ref`), `meta.snowflake`, `source_origin` union (`['dbt','snowflake']`), Snowflake `OBJECT_TAGS` → `snowflake` tag group (`source='snowflake'`, name `TAG_NAME=value`, non-exclusive).
- dbt-owned: description priority over Snowflake COMMENT when non-empty, `meta.dbt` (`raw_code`/`compiled_code` etc.), `materialization`, `latest_run_*`, lineage edges, DQ assertions. dbt ingestion does not clear Snowflake `ddl`/stats/PK-FK.
- **Manual override locks** in `catalog_assets.manual_overrides TEXT[]` (keys `description`, `owner_user_id`, `steward_user_id`, `domain_id`, `tier`, `certification_status`, `column_description:<lower_name>`): inline edit / approval apply add the key when a value is set manually, and remove it when cleared. Snowflake and dbt ingestion skip locked fields.
- `meta` merges per top-level namespace via `merge_asset_meta()` (shallow merge for `meta.dbt`/`meta.snowflake`), never `meta = EXCLUDED.meta`.
- **Stale detection**: every Snowflake upsert stamps `last_seen_run_id = run_id`. The final batch (`finalize: true`) marks active assets of that `service_id` inside the run's database scope whose `last_seen_run_id != run_id` as `deleted_in_source_at = now()` (records `ingestion_runs.assets_stale`); assets seen again have `deleted_in_source_at` cleared. Never hard-deleted.

### Snowflake worker extractor (`worker/src/metadata_worker/snowflake_extractor.py`)
- Reads `INFORMATION_SCHEMA.TABLES`/`COLUMNS`, `SHOW DYNAMIC TABLES`, `SHOW PRIMARY KEYS` / `SHOW IMPORTED KEYS`, `GET_DDL`, and tags via `TABLE(<db>.INFORMATION_SCHEMA.TAG_REFERENCES('<fqn>', 'TABLE'))` with `SNOWFLAKE.ACCOUNT_USAGE.TAG_REFERENCES` fallback. Missing privileges degrade gracefully into `warnings`.
- Streams chunked events (`metadata.lensadata_snowflake`) under the API's 1 MiB limit via `build_snowflake_events` (default 700 KB / 150 assets per chunk); `finalize: true` on the last batch.
- Internal server endpoints: `POST /internal/test-snowflake`, `POST /internal/ingest-snowflake` (Bearer `INGESTION_SERVICE_TOKEN`). `job-worker` River job `snowflake_ingest` calls `/internal/ingest-snowflake`.
- **Long runs**: River's default `JobTimeout` is 1 minute. `SnowflakeIngestWorker.Timeout` overrides it to 50m (HTTP client 45m) and `DbtUploadIngestWorker.Timeout` to 10m (client 5m), so large Snowflake accounts (hundreds of tables, tens of thousands of columns, DDL/tags/query-history) do not fail with `context deadline exceeded`.
- `GET /api/v1/ingestion/runs` now supports `service_id` & `platform` filters and returns `assets_upserted`, `assets_enriched`, `assets_stale`, `warnings[]`, `service_name/service_platform`.

### Ingestion UI (`/settings/ingestion`)
- Two tabs: **Services** (table with platform icon, target, enabled status, asset count, last test/run with compact `w-fit` status pills; actions Test Connection / Run Now for Snowflake, Upload Artifacts for dbt, Edit, Delete) and **Runs** (1-row toolbar: service filter, status filter, Refresh; columns Source / Status / Upserted / Enriched / Stale / Edges (`N table` + `N col`) / Duration / Started / Triggered By; expandable row shows run summary strip, warnings/error cards, and the structured log viewer defaulting to `INFO+` with search/copy/download/expand and per-row SQL detail).
- `+ Add Service` / Edit opens a wide right-side **ServiceEditorDrawer** (`max-w-3xl`, sticky header/footer, 4 section cards: Identity, Connection & Authentication, Scope Filters, Extraction Options with per-toggle descriptions; env-var badge sits next to the field label so long names stay readable; Test Connection shows a capability checklist and a collapsible connection log, auto-open on failure). Plaintext secrets are never accepted/returned.
- **dbt artifact upload** lives in a contextual **DbtUploadDrawer** (`max-w-2xl`) opened from the **Upload Artifacts** button on a dbt service row (or from the dbt ServiceEditorDrawer shortcut). It shows a read-only target context strip (dbt service, target service, FQN prefix bound to the service) and three drop zones (`manifest.json` required, `catalog.json` / `run_results.json` optional); after a 202 the drawer closes and the UI switches to the **Runs** tab. There is no longer a permanent uploader card below the Services table. Manual CLI upload still works with `service_id` or `service_name` (FQN prefix resolves to the target service).
- Asset detail: `PK`/`FK` badges in the Schema column list (FK tooltip shows `database.schema.table.column`), amber `Stale` badge when `deleted_in_source_at` is set, and SQL tab auto-shows `DDL (Snowflake)` when neither raw nor compiled dbt SQL exists.

### Required env vars (Fase 4A)
| Var | Purpose |
|---|---|
| `SESSION_SECRET` | Also used to derive the AES-256-GCM key for `services.secrets_enc` (API + job-worker must share it). Rotating it invalidates stored service credentials (re-enter them). |
