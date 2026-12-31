# Contributing to LensaData

Thank you for your interest in contributing to **LensaData** — our lightweight Metadata Management & Data Governance platform.

## Getting Started

1. Fork this repository and clone your fork locally.
2. Copy `.env.example` to `.env` and start the development stack:
   ```bash
   docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build
   ```
3. Create a dedicated feature or fix branch from `master`:
   ```bash
   git checkout -b feat/your-change
   ```

## Coding & Verification Guidelines

- **Backend (Go):** Run `go vet ./...` and `go test ./...` under `backend/`.
- **Ingestion Worker (Python):** Keep extractors deterministic and covered by unit tests under `worker/`.
- **Frontend (React + TypeScript):** Ensure strict TypeScript compilation and clean UI states under `frontend/`.
- **Commits:** Use clear, concise Conventional Commit messages (`feat:`, `fix:`, `docs:`, `chore:`).

## Pull Request Process

1. Keep pull requests focused on a single feature, fix, or documentation update.
2. Include a clear summary of what changed and how it was verified.
3. Ensure CI checks pass before requesting or completing a merge.
