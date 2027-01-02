# MEMORY.md — LensaData Technical Handoff for AI Agents

> **Purpose:** Durable, current-state technical reference for the LensaData repository. Read before modifying code.
> **Current State (2027-01-02):** Fase 0–4F + Milestones M0–M4 + Documentation Tab (`00026`) + Granular RBAC & Role Editor (`00027`) + Default Role, Strict Marketplace Guard & Dynamic Nav (`00028`) + Ingestion Scheduler (`00029`) + Microsoft Power BI Connector (`00030`) + Glossary Groups, `/explore` Filter Bar & Column Search, Snowflake `ACCOUNT_USAGE` Supplement (`00031`) + Comprehensive Append-Only Audit Log & Diffs (`00032`) + PII Masking Policy Gap Detection & Webhook Alerting (`00033`) + 100% Local ParadeDB pgvector Engine (`00034`) — all complete across Go backend, Python worker, React/TS frontend, and ParadeDB PostgreSQL 17 (`00001`–`00035`).

---

## 1. Architecture & Tech Stack (Pinned)

**Control Plane (Go) + Ingestion Worker (Python) + Unified Database (ParadeDB pg17)** orchestrated by `deploy/docker-compose.yaml`.

| Layer | Technology |
|---|---|
| Backend API & Worker | Go 1.26 (`go.mod` `go 1.26.0`, CI `go-version: '1.26'`), `chi/v5 v5.5.0`, `pgx/v5 v5.14.1`, `google/uuid v1.6.0`, `goose/v3 v3.24.3`, `river v0.27.0` (`riverpgxv5`), `jsonschema/v6 v6.0.1` |
| SQL Codegen | `sqlc v1.30.0` (config at `backend/db/sqlc.yaml`; run `sqlc generate` from `backend/db`; generated files in `backend/internal/db/` are committed) |
| Database | `paradedb/paradedb:0.28.4-pg17` (**pinned**, never `latest-pg17`) with `pg_search`, `vector`, `pg_trgm` |
| Ingestion Worker | Python 3.12, `uv`, `httpx`, `jsonschema`, `cryptography`, `snowflake-connector-python`, `sqlglot>=30.41.0`, `fastembed>=0.4.2` (CPU ONNX local embeddings), `pytest` |
| Frontend | React 19, TypeScript ~5.7, Vite 6, Tailwind CSS v4 (`@tailwindcss/vite`), TanStack Query v5, React Router v7, `@radix-ui/react-select` + `react-popover`, `@xyflow/react`, `@dagrejs/dagre`, `lucide-react`, `openapi-typescript` |
| Reverse Proxy | `nginxinc/nginx-unprivileged:alpine` (`/etc/nginx/templates/default.conf.template` via `NGINX_RESOLVER` default `127.0.0.11` and `API_UPSTREAM` default `http://api:8080`; preserves incoming `X-Forwarded-Proto` via `map`; `client_max_body_size 2m` default, `105m` for `/api/v1/ingestion/dbt/upload`, `30m` for documentation upload routes; gzip, SPA fallback) |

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
    sqlc.yaml                               # run `sqlc generate` from backend/db (maps `vector` -> pgtype.Text)
    migrations/00001..00035_*.sql           # 35 goose migrations
    queries/                                # admin_domains, admin_roles, audit_logs, auth_oidc, auth_rbac, catalog, documentation,
                                            # dq_scores, governance, ingestion_schedules, marketplace, pii_gaps, run_logs,
                                            # sample_data, services, tags
  internal/
    auth/                                   # session.go (HMAC cookie), auth.go (single-query RBAC loader, middleware, BearerToken), oidc.go (PKCE, JWKS, ID token verify)
    authz/                                  # authz.go (Can, EffectivePermissions)
    config/                                 # config.go (env loader, fail-closed IsDev, ValidateAuth, Power BI env defaults, LogLevelValue)
    database/                               # pool.go (pgxpool + sqlc Queries)
    db/                                     # sqlc generated — do NOT edit by hand
    secrets/                                # AES-256-GCM service credential encryption (key from SECRETS_ENCRYPTION_KEY or SESSION_SECRET)
    schedule/                               # 5-field standard cron parser + IANA timezone (embedded tzdata)
    jobs/                                   # enqueue.go, ping.go, dbt_upload.go, snowflake_ingest.go, powerbi_ingest.go,
                                            # pii_gap_alert.go, embed_sync.go, scheduler.go, run_helpers.go
    catalog/
      dbt_types.go, dbt_ingest.go, catalog_upsert.go
      snowflake_types.go, snowflake_ingest.go, snowflake_asset.go
      powerbi_types.go, powerbi_ingest.go
      dq_score.go, marketplace.go, pii_gap_detector.go, propagation.go, queries.go, tagsync.go
    httpapi/
      routes.go, handlers.go, helpers.go, errors.go, middleware.go, audit.go, audit_recorder.go, audit_logs.go
      admin_domains.go, admin_users.go, admin_roles.go, nuke.go
      auth_oidc.go
      catalog_list.go, catalog_facets.go, catalog_columns_search.go, catalog_detail.go, lineage_graph.go, vector_search.go
      glossary.go, governance_requests.go, governance_propagation.go, pii_gaps.go, approvals.go, classifications.go
      impact.go, asset_edits.go, quality.go, profile.go, dq_scores.go, sample_data.go, tags.go
      documentation.go, hackolade_parser.go (+ test)
      marketplace_types.go, marketplace_handlers.go, marketplace_lineage.go
      ingestion.go, ingestion_upload.go, ingestion_schedules.go, run_logs.go, run_progress.go
      services_crud.go, services_actions.go
      schema/ingestion-schema.json          # go:embed copy of api/ingestion-schema.json
    integration/                            # DB-backed integration tests (incl. catalog_facets, glossary_groups_and_columns,
                                            # powerbi, service_delete_assets, schedules, granular_rbac, m4_oidc_auth, nuke)

frontend/
  Dockerfile, nginx.conf, vite.config.ts (manualChunks: react/query/radix/flow/icons)
  src/
    App.tsx (React.lazy route splitting; / -> LandingRedirect, /discover -> /explore, /ingestion -> /settings/ingestion), main.tsx (QueryClient defaults: staleTime 30s, gcTime 10m, retry false)
    api/{client.ts, schema.d.ts}
    content/docs.ts (in-app guides: sso-oidc-setup, snowflake-ingestion, dbt-integration, governance-marketplace)
    hooks/{auth.ts, use-toast.ts, use-copy.ts, use-debounced-value.ts}
    lib/{badges.ts, formatters.ts, platforms.ts, utils.ts}
    components/
      auth-provider.tsx, layout.tsx, command-palette.tsx, modal.tsx, platform-icon.tsx,
      brand-logo.tsx, safe-markdown.tsx, sample-data-table.tsx, toast.tsx, ui.tsx, ui/pickers.tsx,
      lineage-flow.tsx (lazy), quality-explorer.tsx (lazy),
      asset-detail/{types,schema-tab,properties-tab,profile-tab,semantic-view-panel,security-tab,sample-data-tab,sample-queries-panel,history-tab}.tsx,
      documentation/{documentation-tab,markdown-editor,pdf-viewer,hackolade-erd-viewer,types}.tsx,
      explore/{explore-helpers.ts,platform-rail.tsx,top-filter-bar.tsx},
      ingestion/{dbt-upload-drawer,service-editor-drawer,schedule-editor-drawer,schedule-helpers,services-tab,schedules-tab,runs-tab,structured-log-viewer}.tsx,
      ingestion/service-editor/{service-form-types,form-primitives,test-result-panel,snowflake-config-sections,powerbi-config-sections}.tsx,
      quality/{quality-helpers,quality-pills,test-detail-drawer}.tsx,
      marketplace/{overview-tab,assets-tab,dictionary-tab,sample-queries-tab,sample-data-tab,dq-metrics-tab}.tsx,
      settings/{permission-groups.ts,roles-permissions-tab.tsx,audit-logs-tab.tsx}
    pages/
      login, home, discover (Explore), asset-detail, domains, glossary, glossary-detail,
      tags, approvals, approval-detail, pii-gaps, duplicates, quality, marketplace, marketplace-detail,
      settings, settings-users, ingestion, docs, errors

worker/
  Dockerfile                                # context = repo root (uses root .dockerignore); creates /data/uploads & /data/models (uid 10001)
  pyproject.toml, uv.lock
  src/metadata_worker/
    main.py, client.py (persistent httpx.Client), internal_server.py (:8090, incl. /internal/embed),
    embeddings.py (FastEmbed ONNX CPU singleton), dbt_parser.py, sql_lineage.py, query_history_parser.py, runlog.py,
    snowflake_checkpoint.py, snowflake_extractor.py (backward-compatible facade),
    snowflake/{common,connection,catalog,security,sampling,marketplace,
               lineage_ddl,lineage_core,lineage_history,events,orchestrator}.py,
    powerbi/{auth,client,common,extractor,m_lineage,orchestrator}.py
  tests/                                    # pytest unit/mock tests + dbt_target & query_history fixtures

deploy/docker-compose.yaml                  # canonical compose (always pass --env-file .env)
deploy/docker-compose.tunnel.yaml           # optional Cloudflare Tunnel (`cloudflared`) override -> frontend:8080
.github/workflows/ci.yml                    # triggers on master/main/develop + PRs
```

---

## 3. Database Migrations (`00001`–`00035`)

| Migration | Summary |
|---|---|
| `00001`–`00003` | Extensions (`pg_search`, `vector`, `pg_trgm`), auth/RBAC tables, idempotent seed (4 domains, 5 legacy permissions, 6 roles, 7 dev users) |
| `00004`–`00005` | `ingestion_runs`, `catalog_assets` (BM25 + trgm), `catalog_columns`, `lineage_edges`, `lineage_column_edges` |
| `00006`–`00007` | Governance (`business_glossary_terms`, `asset_glossary_links`, `classifications`, `asset_classifications`, `approval_requests`, `approval_steps`), `asset_profiles`, `quality_assertions`, `edit_version` |
| `00008`–`00011` | Dynamic `domains` defaults/active, upload runs, 4-segment FQN `service_name` + enriched `quality_assertions`, `domain_source` + placeholder owners, column case dedupe |
| `00012` | Unified tags (`tag_groups`, `tags`, `tag_assignments`) with system groups (`sensitivity`, `pii`, `dbt`, `general`) |
| `00013`–`00020` | `services` registry, lowercase FQN, `manual_overrides`, `merge_asset_meta()`, `snowflake` tag group, `ingestion_run_logs`, `services.secrets_enc` (AES-256-GCM), stateful `progress`/`checkpoint_path`, tmp cleanup, `query_history_watermark`/`access_history_watermark` |
| `00021`–`00024` | M0 (`asset_policies`, `asset_grants`, `is_secure`, `snowflake_owner_role`, `is_masked`), M1 (`asset_sample_data`, `asset_sample_queries`), M2 (`dq_current_score`), M3 (`data_products`, `data_product_assets`, `data_product_queries`) |
| `00025` | M4 OIDC/SSO: `auth_oauth_states` (single-use state/nonce/PKCE verifier), `users.auth_provider`/`last_login_at`/`idp_groups`, unique index `uq_users_oidc_subject` |
| `00026` | Documentation Tab: `documentation_items` (`asset`/`data_product`, `markdown`/`pdf`/`hackolade_erd`) + 6 docs permissions (`asset_docs:*`, `marketplace_docs:*`) mapped to seeded roles |
| `00027` | Granular RBAC: 39 Airflow/Superset-style `resource:action` permissions across Catalog, Marketplace, Quality, Governance, Ingestion, Admin (legacy `metadata:read`/`metadata:write` kept as umbrella; seeded roles mapped to granular sets) |
| `00028` | Default Role: `roles.is_default` + partial unique index `uq_roles_single_default` (at most 1 non-admin default role; auto-granted to new OIDC users) |
| `00029` | Ingestion Scheduler: `ingestion_schedules` (cron + IANA timezone, enabled flag, next/last run, skip reason) + `ingestion_runs.schedule_id` |
| `00030` | Power BI Connector: `powerbi` system tag group |
| `00031` | Glossary Groups (`glossary_groups` + default `general` system group + `business_glossary_terms.group_id` backfill) + lowercase `database_name`/`schema_name` normalization |
| `00032` | Comprehensive Audit Log: `audit_logs` enriched (`actor_email`, `actor_display_name`, `before_state`, `after_state`, `diff`, `request_id`, `ip_address`, `user_agent`, `status`) + append-only trigger `trg_audit_logs_append_only` |
| `00033` | PII Masking Policy Gaps: `pii_policy_gaps` table + unique target index (`asset_id`, `lower(column_name)`, `classification_id`) & status/waiver indexes |
| `00034` | ParadeDB Local Vector Engine: `embedding vector(384)`, `embedding_text_hash`, `embedded_at` + HNSW cosine indexes on `catalog_assets`, `catalog_columns`, `business_glossary_terms`, `tags` |
| `00035` | Search Performance Indexes: `gin_trgm_ops` GIN indexes on `catalog_columns(name, description)` and `catalog_assets(description)` to eliminate 80k-row sequential scans |

River queue tables (`river_job`, etc.) are migrated automatically by `rivermigrate` inside `cmd/migrate`.

---

## 4. Core Domain Rules & Invariants (CRITICAL)

### Auth & RBAC
- **Fail-closed auth & OIDC SSO (M4)**: `config.IsDev()` is true ONLY for exact `APP_ENV == "development"`. `AUTH_MODE` (`dev | oidc | both`) defaults to `dev` in development and `oidc` outside development; `ValidateAuth()` rejects `dev`/`both` outside development and fails fast if OIDC vars are missing. `GET /api/v1/auth/providers` drives `/login`; `GET /api/v1/auth/dev-users` & `POST /api/v1/auth/dev-login` return `404` when dev auth is disabled. `GET /api/v1/auth/login` starts PKCE S256 OIDC redirect when OIDC is enabled (or preserves legacy dev-users JSON in `AUTH_MODE=dev`); `GET /api/v1/auth/callback` consumes single-use `auth_oauth_states`, exchanges code (`client_secret_post` + PKCE), validates RS*/ES* ID Token via cached JWKS (compatible with Keycloak, Entra ID, Google), guards against `@placeholder.local` auto-merge, provisions new OIDC users with zero bindings (or global binding to the default role), and sets session cookie; `POST /api/v1/auth/logout` returns `200 {ok, logout_url?}`. See in-app Docs (`/docs/sso-oidc-setup`).
- **Session cookie**: `lensadata_session` (`HttpOnly`, `SameSite=Lax`, HMAC-SHA256 signed with `SESSION_SECRET`, `Secure` when `COOKIE_SECURE=true`).
- **CSRF & headers**: `CSRFOriginMiddleware` rejects cross-site/mismatched-Origin state-changing cookie requests (`403 csrf_rejected`) comparing `Origin` host against `r.Host` by default (`X-Forwarded-Host` ignored unless `TRUST_PROXY_FORWARDED_HOST=true`); API security headers (`X-Frame-Options: DENY`, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`, `COOP`, `CORP`, `Cache-Control: no-store` on `/api/`); default JSON body cap 2 MiB with dedicated large-upload routes for dbt (`100 MiB`) and documentation (PDF 25 MiB / Hackolade 20 MiB / Markdown 2 MiB).
- **Default-deny, zero hardcoded admin bypass & default role (`00028`)**: user with no `user_role_bindings` gets `permissions: []` (`norole@lensadata.local`) and is denied (`403`) across ALL modules including Marketplace (only `/me`, `/logout`, and in-app `/docs` remain accessible); sidebar menus hide dynamically based on effective permissions and `/` redirects to the user's first accessible page. Admins can mark at most **1 non-admin, non-privileged role** as `is_default` under **Settings → Roles & Permissions** (DB-enforced via `uq_roles_single_default`; roles holding `admin:manage`, `system:nuke`, `users:manage`, `roles:manage`, `domains:manage`, or `services:manage` are rejected with `409`); brand-new SSO/OIDC users automatically receive a global binding to that role on first sign-in (or 0 bindings if none is set). User management lives in **Settings → Users** (next to Overview; `/settings/users` redirects to `/settings?tab=users`).
- **Granular permissions (`00026` + `00027`)**: 50 distinct permission codes total = 5 legacy umbrellas from `00003` (`metadata:read`, `metadata:write`, `glossary:approve`, `ingestion:run`, `admin:manage`) + 6 documentation (`asset_docs:*`, `marketplace_docs:*`, from `00026`) + 39 granular `resource:action` codes in `00027` (`catalog:*`, `marketplace:*`, `quality:*`, `domains:*`, `glossary:read/write`, `tags:*`, `approvals:*`, `scorecard:read`, `services:*`, `ingestion:read/logs:read/dbt:upload`, `users:*`, `roles:*`, `audit:read`, `diagnostics:run`, `system:nuke`). Custom roles are created/edited/cloned/deleted via `/api/v1/admin/roles` (Role Editor UI under **Settings → Roles & Permissions**); callers cannot grant or modify permissions exceeding their own; built-in roles (`admin`, `viewer`, `custodian`, `data_steward`, `data_owner`, `data_engineer`) cannot be renamed/deleted and `admin` must retain `admin:manage` + `roles:manage` (anti-lockout `409`). Note: several handlers still accept legacy umbrella fallbacks (e.g. `glossary.go` checks `metadata:write`/`admin:manage`, `catalog`/`quality`/`approvals` accept `metadata:read`/`metadata:write`), so both old and new role sets work.
- **`authz.Can(user, perm, domainID)`**: `nil` = global bindings only; non-`nil` = union of global + domain bindings.
- **Seed RBAC (`00003_seed_rbac.sql` + `00026`/`00027` mappings, idempotent)**:
  - Domains: `mining`, `processing`, `ops`, `default`.
  - Legacy permissions (5 seed): `metadata:read`, `metadata:write`, `glossary:approve`, `ingestion:run`, `admin:manage`.
  - Roles (6, data-driven): `viewer` (read-only catalog/marketplace/quality/governance/docs), `custodian` & `data_engineer` (read/write + ingestion + services + docs), `data_steward` & `data_owner` (read/write + glossary:write/approve + tags/approvals/docs), `admin` (all permissions).
  - Dev users (7): `admin@`, `engineer@`, `custodian@`, `viewer@` (global); `steward@`, `owner@` (domain `mining`); `norole@lensadata.local` (no bindings).
- **Anti-lockout**: cannot delete/deactivate or remove the last active global admin binding (`409`); cannot self-delete (`409`); domain `default` cannot be deactivated/deleted (`409`).
- **Auth loader** uses a single batched `ListRolePermissionsForUser` SQL query per request (no N+1 per-role query).
- **Admin Nuke (`POST /api/v1/admin/nuke`)**: disabled in `APP_ENV=production` unless `ALLOW_ADMIN_NUKE=true` (route unmounted -> `404`, handler guard -> `403`); requires `system:nuke` or `admin:manage` + `{"confirm":"NUKE"}`; wipes all operational/config tables (including `glossary_groups` non-system rows, `documentation_items`, `ingestion_schedules`, `auth_oauth_states`, data products, catalog, runs) in one transaction while preserving historical `audit_logs`, the acting admin, `admin` role + permissions, and global admin binding, plus best-effort cleanup of `UPLOADS_DIR`.

### Catalog, FQN & Zero-Data-Loss Merge
- **Canonical FQN**: full lowercase 4-segment `<service>.<database>.<schema>.<name>` (`uq_catalog_assets_asset_key_lower`). `catalog_upsert.go` lowercases `database_name`/`schema_name`/`name` on every upsert.
- **Service prefix resolution**: when a dbt service sets `target_service_id`, dbt ingestion resolves FQN prefix to the target warehouse service name so dbt and Snowflake merge into the same asset.
- **Manual override locks (`catalog_assets.manual_overrides`)**: keys `description`, `owner_user_id`, `steward_user_id`, `domain_id`, `tier`, `certification_status`, `column_description:<lower_name>`. Both Snowflake/dbt/Power BI ingestion skip locked fields; clearing a manual value removes the lock so inheritance/sync resumes.
- **Inherited owner/steward**: `COALESCE(asset.owner_user_id, domain.default_owner_user_id)` with `owner_source` (`asset|domain|none`).
- **Meta merge**: `merge_asset_meta(existing, incoming)` merges per top-level namespace (`meta.dbt`, `meta.snowflake`, `meta.powerbi`) — never overwrites `meta` wholesale.
- **Stale detection**: Snowflake/Power BI finalize marks unseen active assets in run scope with `deleted_in_source_at = now()` (soft stale, never hard-deleted).
- **Explore API (`GET /api/v1/catalog/assets`, `/catalog/facets`, `/catalog/columns/search`)**: `assets` accepts filters `domain`/`asset_type`/`platform`/`service`/`database`/`schema`/`data_product`/`run_status`/`tag`/`certification`/`tier`/`owner`/`glossary_term`/`policy_kind`/`pii`/`has_policy`/`is_secure` + `q`, `sort`, `limit`, `offset`; `/catalog/facets` returns disjunctive facet counts (`platforms`, `asset_types`, `domains`, `services`, `databases`, `schemas`, `owners`, `tiers`, `certifications`, `tags`, `glossary_terms`, `data_products`, `run_statuses`, `security` + category rollups) in one PostgreSQL query respecting RBAC scope; `/catalog/columns/search` searches columns across assets with `q`/`domain`/`platform`/`data_product`/`owner`/`certification`/`tag`.
- **Service delete asset purge (`DELETE /api/v1/services/{id}?delete_assets=1|true`)**: default keeps assets (sets `service_id = NULL`); with flag, transactionally deletes service-owned `catalog_assets` (cascades columns, lineage, tags, profiles, quality, policies, grants, samples, DQ scores), polymorphic `documentation_items`/`approval_requests` for those assets, marketplace `data_products` owned by the service, and upstream/downstream `meta->>'stub' = 'true'` assets that become orphaned after edge cascade. Returns `{deleted, assets_deleted, data_products_deleted, message}`; `409` when another service references it as `target_service_id`.

### Governance, Tags & Approvals
- **Inline edits (`POST /catalog/assets/{id}/edits`)**: `admin` global or `data_owner` of asset domain → `mode: applied`; `data_steward`, `data_engineer`, `custodian` → ticket `asset_metadata_edit` with `status=pending_owner` (Step 1 steward skipped); optimistic lock via `base_edit_version` (`409`).
- **Glossary & governance requests**: 2-stage approval (`data_steward` → `data_owner`; checked by role binding, NOT `glossary:approve` permission). One active pending ticket per `(target_id, request_type)` (`409`). Request types include `glossary_create`, `glossary_update`, `glossary_deprecate`, `asset_metadata_edit`. **Glossary Groups (`00031`)**: terms belong to a group (`general` system group by default; CRUD on `/glossary/groups`, system groups cannot be deleted `409`); **direct term management** is available for privileged users (`glossary:manage`/`metadata:write`/`admin:manage` — handlers accept these) via `POST/PATCH/DELETE /glossary/terms`, while standard users use `propose-update`/`propose-deprecate`/`links`.
- **Classification/Tag propagation & PII Masking Policy Gaps (`00033`)**: `severity >= 2` (`confidential`, `restricted`, `pii`) propagates synchronously down `lineage_edges` & `lineage_column_edges` (`source='propagated'`, never overwrites `manual`), mirrored to `tag_assignments`, and reconciled on new lineage ingest or manual removal. `catalog.ReconcilePiiPolicyGaps` runs automatically after ingestion (`ProcessEvent`) and classification changes, flagging unprotected Snowflake columns (`severity >= 2` lacking active `MASKING_POLICY` or `is_masked=true`), auto-resolving once protected, auto-reopening expired waivers (`waived_until <= now()`), and enqueueing non-blocking River `pii_gap_alert` webhooks (`ALERT_WEBHOOK_URL`). Endpoints: `GET /governance/pii-gaps`, `/summary`, `POST /scan`, `POST /{id}/action` (`acknowledge|waive|reopen`); UI at `/compliance/pii-gaps` + banners in Asset Detail Schema/Security tabs.
- **Comprehensive Append-Only Audit Log (`00032`)**: `RecordAudit` / `recordAuditQ` capture actor snapshot, `before_state`, `after_state`, field-level `diff`, `request_id`, `ip_address`, `user_agent`, and redact secrets (`password`, `private_key`, `client_secret`, `token`, etc.). Trigger `trg_audit_logs_append_only` blocks `DELETE` and arbitrary `UPDATE` (allowing only PostgreSQL FK `ON DELETE SET NULL` on `actor_user_id`). Endpoints: `GET /audit-logs`, `/audit-logs/facets`, `/audit-logs/export?format=csv|json` (with CSV formula injection guard), `/catalog/assets/{id}/history`. UI: **Settings → Audit Logs** tab + Asset Detail **History** tab.
- **100% Local ParadeDB Vector Engine (`00034`, Zero External AI)**: CPU-only `fastembed` (`sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2`, 384-dim, ID+EN, cached in `EMBEDDING_CACHE_DIR=/data/models`, toggleable via `VECTOR_SEARCH_ENABLED=true|false`) exposed via authenticated `POST /internal/embed` on `ingestion-worker`. Asynchronous River `embed_sync` job computes SHA-256 `embedding_text_hash` (skipping unchanged rows) and populates `catalog_assets`, `catalog_columns`, `business_glossary_terms`, and `tags`. Go API provides a 500-entry/10-min LRU query cache with 1.5s timeout fallback to BM25-only and 5 domain-RBAC-enforced features: (1) Hybrid Search (BM25 + pgvector via RRF) on `/catalog/assets`, (2) Similar Assets `GET /catalog/assets/{id}/similar`, (3) Duplicate & Redundancy Radar `GET /governance/duplicates` (`/governance/duplicates` UI), (4) Auto-Suggest Glossary & Tags `GET /catalog/assets/{id}/suggestions`, (5) Semantic Column Search on `/catalog/columns/search`; plus admin `GET /admin/embeddings/status` & `POST /admin/embeddings/backfill` (UI in **Settings → Diagnostics**).
- **Documentation Tab (`00026`)**: `POST/GET /catalog/assets/{id}/documentation`, `/marketplace/products/{slug}/documentation`, plus `GET/PATCH/DELETE /documentation/{id}` and `GET /documentation/{id}/file`. Supports `markdown` (inline/SafeMarkdown), `pdf` (multipart, ≤25 MiB, served with PDF mime), and `hackolade_erd` (multipart JSON, ≤20 MiB, parsed into interactive ERD). Files stored under `UPLOADS_DIR/docs`. Permissions `asset_docs:read/write/delete`, `marketplace_docs:read/write/delete`, with marketplace read additionally obeying product visibility/domain scope.

### Lineage, DQ, Security, Sampling & Marketplace
- **Lineage edge priority**: `dbt (5) > snowflake_ddl / snowflake_semantic_view / powerbi_lineage (4) > snowflake_dependency / powerbi_datasource (3) > query_history / snowflake_access_history (2) > snowflake_get_lineage (1)`. Graph response returns sorted `edge_sources[]` and `lineage_meta`.
- **`DQ_CURRENT_SCORE`**: recomputed automatically on every `IngestDbtBatch` and manual assertion create; external `snowflake_dq_table` rows never overwrite `source_system='dbt'`.
- **Sample Data redaction**: defense-in-depth — worker skips/sanitizes sensitive columns, backend redacts any column marked `is_masked` or tagged `pii.sensitive` / `sensitivity.restricted` (manual or propagated) on every read, and records audit `asset.sample_data_viewed`.
- **Marketplace (read-only)**: strictly sourced from Snowflake Internal Marketplace / Organizational Listings ingestion (no manual CRUD API, no auto-product from dbt `meta.data_product`). Strictly guarded by granular permissions (`marketplace:read`, `marketplace:restricted:read`, `marketplace:lineage:read`, `marketplace:sample_data:read`, `marketplace_docs:read`) via separate consumer DTOs (`ddl`/`raw_code`/`compiled_code`/`grants` excluded).

### Snowflake Ingestion & Worker Architecture
- **Encrypted credentials**: typed/uploaded in UI (`credentials` object), stored AES-256-GCM in `services.secrets_enc` (key derived from `SECRETS_ENCRYPTION_KEY`, falling back to `SESSION_SECRET` — shared by `api` and `job-worker`; job workers also try `SESSION_SECRET` fallback and fail jobs explicitly with a structured error if decryption fails). Legacy `*_env` refs are stripped/ignored.
- **ACCOUNT_USAGE supplement**: `snowflake/catalog.py` supplements objects invisible to `INFORMATION_SCHEMA` (no direct grants) from `SNOWFLAKE.ACCOUNT_USAGE.TABLES` (`account_usage_only=true`) and their columns from `ACCOUNT_USAGE.COLUMNS`; `lineage_history.fetch_access_history_edges_pushdown` builds `real_objs` from `ACCOUNT_USAGE.TABLES` instead of per-db `INFORMATION_SCHEMA`; `sampling.py` skips `account_usage_only` objects; `connection.py` probe checks `TAG_REFERENCES`, `OBJECT_DEPENDENCIES`, `POLICY_REFERENCES`, `GRANTS_TO_ROLES`, `LISTINGS` (requires `IMPORTED PRIVILEGES ON SNOWFLAKE`).
- **dbt upload & CLI**: `POST /api/v1/ingestion/dbt/upload` (multipart up to 100 MiB; Nginx `client_max_body_size 105m`) accepts `manifest.json` (required), `catalog.json`, `run_results.json`, and enqueues River job `dbt_upload_ingest`. CLI: `python -m metadata_worker ingest-dbt --dir <path>`. Auto-syncs `meta.data_domain` & `meta.data_owner` (placeholder user `<slug>@placeholder.local`) and catalog profile stats.
- **Stateful async execution**: `POST /api/v1/services/{id}/run` enqueues River `snowflake_ingest`; `POST /internal/ingest-snowflake` returns `202`; `job-worker` polls `/internal/ingest-status/{run_id}` every 5s up to `SNOWFLAKE_JOB_TIMEOUT` (default `2h`). Single-flight per service (`409` if already `queued`/`running`). Resume via `POST /api/v1/ingestion/runs/{run_id}/retry`; logs via `GET /api/v1/ingestion/runs/{run_id}/logs`.
- **Ingestion Scheduler (`00029`)**: `ingestion_schedules` stores 5-field cron + IANA timezone schedules for Snowflake and Power BI services (CRUD + `/preview` + `/trigger` under `/api/v1/ingestion/schedules*`). Inside `job-worker`, `jobs.Scheduler` polls due rows every `SCHEDULER_POLL_INTERVAL` (default `15s`, controlled by `SCHEDULER_ENABLED`) using `FOR UPDATE OF sch SKIP LOCKED` (multi-replica safe), enforces single-flight per service (records `last_skip_reason` if active/disabled/unsupported platform), creates `ingestion_runs` linked via `schedule_id` (`run_id` prefix `sf-` or `pbi-`), enqueues River `snowflake_ingest` / `powerbi_ingest` atomically, and syncs `last_run_status` on completion/failure.
- **Power BI Ingestion (`00030`)**: Supports Service Principal (Entra ID OAuth2 `client_credentials`, stored AES-256-GCM encrypted in `services.secrets_enc`, or optional `use_env_credentials: true` reusing server `POWERBI_*` / Entra `OIDC_*` env vars via `GET /api/v1/services/powerbi-defaults` without leaking secrets). Worker package `metadata_worker/powerbi/*` supports Admin Scanner API (`/admin/workspaces/modified` + `getInfo`/`scanStatus`/`scanResult`) with automatic fallback to Workspace REST API (`/groups`), parses Power Query M expressions + `Value.NativeQuery` SQL (`sqlglot`) to link upstream Snowflake/warehouse tables (`target_service_id`) → Datasets (tables/columns/DAX measures) → Reports → Dashboards with automatic PII propagation via `ReconcileForEdges`. Assets use 4-segment FQN `<service>.<workspace_slug>.<kind>.<object_slug>` (kinds `dataset`/`report`/`dashboard`/`dataflow`); metadata is stored under `meta.powerbi`; progress phases `authenticating` → `discover_workspaces` → `scan_workspaces` → `extract` → `sending` → `completed`. Runs asynchronously via River `powerbi_ingest` (`POST /internal/ingest-powerbi`, `POST /internal/test-powerbi`, timeout `POWERBI_JOB_TIMEOUT` default `1h`).
- **Checkpoint phases** (`/data/uploads/checkpoints/<run_id>/` on shared `lensadata_uploads` volume): `tables`, `semantic_views`, `columns`, `constraints_ddl`, `tags`, `policies`, `grants`, `sample_data`, `sample_queries`, `object_dependencies`, `dq_scores`, `marketplace_listings`, `get_lineage`, `extract`, `access_history`, `query_history`, `send`.
- **Query/Access History performance**: `sql_lineage.py` slices schema per query (`_subset_schema`), qualifies once per query, reuses `root_scope`, and enforces caps (`64 KB` SQL / `150` target cols); `ProcessPoolExecutor` uses `initializer=_init_qh_worker` + `max_tasks_per_child=200`. `ACCESS_HISTORY` uses single-query Snowflake SQL pushdown (`LATERAL FLATTEN`). `GET_LINEAGE` uses thread-local pooled connections.
- **HTTP & cursor hygiene**: persistent `httpx.Client` in `IngestionClient`, `runlog`, and progress reporter; `_LoggingCursor` context manager; shared `*http.Client` in Go `Server` and `jobs` workers.

### Docker Compose Startup Sequence
1. `postgres` → `pg_isready` healthy (`127.0.0.1:5432`)
2. `migrate` → goose (`00001`–`00035`) → River migrate → verify `pg_search`, `vector`, `pg_trgm` → exit 0
3. `api` (`127.0.0.1:8080`, healthcheck `/readyz`) & `job-worker` → start after `migrate` succeeds
4. `ingestion-worker` (`:8090` internal) → starts after `api` healthy → schema self-check + `/healthz` → optional `DBT_AUTO_INGEST` → internal HTTP server + idle loop
5. `frontend` (`:3000`) → starts after `api` healthy

---

## 5. Build, Run & Verify Commands

### Docker Compose
```bash
docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
docker compose -f deploy/docker-compose.yaml --env-file .env ps

# Optional: include Cloudflare Tunnel (`cloudflared` -> frontend:8080; requires CLOUDFLARE_TUNNEL_TOKEN in .env)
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
7. **Nuke cleanup**: `NukeAssetsTx` (`backend/internal/httpapi/nuke.go`) must be updated whenever a new operational table is added in a migration (currently covers `glossary_groups` non-system, `documentation_items`, `ingestion_schedules`, `auth_oauth_states`, etc.).
8. **Service delete purge order**: when `delete_assets` is true, capture stub candidates BEFORE deleting `catalog_assets` (shared edges must still exist to find linked stubs), delete polymorphic `documentation_items`/`approval_requests` for target assets before deleting assets, then delete orphaned stubs (`meta->>'stub' = 'true'` and no remaining edges).
9. **Secret encryption key**: `SECRETS_ENCRYPTION_KEY` (preferred, ≥16 chars when set) falls back to `SESSION_SECRET`; rotating the effective key invalidates stored `services.secrets_enc` (Snowflake + Power BI credentials must be re-entered). Both `api` and `job-worker` must share the same effective key.
10. **Glossary group permission mismatch**: `glossary_groups` handlers check `glossary:manage` / `metadata:write` / `admin:manage`; `glossary:manage` is not yet seeded as a permission code — seeded admins/engineers/stewards can manage groups via `metadata:write` or `admin:manage`, custom roles should include one of those.
11. **Remaining roadmap items**: Fine-grained RBAC segregation (M5) — some handlers still accept legacy umbrellas (`metadata:read`/`metadata:write`) alongside granular codes; live IdP SSO cutover per deployment (see in-app Docs `/docs/sso-oidc-setup`).
