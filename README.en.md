# LensaData

[![Release](https://img.shields.io/github/v/release/siddiqqulhakim/LensaData?style=flat-square&color=38BDF8&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/releases)
[![License](https://img.shields.io/badge/License-Apache--2.0-34D399?style=flat-square&labelColor=0F172A)](LICENSE)
[![GitHub Stars](https://img.shields.io/github/stars/siddiqqulhakim/LensaData?style=flat-square&color=FBBF24&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/stargazers)
[![CI](https://img.shields.io/github/actions/workflow/status/siddiqqulhakim/LensaData/ci.yml?branch=master&label=CI&style=flat-square&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/actions/workflows/ci.yml)
[![Security](https://img.shields.io/github/actions/workflow/status/siddiqqulhakim/LensaData/security.yml?branch=master&label=Security&style=flat-square&labelColor=0F172A)](https://github.com/siddiqqulhakim/LensaData/actions/workflows/security.yml)

[Bahasa Indonesia](README.md) | **English**

**LensaData** is an internal **Metadata Management & Data Governance** platform that helps data and business teams discover data assets, trace data lineage, monitor data quality, and manage governance workflows in one place.

---

## Key Capabilities

| Area | Overview |
|---|---|
| **Data Catalog & Hybrid Search (Explore)** | Search tables, views, semantic views, BI datasets/reports/dashboards, and columns with **Hybrid Search (BM25 + Vector RRF)** or exact lexical search, *disjunctive facets*, rich filters (domain, tags, status, security), and inline metadata editing. |
| **Local Vector AI (Zero External API)** | 100% local CPU embedding engine (`fastembed` / ONNX, `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2` ID+EN) powered by ParadeDB `pgvector` with zero GPU or external AI API calls: **Hybrid Search**, **Semantic Column Search**, **Similar Assets**, **Duplicate & Redundancy Radar** (`/governance/duplicates`), and **Auto-Suggest Glossary & Tags**. |
| **Data Lineage & Impact** | Explore interactive table- and column-level lineage across dbt, Snowflake, and Power BI, complete with downstream impact analysis. |
| **Data Quality** | Track data quality test assertions and current quality scores (*DQ Current Score*) per asset and quality dimension. |
| **Governance & Approvals** | Manage Business Glossary terms (with *Glossary Groups* and direct term management), Unified Tags, sensitivity/PII classifications (with automatic lineage propagation), domain ownership, and 2-stage approvals (*Data Steward → Data Owner*). |
| **PII Masking Gap Detection & Alerting** | Automatically flag PII columns (`severity >= 2`, including lineage-propagated PII) lacking an active Snowflake Masking Policy, with `/compliance/pii-gaps` triage (acknowledge/waive + expiry reopen), auto-resolution once masked, and webhook notifications (`ALERT_WEBHOOK_URL`). |
| **Comprehensive Audit Log** | Append-only audit trail with before/after field diffs, automatic secret redaction, IP/request ID context, **Settings → Audit Logs** explorer with CSV/JSON export, and per-asset **History** timeline. |
| **Ingestion (dbt, Snowflake & Power BI)** | Connect Snowflake and Microsoft Power BI using encrypted credentials in the UI (or server env credentials), upload dbt artifacts (`manifest.json`, `catalog.json`, `run_results.json`), and schedule recurring syncs (*Ingestion Scheduler* with cron + timezone), with live progress tracking and structured logs. |
| **Security & Sample Data** | Inspect Snowflake security policies (*masking / row access policies*, *grants*) and preview sample data & queries with automatic sensitive/PII column redaction. |
| **Documentation Tab** | Attach documentation to catalog assets and Marketplace Data Products: Markdown, PDF, and interactive Hackolade ERD diagrams. |
| **Internal Marketplace** | Browse read-only *Data Products* synced from Snowflake Internal Marketplace with documentation, data dictionaries, sample queries, quality metrics, and lineage. |
| **Granular RBAC & OIDC/SSO** | *Default-deny* authentication with 50 granular permission codes (`resource:action`, including documentation & administration), a Role Editor for custom roles, an automatic *Default Role* for new SSO users, and OIDC/SSO login (PKCE + JWKS: Keycloak, Entra ID, Google). |

---

## Comparison: LensaData vs DataHub vs OpenMetadata

All three are open-source Metadata Management & Data Governance platforms, but each makes different architectural trade-offs:

| Dimension | **LensaData** | **DataHub** | **OpenMetadata** |
|---|---|---|---|
| **Infrastructure** | **Single-DB** (PostgreSQL 17 / ParadeDB handles storage, BM25 search, vector, and job queue) | Multi-component: **Kafka + Elasticsearch/OpenSearch + MySQL/Postgres + GMS** | Multi-component: **MySQL/Postgres + Elasticsearch/OpenSearch + orchestrator** |
| **Resource Footprint** | **Very light (~2–4 GB RAM for BM25, or 4–8 GB RAM with Local Vector AI)** — runs smoothly on a single small VM | **Heavy (~8–16+ GB RAM, 4+ vCPU)** — multi-node cluster recommended for production | **Medium–heavy (~6–8+ GB RAM, 4 vCPU)** — JVM server + ES/OpenSearch + DB |
| **Speed (Startup & Runtime)** | **< 1 min startup**; Go API + lean UI (~45 kB entry) + local Postgres BM25 (no ES hop); Snowflake `ACCESS_HISTORY` uses SQL pushdown & resumable checkpoints | Slower cold boot (Kafka + ES + JVM); excels at high-throughput real-time streaming once running | Moderate startup (JVM + ES + orchestrator); fast search & UI with dedicated resources |
| **Estimated Cost (Self-Hosted)** | **Very low (~$15–$50/mo)** — 1 VM + 1 Postgres, minimal DevOps overhead | **High (~$300–$1,000+/mo)** — managed Kafka + OpenSearch + RDS + compute (or DataHub Cloud) | **Medium–high (~$150–$500+/mo)** — OpenSearch + RDS + compute + orchestrator (or Collate Cloud) |
| **Tech Stack** | Go 1.26 (`chi`, `River`), Python (`sqlglot`, `fastembed`), React 19 + TS | Java (Spring/GMS), Python ingestion, React | Java (Dropwizard), Python ingestion, React |
| **Connector Ecosystem** | **Deep focus on dbt, Snowflake & Power BI** (additional connectors planned) | **Broad (70+ connectors)** across warehouses, BI, streaming, ML | **Broad (80+ connectors)** across warehouses, BI, pipelines, ML |
| **Governance & Approvals** | **Built-in 2-stage approvals** (*Steward → Owner*), inline editing, **manual override locks**, PII propagation + **PII Masking Gap Radar**, **append-only Audit Log + diffs**, Glossary Groups, Documentation Tab, **Local Vector Search & Duplicate Radar (zero external AI)** | Strong metadata graph & real-time streaming; advanced approval workflows often require customization or Cloud edition | Strong collaboration UX (tasks/threads, glossary, built-in DQ profiler) |
| **Deep Snowflake & BI Support** | Native: **Semantic Views**, masking/row access policies, grants, multi-layer redacted sample data, `ACCESS_HISTORY` SQL pushdown, `GET_LINEAGE`, `ACCOUNT_USAGE` supplement, Internal Marketplace, and **Microsoft Power BI** (Scanner/Workspace API, DAX/M lineage) | Mature broad Snowflake support (some advanced governance in commercial edition) | Mature broad Snowflake & DQ support with JSON-first schemas |
| **RBAC & Auth** | Domain-scoped *default-deny* RBAC + **50 granular permission codes** & Role Editor, AES-256-GCM encrypted credentials; **built-in OIDC/SSO** (PKCE + JWKS) | Mature enterprise OIDC/SAML & RBAC | Mature policy-based RBAC & OIDC/SAML |
| **Community & Maturity** | Young & lean — easy to understand, customize, and self-host | Very mature, large enterprise adoption & ecosystem | Very mature, active community & rich all-in-one UI |

### Which One Should You Choose?
- **Choose LensaData** if you want a **lightweight, single-Postgres open-source platform (no Kafka or Elasticsearch)** that starts in minutes with Docker Compose, is easy for a small/mid-sized team to own and customize, offers deep **Snowflake + dbt + Power BI** support, and includes **2-stage approvals + manual override locks** out of the box.
- **Choose DataHub** if you operate at large scale with Kafka-based real-time metadata streaming and need dozens of connectors across BI, streaming, and ML stacks.
- **Choose OpenMetadata** if you want the broadest out-of-the-box connector catalog and a mature all-in-one collaboration suite, and are comfortable running Elasticsearch/OpenSearch plus an orchestrator.

---

## Quick Start

### Prerequisites
- **Docker Desktop / Docker Engine** + **Docker Compose v2**
- No local Go, Node.js, or Python installation is required to run the stack.

### 1. Create your environment file
```bash
cp .env.example .env
```

### 2. Start all services
```bash
docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
```
*(On Linux/macOS/WSL, you can also run `make env && make up`.)*

### 3. Open the app & sign in
Visit **http://localhost:3000** in your browser. In `development` mode, the login screen offers seeded demo accounts to explore each role:

| Demo Email | Role | Access Scope |
|---|---|---|
| `admin@lensadata.local` | Admin | Full access (user, role, and domain management, ingestion, approvals) |
| `engineer@lensadata.local` | Data Engineer | Read/write metadata & run ingestion (global) |
| `custodian@lensadata.local` | Data Custodian | Metadata operations & ingestion (global) |
| `steward@lensadata.local` | Data Steward | Stage 1 approvals & metadata curation (`mining` domain) |
| `owner@lensadata.local` | Data Owner | Stage 2 approvals & direct edits (`mining` domain) |
| `viewer@lensadata.local` | Viewer | Read-only catalog & marketplace access (global) |
| `norole@lensadata.local` | No Role | Demonstrates *default-deny* (only `/me`, `/docs`, and logout remain accessible) |

> **Local endpoints:** Frontend `http://localhost:3000` · API `http://127.0.0.1:8080` · PostgreSQL `127.0.0.1:5432`

---

## Architecture Overview

```
Browser
   │
   ▼
Frontend (React + Nginx :3000) ──▶ API (Go :8080)
                                       │
           ┌───────────────────────────┼───────────────────────┐
           ▼                           ▼                       ▼
  PostgreSQL 17 (ParadeDB) ◀── Job Worker (Go)         Ingestion Worker (Python)
  Full-text Search · Vector    River Queue + Scheduler  dbt, Snowflake & Power BI
```

| Service | Stack | Role |
|---|---|---|
| `frontend` | React 19, TypeScript, Tailwind CSS v4, Nginx | Web UI and reverse proxy to the API |
| `api` | Go (`chi`), REST API v1 | Auth + OIDC/SSO, granular RBAC, catalog, governance, documentation, marketplace, job orchestration |
| `job-worker` | Go (`River`) + `Scheduler` | Runs async background jobs (dbt uploads, Snowflake/Power BI sync, `embed_sync` vector pipeline, `pii_gap_alert` webhooks) and the ingestion schedule poller |
| `ingestion-worker` | Python 3.12 (`sqlglot`, `fastembed`, Snowflake & Power BI clients) | Extracts metadata, lineage, quality, security, marketplace listings, Power BI, and serves local CPU embeddings (`POST /internal/embed`) |
| `postgres` | ParadeDB (PostgreSQL 17) | Primary database, BM25 full-text search, `pgvector` HNSW, and job queue |
| `migrate` | Go (`goose` + `River`) | Idempotent schema migrations (`00001`–`00034`) and initial seed on startup |

---

## Common Commands & Testing

### Using `Makefile` (optional)
```bash
make up          # Build and start all services
make ps          # Check container status
make logs        # Follow logs across services
make down        # Stop services (preserves database volume)
make reset-db    # Wipe database volume and re-run migrations
make test        # Run all tests (backend, worker, frontend) in Docker
```

### Local Development Checks
```bash
# Go backend
cd backend && go vet ./... && go test -count=1 ./internal/auth ./internal/authz ./internal/config ./internal/jobs ./internal/secrets ./internal/httpapi ./internal/schedule

# Python worker
cd worker && uv sync --extra dev && uv run pytest -q

# React frontend
cd frontend && npm install && npm run lint && npx tsc --noEmit && npm run build
```

---

## Resource Sizing Recommendations (Docker & Kubernetes)

The following sizing guide is grounded in live benchmarks on **~84k embedded entities** (`1,926` assets, `82,268` columns, `172` tags) with Local Vector Embeddings enabled (full-stack peak RAM **~1.6 GiB**, ParadeDB database size including HNSW indexes **~418 MB** ≈ 4 KB/column, local ONNX model cache **~241 MB**):

### Host / Node Sizing

| Tier / Catalog Scale | Column Count | Total vCPU | Total RAM | Storage (SSD/NVMe) |
|---|---|---:|---:|---:|
| **Small / Dev / Pilot** | < 50k columns | **2 vCPU** | **4 GiB** | **20 GiB** |
| **Recommended Production** | 50k – 250k columns | **4 vCPU** | **8 GiB** | **50 GiB** |
| **Large Enterprise** | 250k – 1M+ columns | **8 vCPU** | **16 GiB** | **100+ GiB** |

> With `VECTOR_SEARCH_ENABLED=false` (BM25-only mode), requirements drop to **2 vCPU / 2–4 GiB RAM**.

### Per-Service Sizing (Kubernetes `requests` / `limits`)

| Service | Replicas | CPU (`req` / `lim`) | RAM (`req` / `lim`) | Volumes / Notes |
|---|---:|---:|---:|---|
| `postgres` (ParadeDB pg17) | 1 | `500m` / `2000m` | `1Gi` / `2Gi–4Gi` | **30–50 GiB** SSD PVC + `/dev/shm` `emptyDir` (`medium: Memory`, `sizeLimit: 512Mi`) |
| `ingestion-worker` (Python + FastEmbed) | 1–2 | `500m` / `2000m–4000m` | `1Gi` / `1.5Gi–2Gi` | **2 GiB** PVC for `/data/models` + **5 GiB** `/data/uploads`; set `OMP_NUM_THREADS=2` to prevent CPU starvation on shared nodes |
| `api` (Go) | 2 (HA) | `100m` / `500m` | `128Mi` / `512Mi` | Mount `/data/uploads` (use **RWX** PVC for multi-pod deployments) |
| `job-worker` (Go River + Scheduler) | 1–2 | `100m` / `500m` | `128Mi` / `256Mi` | Mount `/data/uploads` (RWX for dbt uploads) |
| `frontend` (Nginx SPA) | 2 (HA) | `50m` / `200m` | `64Mi` / `128Mi` | Stateless; point `NGINX_RESOLVER` to CoreDNS and `API_UPSTREAM` to the API service |

> For single-VM **Docker Compose** deployments (4 vCPU / 8 GiB RAM), keep `postgres` `shm_size: 512m` (configured by default in [deploy/docker-compose.yaml](deploy/docker-compose.yaml)) and optionally cap `ingestion-worker` with `OMP_NUM_THREADS=2` / `deploy.resources.limits.cpus: "2.0"` to avoid saturating host CPU during initial vector backfill.

---

## Production Readiness Checklist

- [ ] Replace all default secrets in `.env` (`POSTGRES_PASSWORD`, `SESSION_SECRET` ≥ 32 random chars, `INGESTION_SERVICE_TOKEN`) and set a dedicated `SECRETS_ENCRYPTION_KEY` (recommended, so rotating `SESSION_SECRET` does not invalidate stored connector credentials).
- [ ] Set `APP_ENV=production` so dev login automatically fails closed (`404`), `POST /api/v1/admin/nuke` is disabled by default (unless `ALLOW_ADMIN_NUKE=true`), and `AUTH_MODE` must be `oidc` (fail-closed).
- [ ] Configure real **OIDC/SSO** authentication (`AUTH_MODE=oidc`, set `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_REDIRECT_URI`), ensure your SSO admin account has the global `admin` role, configure a *Default Role* if needed, and disable/remove seeded demo users before going live. See the in-app guide at `/docs/sso-oidc-setup`.
- [ ] Set `COOKIE_SECURE=true`, `INGESTION_DEBUG_SQL=0`, `DBT_AUTO_INGEST=false` (to avoid re-ingesting bundled demo fixtures), and serve behind HTTPS/TLS (Nginx preserves incoming `X-Forwarded-Proto` from Ingress/Cloudflare Tunnel; on Kubernetes set `NGINX_RESOLVER` to CoreDNS and `API_UPSTREAM` to your API service URL).
- [ ] Keep `postgres` and `api` ports internal-only and manage secrets through a secret manager.
- [ ] Decide whether `SCHEDULER_ENABLED=true` (default) fits your deployment, populate `POWERBI_*` env defaults only if you use that mode, and optionally set `ALERT_WEBHOOK_URL` (Slack/Teams/JSON) for newly detected *PII Masking Policy Gaps*.
- [ ] Keep the `lensadata_models` volume (`/data/models`) persistent so the local `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2` model weights are cached across restarts (or set `VECTOR_SEARCH_ENABLED=false` for BM25-only mode); trigger **Settings → Diagnostics → Run Backfill** after initial migration.

### Optional: Go Live via Cloudflare Tunnel (No Port Forwarding)

To expose LensaData securely over HTTPS through a Cloudflare domain (e.g., from an internal VM or local host without a public IP), use the [deploy/docker-compose.tunnel.yaml](deploy/docker-compose.tunnel.yaml) override:

1. Create a tunnel in **Cloudflare Zero Trust → Networks → Tunnels** and point its **Public Hostname** to service `HTTP` with URL `frontend:8080`.
2. Set `CLOUDFLARE_TUNNEL_TOKEN` in `.env` (along with `COOKIE_SECURE=true` and `OIDC_REDIRECT_URI=https://<your-domain>/api/v1/auth/callback`).
3. Start the stack with the `cloudflared` container:
   ```bash
   docker compose -f deploy/docker-compose.yaml -f deploy/docker-compose.tunnel.yaml --env-file .env up -d --build
   ```

> **Security tip:** Enable **Cloudflare Access** in front of the domain to restrict access to authorized corporate emails. Note that Cloudflare's Free plan enforces a 100 MB per-request upload limit.

---

## Technical Documentation & Contracts

- **REST API Spec (OpenAPI 3.1):** [api/openapi.yaml](api/openapi.yaml)
- **Ingestion Event Contract (JSON Schema):** [api/ingestion-schema.json](api/ingestion-schema.json)
- **Deep Technical Reference (Architecture, Migrations, RBAC & Lineage Invariants):** [MEMORY.md](MEMORY.md)
- **Changelog:** [CHANGELOG.md](CHANGELOG.md)
- **Contributing Guidelines:** [CONTRIBUTING.md](CONTRIBUTING.md)
- **Security Policy:** [SECURITY.md](SECURITY.md)
- **In-app guides (SSO/OIDC, Snowflake, dbt, Governance & Marketplace):** `/docs` · `/docs/sso-oidc-setup` · `/docs/snowflake-ingestion` · `/docs/dbt-integration` · `/docs/governance-marketplace`

---

## License

This project is licensed under the **Apache License 2.0** — see the [LICENSE](LICENSE) file for details.
