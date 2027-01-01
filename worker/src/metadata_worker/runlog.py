"""Run-scoped debug logging for ingestion runs + test connections.

Every ingestion/test has a ``run_id``. Emitting through :func:`log_event` writes
a structured JSON line to the container log (level per ``LOG_LEVEL``) AND
buffers the entry for the run so it can be shipped to the API
(``POST /api/v1/ingestion/runs/{run_id}/logs``) and shown in the Ingestion UI.

Set ``INGESTION_DEBUG_SQL=0`` to stop shipping query text past the container
log; set ``LOG_LEVEL=debug`` to see DEBUG lines in ``docker compose logs``.
"""

from __future__ import annotations

import contextlib
import contextvars
import json
import logging
import os
import threading
from typing import Any, Iterator

logger = logging.getLogger("metadata_worker.runlog")

_current_run_id: contextvars.ContextVar[str] = contextvars.ContextVar("run_id", default="")

_LEVELS = {"debug": 10, "info": 20, "warning": 30, "warn": 30, "error": 40}
_RESERVED_LOG_ATTRS: frozenset[str] = frozenset(
    logging.LogRecord("", 0, "", 0, "", (), None).__dict__
) | {"message", "asctime", "taskName"}

_buffers: dict[str, list[dict]] = {}
_shipped: dict[str, int] = {}
_lock = threading.Lock()
_MAX_BUFFER = 5000


def set_run_id(run_id: str) -> contextvars.Token:
    return _current_run_id.set(run_id or "")


def reset_run_id(token: contextvars.Token) -> None:
    _current_run_id.reset(token)


def current_run_id() -> str:
    return _current_run_id.get()


def debug_sql_enabled() -> bool:
    return os.environ.get("INGESTION_DEBUG_SQL", "1").strip().lower() not in ("0", "false", "no", "off")


def _safe_log_extra(extra: dict) -> dict:
    """Drop keys that collide with LogRecord attributes (e.g. ``message``)."""
    return {k: v for k, v in extra.items() if k not in _RESERVED_LOG_ATTRS}


def record(run_id: str, level: str, message: str, *, name: str = "metadata_worker", extra: dict | None = None) -> None:
    """Log to the container (slog-style) and buffer for shipping when run_id is set."""
    lvl = (level or "info").lower()
    lvl = "warning" if lvl == "warn" else lvl
    payload_extra = extra or {}
    py_logger = logging.getLogger(name)
    py_logger.log(
        _LEVELS.get(lvl, 20),
        message,
        extra=_safe_log_extra({**payload_extra, "run_id": run_id} if run_id else payload_extra),
    )
    if not run_id:
        return
    entry = {"level": lvl, "logger": name, "message": message, "extra": payload_extra}
    with _lock:
        buf = _buffers.setdefault(run_id, [])
        if len(buf) < _MAX_BUFFER:
            buf.append(entry)


def log_event(message: str, level: str = "info", *, name: str = "metadata_worker", **extra) -> None:
    """Emit to container log; buffer for the current run when one is active."""
    record(current_run_id(), level, message, name=name, extra=extra)


def log_sql(sql: str, *, name: str = "metadata_worker.snowflake", params: list | None = None,
            max_len: int = 4000) -> None:
    """DEBUG log one SQL statement about to execute (never includes secret values)."""
    text = " ".join(str(sql or "").split())
    if params is not None:
        try:
            preview = json.dumps(params, ensure_ascii=False, default=str)
        except Exception:  # noqa: BLE001
            preview = str(params)
        text = f"{text}  -- params={preview[:1000]}"
    if len(text) > max_len:
        text = text[:max_len] + " …"
    log_event("sql_query", "debug", name=name, sql=text)


def set_current_logger_levels(level: str) -> None:
    """Apply LOG_LEVEL (debug|info|warning|error) to the worker root logger."""
    lvl = _LEVELS.get((level or "info").strip().lower(), 20)
    logging.getLogger().setLevel(lvl)


class JsonLogFormatter(logging.Formatter):
    """Slog-style JSON line: level, logger, time, message + extra fields."""

    _RESERVED = _RESERVED_LOG_ATTRS

    def format(self, record: logging.LogRecord) -> str:
        out: dict[str, Any] = {
            "level": record.levelname,
            "logger": record.name,
            "time": self.formatTime(record),
            "message": record.getMessage(),
        }
        for k, v in record.__dict__.items():
            if k in self._RESERVED or k.startswith("_"):
                continue
            out[k] = v
        if record.exc_info:
            out["exception"] = self.formatException(record.exc_info)
        return json.dumps(out, ensure_ascii=False, default=str)


def peek(run_id: str) -> list[dict]:
    with _lock:
        return list(_buffers.get(run_id, []))


def clear(run_id: str) -> None:
    with _lock:
        _buffers.pop(run_id, None)
        _shipped.pop(run_id, None)


def _pending(run_id: str) -> list[dict]:
    with _lock:
        buf = _buffers.get(run_id, [])
        start = _shipped.get(run_id, 0)
        return list(buf[start:])


def _mark_shipped(run_id: str, count: int) -> None:
    with _lock:
        _shipped[run_id] = _shipped.get(run_id, 0) + count


def ship_pending(
    run_id: str,
    api_url: str,
    token: str,
    timeout: float = 10.0,
    *,
    client: Any = None,
) -> int:
    """POST unshipped buffered entries to the API. Returns number shipped; never raises."""
    if not run_id or not api_url or not token:
        return 0
    entries = _pending(run_id)
    if not entries:
        return 0
    sent = 0
    url = api_url.rstrip("/") + f"/api/v1/ingestion/runs/{run_id}/logs"
    headers = {"Authorization": f"Bearer {token}"}
    try:
        if client is not None:
            for i in range(0, len(entries), 200):
                batch = entries[i : i + 200]
                resp = client.post(url, json={"entries": batch}, headers=headers)
                if resp.status_code >= 300:
                    logger.debug("run_log_ship_failed status=%s", resp.status_code)
                    break
                sent += len(batch)
        else:
            import httpx

            with httpx.Client(timeout=timeout) as local_client:
                for i in range(0, len(entries), 200):
                    batch = entries[i : i + 200]
                    resp = local_client.post(url, json={"entries": batch}, headers=headers)
                    if resp.status_code >= 300:
                        logger.debug("run_log_ship_failed status=%s", resp.status_code)
                        break
                    sent += len(batch)
    except Exception as exc:  # noqa: BLE001 - log shipping must never break ingestion
        logger.debug("run_log_ship_error %s", exc)
        return 0
    if sent:
        _mark_shipped(run_id, sent)
    return sent


@contextlib.contextmanager
def session(run_id: str, api_url: str = "", token: str = "", interval: float = 1.0) -> Iterator[str]:
    """Activate a run id for logging, ship buffered entries live, flush at exit."""
    token_var = set_run_id(run_id)
    stop = threading.Event()
    ship_lock = threading.Lock()
    thread: threading.Thread | None = None
    shipping = bool(run_id and api_url and token)

    with contextlib.ExitStack() as stack:
        ship_client = None
        if shipping:
            try:
                import httpx

                ship_client = stack.enter_context(httpx.Client(timeout=10.0))
            except Exception as exc:  # noqa: BLE001
                logger.debug("run_log_client_init_error %s", exc)

        def _flush() -> None:
            with ship_lock:
                ship_pending(run_id, api_url, token, client=ship_client)

        def _loop() -> None:
            while not stop.wait(interval):
                _flush()

        if shipping:
            thread = threading.Thread(target=_loop, name=f"runlog-ship-{run_id[:8]}", daemon=True)
            thread.start()
        try:
            yield run_id
        finally:
            stop.set()
            if thread is not None:
                thread.join(timeout=2.0)
            if shipping:
                _flush()
            reset_run_id(token_var)
            clear(run_id)
