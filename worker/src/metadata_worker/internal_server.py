"""Internal HTTP server for the ingestion worker (Docker network only).

Endpoint:
  POST /internal/ingest-dbt
    Authorization: Bearer <INGESTION_SERVICE_TOKEN>
    Body: {"run_id": "...", "dir": "/data/uploads/<run_id>", "platform": "snowflake"}
    -> parses the dbt artifacts in ``dir`` and posts the chunked ingestion events
       to the Control Plane API using the given ``run_id``.
"""

from __future__ import annotations

import hmac
import json
import logging
import os
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

from .main import run_ingest_dbt
from .main import self_check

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
        if self.path != "/internal/ingest-dbt":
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
        run_id = str(payload.get("run_id") or "").strip()
        target_dir = str(payload.get("dir") or "").strip()
        platform = payload.get("platform") or None
        service_name = payload.get("service_name") or None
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
                service_name=service_name, validator=self.server.validator  # type: ignore[attr-defined]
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