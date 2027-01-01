# MEMORY.md — LensaData Technical Handoff for AI Agents

> **Purpose:** Durable, current-state technical reference for the LensaData repository. Read before modifying code.
> **Current State (2027-01-01):** Fase 0–4F + Milestones M0–M4 + Documentation Tab (`00026`) + Granular RBAC & Role Editor (`00027`) + Default Role, Strict Marketplace Guard & Dynamic Nav (`00028`) + Ingestion Scheduler (`00029`) + Microsoft Power BI Connector (`00030`) + Glossary Groups, `/explore` Filter Bar & Column Search, Snowflake `ACCOUNT_USAGE` Supplement (`00031`) complete across Go backend, Python worker, React/TS frontend, and ParadeDB PostgreSQL 17 (`00001`–`00031`).

---

## 1. Architecture & Tech Stack (Pinned)

**Control Plane (Go) + Ingestion Worker (Python) + Unified Database (ParadeDB pg17)** orchestrated by `deploy/docker-compose.yaml`.

| Layer | Technology |
|---|---|
| Backend API & Worker | Go 1.24, `chi/v5 v5.2.1`, `pgx/v5 v5.7.6`, `google/uuid`, `goose/v3`, `river v0.27.0` (`riverpgxv5`), `jsonschema/v6` |
| SQL Codegen | `sqlc v1.30.0` (config at `backend/db/sqlc.yaml`; run `sqlc generate` from `backend/db`; generated files in `backend/internal/db/` are committed) |
| Database | `paradedb/paradedb:0.28.4-pg17` (**pinned**, never `latest-pg17`) with `pg_search`, `vector`, `pg_trgm` |
| Ingestion Worker | Python 3.12, `uv`, `httpx`, `jsonschema`, `cryptography`, `snowflake-connector-python`, `sqlglot>=30.41.0`, `pytest` |
| Frontend | React 19, TypeScript ~5.7, Vite 6, Tailwind CSS v4 (`@tailwindcss/vite`), TanStack Query v5, React Router v7, `@radix-ui/react-select` + `react-popover`, `@xyflow/react`, `@dagrejs/dagre`, `lucide-react`, `openapi-typescript` |
| Reverse Proxy | `nginx:1.27-alpine` (`client_max_body_size 105m`, gzip, SPA fallback, proxies `/api/`, `/healthz`, `/readyz` → `api:8080`) |

**Branding:** LensaData — "Metadata Management & Data Governance". Keep UI and core code generic (no hardcoded company branding).

---

## 2. Repository Structure

```
api/
  openapi.yaml                              # OpenAPI 3.1 single source of truth
  ingestion-schema.json                     # JSON Schema 2020-12 (MUST match embedded Go copy byte-for-byte)

backend/
  Dockerfile                                # builder → runtime(api|worker|migrate) + test; creates /data/uploads (uid 10001)
  cmd/{api,migrate,worker}/main.go
  db/
    sqlc.yaml                               # run `sqlc generate` from backend/db
    migrations/00001..00024_*.sql           # 24 goose migrations
    queries/                                # admin_domains, auth_rbac, catalog, dq_scores, governance,
                                            # marketplace, run_logs, sample_data, services, tags
  internal/
    auth/                                   # session.go (HMAC cookie), auth.go (single-query RBAC loader, middleware, BearerToken)
    authz/                                  # authz.go (Can, EffectivePermissions)
    config/                                 # config.go (env loader, fail-closed IsDev, LogLevelValue)
    database/                               # pool.go (pgxpool + sqlc Queries)
    db/                                     # sqlc generated — do NOT edit by hand
    secrets/                                # AES-256-GCM service credential encryption (key derived from SESSION_SECRET)
    schedule/                               # 5-field standard cron parser + IANA timezone (embedded tzdata)
    jobs/                                   # enqueue.go, ping.go, dbt_upload.go, snowflake_ingest.go, scheduler.go, run_helpers.go
    catalog/
      dbt_types.go, dbt_ingest.go, catalog_upsert.go
      snowflake_types.go, snowflake_ingest.go, snowflake_asset.go
      dq_score.go, marketplace.go, propagation.go, queries.go, tagsync.go
    httpapi/
      routes.go, handlers.go, helpers.go, errors.go, middleware.go, audit.go
      admin_domains.go, admin_users.go, nuke.go
      catalog_list.go, catalog_facets.go, catalog_columns_search.go, catalog_detail.go, lineage_graph.go
      glossary.go, governance_requests.go, governance_propagation.go, approvals.go, classifications.go
      impact.go, asset_edits.go, quality.go, profile.go, dq_scores.go, sample_data.go, tags.go
      marketplace_types.go, marketplace_handlers.go, marketplace_lineage.go
      ingestion.go, ingestion_upload.go, ingestion_schedules.go, run_logs.go, run_progress.go
      services_crud.go, services_actions.go
      schema/ingestion-schema.json          # go:embed copy of api/ingestion-schema.json
    integration/                            # DB-backed integration tests

frontend/
  Dockerfile, nginx.conf, vite.config.ts (manualChunks: react/query/radix/flow/icons)
  src/
    App.tsx (React.lazy route splitting), main.tsx (QueryClient defaults: staleTime 30s, gcTime 10m, retry false)
    api/{client.ts, schema.d.ts}
    hooks/{auth.ts, use-toast.ts, use-copy.ts, use-debounced-value.ts}
    lib/{badges.ts, formatters.ts, platforms.ts, utils.ts}
    components/
      auth-provider.tsx, layout.tsx, command-palette.tsx, modal.tsx, platform-icon.tsx,
      safe-markdown.tsx, sample-data-table.tsx, toast.tsx, ui.tsx, ui/pickers.tsx,
      lineage-flow.tsx (lazy), quality-explorer.tsx (lazy),
      asset-detail/{types,schema-tab,properties-tab,profile-tab,semantic-view-panel,security-tab,sample-data-tab,sample-queries-panel}.tsx,
      explore/{explore-helpers.ts,platform-rail.tsx,top-filter-bar.tsx},
      ingestion/{dbt-upload-drawer,service-editor-drawer,schedule-editor-drawer,schedule-helpers,services-tab,schedules-tab,runs-tab,structured-log-viewer}.tsx,
      ingestion/service-editor/{service-form-types,form-primitives,test-result-panel,snowflake-config-sections}.tsx,
      quality/{quality-helpers,quality-pills,test-detail-drawer}.tsx,
      marketplace/{overview-tab,assets-tab,dictionary-tab,sample-queries-tab,sample-data-tab,dq-metrics-tab}.tsx
    pages/
      login, home, discover, asset-detail, domains, glossary, glossary-detail,
      tags, approvals, approval-detail, quality, marketplace, marketplace-detail,
      settings, settings-users, ingestion, errors

worker/
  Dockerfile                                # context = repo root (uses root .dockerignore)
  pyproject.toml, uv.lock
  src/metadata_worker/
    main.py, client.py (persistent httpx.Client), internal_server.py (:8090),
    dbt_parser.py, sql_lineage.py, query_history_parser.py, runlog.py,
    snowflake_checkpoint.py, snowflake_extractor.py (backward-compatible facade),
    snowflake/{common,connection,catalog,security,sampling,marketplace,
               lineage_ddl,lineage_core,lineage_history,events,orchestrator}.py
  tests/                                    # pytest unit/mock tests + dbt_target & query_history fixtures

deploy/docker-compose.yaml                  # canonical compose (always pass --env-file .env)
deploy/docker-compose.tunnel.yaml           # optional Cloudflare Tunnel (`cloudflared`) override -> frontend:80
.github/workflows/ci.yml                    # triggers on master/main/develop + PRs
```

---

## 3. Database Migrations (`00001`–`00024`)

| Migration | Summary |
|---|---|
| `00001`–`00003` | Extensions (`pg_search`, `vector`, `pg_trgm`), auth/RBAC tables, idempotent seed (4 domains, 5 perms, 6 roles, 7 dev users) |
| `00004`–`00005` | `ingestion_runs`, `catalog_assets` (BM25 + trgm), `catalog_columns`, `lineage_edges`, `lineage_column_edges` |
| `00006`–`00007` | Governance (`business_glossary_terms`, `asset_glossary_links`, `classifications`, `asset_classifications`, `approval_requests`, `approval_steps`), `asset_profiles`, `quality_assertions`, `edit_version` |
| `00008`–`00011` | Dynamic `domains` defaults/active, upload runs, 4-segment FQN `service_name` + enriched `quality_assertions`, `domain_source` + placeholder owners, column case dedupe |
| `00012` | Unified tags (`tag_groups`, `tags`, `tag_assignments`) with system groups (`sensitivity`, `pii`, `dbt`, `general`) |
| `00013`–`00020` | `services` registry, lowercase FQN, `manual_overrides`, `merge_asset_meta()`, `snowflake` tag group, `ingestion_run_logs`, `services.secrets_enc` (AES-256-GCM), stateful `progress`/`checkpoint_path`, tmp cleanup, `query_history_watermark`/`access_history_watermark` |
| `00021`–`00031` | M0 (`asset_policies`, `asset_grants`, `is_secure`, `snowflake_owner_role`, `is_masked`), M1 (`asset_sample_data`, `asset_sample_queries`), M2 (`dq_current_score`), M3 (`data_products`, `data_product_assets`, `data_product_queries`), M4 (`auth_oauth_states`, `users.auth_provider`/`last_login_at`/`idp_groups`), Documentation (`documentation_items` + `asset_docs:*`/`marketplace_docs:*`), Granular RBAC (50 Airflow/Superset-style permissions + Roles CRUD API/UI), Default Role (`roles.is_default` + partial unique index `uq_roles_single_default`), Ingestion Scheduler (`ingestion_schedules` + `ingestion_runs.schedule_id`), Power BI Connector (`powerbi` system tag group), Glossary Groups (`glossary_groups` + `business_glossary_terms.group_id` + lowercase catalog DB/schema normalization) |

River queue tables (`river_job`, etc.) are migrated automatically by `rivermigrate` inside `cmd/migrate`.

---

## 4. Core Domain Rules & Invariants (CRITICAL)

### Auth & RBAC
- **Fail-closed auth & OIDC SSO (M4)**: `config.IsDev()` is true ONLY for exact `APP_ENV == "development"`. `AUTH_MODE` (`dev | oidc | both`) defaults to `dev` in development and `oidc` outside development; `ValidateAuth()` rejects `dev`/`both` outside development and fails fast if OIDC vars are missing. `GET /api/v1/auth/providers` drives `/login`; `GET /api/v1/auth/dev-users` & `POST /api/v1/auth/dev-login` return `404` when dev auth is disabled. `GET /api/v1/auth/login` starts PKCE S256 OIDC redirect when OIDC is enabled (or preserves legacy dev-users JSON in `AUTH_MODE=dev`); `GET /api/v1/auth/callback` consumes single-use `auth_oauth_states`, exchanges code (`client_secret_post` + PKCE), validates RS*/ES* ID Token via cached JWKS (compatible with Keycloak, Entra ID, Google), guards against `@placeholder.local` auto-merge, provisions new OIDC users with zero bindings, and sets session cookie; `POST /api/v1/auth/logout` returns `200 {ok, logout_url?}`. See in-app Docs (`/docs/sso-oidc-setup`).
- **Session cookie**: `lensadata_session` (`HttpOnly`, `SameSite=Lax`, HMAC-SHA256 signed with `SESSION_SECRET`, `Secure` when `COOKIE_SECURE=true`).
- **Default-deny, zero hardcoded admin bypass & default role (`00028`)**: user with no `user_role_bindings` gets `permissions: []` (`norole@lensadata.local`) and is denied (`403`) across ALL modules including Marketplace (only `/me`, `/logout`, and in-app `/docs` remain accessible); sidebar menus hide dynamically based on effective permissions and `/` redirects to the user's first accessible page. Admins can mark at most **1 non-admin role** as `is_default` under **Settings → Roles & Permissions** (DB-enforced via `uq_roles_single_default`); brand-new SSO/OIDC users automatically receive a global binding to that role on first sign-in (or 0 bindings if none is set). User management lives in **Settings → Users** (next to Overview; `/settings/users` redirects to `/settings?tab=users`).
- **`authz.Can(user, perm, domainID)`**: `nil` = global bindings only; non-`nil` = union of global + domain bindings.
- **Seed RBAC (`00003_seed_rbac.sql`, idempotent)**:
  - Domains: `mining`, `processing`, `ops`, `default`.
  - Permissions (5): `metadata:read`, `metadata:write`, `glossary:approve`, `ingestion:run`, `admin:manage`.
  - Roles (6, data-driven): `viewer` (`metadata:read`), `custodian` & `data_engineer` (`metadata:read`, `metadata:write`, `ingestion:run`), `data_steward` & `data_owner` (`metadata:read`, `metadata:write`, `glossary:approve`), `admin` (all 5).
  - Dev users (7): `admin@`, `engineer@`, `custodian@`, `viewer@` (global); `steward@`, `owner@` (domain `mining`); `norole@lensadata.local` (no bindings).
- **Anti-lockout**: cannot delete/deactivate or remove the last active global admin binding (`409`); cannot self-delete (`409`); domain `default` cannot be deactivated/deleted (`409`).
- **Auth loader** uses a single batched `ListRolePermissionsForUser` SQL query per request (no N+1 per-role query).
- **Admin Nuke (`POST /api/v1/admin/nuke`)**: requires `admin:manage` + `{"confirm":"NUKE"}`; wipes all operational/config tables in one transaction while preserving the acting admin, `admin` role + permissions, and global admin binding, plus best-effort cleanup of `UPLOADS_DIR`.

### Catalog, FQN & Zero-Data-Loss Merge
- **Canonical FQN**: full lowercase 4-segment `<service>.<database>.<schema>.<name>` (`uq_catalog_assets_asset_key_lower`).
- **Service prefix resolution**: when a dbt service sets `target_service_id`, dbt ingestion resolves FQN prefix to the target warehouse service name so dbt and Snowflake merge into the same asset.
- **Manual override locks (`catalog_assets.manual_overrides`)**: keys `description`, `owner_user_id`, `steward_user_id`, `domain_id`, `tier`, `certification_status`, `column_description:<lower_name>`. Both Snowflake and dbt ingestion skip locked fields; clearing a manual value removes the lock so inheritance/sync resumes.
- **Inherited owner/steward**: `COALESCE(asset.owner_user_id, domain.default_owner_user_id)` with `owner_source` (`asset|domain|none`).
- **Meta merge**: `merge_asset_meta(existing, incoming)` merges per top-level namespace (`meta.dbt`, `meta.snowflake`) — never overwrites `meta` wholesale.
- **Stale detection**: Snowflake finalize marks unseen active assets in run scope with `deleted_in_source_at = now()` (soft stale, never hard-deleted).

### Governance, Tags & Approvals
- **Inline edits (`POST /catalog/assets/{id}/edits`)**: `admin` global or `data_owner` of asset domain → `mode: applied`; `data_steward`, `data_engineer`, `custodian` → ticket `asset_metadata_edit` with `status=pending_owner` (Step 1 steward skipped); optimistic lock via `base_edit_version` (`409`).
- **Glossary & governance requests**: 2-stage approval (`data_steward` → `data_owner`; checked by role binding, NOT `glossary:approve` permission). One active pending ticket per `(target_id, request_type)` (`409`).
- **Classification/Tag propagation**: `severity >= 2` (`confidential`, `restricted`, `pii`) propagates synchronously down `lineage_edges` & `lineage_column_edges` (`source='propagated'`, never overwrites `manual`), mirrored to `tag_assignments`, and reconciled on new lineage ingest or manual removal.

### Lineage, DQ, Security, Sampling & Marketplace
- **Lineage edge priority**: `dbt (5) > snowflake_ddl / snowflake_semantic_view (4) > snowflake_dependency (3) > query_history / snowflake_access_history (2) > snowflake_get_lineage (1)`. Graph response returns sorted `edge_sources[]` and `lineage_meta`.
- **`DQ_CURRENT_SCORE`**: recomputed automatically on every `IngestDbtBatch` and manual assertion create; external `snowflake_dq_table` rows never overwrite `source_system='dbt'`.
- **Sample Data redaction**: defense-in-depth — worker skips/sanitizes sensitive columns, backend redacts any column marked `is_masked` or tagged `pii.sensitive` / `sensitivity.restricted` (manual or propagated) on every read, and records audit `asset.sample_data_viewed`.
- **Marketplace (read-only)**: strictly sourced from Snowflake Internal Marketplace / Organizational Listings ingestion (no manual CRUD API, no auto-product from dbt `meta.data_product`). Strictly guarded by granular permissions (`marketplace:read`, `marketplace:restricted:read`, `marketplace:lineage:read`, `marketplace:sample_data:read`, `marketplace_docs:read`) via separate consumer DTOs (`ddl`/`raw_code`/`compiled_code`/`grants` excluded).

### Snowflake Ingestion & Worker Architecture
- **Encrypted credentials**: typed/uploaded in UI (`credentials` object), stored AES-256-GCM in `services.secrets_enc` (key derived from `SESSION_SECRET` — shared by `api` and `job-worker`). Legacy `*_env` refs are stripped/ignored.
- **dbt upload & CLI**: `POST /api/v1/ingestion/dbt/upload` (multipart up to 100 MiB; Nginx `client_max_body_size 105m`) accepts `manifest.json` (required), `catalog.json`, `run_results.json`, and enqueues River job `dbt_upload_ingest`. CLI: `python -m metadata_worker ingest-dbt --dir <path>`. Auto-syncs `meta.data_domain` & `meta.data_owner` (placeholder user `<slug>@placeholder.local`) and catalog profile stats.
- **Stateful async execution**: `POST /api/v1/services/{id}/run` enqueues River `snowflake_ingest`; `POST /internal/ingest-snowflake` returns `202`; `job-worker` polls `/internal/ingest-status/{run_id}` every 5s up to `SNOWFLAKE_JOB_TIMEOUT` (default `2h`). Single-flight per service (`409` if already `queued`/`running`). Resume via `POST /api/v1/ingestion/runs/{run_id}/retry`; logs via `GET /api/v1/ingestion/runs/{run_id}/logs`.
- **Ingestion Scheduler (`00029`)**: `ingestion_schedules` stores 5-field cron + IANA timezone schedules for Snowflake and Power BI services (CRUD + `/preview` + `/trigger` under `/api/v1/ingestion/schedules*`). Inside `job-worker`, `jobs.Scheduler` polls due rows every `SCHEDULER_POLL_INTERVAL` (default `15s`, controlled by `SCHEDULER_ENABLED`) using `FOR UPDATE OF sch SKIP LOCKED` (multi-replica safe), enforces single-flight per service (records `last_skip_reason` if active/disabled), creates `ingestion_runs` linked via `schedule_id`, enqueues River `snowflake_ingest` / `powerbi_ingest` atomically, and syncs `last_run_status` on completion/failure.
- **Power BI Ingestion (`00030`)**: Supports Service Principal (Entra ID OAuth2 `client_credentials`, stored AES-256-GCM encrypted in `services.secrets_enc`, or optional `use_env_credentials: true` reusing server `POWERBI_*` / Entra `OIDC_*` env vars via `GET /api/v1/services/powerbi-defaults` without leaking secrets). Worker package `metadata_worker/powerbi/*` supports Admin Scanner API (`/admin/workspaces/modified` + `getInfo`/`scanStatus`/`scanResult`) with automatic fallback to Workspace REST API (`/groups`), parses Power Query M expressions + `Value.NativeQuery` SQL (`sqlglot`) to link upstream Snowflake/warehouse tables (`target_service_id`) → Datasets (tables/columns/DAX measures) → Reports → Dashboards with automatic PII propagation via `ReconcileForEdges`. Runs asynchronously via River `powerbi_ingest` (`POST /internal/ingest-powerbi`, `POST /internal/test-powerbi`).
- **Checkpoint phases** (`/data/uploads/checkpoints/<run_id>/` on shared `lensadata_uploads` volume): `tables`, `columns`, `constraints_ddl`, `tags`, `semantic_views`, `policies`, `grants`, `sample_data`, `sample_queries`, `object_dependencies`, `dq_scores`, `marketplace_listings`, `get_lineage`, `extract`, `access_history`, `query_history`, `send`.
- **Query/Access History performance**: `sql_lineage.py` slices schema per query (`_subset_schema`), qualifies once per query, reuses `root_scope`, and enforces caps (`64 KB` SQL / `150` target cols); `ProcessPoolExecutor` uses `initializer=_init_qh_worker` + `max_tasks_per_child=200`. `ACCESS_HISTORY` uses single-query Snowflake SQL pushdown (`LATERAL FLATTEN`). `GET_LINEAGE` uses thread-local pooled connections.
- **HTTP & cursor hygiene**: persistent `httpx.Client` in `IngestionClient`, `runlog`, and progress reporter; `_LoggingCursor` context manager; shared `*http.Client` in Go `Server` and `jobs` workers.

### Docker Compose Startup Sequence
1. `postgres` → `pg_isready` healthy (`127.0.0.1:5432`)
2. `migrate` → goose (`00001`–`00024`) → River migrate → verify `pg_search`, `vector`, `pg_trgm` → exit 0
3. `api` (`127.0.0.1:8080`, healthcheck `/readyz`) & `job-worker` → start after `migrate` succeeds
4. `ingestion-worker` (`:8090` internal) → starts after `api` healthy → schema self-check + `/healthz` → optional `DBT_AUTO_INGEST` → internal HTTP server + idle loop
5. `frontend` (`:3000`) → starts after `api` healthy

---

## 5. Build, Run & Verify Commands

### Docker Compose
```bash
docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
docker compose -f deploy/docker-compose.yaml --env-file .env ps

# Optional: include Cloudflare Tunnel (`cloudflared` -> frontend:80; requires CLOUDFLARE_TUNNEL_TOKEN in .env)
docker compose -f deploy/docker-compose.yaml -f deploy/docker-compose.tunnel.yaml --env-file .env up -d --build
```

### Tests & Checks
```bash
# Backend (Docker, requires stack running for integration tests)
docker build -f backend/Dockerfile --target test -t lensadata-backend-test ./backend
docker run --rm --network lensadata_default \
  -e DATABASE_URL="postgres://lensadata:<password>@postgres:5432/lensadata?sslmode=disable" \
  -e SESSION_SECRET=test-session-secret-0123456789abcdef \
  -e INGESTION_SERVICE_TOKEN=test-service-token \
  lensadata-backend-test sh -c "go vet ./... && go test -count=1 ./..."

# Backend (local unit tests + integration compile check)
cd backend && go vet ./... && go test -count=1 ./internal/auth ./internal/authz ./internal/config ./internal/jobs ./internal/secrets

# Worker (Docker or local)
docker build -f worker/Dockerfile --target test -t lensadata-worker-test . && docker run --rm lensadata-worker-test
cd worker && uv run pytest -q

# Frontend (Docker or local; on Windows PowerShell use npm.cmd / npx.cmd)
cd frontend && npm run lint && npx tsc --noEmit && npm run build

# Codegen & contract sync
cd backend/db && sqlc generate
cd frontend && npm run generate:api
cmp -s api/ingestion-schema.json backend/internal/httpapi/schema/ingestion-schema.json
```

---

## 6. Key Gotchas

1. **Embedded schema copy**: `api/ingestion-schema.json` and `backend/internal/httpapi/schema/ingestion-schema.json` MUST remain byte-identical (enforced in `.github/workflows/ci.yml`).
2. **`sqlc` rules**: run from `backend/db`; avoid SQL keywords (`limit`/`offset` → use `sqlc.arg(lim)`/`off`); cast `array_agg(...)::text[]`; `INSERT ... ON CONFLICT DO NOTHING` queries must use `:execrows` (not `:one`); ParadeDB V2 uses `USING paradedb (...)` and `col ||| sqlc.narg(q)::text`.
3. **Worker monkeypatch compatibility**: `snowflake_extractor.py` is a facade over `metadata_worker/snowflake/*`. Submodules resolve `build_connection` and `_fetch_presigned_json` via `_resolve_facade_attr` so tests monkeypatching `snowflake_extractor` continue to work. Keep `_init_qh_worker` and `_parse_query_record_pool_task` top-level importable for `ProcessPoolExecutor` pickling on Windows.
4. **Snowflake SQL strings**: never mix literal `%` (`ILIKE 'SHOW %'`) with `%s` driver parameters in `snowflake-connector-python` (causes `not enough arguments for format string`).
5. **Uploads volume permissions**: Dockerfiles create `/data/uploads` owned by uid `10001` (`appuser`) before `USER appuser` so non-root containers can write uploads/checkpoints.
6. **Frontend ESLint & performance**: keep `npm run lint` at **0 errors, 0 warnings** (keep non-component helpers/hooks out of `.tsx` component files); never add `key={location.pathname}` to `<main>` (breaks tab state on `/table/:fqn/:tab` and `/marketplace/:slug/:tab`); keep heavy views (`LineageFlowExplorer`, `QualityExplorer`, drawers, routes) lazy-loaded.
7. **Nuke cleanup**: `NukeAssetsTx` (`backend/internal/httpapi/nuke.go`) must be updated whenever a new operational table is added in a migration.
8. **Remaining roadmap items**: Fine-grained RBAC segregation (M5) and live IdP SSO cutover (see in-app Docs `/docs/sso-oidc-setup`).
