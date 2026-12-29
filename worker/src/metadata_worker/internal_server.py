"""Internal HTTP server for the ingestion worker (Docker network only).

Endpoints (all require Authorization: Bearer <INGESTION_SERVICE_TOKEN>):
  POST /internal/ingest-dbt
    Body: {"run_id": "...", "dir": "/data/uploads/<run_id>", "platform": "snowflake",
           "service_name": "...", "service_id": "uuid"}
    -> parses the dbt artifacts in ``dir`` and posts chunked ingestion events.
  POST /internal/test-snowflake
    Body: {"connection_config": {...}, "service_id": "...", "name": "..."}
    -> validates connectivity + metadata privileges; returns capabilities.
  POST /internal/ingest-snowflake
    Body: {"run_id": "...", "service_id": "...", "service_name": "...", "connection_config": {...}}
    -> extracts Snowflake metadata and posts chunked lensadata_snowflake events.
"""

from __future__ import annotations

import hmac
import json
import logging
import os
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

from .main import run_ingest_dbt
from .main import self_check
from .snowflake_extractor import SnowflakeConfigError, run_ingest_snowflake, test_connection

logger = logging.getLogger("metadata_worker.internal")


class _Handler(BaseHTTPRequestHandler):
    server_version = "LensaDataIngestionWorker/1.0"

    def log_message(self, fmt: str, *args: Any) -> None:  # noqa: A003 - quiet default logging
        logger.debug("internal_http: " + fmt, *args)

    def _send(self, status: int, payload: dict[str, Any]) -> None:
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self) -> None:  # noqa: N802
        if self.path == "/healthz":
            self._send(200, {"status": "ok"})
            return
        self._send(404, {"error": "not_found"})

    def do_POST(self) -> None:  # noqa: N802
        if self.path not in ("/internal/ingest-dbt", "/internal/test-snowflake", "/internal/ingest-snowflake"):
            self._send(404, {"error": "not_found"})
            return
        expected = os.environ.get("INGESTION_SERVICE_TOKEN", "")
        header = self.headers.get("Authorization", "")
        provided = header[7:].strip() if header.lower().startswith("bearer ") else ""
        if not expected or not provided or not hmac.compare_digest(provided, expected):
            self._send(401, {"error": "unauthorized"})
            return
        length = int(self.headers.get("Content-Length") or 0)
        if length <= 0 or length > 1_000_000:
            self._send(400, {"error": "invalid_body"})
            return
        try:
            payload = json.loads(self.rfile.read(length))
        except ValueError:
            self._send(400, {"error": "invalid_json"})
            return
        if self.path == "/internal/test-snowflake":
            self._handle_test_snowflake(payload)
            return
        if self.path == "/internal/ingest-snowflake":
            self._handle_ingest_snowflake(payload)
            return
        run_id = str(payload.get("run_id") or "").strip()
        target_dir = str(payload.get("dir") or "").strip()
        platform = payload.get("platform") or None
        service_name = payload.get("service_name") or None
        service_id = payload.get("service_id") or None
        if not run_id or not target_dir:
            self._send(422, {"error": "run_id and dir are required"})
            return
        if not os.path.isdir(target_dir):
            self._send(404, {"error": "target dir not found"})
            return
        api_url = os.environ.get("INGESTION_API_URL", "http://api:8080")
        token = os.environ.get("INGESTION_SERVICE_TOKEN", "")
        try:
            code = run_ingest_dbt(
                target_dir, api_url, token, platform=platform, run_id_override=run_id,
                service_name=service_name, service_id=service_id,
                validator=self.server.validator,  # type: ignore[attr-defined]
            )
        except FileNotFoundError as exc:
            logger.error("internal_ingest_failed", extra={"error": str(exc)})
            self._send(422, {"error": str(exc)})
            return
        except Exception as exc:  # noqa: BLE001
            logger.error("internal_ingest_failed", extra={"error": str(exc)})
            self._send(500, {"error": str(exc)})
            return
        if code != 0:
            self._send(502, {"error": "one or more chunks failed"})
            return
        self._send(200, {"ok": True, "run_id": run_id})

    def _handle_test_snowflake(self, payload: dict[str, Any]) -> None:
        from . import runlog

        cfg = payload.get("connection_config") or {}
        if not isinstance(cfg, dict):
            self._send(422, {"ok": False, "message": "connection_config must be an object", "capabilities": {}})
            return
        # Test connections are not persisted as ingestion runs; collect their debug
        # log in memory for this request only and return it to the caller.
        test_run_id = f"test-{uuid.uuid4()}"
        with runlog.session(test_run_id):
            runlog.record(test_run_id, "info", "snowflake_test_started", name="metadata_worker.internal", extra={
                "account": str(cfg.get("account") or ""), "username": str(cfg.get("username") or ""),
                "role": str(cfg.get("role") or ""), "warehouse": str(cfg.get("warehouse") or ""),
            })
            try:
                res = test_connection(cfg)
            except SnowflakeConfigError as exc:
                runlog.record(test_run_id, "warning", "snowflake_test_failed", name="metadata_worker.internal", extra={"error": str(exc)})
                res = {"ok": False, "message": str(exc), "capabilities": {}}
            except Exception as exc:  # noqa: BLE001
                logger.error("snowflake_test_failed", extra={"error": str(exc)})
                runlog.record(test_run_id, "error", "snowflake_test_failed", name="metadata_worker.internal", extra={"error": str(exc)})
                res = {"ok": False, "message": f"{type(exc).__name__}: {exc}", "capabilities": {}}
            else:
                runlog.record(
                    test_run_id, "info", "snowflake_test_finished", name="metadata_worker.internal",
                    extra={"ok": bool(res.get("ok")), "message": str(res.get("message") or "")[:300]},
                )
            res = dict(res)
            res["logs"] = runlog.peek(test_run_id)
        self._send(200, res)

    def _handle_ingest_snowflake(self, payload: dict[str, Any]) -> None:
        run_id = str(payload.get("run_id") or "").strip()
        cfg = payload.get("connection_config") or {}
        if not run_id:
            self._send(422, {"ok": False, "error": "run_id is required"})
            return
        if not isinstance(cfg, dict):
            self._send(422, {"ok": False, "error": "connection_config must be an object"})
            return
        api_url = os.environ.get("INGESTION_API_URL", "http://api:8080")
        token = os.environ.get("INGESTION_SERVICE_TOKEN", "")
        try:
            code, summary = run_ingest_snowflake(
                payload, api_url, token, validator=self.server.validator,  # type: ignore[attr-defined]
            )
        except SnowflakeConfigError as exc:
            logger.error("snowflake_ingest_config_error", extra={"error": str(exc)})
            self._send(200, {"ok": False, "error": str(exc), "warnings": []})
            return
        except Exception as exc:  # noqa: BLE001
            logger.error("snowflake_ingest_failed", extra={"error": str(exc)})
            self._send(200, {"ok": False, "error": f"{type(exc).__name__}: {exc}", "warnings": []})
            return
        warnings = list(summary.get("warnings") or [])
        out = {
            "ok": code == 0,
            "run_id": run_id,
            "assets": summary.get("assets", 0),
            "edges": summary.get("edges", 0),
            "column_edges": summary.get("column_edges", 0),
            "warnings": warnings,
        }
        if code != 0:
            out["error"] = "one or more chunks failed"
            self._send(502, out)
            return
        self._send(200, out)


class InternalServer(ThreadingHTTPServer):
    allow_reuse_address = True
    daemon_threads = True


def start_internal_server(port: int = 8090) -> InternalServer:
    server = InternalServer(("0.0.0.0", port), _Handler)
    server.validator = self_check()  # type: ignore[attr-defined]
    thread = threading.Thread(target=server.serve_forever, name="internal-http", daemon=True)
    thread.start()
    logger.info("internal_server_started", extra={"port": port})
    return server