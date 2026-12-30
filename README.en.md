# LensaData

[Bahasa Indonesia](README.md) | **English**

**LensaData** is an internal **Metadata Management & Data Governance** platform that helps data and business teams discover data assets, trace data lineage, monitor data quality, and manage governance workflows in one place.

---

## Key Capabilities

| Area | Overview |
|---|---|
| **Data Catalog & Search** | Search tables, views, semantic views, and columns with fast full-text search, rich filters (domain, tags, status, security), and inline metadata editing. |
| **Data Lineage & Impact** | Explore interactive table- and column-level lineage across dbt and Snowflake, complete with downstream impact analysis. |
| **Data Quality** | Track data quality test assertions and current quality scores (*DQ Current Score*) per asset and quality dimension. |
| **Governance & Approvals** | Manage Business Glossary terms, Unified Tags, sensitivity/PII classifications (with automatic lineage propagation), domain ownership, and 2-stage approvals (*Data Steward → Data Owner*). |
| **Ingestion (dbt & Snowflake)** | Connect Snowflake using encrypted credentials in the UI or upload dbt artifacts (`manifest.json`, `catalog.json`, `run_results.json`) with live progress tracking and structured logs. |
| **Security & Sample Data** | Inspect Snowflake security policies (*masking / row access policies*, *grants*) and preview sample data & queries with automatic sensitive/PII column redaction. |
| **Internal Marketplace** | Browse read-only *Data Products* synced from Snowflake Internal Marketplace with documentation, data dictionaries, sample queries, quality metrics, and lineage. |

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
| `admin@lensadata.local` | Admin | Full access (user/domain management, ingestion, approvals) |
| `engineer@lensadata.local` | Data Engineer | Read/write metadata & run ingestion (global) |
| `steward@lensadata.local` | Data Steward | Stage 1 approvals & metadata curation (`mining` domain) |
| `owner@lensadata.local` | Data Owner | Stage 2 approvals & direct edits (`mining` domain) |
| `viewer@lensadata.local` | Viewer | Read-only catalog & marketplace access (global) |
| `norole@lensadata.local` | No Role | Demonstrates *default-deny* (basic profile & public marketplace only) |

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
  Full-text Search · Vector    Background Queue        dbt & Snowflake Extractor
```

| Service | Stack | Role |
|---|---|---|
| `frontend` | React 19, TypeScript, Tailwind CSS v4, Nginx | Web UI and reverse proxy to the API |
| `api` | Go (`chi`), REST API v1 | Auth, RBAC, catalog, governance, marketplace, job orchestration |
| `job-worker` | Go (`River`) | Runs async background jobs (dbt uploads & Snowflake sync) |
| `ingestion-worker` | Python 3.12 (`sqlglot`, Snowflake connector) | Extracts metadata, lineage, quality, security, and marketplace listings |
| `postgres` | ParadeDB (PostgreSQL 17) | Primary database, BM25 full-text search, and job queue |
| `migrate` | Go (`goose` + `River`) | Idempotent schema migrations and initial seed on startup |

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
cd backend && go vet ./... && go test -count=1 ./internal/auth ./internal/authz ./internal/config ./internal/jobs ./internal/secrets

# Python worker
cd worker && uv sync --extra dev && uv run pytest -q

# React frontend
cd frontend && npm install && npm run lint && npx tsc --noEmit && npm run build
```

---

## Production Readiness Checklist

- [ ] Replace all default secrets in `.env` (`POSTGRES_PASSWORD`, `SESSION_SECRET` ≥ 32 random chars, `INGESTION_SERVICE_TOKEN`).
- [ ] Set `APP_ENV=production` so dev login automatically fails closed (`404`).
- [ ] Configure real **OIDC/SSO** authentication and disable/remove seeded demo users before going live.
- [ ] Set `COOKIE_SECURE=true`, `INGESTION_DEBUG_SQL=0`, and serve behind HTTPS/TLS.
- [ ] Keep `postgres` and `api` ports internal-only and manage secrets through a secret manager.

---

## Technical Documentation & Contracts

- **REST API Spec (OpenAPI 3.1):** [api/openapi.yaml](api/openapi.yaml)
- **Ingestion Event Contract (JSON Schema):** [api/ingestion-schema.json](api/ingestion-schema.json)
- **Deep Technical Reference (Architecture, Migrations, RBAC & Lineage Invariants):** [MEMORY.md](MEMORY.md)
