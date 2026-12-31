"""Shared constants, cursor proxy, and helper utilities for Snowflake extraction."""

from __future__ import annotations

import fnmatch
import logging
import re
import sys
import time
from datetime import datetime, timezone
from typing import Any, Iterable

from .. import runlog
from ..runlog import log_event, log_sql

logger = logging.getLogger("metadata_worker.snowflake")

DEFAULT_CHUNK_BYTES = 700_000
DEFAULT_CHUNK_ASSETS = 150
PRODUCER = "https://lensadata.local/ingestion-worker"
SYSTEM_DATABASES = {"SNOWFLAKE", "SNOWFLAKE_SAMPLE_DATA", "SNOWFLAKE_LEARNING_DB"}

DEFAULT_GET_LINEAGE_MAX_DISTANCE = 10
DEFAULT_GET_LINEAGE_WORKERS = 8
GET_LINEAGE_WORKER_OBJECTS = 25  # objects per checkpoint chunk in stateful mode

DEFAULT_QUERY_HISTORY_LIMIT = 1000
MAX_QUERY_HISTORY_LIMIT = 100000
DEFAULT_QUERY_BATCH_SIZE = 50
DEFAULT_QUERY_WINDOW_HOURS = 6
DEFAULT_QUERY_PARSE_WORKERS = 4

ACCESS_HISTORY_COLUMNS = (
    "QUERY_ID, QUERY_START_TIME, DIRECT_OBJECTS_ACCESSED, BASE_OBJECTS_ACCESSED, OBJECTS_MODIFIED"
)

# Pre-compiled hot regexes.
_IDENT_RE = re.compile(r"[A-Za-z0-9_$-]+")
_QUOTE_IDENT_STRIP_RE = re.compile(r"[^A-Za-z0-9_$]")
_REQ_ID_RE = re.compile(r"\(request_id=[^)]*\)")
_SFQID_RE = re.compile(r"\(sfqid=[^)]*\)")
_GET_LINEAGE_TMP_RE = re.compile(r"(?:__dbt_tmp|_dbt_tmp|_tmp|_temp)$", re.IGNORECASE)


class SnowflakeConfigError(RuntimeError):
    """Raised when a credential / private key is missing or invalid."""


class _LoggingCursor:
    """Cursor proxy: DEBUG-logs every SQL statement + duration + errors."""

    def __init__(self, inner: Any) -> None:
        self._inner = inner

    def execute(self, sql: str, params: Any = None):
        if runlog.debug_sql_enabled():
            log_sql(sql, params=list(params) if isinstance(params, (list, tuple)) else None)
        t0 = time.monotonic()
        try:
            if params is None:
                res = self._inner.execute(sql)
            else:
                res = self._inner.execute(sql, params)
        except Exception as exc:  # noqa: BLE001 - re-raised to caller
            log_event(
                "sql_error",
                "warning",
                error=_sanitize_error(str(exc)),
                duration_ms=round((time.monotonic() - t0) * 1000, 1),
                sql_head=" ".join(str(sql or "").split())[:120],
            )
            raise
        log_event(
            "sql_done",
            "debug",
            duration_ms=round((time.monotonic() - t0) * 1000, 1),
            sql_head=" ".join(str(sql or "").split())[:120],
        )
        return res

    def fetchone(self):
        return self._inner.fetchone()

    def fetchall(self):
        return self._inner.fetchall()

    def close(self) -> None:
        close_fn = getattr(self._inner, "close", None)
        if callable(close_fn):
            close_fn()

    def __enter__(self) -> _LoggingCursor:
        return self

    def __exit__(self, *_exc: Any) -> None:
        try:
            self.close()
        except Exception:  # noqa: BLE001
            pass

    @property
    def description(self):
        return self._inner.description

    def __getattr__(self, item: str):
        return getattr(self._inner, item)


def _resolve_facade_attr(name: str, default: Any) -> Any:
    """Resolve an attribute via ``metadata_worker.snowflake_extractor`` when loaded.

    Tests monkeypatch symbols like ``build_connection`` and ``_fetch_presigned_json``
    on the facade module; consulting it dynamically ensures submodules always honor
    monkeypatches without circular imports.
    """
    facade = sys.modules.get("metadata_worker.snowflake_extractor")
    if facade is not None:
        return getattr(facade, name, default)
    return default


def _norm(value: Any) -> str:
    return str(value or "").strip()


def build_fqn(service_name: str, database: str, schema: str, name: str) -> str:
    """Full lowercase 4-segment FQN <service>.<database>.<schema>.<name>."""
    return ".".join(p.strip().lower() for p in (service_name, database, schema, name))


def _matches_any(name: str, patterns: Iterable[str] | None) -> bool:
    if not patterns:
        return False
    upper = name.upper()
    for p in patterns:
        pat = str(p or "").strip().upper()
        if not pat:
            continue
        if fnmatch.fnmatchcase(upper, pat):
            return True
    return False


def _as_bool(value: Any, default: bool = False) -> bool:
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        return value.strip().lower() in ("1", "true", "yes", "on")
    if value is None:
        return default
    return bool(value)


def _parse_int(value: Any, default: int, lo: int, hi: int) -> int:
    if value is None or value == "":
        return default
    try:
        v = int(value)
    except (TypeError, ValueError):
        return default
    return max(lo, min(v, hi))


def _sanitize_error(message: str) -> str:
    """Collapse multiline Snowflake errors onto one line, strip request ids, never echo passwords."""
    lines = [ln.strip() for ln in (message or "").splitlines() if ln.strip()]
    joined = " ".join(lines[:3])
    joined = _REQ_ID_RE.sub("", joined)
    joined = _SFQID_RE.sub("", joined)
    return " ".join(joined.split())[:400]


def _quote_ident(name: str) -> str:
    safe = _QUOTE_IDENT_STRIP_RE.sub("", str(name or ""))
    if not safe:
        raise SnowflakeConfigError("Invalid Snowflake identifier")
    return safe


def _quote_sql_ident(name: str) -> str:
    """Double-quote a Snowflake identifier without stripping valid special characters.

    Preserves exact case, spaces, slashes (e.g. SAP /BIC/ columns), hyphens, etc.,
    escaping embedded double quotes per SQL standard (""). Rejects control chars.
    """
    raw = str(name or "")
    if not raw or any(ord(ch) < 32 for ch in raw):
        raise SnowflakeConfigError("Invalid Snowflake identifier")
    return '"' + raw.replace('"', '""') + '"'


def _quote_sql_literal(value: str) -> str:
    """Return a single-quoted Snowflake SQL string literal with embedded quotes escaped."""
    raw = str(value or "")
    if "\x00" in raw:
        raise SnowflakeConfigError("Invalid SQL string literal")
    return "'" + raw.replace("'", "''") + "'"


def _unquote_fqn_parts(raw: str) -> list[str]:
    """Split a Snowflake object name like '"DB"."SCH"."TBL"' or 'DB.SCH.TBL' into parts."""
    text = _norm(raw)
    if not text:
        return []
    return [p.strip().strip('"') for p in text.split(".") if p.strip().strip('"')]


def _select_databases(cfg: dict[str, Any], cur) -> list[str]:
    include = cfg.get("databases_include") or []
    if include:
        return [_quote_ident(d) for d in include if str(d).strip()]
    cur.execute("SHOW DATABASES")
    names = [str(r[1]) for r in cur.fetchall() if len(r) > 1]
    return [n for n in names if n.upper() not in SYSTEM_DATABASES]


def _rows_as_dicts(cur) -> list[dict[str, Any]]:
    if not cur.description:
        return []
    cols = [d[0].lower() for d in cur.description]
    return [{cols[i]: row[i] for i in range(len(cols))} for row in cur.fetchall()]


def _iso(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, datetime):
        if value.tzinfo is None:
            value = value.replace(tzinfo=timezone.utc)
        return value.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    return str(value)


def _now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _parse_iso_ts(value: Any) -> datetime | None:
    raw = _norm(value)
    if not raw:
        return None
    try:
        dt = datetime.fromisoformat(raw.replace("Z", "+00:00"))
        if dt.tzinfo is None:
            dt = dt.replace(tzinfo=timezone.utc)
        return dt.astimezone(timezone.utc)
    except ValueError:
        return None


def _fmt_sf_ts(dt: datetime) -> str:
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
