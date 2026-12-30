"""LensaData metadata ingestion worker daemon and CLI.

Modes:
  - daemon (default, used by docker compose): self-check schema, start internal
    HTTP server, optionally auto-ingest ``DBT_ARTIFACTS_DIR`` once when
    ``DBT_AUTO_INGEST=true`` and a ``manifest.json`` is present, then keep a
    light idle heartbeat loop.
  - CLI: ``python -m metadata_worker ingest-dbt --dir <path> [--platform snowflake]``
         ``python -m metadata_worker ingest-queries --file <path> [--platform snowflake]``
"""

from __future__ import annotations

import argparse
import json
import logging
import os
import signal
import sys
import threading
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

from jsonschema import Draft202012Validator

from .client import IngestionClient
from .dbt_parser import (
    DEFAULT_CHUNK_ASSETS,
    DEFAULT_CHUNK_BYTES,
    build_events,
    extract_quality_assertions_for_target,
    load_dbt_artifacts,
    parse_dbt_target,
)

logger = logging.getLogger("metadata_worker")


def _json_formatter():
    from .runlog import JsonLogFormatter

    return JsonLogFormatter()


def load_schema(path: str | None = None) -> dict:
    schema_path = Path(path or os.environ.get("INGESTION_SCHEMA_PATH", "/app/ingestion-schema.json"))
    with schema_path.open(encoding="utf-8") as fh:
        return json.load(fh)


def self_check() -> Draft202012Validator:
    """Validate the schema compiles; exit non-zero on failure."""
    schema = load_schema()
    Draft202012Validator.check_schema(schema)
    logger.info("schema_check_ok", extra={"schema_id": schema.get("$id", "unknown")})
    return Draft202012Validator(schema)


def run_ingest_dbt(
    target_dir: str,
    api_url: str,
    token: str,
    platform: str | None = None,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
    dry_run: bool = False,
    validator: Draft202012Validator | None = None,
    run_id_override: str | None = None,
    service_name: str | None = None,
    service_id: str | None = None,
) -> int:
    """Parse dbt artifacts and send chunked events to the API. Returns exit code."""
    from . import runlog

    # Load manifest/catalog/run_results once and share across parsing + assertions.
    manifest, catalog, run_results = load_dbt_artifacts(target_dir)
    session_run_id = run_id_override or "dbt-unknown"
    if not run_id_override:
        invocation_id = str((manifest.get("metadata") or {}).get("invocation_id") or "").strip()
        if invocation_id:
            session_run_id = f"dbt-{invocation_id}"

    with runlog.session(session_run_id, api_url=api_url, token=token):
        models, run_id, column_edges = parse_dbt_target(
            target_dir,
            platform=platform,
            service_name=service_name,
            manifest=manifest,
            catalog=catalog,
            run_results=run_results,
        )
        if run_id_override:
            run_id = run_id_override
        runlog.set_run_id(run_id)
        logger.info("dbt_run_started", extra={"run_id": run_id, "target_dir": str(target_dir)})
        quality_assertions = extract_quality_assertions_for_target(
            target_dir, models, manifest=manifest, run_results=run_results,
        )
        event_time = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        events = build_events(
            models,
            run_id=run_id,
            event_time=event_time,
            platform=platform,
            chunk_bytes=chunk_bytes,
            chunk_assets=chunk_assets,
            column_edges=column_edges,
            quality_assertions=quality_assertions,
            service_id=service_id,
        )
        logger.info(
            "dbt_ingest_prepared",
            extra={
                "target_dir": str(target_dir),
                "run_id": run_id,
                "assets": len(models),
                "chunks": len(events),
            },
        )
        if validator is not None:
            for ev in events:
                validator.validate(ev)
        if dry_run:
            print(json.dumps({"run_id": run_id, "assets": len(models), "chunks": len(events)}))
            return 0

        failures = 0
        with IngestionClient(api_url, token, timeout=60.0) as client:
            for i, ev in enumerate(events):
                resp = client.send_raw_event(ev)
                if resp.status_code >= 300:
                    failures += 1
                    logger.error(
                        "dbt_chunk_failed",
                        extra={"batch_index": i, "status": resp.status_code, "body": resp.text[:300]},
                    )
                    print(f"[chunk {i + 1}/{len(events)}] FAILED {resp.status_code}: {resp.text[:200]}", file=sys.stderr)
                else:
                    body: Any
                    try:
                        body = resp.json()
                    except ValueError:
                        body = {}
                    logger.debug(
                        "dbt_chunk_accepted",
                        extra={
                            "batch_index": i,
                            "assets_upserted": body.get("assets_upserted", 0),
                            "edges_upserted": body.get("edges_upserted", 0),
                            "column_edges_upserted": body.get("column_edges_upserted", 0),
                        },
                    )
                    print(
                        f"[chunk {i + 1}/{len(events)}] accepted assets={body.get('assets_upserted', 0)} "
                        f"edges={body.get('edges_upserted', 0)} audit={body.get('audit_log_id', '')}"
                    )
        logger.info("dbt_ingest_finished", extra={"chunks": len(events), "failures": failures})
        return 1 if failures else 0


def maybe_auto_ingest(validator: Draft202012Validator) -> None:
    """Daemon: run ingest once when enabled and artifacts are present."""
    if os.environ.get("DBT_AUTO_INGEST", "false").strip().lower() not in ("1", "true", "yes"):
        return
    target_dir = os.environ.get("DBT_ARTIFACTS_DIR", "").strip()
    if not target_dir:
        logger.info("dbt_auto_ingest_skipped", extra={"reason": "DBT_ARTIFACTS_DIR not set"})
        return
    manifest = Path(target_dir) / "manifest.json"
    if not manifest.is_file():
        logger.info("dbt_auto_ingest_skipped", extra={"reason": "manifest.json not found", "dir": target_dir})
        return
    api_url = os.environ.get("INGESTION_API_URL", "http://api:8080")
    token = os.environ.get("INGESTION_SERVICE_TOKEN", "")
    platform = os.environ.get("DBT_PLATFORM") or None
    try:
        code = run_ingest_dbt(target_dir, api_url, token, platform=platform, validator=validator)
        logger.info("dbt_auto_ingest_done", extra={"exit_code": code})
    except Exception as exc:  # noqa: BLE001 - daemon must not crash
        logger.error("dbt_auto_ingest_failed", extra={"error": str(exc)})


def daemon() -> int:
    validator = self_check()
    api_url = os.environ.get("INGESTION_API_URL", "http://api:8080")
    token = os.environ.get("INGESTION_SERVICE_TOKEN", "")
    heartbeat = int(os.environ.get("INGESTION_HEARTBEAT_SECONDS", "30"))
    from . import runlog

    runlog.set_current_logger_levels(os.environ.get("LOG_LEVEL", "info"))
    logger.info("worker_starting", extra={"api_url": api_url, "heartbeat_s": heartbeat})

    # Internal HTTP endpoint for on-demand ingestion (dbt artifact uploads + Snowflake runs).
    try:
        from .internal_server import start_internal_server

        port = int(os.environ.get("INGESTION_WORKER_PORT", "8090"))
        start_internal_server(port)
    except Exception as exc:  # noqa: BLE001 - daemon must not crash on server issues
        logger.error("internal_server_failed", extra={"error": str(exc)})

    maybe_auto_ingest(validator)

    stop_event = threading.Event()

    def _handle_signal(signum, _frame):
        stop_event.set()
        logger.info("worker_stopping", extra={"signal": signum})

    signal.signal(signal.SIGTERM, _handle_signal)
    signal.signal(signal.SIGINT, _handle_signal)

    with IngestionClient(api_url, token) as client:
        while not stop_event.is_set():
            if client.health():
                logger.info("api_health_ok")
            else:
                logger.warning("api_health_unavailable")
            stop_event.wait(heartbeat)
    logger.info("worker_stopped")
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="metadata_worker", description="LensaData ingestion worker")
    sub = parser.add_subparsers(dest="command")
    p = sub.add_parser("ingest-dbt", help="Ingest dbt artifacts (manifest/catalog/run_results)")
    p.add_argument("--dir", dest="target_dir", default=os.environ.get("DBT_ARTIFACTS_DIR", ""))
    p.add_argument("--platform", default=None)
    p.add_argument("--service", default=None)
    p.add_argument("--api-url", default=os.environ.get("INGESTION_API_URL", "http://api:8080"))
    p.add_argument("--token", default=os.environ.get("INGESTION_SERVICE_TOKEN", ""))
    p.add_argument("--chunk-bytes", type=int, default=DEFAULT_CHUNK_BYTES)
    p.add_argument("--chunk-assets", type=int, default=DEFAULT_CHUNK_ASSETS)
    p.add_argument("--dry-run", action="store_true")
    q = sub.add_parser("ingest-queries", help="Ingest query history JSONL (sqlglot lineage)")
    q.add_argument("--file", dest="query_file", required=True)
    q.add_argument("--platform", default="snowflake")
    q.add_argument("--api-url", default=os.environ.get("INGESTION_API_URL", "http://api:8080"))
    q.add_argument("--token", default=os.environ.get("INGESTION_SERVICE_TOKEN", ""))
    q.add_argument("--dry-run", action="store_true")
    return parser


def main(argv: list[str] | None = None) -> int:
    handler = logging.StreamHandler()
    handler.setFormatter(_json_formatter())
    logging.basicConfig(level=logging.INFO, handlers=[handler])
    from . import runlog

    runlog.set_current_logger_levels(os.environ.get("LOG_LEVEL", "info"))
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.command == "ingest-queries":
        from .query_history_parser import build_query_events, parse_query_history

        validator = self_check()
        lineages = parse_query_history(args.query_file, platform=args.platform)
        event_time = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        events = build_query_events(lineages, platform=args.platform, event_time=event_time)
        for ev in events:
            validator.validate(ev)
        print(json.dumps({"queries": len(lineages), "events": len(events)}))
        if args.dry_run:
            return 0
        failures = 0
        with IngestionClient(args.api_url, args.token, timeout=60.0) as client:
            for ev in events:
                resp = client.send_raw_event(ev)
                if resp.status_code >= 300:
                    failures += 1
                    print(f"FAILED {resp.status_code}: {resp.text[:200]}", file=sys.stderr)
                else:
                    print(f"accepted query={ev['job']['name']} status={resp.status_code}")
        return 1 if failures else 0
    if args.command == "ingest-dbt":
        if not args.target_dir:
            print("--dir or DBT_ARTIFACTS_DIR is required", file=sys.stderr)
            return 2
        validator = self_check()
        return run_ingest_dbt(
            args.target_dir,
            args.api_url,
            args.token,
            platform=args.platform,
            service_name=args.service,
            chunk_bytes=args.chunk_bytes,
            chunk_assets=args.chunk_assets,
            dry_run=args.dry_run,
            validator=validator,
        )
    return daemon()


if __name__ == "__main__":
    sys.exit(main())
