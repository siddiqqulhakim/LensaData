COMPOSE := docker compose -f deploy/docker-compose.yaml --env-file .env

.PHONY: help env up down logs ps migrate reset-db seed test test-backend test-frontend test-worker sqlc security-scan security-dast

help:
	@echo "LensaData — Docker targets"
	@echo "  make env            Copy .env.example -> .env (if missing)"
	@echo "  make up             Build and start the full stack"
	@echo "  make down           Stop stack (keep data)"
	@echo "  make logs           Follow logs"
	@echo "  make ps             Show service status"
	@echo "  make migrate        Re-run migrations + River + seed"
	@echo "  make reset-db       Drop volume and recreate DB from migrations"
	@echo "  make seed           Re-run seed migration (idempotent)"
	@echo "  make test           Run backend + worker + frontend checks in Docker"
	@echo "  make test-backend   go vet + go test (unit + integration) in Docker"
	@echo "  make test-worker    pytest in Docker"
	@echo "  make test-frontend  eslint + tsc + vite build in Docker"
	@echo "  make sqlc           Regenerate Go code from SQL (requires local sqlc)"
	@echo "  make security-scan  Run free static security scans (gitleaks, semgrep, trivy)"
	@echo "  make security-dast  Run OWASP ZAP (OpenAPI) + Nuclei against local stack"

env:
	@if [ ! -f .env ]; then cp .env.example .env && echo "Created .env from .env.example"; else echo ".env exists"; fi

up:
	$(COMPOSE) up -d --build
	@echo "Frontend: http://localhost:$$(grep -E '^APP_PORT=' .env | cut -d= -f2 | tr -d '\r' || echo 3000)"

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs -f --tail=200

ps:
	$(COMPOSE) ps

migrate:
	$(COMPOSE) run --rm migrate

seed:
	$(COMPOSE) run --rm migrate

reset-db:
	$(COMPOSE) down -v
	$(COMPOSE) up -d --build postgres
	$(COMPOSE) run --rm migrate
	$(COMPOSE) up -d api job-worker ingestion-worker frontend
	@echo "Database reset complete"

sqlc:
	cd backend/db && sqlc generate

# --- Tests (all inside Docker) ---

# Requires the stack to be up (`make up`) so the `postgres` service is reachable
# on the lensadata_default network.
test-backend:
	docker build -f backend/Dockerfile --target test -t lensadata-backend-test ./backend
	docker run --rm --network lensadata_default \
		-e DATABASE_URL="postgres://$$(grep -E '^POSTGRES_USER=' .env | cut -d= -f2 | tr -d '\r'):$$(grep -E '^POSTGRES_PASSWORD=' .env | cut -d= -f2 | tr -d '\r')@postgres:5432/$$(grep -E '^POSTGRES_DB=' .env | cut -d= -f2 | tr -d '\r')?sslmode=disable" \
		-e SESSION_SECRET=test-session-secret-0123456789abcdef \
		-e INGESTION_SERVICE_TOKEN=test-service-token \
		lensadata-backend-test sh -c "go vet ./... && go test -count=1 ./..."

test-worker:
	docker build -f worker/Dockerfile --target test -t lensadata-worker-test .
	docker run --rm lensadata-worker-test

test-frontend:
	docker build -f frontend/Dockerfile --target builder -t lensadata-frontend-test ./frontend
	docker run --rm lensadata-frontend-test sh -c "npm run lint && npx tsc --noEmit && npm run build"

test: test-backend test-worker test-frontend

# --- Security ($0 Docker baseline; see docs/SECURITY_TESTING.md) ---

security-scan:
	mkdir -p security-reports
	docker run --rm -v "$$(pwd):/repo:ro" -v "$$(pwd)/security-reports:/reports" \
		zricethezav/gitleaks:latest detect --source=/repo --report-format=json --report-path=/reports/gitleaks.json
	docker run --rm -v "$$(pwd):/src:ro" -v "$$(pwd)/security-reports:/reports" \
		semgrep/semgrep:latest semgrep scan /src --config p/default --config p/golang --config p/python --config p/typescript --config p/react --config p/dockerfile --config p/secrets --metrics=off --json-output=/reports/semgrep.json
	docker run --rm -v "$$(pwd):/repo:ro" -v "$$(pwd)/security-reports:/reports" \
		aquasec/trivy:latest fs /repo --scanners vuln,misconfig,secret --severity MEDIUM,HIGH,CRITICAL --ignore-unfixed --format json --output /reports/trivy-fs.json

security-dast:
	mkdir -p security-reports
	docker run --rm --add-host=host.docker.internal:host-gateway \
		-v "$$(pwd)/api:/zap/wrk/api:ro" -v "$$(pwd)/security-reports:/zap/wrk/reports" \
		ghcr.io/zaproxy/zaproxy:stable zap-api-scan.py \
		-t /zap/wrk/api/openapi.yaml -f openapi -O http://host.docker.internal:8080 \
		-r /zap/wrk/reports/zap-api-report.html -J /zap/wrk/reports/zap-api-report.json
	docker run --rm --add-host=host.docker.internal:host-gateway \
		-v "$$(pwd)/security-reports:/reports" \
		projectdiscovery/nuclei:latest -u http://host.docker.internal:3000 \
		-tags misconfig,exposure,headers,cve -severity low,medium,high,critical -jsonl -o /reports/nuclei.jsonl
