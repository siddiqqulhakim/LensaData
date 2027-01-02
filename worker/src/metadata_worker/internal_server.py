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
    -> starts the Snowflake extraction in a background thread and returns 202
       {"ok": true, "run_id": "...", "status": "accepted"}. Poll
       GET /internal/ingest-status/{run_id} for progress/results.
  GET  /internal/ingest-status/{run_id}
    -> {"run_id", "active", "status", "progress", "summary", "error", "updated_at"}
"""

from __future__ import annotations

import hmac
import json
import logging
import os
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

from .embeddings import EmbeddingError, EmbeddingUnavailableError, MAX_EMBED_BATCH, embed_texts
from .main import run_ingest_dbt
from .main import self_check
from .powerbi import PowerBIConfigError, run_ingest_powerbi, test_connection as test_powerbi_connection
from .snowflake_checkpoint import load_state
from .snowflake_extractor import SnowflakeConfigError, run_ingest_snowflake, test_connection

logger = logging.getLogger("metadata_worker.internal")

# Active Snowflake runs in this worker process: run_id -> {"active": bool, "status": str,
# "progress": dict, "summary": dict, "error": str, "started_at": float, "finished_at": float}
_snowflake_tasks: dict[str, dict[str, Any]] = {}
_snowflake_lock = threading.Lock()
_MAX_FINISHED_TASKS = 200
_TASK_TTL_SECONDS = 86_400.0


def _evict_finished_tasks_locked(now: float | None = None) -> None:
    """Evict finished tasks older than 24h and cap finished task retention."""
    cur = time.time() if now is None else now
    cutoff = cur - _TASK_TTL_SECONDS
    finished: list[tuple[float, str]] = []
    for rid, task in list(_snowflake_tasks.items()):
        if task.get("active"):
            continue
        fin = float(task.get("finished_at") or task.get("started_at") or 0.0)
        if fin and fin < cutoff:
            _snowflake_tasks.pop(rid, None)
        else:
            finished.append((fin, rid))
    if len(finished) > _MAX_FINISHED_TASKS:
        finished.sort()
        for _, rid in finished[: len(finished) - _MAX_FINISHED_TASKS]:
            _snowflake_tasks.pop(rid, None)


def _task_snapshot(run_id: str) -> dict[str, Any] | None:
    with _snowflake_lock:
        t = _snowflake_tasks.get(run_id)
        return dict(t) if t else None


def _update_task(run_id: str, **fields: Any) -> None:
    with _snowflake_lock:
        t = _snowflake_tasks.get(run_id)
        if t is not None:
            t.update(fields)
        if fields.get("active") is False:
            _evict_finished_tasks_locked()


def _run_snowflake_task(run_id: str, payload: dict[str, Any], api_url: str, token: str, validator) -> None:
    try:
        code, summary = run_ingest_snowflake(
            payload, api_url, token, validator=validator,  # type: ignore[attr-defined]
        )
        warnings = list(summary.get("warnings") or [])
        if code != 0:
            err = str(summary.get("error") or "one or more chunks failed")
            _update_task(
                run_id, active=False, status="failed", error=err,
                summary={"assets": summary.get("assets", 0), "edges": summary.get("edges", 0),
                         "column_edges": summary.get("column_edges", 0), "warnings": warnings},
                finished_at=time.time(),
            )
        else:
            _update_task(
                run_id, active=False, status="completed", error="",
                summary={"ok": True, "assets": summary.get("assets", 0), "edges": summary.get("edges", 0),
                         "column_edges": summary.get("column_edges", 0), "warnings": warnings},
                finished_at=time.time(),
            )
    except SnowflakeConfigError as exc:
        logger.error("snowflake_ingest_config_error", extra={"error": str(exc)})
        _update_task(run_id, active=False, status="failed", error=str(exc), warnings=[], finished_at=time.time())
    except Exception as exc:  # noqa: BLE001
        logger.error("snowflake_ingest_failed", extra={"error": str(exc)})
        _update_task(run_id, active=False, status="failed", error=f"{type(exc).__name__}: {exc}",
                     warnings=[], finished_at=time.time())


def _run_powerbi_task(run_id: str, payload: dict[str, Any], api_url: str, token: str, validator) -> None:
    def on_progress(prog: dict[str, Any]) -> None:
        _update_task(run_id, progress=prog)

    try:
        code, summary = run_ingest_powerbi(
            payload, api_url, token, validator=validator, progress_cb=on_progress,
        )
        warnings = list(summary.get("warnings") or [])
        if code != 0:
            err = str(summary.get("error") or "one or more chunks failed")
            _update_task(
                run_id, active=False, status="failed", error=err,
                summary={"assets": summary.get("assets", 0), "edges": summary.get("edges", 0),
                         "column_edges": summary.get("column_edges", 0), "warnings": warnings},
                warnings=warnings,
                finished_at=time.time(),
            )
        else:
            _update_task(
                run_id, active=False, status="completed", error="",
                summary={"ok": True, "assets": summary.get("assets", 0), "edges": summary.get("edges", 0),
                         "column_edges": summary.get("column_edges", 0), "warnings": warnings},
                warnings=warnings,
                finished_at=time.time(),
            )
    except PowerBIConfigError as exc:
        logger.error("powerbi_ingest_config_error", extra={"error": str(exc)})
        _update_task(run_id, active=False, status="failed", error=str(exc), warnings=[], finished_at=time.time())
    except Exception as exc:  # noqa: BLE001
        logger.error("powerbi_ingest_failed", extra={"error": str(exc)})
        _update_task(run_id, active=False, status="failed", error=f"{type(exc).__name__}: {exc}",
                     warnings=[], finished_at=time.time())


def _is_allowed_dbt_dir(target_dir: str) -> bool:
    """Confine dbt ingestion paths under configured upload/artifacts root directories."""
    real_target = os.path.realpath(target_dir)
    roots = [
        os.environ.get("UPLOADS_DIR", "/data/uploads"),
        os.environ.get("DBT_ARTIFACTS_DIR", "/data/dbt"),
    ]
    for root in roots:
        root = str(root or "").strip()
        if not root:
            continue
        real_root = os.path.realpath(root)
        try:
            if os.path.commonpath([real_root, real_target]) == real_root:
                return True
        except ValueError:
            continue
    return False


class _Handler(BaseHTTPRequestHandler):
    server_version = "LensaDataIngestionWorker/2.0"

    def log_message(self, fmt: str, *args: Any) -> None:  # noqa: A003 - quiet default logging
        logger.debug("internal_http: " + fmt, *args)

    def _send(self, status: int, payload: dict[str, Any]) -> None:
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _authorized(self) -> bool:
        expected = os.environ.get("INGESTION_SERVICE_TOKEN", "")
        header = self.headers.get("Authorization", "")
        provided = header[7:].strip() if header.lower().startswith("bearer ") else ""
        return bool(expected and provided and hmac.compare_digest(provided, expected))

    def do_GET(self) -> None:  # noqa: N802
        if self.path == "/healthz":
            self._send(200, {"status": "ok"})
            return
        if self.path.startswith("/internal/ingest-status/"):
            if not self._authorized():
                self._send(401, {"error": "unauthorized"})
                return
            run_id = self.path[len("/internal/ingest-status/"):].split("?", 1)[0].strip()
            self._handle_ingest_status(run_id)
            return
        self._send(404, {"error": "not_found"})

    def do_POST(self) -> None:  # noqa: N802
        if self.path not in (
            "/internal/ingest-dbt",
            "/internal/test-snowflake",
            "/internal/ingest-snowflake",
            "/internal/test-powerbi",
            "/internal/ingest-powerbi",
            "/internal/embed",
        ):
            self._send(404, {"error": "not_found"})
            return
        if not self._authorized():
            self._send(401, {"error": "unauthorized"})
            return
        try:
            length = int(self.headers.get("Content-Length") or 0)
        except ValueError:
            self._send(400, {"error": "invalid_content_length"})
            return
        max_body = 4_000_000 if self.path == "/internal/embed" else 1_000_000
        if length <= 0 or length > max_body:
            self._send(400, {"error": "invalid_body"})
            return
        try:
            payload = json.loads(self.rfile.read(length))
        except ValueError:
            self._send(400, {"error": "invalid_json"})
            return
        if self.path == "/internal/embed":
            self._handle_embed(payload)
            return
        if self.path == "/internal/test-snowflake":
            self._handle_test_snowflake(payload)
            return
        if self.path == "/internal/ingest-snowflake":
            self._handle_ingest_snowflake(payload)
            return
        if self.path == "/internal/test-powerbi":
            self._handle_test_powerbi(payload)
            return
        if self.path == "/internal/ingest-powerbi":
            self._handle_ingest_powerbi(payload)
            return
        run_id = str(payload.get("run_id") or "").strip()
        target_dir = str(payload.get("dir") or "").strip()
        platform = payload.get("platform") or None
        service_name = payload.get("service_name") or None
        service_id = payload.get("service_id") or None
        if not run_id or not target_dir:
            self._send(422, {"error": "run_id and dir are required"})
            return
        if not _is_allowed_dbt_dir(target_dir):
            self._send(403, {"error": "target dir is outside allowed ingestion roots"})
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

    def _handle_embed(self, payload: dict[str, Any]) -> None:
        if not isinstance(payload, dict):
            self._send(422, {"error": "validation_error", "message": "payload must be an object"})
            return
        texts = payload.get("texts")
        mode = str(payload.get("mode") or "passage").strip().lower()
        if not isinstance(texts, list):
            self._send(422, {"error": "validation_error", "message": "texts must be a list of strings"})
            return
        if len(texts) > MAX_EMBED_BATCH:
            self._send(422, {"error": "validation_error", "message": f"texts exceeds max batch size of {MAX_EMBED_BATCH}"})
            return
        try:
            res = embed_texts(texts, mode=mode)
        except ValueError as exc:
            self._send(422, {"error": "validation_error", "message": str(exc)})
            return
        except EmbeddingUnavailableError as exc:
            logger.warning("internal_embed_unavailable", extra={"error": str(exc)})
            self._send(503, {"error": "embedding_unavailable", "message": str(exc)})
            return
        except EmbeddingError as exc:
            logger.error("internal_embed_failed", extra={"error": str(exc)})
            self._send(500, {"error": "embedding_error", "message": str(exc)})
            return
        self._send(200, res)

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
        with _snowflake_lock:
            _evict_finished_tasks_locked()
            existing = _snowflake_tasks.get(run_id)
            if existing and existing.get("active"):
                # Idempotent accept: the run is already being processed in this worker.
                self._send(202, {"ok": True, "run_id": run_id, "status": "accepted", "already_running": True})
                return
            _snowflake_tasks[run_id] = {
                "active": True, "status": "running", "progress": {}, "summary": {}, "error": "",
                "warnings": [], "started_at": time.time(), "finished_at": 0.0,
            }
        api_url = os.environ.get("INGESTION_API_URL", "http://api:8080")
        token = os.environ.get("INGESTION_SERVICE_TOKEN", "")
        validator = getattr(self.server, "validator", None)
        thread = threading.Thread(
            target=_run_snowflake_task, args=(run_id, payload, api_url, token, validator),
            name=f"snowflake-run-{run_id[:16]}", daemon=True,
        )
        thread.start()
        self._send(202, {"ok": True, "run_id": run_id, "status": "accepted"})

    def _handle_test_powerbi(self, payload: dict[str, Any]) -> None:
        from . import runlog

        cfg = payload.get("connection_config") or {}
        if not isinstance(cfg, dict):
            self._send(422, {"ok": False, "message": "connection_config must be an object", "capabilities": {}})
            return
        test_run_id = f"test-pbi-{uuid.uuid4()}"
        with runlog.session(test_run_id):
            runlog.record(test_run_id, "info", "powerbi_test_started", name="metadata_worker.internal", extra={
                "tenant_id": str(cfg.get("tenant_id") or ""),
                "client_id": str(cfg.get("client_id") or ""),
                "api_mode": str(cfg.get("api_mode") or "auto"),
            })
            try:
                res = test_powerbi_connection(cfg)
            except PowerBIConfigError as exc:
                runlog.record(test_run_id, "warning", "powerbi_test_failed", name="metadata_worker.internal", extra={"error": str(exc)})
                res = {"ok": False, "message": str(exc), "capabilities": {"platform": "powerbi"}}
            except Exception as exc:  # noqa: BLE001
                logger.error("powerbi_test_failed", extra={"error": str(exc)})
                runlog.record(test_run_id, "error", "powerbi_test_failed", name="metadata_worker.internal", extra={"error": str(exc)})
                res = {"ok": False, "message": f"{type(exc).__name__}: {exc}", "capabilities": {"platform": "powerbi"}}
            else:
                runlog.record(
                    test_run_id, "info", "powerbi_test_finished", name="metadata_worker.internal",
                    extra={"ok": bool(res.get("ok")), "message": str(res.get("message") or "")[:300]},
                )
            res = dict(res)
            res["logs"] = runlog.peek(test_run_id)
        self._send(200, res)

    def _handle_ingest_powerbi(self, payload: dict[str, Any]) -> None:
        run_id = str(payload.get("run_id") or "").strip()
        cfg = payload.get("connection_config") or {}
        if not run_id:
            self._send(422, {"ok": False, "error": "run_id is required"})
            return
        if not isinstance(cfg, dict):
            self._send(422, {"ok": False, "error": "connection_config must be an object"})
            return
        with _snowflake_lock:
            _evict_finished_tasks_locked()
            existing = _snowflake_tasks.get(run_id)
            if existing and existing.get("active"):
                self._send(202, {"ok": True, "run_id": run_id, "status": "accepted", "already_running": True})
                return
            _snowflake_tasks[run_id] = {
                "active": True, "status": "running", "progress": {}, "summary": {}, "error": "",
                "warnings": [], "started_at": time.time(), "finished_at": 0.0,
            }
        api_url = os.environ.get("INGESTION_API_URL", "http://api:8080")
        token = os.environ.get("INGESTION_SERVICE_TOKEN", "")
        validator = getattr(self.server, "validator", None)
        thread = threading.Thread(
            target=_run_powerbi_task, args=(run_id, payload, api_url, token, validator),
            name=f"powerbi-run-{run_id[:16]}", daemon=True,
        )
        thread.start()
        self._send(202, {"ok": True, "run_id": run_id, "status": "accepted"})

    def _handle_ingest_status(self, run_id: str) -> None:
        if not run_id:
            self._send(400, {"error": "run_id is required"})
            return
        snap = _task_snapshot(run_id)
        ckpt = load_state(run_id)
        if snap is not None:
            # Prefer the live in-memory snapshot; merge the latest checkpoint progress.
            progress = dict(snap.get("progress") or {})
            if ckpt.get("progress"):
                progress = {**ckpt.get("progress", {}), **progress}
            out = {
                "ok": not bool(snap.get("error")),
                "run_id": run_id,
                "active": bool(snap.get("active")),
                "status": snap.get("status") or "running",
                "progress": progress,
                "summary": snap.get("summary") or {},
                "warnings": snap.get("warnings") or (snap.get("summary") or {}).get("warnings") or [],
                "error": snap.get("error") or "",
                "updated_at": snap.get("finished_at") or snap.get("started_at") or time.time(),
            }
            if not out["active"]:
                out.update({k: v for k, v in (snap.get("summary") or {}).items() if k not in ("warnings",)})
            self._send(200, out)
            return
        # No live task in this process: report what the checkpoint on the volume says.
        if ckpt:
            status = str(ckpt.get("status") or "unknown")
            if status == "running":
                # Checkpoint says running but this worker process has no live task:
                # the worker was restarted (or crashed) mid-run.
                status = "interrupted"
            out = {
                "ok": status == "completed",
                "run_id": run_id,
                "active": False,
                "status": status,
                "progress": ckpt.get("progress") or {},
                "summary": {},
                "warnings": ckpt.get("warnings") or [],
                "error": "ingestion-worker restarted or lost run state" if status == "interrupted" else "",
                "updated_at": ckpt.get("updated_at") or 0,
                "from_checkpoint": True,
            }
            self._send(200, out)
            return
        self._send(404, {"ok": False, "run_id": run_id, "error": "run not found"})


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
