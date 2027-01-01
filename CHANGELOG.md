# Changelog

All notable changes to **LensaData** are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2027-01-01

Initial public open-source release of **LensaData** — a lightweight, single-Postgres Metadata Management & Data Governance platform built with Go, Python, React 19, and ParadeDB (PostgreSQL 17).

### Added
- **Data Catalog & BM25 Search:** Fast catalog discovery across tables, views, semantic views, and columns powered by PostgreSQL 17 / ParadeDB without Elasticsearch or Kafka.
- **Interactive Table & Column Lineage:** End-to-end upstream/downstream lineage visualization and impact analysis extracted from dbt artifacts (`manifest.json`, `catalog.json`, `run_results.json`) and Snowflake (`ACCESS_HISTORY` pushdown & `GET_LINEAGE`).
- **Data Quality Monitoring:** Asset-level and dimension-level DQ scores and test assertion tracking.
- **Governance & 2-Stage Approvals:** Business Glossary, Unified Tags, automatic PII/sensitivity propagation along lineage, manual override locks (re-ingestion safe), and built-in **Data Steward → Data Owner** approval workflows.
- **Snowflake Security & Internal Marketplace:** Native inspection of masking policies, row access policies, grants, layered PII-redacted sample data previews, and Snowflake Internal Marketplace read-only Data Products catalog.
- **Hardened Security & RBAC:** Domain-scoped default-deny RBAC, AES-256-GCM encrypted connector credentials, hardened container images, and automated CI/Security workflows (Trivy, Gitleaks, CodeQL).
- **Branding & Community Health:** Dark optical lens SVG brand identity, bilingual documentation (ID/EN), `CONTRIBUTING.md`, `SECURITY.md`, PR template, and Apache-2.0 license.
