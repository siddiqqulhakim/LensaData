COMPOSE := docker compose -f deploy/docker-compose.yaml --env-file .env

.PHONY: help env up down logs ps migrate reset-db seed test test-backend test-frontend test-worker sqlc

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
