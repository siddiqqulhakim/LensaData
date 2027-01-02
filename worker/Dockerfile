# Build context: repository root (see deploy/docker-compose.yaml)
FROM python:3.12-slim AS base

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    UV_COMPILE_BYTECODE=1 \
    UV_LINK_MODE=copy

# Install uv
COPY --from=ghcr.io/astral-sh/uv:0.6.14 /uv /usr/local/bin/uv

WORKDIR /app

# --- test stage (includes dev deps + tests) ---
FROM base AS test
COPY worker/pyproject.toml worker/uv.lock ./
RUN uv sync --frozen --extra dev && useradd -r -u 10001 appuser
COPY worker/src ./src
COPY worker/tests ./tests
COPY api/ingestion-schema.json /app/ingestion-schema.json
ENV PATH="/app/.venv/bin:$PATH" \
    PYTHONPATH="/app/src:/app" \
    INGESTION_SCHEMA_PATH="/app/ingestion-schema.json"
USER appuser
CMD ["pytest", "-q", "-o", "cache_dir=/tmp/pytest_cache"]

# --- runtime ---
FROM base AS runtime
COPY worker/pyproject.toml worker/uv.lock ./
RUN uv sync --frozen --no-dev
COPY worker/src ./src
# Shared ingestion contract (single source of truth in api/) for runtime self-check.
COPY api/ingestion-schema.json /app/ingestion-schema.json
ENV PATH="/app/.venv/bin:$PATH" \
    PYTHONPATH="/app/src" \
    INGESTION_SCHEMA_PATH="/app/ingestion-schema.json" \
    EMBEDDING_CACHE_DIR="/data/models" \
    HF_HOME="/data/models/hf" \
    HF_HUB_CACHE="/data/models/hf/hub" \
    XDG_CACHE_HOME="/data/models/xdg"
RUN useradd -r -u 10001 appuser && mkdir -p /data/uploads /data/models/hf/hub /data/models/xdg && chown -R appuser:appuser /data
USER appuser
CMD ["python", "-m", "metadata_worker.main"]
