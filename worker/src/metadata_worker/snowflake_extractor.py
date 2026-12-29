"""Snowflake metadata extractor for LensaData ingestion.

Reads physical metadata from INFORMATION_SCHEMA (tables/columns), GET_DDL,
SHOW PRIMARY/IMPORTED KEYS and object tags (ACCOUNT_USAGE.TAG_REFERENCES), then
streams chunked lowercase-FQN batches to the Control Plane API through the
``metadata.lensadata_snowflake`` facet.

Auth is env-var referenced only: ``connection_config`` stores env var NAMES
(never secret values). Supported auth types: ``password`` and ``key_pair``
(RSA private key from env or file path, optional passphrase env).
"""

from __future__ import annotations

import base64
import fnmatch
import json
import logging
import os
import re
import time
from datetime import datetime, timezone
from typing import Any, Iterable

import sqlglot
from sqlglot import exp

from . import runlog
from .runlog import log_event, log_sql
from .sql_lineage import extract_column_edges, extract_table_edges

logger = logging.getLogger("metadata_worker.snowflake")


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

    @property
    def description(self):
        return self._inner.description

    def __getattr__(self, item: str):
        return getattr(self._inner, item)

DEFAULT_CHUNK_BYTES = 700_000
DEFAULT_CHUNK_ASSETS = 150
PRODUCER = "https://lensadata.local/ingestion-worker"
SYSTEM_DATABASES = {"SNOWFLAKE", "SNOWFLAKE_SAMPLE_DATA", "SNOWFLAKE_LEARNING_DB"}


class SnowflakeConfigError(RuntimeError):
    """Raised when a credential / private key is missing or invalid."""


# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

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


def _cred_value(cfg: dict[str, Any], key: str, required: bool = True) -> str:
    """Return a typed credential value (encrypted at rest, decrypted before send)."""
    value = _norm(cfg.get(key))
    if not value and required:
        raise SnowflakeConfigError(f"credential {key} is not configured for this service")
    return value


def _load_private_key_der(cfg: dict[str, Any]) -> bytes:
    """Parse an RSA private key (PEM or base64-encoded PEM) with optional passphrase."""
    from cryptography.hazmat.primitives import serialization

    raw = _cred_value(cfg, "private_key", required=True)
    if not raw.strip():
        raise SnowflakeConfigError("credential private_key is empty")

    raw = raw.strip()
    if "BEGIN" not in raw:
        # Allow base64-encoded PEM.
        try:
            decoded = base64.b64decode(raw, validate=True).decode("utf-8")
            if "BEGIN" in decoded:
                raw = decoded
        except Exception:  # noqa: BLE001 - not base64; treat as raw
            pass

    passphrase = _cred_value(cfg, "private_key_passphrase", required=False)

    try:
        key = serialization.load_pem_private_key(
            raw.encode("utf-8"),
            password=passphrase.encode("utf-8") if passphrase else None,
        )
    except Exception as exc:  # noqa: BLE001
        raise SnowflakeConfigError(
            f"Failed to parse RSA private key: {type(exc).__name__}"
        ) from exc
    return key.private_bytes(
        encoding=serialization.Encoding.DER,
        format=serialization.PrivateFormat.PKCS8,
        encryption_algorithm=serialization.NoEncryption(),
    )


def build_connection_params(cfg: dict[str, Any]) -> dict[str, Any]:
    """Build snowflake.connector.connect() kwargs from a service connection_config.

    Credentials are stored encrypted at rest (services.secrets_enc) and delivered
    decrypted in-memory by the control plane / job worker; nothing comes from .env.
    """
    account = _norm(cfg.get("account"))
    username = _norm(cfg.get("username"))
    if not account:
        raise SnowflakeConfigError("connection_config.account is required")
    if not username:
        raise SnowflakeConfigError("connection_config.username is required")
    auth_type = _norm(cfg.get("auth_type")).lower() or "password"
    params: dict[str, Any] = {
        "account": account,
        "user": username,
        "role": _norm(cfg.get("role")) or None,
        "warehouse": _norm(cfg.get("warehouse")) or None,
        "database": _norm(cfg.get("database")) or None,
        "login_timeout": 30,
        "network_timeout": 120,
        "application": "LensaData",
    }
    if auth_type == "key_pair":
        params["private_key"] = _load_private_key_der(cfg)
    elif auth_type == "password":
        params["password"] = _cred_value(cfg, "password", required=True)
    else:
        raise SnowflakeConfigError(f"connection_config.auth_type must be 'password' or 'key_pair' (got {auth_type!r})")
    return {k: v for k, v in params.items() if v is not None}


def build_connection(cfg: dict[str, Any]):
    """Create a live snowflake.connector connection."""
    import snowflake.connector

    return snowflake.connector.connect(**build_connection_params(cfg))


# ---------------------------------------------------------------------------
# Connection test
# ---------------------------------------------------------------------------

def test_connection(cfg: dict[str, Any]) -> dict[str, Any]:
    """Test credentials and probe metadata privileges gracefully."""
    result: dict[str, Any] = {
        "ok": False,
        "message": "",
        "capabilities": {
            "version": "",
            "role": "",
            "warehouse": "",
            "databases_found": [],
            "tag_references_accessible": False,
            "get_ddl_accessible": False,
            "constraints_accessible": False,
            "object_dependencies": False,
        },
    }
    try:
        build_connection_params(cfg)
    except SnowflakeConfigError as exc:
        result["message"] = str(exc)
        return result

    try:
        conn = build_connection(cfg)
    except Exception as exc:  # noqa: BLE001 - report sanitized error
        result["message"] = f"Connection failed: {type(exc).__name__}: {_sanitize_error(str(exc))}"
        return result

    log_event(
        "snowflake_connected",
        "info",
        account=str(cfg.get("account") or ""),
        username=str(cfg.get("username") or ""),
        role=str(cfg.get("role") or ""),
        warehouse=str(cfg.get("warehouse") or ""),
        auth_type=str(cfg.get("auth_type") or ""),
    )
    caps = result["capabilities"]
    try:
        cur = _LoggingCursor(conn.cursor())
        try:
            cur.execute("SELECT CURRENT_USER(), CURRENT_ROLE(), CURRENT_WAREHOUSE(), CURRENT_VERSION()")
            row = cur.fetchone() or ()
            user, role, warehouse, version = (list(row) + ["", "", "", ""])[:4]
            caps["user"] = str(user)
            caps["role"] = str(role or "")
            caps["warehouse"] = str(warehouse or "")
            caps["version"] = str(version or "")
            if not caps["warehouse"]:
                caps["warning"] = "No warehouse active on the service role (SELECT metadata still works; GET_DDL may not)."
        except Exception as exc:  # noqa: BLE001
            result["message"] = f"Session probe failed: {_sanitize_error(str(exc))}"
            return result

        # databases probe
        databases: list[str] = []
        try:
            cfg_dbs = cfg.get("databases_include") or []
            if cfg_dbs:
                for db in cfg_dbs:
                    cur.execute(
                        "SELECT COUNT(*) FROM {db}.INFORMATION_SCHEMA.SCHEMATA".format(db=_quote_ident(db))
                    )
                    cur.fetchone()
                    databases.append(str(db))
            else:
                cur.execute("SHOW DATABASES")
                names = [str(r[1]) for r in cur.fetchall() if len(r) > 1]
                databases = [n for n in names if n.upper() not in SYSTEM_DATABASES]
        except Exception as exc:  # noqa: BLE001
            caps.setdefault("warnings", []).append(f"databases probe failed: {_sanitize_error(str(exc))}")
        caps["databases_found"] = databases

        # tag references probe
        try:
            cur.execute("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.TAG_REFERENCES WHERE 1=0")
            cur.fetchone()
            caps["tag_references_accessible"] = True
        except Exception as exc:  # noqa: BLE001
            caps.setdefault("warnings", []).append(
                f"ACCOUNT_USAGE.TAG_REFERENCES unavailable (IMPORTED PRIVILEGES on SNOWFLAKE database?): {_sanitize_error(str(exc))}"
            )

        # OBJECT_DEPENDENCIES probe (Snowsight-style lineage capability)
        try:
            cur.execute("SELECT 1 FROM SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES LIMIT 1")
            cur.fetchone()
            caps["object_dependencies"] = True
        except Exception as exc:  # noqa: BLE001
            caps.setdefault("warnings", []).append(
                f"ACCOUNT_USAGE.OBJECT_DEPENDENCIES unavailable (IMPORTED PRIVILEGES on SNOWFLAKE?): {_sanitize_error(str(exc))}"
            )

        # DDL + constraint probes on a single object if possible
        target_db = (cfg.get("databases_include") or databases or [None])[0]
        if target_db:
            try:
                cur.execute(f"SHOW PRIMARY KEYS IN DATABASE {_quote_ident(target_db)}")
                cur.fetchall()
                caps["constraints_accessible"] = True
            except Exception as exc:  # noqa: BLE001
                caps.setdefault("warnings", []).append(f"constraint probe failed: {_sanitize_error(str(exc))}")
            try:
                cur.execute(
                    f"SELECT TABLE_SCHEMA, TABLE_NAME FROM {_quote_ident(target_db)}.INFORMATION_SCHEMA.TABLES "
                    f"WHERE TABLE_SCHEMA <> 'INFORMATION_SCHEMA' LIMIT 1"
                )
                probe = cur.fetchone()
                if probe:
                    qualified = f"{_quote_ident(target_db)}.{_quote_ident(probe[0])}.{_quote_ident(probe[1])}"
                    cur.execute(f"SELECT GET_DDL('TABLE', '{qualified}')")
                    cur.fetchone()
                caps["get_ddl_accessible"] = True
            except Exception as exc:  # noqa: BLE001
                caps.setdefault("warnings", []).append(f"GET_DDL probe failed: {_sanitize_error(str(exc))}")

        result["ok"] = True
        if not result["message"]:
            result["message"] = f"Connected as {caps.get('user', '')} with role {caps.get('role', '')}"
    finally:
        try:
            conn.close()
        except Exception:  # noqa: BLE001
            pass
    return result


def _sanitize_error(message: str) -> str:
    """Keep the first line, strip request ids/newlines, never echo passwords."""
    line = (message or "").strip().splitlines()[0] if message else ""
    line = re.sub(r"\(request_id=[^)]*\)", "", line)
    line = re.sub(r"\(sfqid=[^)]*\)", "", line)
    return line.strip()[:400]


def _quote_ident(name: str) -> str:
    safe = re.sub(r"[^A-Za-z0-9_$]", "", str(name or ""))
    if not safe:
        raise SnowflakeConfigError("Invalid Snowflake identifier")
    return safe


# ---------------------------------------------------------------------------
# DDL lineage (sqlglot)
# ---------------------------------------------------------------------------

_HAS_SELECT_RE = re.compile(r"\b(?:SELECT|WITH)\b", re.IGNORECASE)
_LINEAGE_TABLE_TYPES = ("VIEW", "MATERIALIZED VIEW", "DYNAMIC TABLE")


def strip_ddl_to_select(ddl: str) -> str:
    """Return the query body (WITH/SELECT...) of a CREATE VIEW/DYNAMIC TABLE DDL.

    Snowflake GET_DDL returns e.g. ``CREATE OR REPLACE DYNAMIC TABLE X
    TARGET_LAG = '1 minute' WAREHOUSE = WH AS select ...``; sqlglot needs the
    body only. Only the top-level ``AS`` (paren depth 0, outside quotes/comments)
    followed by WITH/SELECT/( is considered, so CTE ``AS (SELECT ...)`` bodies do
    not confuse the split. Returns an empty string when no body is found.
    """
    text = (ddl or "").strip()
    if not text:
        return ""
    depth = 0
    in_single = False
    in_double = False
    i = 0
    n = len(text)
    body = ""
    while i < n:
        ch = text[i]
        if in_single:
            if ch == "'":
                if i + 1 < n and text[i + 1] == "'":
                    i += 2
                    continue
                in_single = False
            i += 1
            continue
        if in_double:
            if ch == '"':
                in_double = False
            i += 1
            continue
        if ch == "'":
            in_single = True
            i += 1
            continue
        if ch == '"':
            in_double = True
            i += 1
            continue
        if ch == "(":
            depth += 1
            i += 1
            continue
        if ch == ")":
            depth = max(0, depth - 1)
            i += 1
            continue
        if depth == 0 and ch in "aA" and text[i:i + 2].upper() == "AS":
            prev_ok = i == 0 or not (text[i - 1].isalnum() or text[i - 1] == "_")
            next_i = i + 2
            next_ok = next_i >= n or not (text[next_i].isalnum() or text[next_i] == "_")
            if prev_ok and next_ok:
                j = next_i
                while j < n and text[j].isspace():
                    j += 1
                rest = text[j:]
                upper_rest = rest[:8].upper()
                if upper_rest.startswith("WITH") or upper_rest.startswith("SELECT") or rest.startswith("("):
                    body = rest.lstrip()
                    break
            i += 2
            continue
        i += 1
    if not body or not _HAS_SELECT_RE.search(body):
        return ""
    return body


def _normalize_ddl_body(body: str) -> str:
    """Convert a Snowflake SELECT body into a parseable standalone query.

    A top-level ``WITH`` query in Snowflake needs a SELECT; sqlglot's Snowflake
    dialect handles ``WITH ... SELECT ...`` directly, so only trailing semicolon
    is stripped here.
    """
    return body.strip().rstrip(";").strip()


def _ddl_resolver(service_name: str, asset_database: str, asset_schema: str, self_asset_key: str, parsed):
    """Build a resolve_base(table_ref) that maps parsed table refs to lowercase 4-seg FQNs.

    ``sqlglot.lineage``/``extract_table_edges`` try candidates least-qualified first
    (name -> db.name -> catalog.db.name). Pre-registering each parsed TABLE reference
    at its most specific qualification prevents a qualified reference (e.g.
    DEV_DB.SCH.TBL) from resolving to the target asset's default schema.
    """
    svc = (service_name or "snowflake").strip().lower()
    db_default = (asset_database or "").strip().lower()
    schema_default = (asset_schema or "").strip().lower()
    refs: dict[str, str] = {}

    def key_for(catalog: str, db: str, table: str) -> str:
        if catalog and db:
            return f"{svc}.{catalog}.{db}.{table}".lower()
        if db:
            return f"{svc}.{db_default}.{db}.{table}".lower()
        return f"{svc}.{db_default}.{schema_default}.{table}".lower()

    cte_names = {cte.alias_or_name.lower() for cte in parsed.find_all(exp.CTE)}
    for table in parsed.find_all(exp.Table):
        tname = (table.name or "").strip().lower()
        if not tname:
            continue
        tdb = (table.db or "").strip().lower()
        tcat = (table.catalog or "").strip().lower()
        if not tdb and not tcat and tname in cte_names:
            continue
        full = key_for(tcat, tdb, tname)
        if full == self_asset_key:
            continue
        if tcat and tdb:
            refs[f"{tcat}.{tdb}.{tname}"] = full
            refs.setdefault(f"{tdb}.{tname}", full)
        elif tdb:
            refs[f"{tdb}.{tname}"] = full
        else:
            refs[tname] = full

    def resolve_base(ref: str) -> dict[str, Any] | None:
        key = refs.get(str(ref or "").strip().lower())
        if not key or key == self_asset_key:
            return None
        return {"unique_id": key, "asset_key": key, "name": key.rsplit(".", 1)[-1], "columns": []}

    return resolve_base


def extract_ddl_lineage(
    asset: dict[str, Any],
    service_name: str,
    warnings: list[str],
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Extract table-level and column-level lineage from one asset's DDL.

    Returns (edges, column_edges) with lowercase 4-segment FQNs and lowercase
    column names. Parse failures never raise; they are recorded in warnings.
    """
    table_type = _norm(asset.get("table_type")).upper()
    ddl = asset.get("ddl") or ""
    if not ddl.strip() or table_type not in _LINEAGE_TABLE_TYPES:
        return [], []
    self_key = _norm(asset.get("asset_key")).lower()
    if not self_key:
        return [], []

    body = strip_ddl_to_select(ddl)
    if not body:
        return [], []
    body = _normalize_ddl_body(body)
    try:
        parsed = sqlglot.parse_one(body, read="snowflake")
    except Exception as exc:  # noqa: BLE001 - best effort
        warnings.append(f"DDL lineage skipped for {self_key}: {_sanitize_error(str(exc))}")
        return [], []
    if parsed is None:
        return [], []

    resolve_base = _ddl_resolver(service_name, asset.get("database", ""), asset.get("schema", ""), self_key, parsed)
    # self_asset columns must carry lowercased names matching catalog_columns.
    self_columns = [{"name": _norm(c.get("name")).lower()} for c in (asset.get("columns") or []) if _norm(c.get("name"))]
    self_asset = {
        "unique_id": self_key,
        "asset_key": self_key,
        "name": _norm(asset.get("name")) or self_key.rsplit(".", 1)[-1],
        "columns": self_columns,
    }

    edges: list[dict[str, Any]] = []
    seen_edges: set[tuple[str, str]] = set()
    try:
        table_edges = extract_table_edges(body, self_asset, resolve_base, dialect="snowflake")
    except Exception as exc:  # noqa: BLE001 - best effort
        warnings.append(f"DDL table lineage skipped for {self_key}: {_sanitize_error(str(exc))}")
        table_edges = []
    for e in table_edges:
        src = _norm(e["fromAsset"]["asset_key"]).lower()
        tgt = _norm(e["toAsset"]["asset_key"]).lower()
        if not src or src == tgt or (src, tgt) in seen_edges:
            continue
        seen_edges.add((src, tgt))
        edges.append({"source_asset_key": src, "target_asset_key": tgt, "edge_source": "snowflake_ddl"})

    column_edges: list[dict[str, Any]] = []
    seen_cols: set[tuple[str, str, str, str]] = set()
    try:
        col_edges = extract_column_edges(body, self_asset, resolve_base, dialect="snowflake")
    except Exception as exc:  # noqa: BLE001 - best effort
        warnings.append(f"DDL column lineage skipped for {self_key}: {_sanitize_error(str(exc))}")
        col_edges = []
    for ce in col_edges:
        src = _norm(ce["fromAsset"]["asset_key"]).lower()
        dst = self_key
        src_col = _norm(ce.get("fromColumn")).lower()
        tgt_col = _norm(ce.get("toColumn")).lower()
        transform = _norm(ce.get("transform")) or "SQL"
        if transform not in ("Direct", "Derived", "SQL"):
            transform = "SQL"
        if not src or src == dst or not src_col or not tgt_col:
            continue
        key = (src, src_col, dst, tgt_col)
        if key in seen_cols:
            continue
        seen_cols.add(key)
        column_edges.append(
            {
                "source_asset_key": src,
                "source_column": src_col,
                "target_asset_key": dst,
                "target_column": tgt_col,
                "transform": transform,
                "edge_source": "snowflake_ddl",
            }
        )
    return edges, column_edges


# ---------------------------------------------------------------------------
# OBJECT_DEPENDENCIES lineage
# ---------------------------------------------------------------------------

def extract_object_dependencies(
    cur,
    service_name: str,
    include_databases: Iterable[str] | None,
    warnings: list[str],
) -> list[dict[str, Any]]:
    """Read SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES and return edge dicts.

    Uses parameterised placeholders when supported by the cursor (snowflake
    connector uses ``%s``); falls back to an inlined escaped list otherwise.
    Errors (privilege / edition) degrade gracefully into warnings.
    """
    databases = [str(d).strip().upper() for d in (include_databases or []) if str(d).strip()]
    base_select = (
        "SELECT REFERENCED_DATABASE, REFERENCED_SCHEMA, REFERENCED_OBJECT_NAME, REFERENCED_OBJECT_DOMAIN, "
        "REFERENCING_DATABASE, REFERENCING_SCHEMA, REFERENCING_OBJECT_NAME, REFERENCING_OBJECT_DOMAIN "
        "FROM SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES "
    )
    domain_filter = (
        "AND REFERENCED_OBJECT_DOMAIN IN ('TABLE', 'VIEW', 'DYNAMIC TABLE', 'MATERIALIZED VIEW') "
        "AND REFERENCING_OBJECT_DOMAIN IN ('TABLE', 'VIEW', 'DYNAMIC TABLE', 'MATERIALIZED VIEW')"
    )
    rows: list[dict[str, Any]] = []
    try:
        if databases:
            placeholders = ", ".join(["%s"] * len(databases))
            sql = (
                base_select
                + f"WHERE (UPPER(REFERENCED_DATABASE) IN ({placeholders}) OR UPPER(REFERENCING_DATABASE) IN ({placeholders})) "
                + domain_filter
            )
            params = databases + databases
            try:
                cur.execute(sql, params)
            except TypeError:
                # Cursor does not accept parameters; inline escaped literals.
                quoted = ", ".join("'" + d.replace("'", "''") + "'" for d in databases)
                fallback_sql = (
                    base_select
                    + f"WHERE (UPPER(REFERENCED_DATABASE) IN ({quoted}) OR UPPER(REFERENCING_DATABASE) IN ({quoted})) "
                    + domain_filter
                )
                cur.execute(fallback_sql)
        else:
            cur.execute(base_select + "WHERE 1=0 " + domain_filter)
        rows = _rows_as_dicts(cur)
    except Exception as exc:  # noqa: BLE001 - optional capability
        warnings.append(
            f"OBJECT_DEPENDENCIES unavailable (ACCOUNT_USAGE privileges?): {_sanitize_error(str(exc))}"
        )
        return []

    svc = (service_name or "snowflake").strip().lower()
    db_scope = set(databases)
    edges: list[dict[str, Any]] = []
    seen: set[tuple[str, str]] = set()
    for r in rows:
        ref_db = _norm(r.get("referenced_database")).upper()
        ref_schema = _norm(r.get("referenced_schema"))
        ref_name = _norm(r.get("referenced_object_name"))
        ring_db = _norm(r.get("referencing_database")).upper()
        ring_schema = _norm(r.get("referencing_schema"))
        ring_name = _norm(r.get("referencing_object_name"))
        if not all((ref_db, ref_schema, ref_name, ring_db, ring_schema, ring_name)):
            continue
        # Skip internal/system objects and anything outside the configured database scope.
        if db_scope and (ref_db not in db_scope or ring_db not in db_scope):
            continue
        parts = (ref_schema, ref_name, ring_schema, ring_name)
        if any(not re.fullmatch(r"[A-Za-z0-9_$-]+", p) for p in parts):
            continue
        src = f"{svc}.{ref_db}.{ref_schema}.{ref_name}".lower()
        tgt = f"{svc}.{ring_db}.{ring_schema}.{ring_name}".lower()
        if src == tgt or (src, tgt) in seen:
            continue
        seen.add((src, tgt))
        edges.append({"source_asset_key": src, "target_asset_key": tgt, "edge_source": "snowflake_dependency"})
    return edges


# ---------------------------------------------------------------------------
# Metadata extraction
# ---------------------------------------------------------------------------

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
    out = []
    for row in cur.fetchall():
        out.append({cols[i]: row[i] for i in range(len(cols))})
    return out


def _iso(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, datetime):
        if value.tzinfo is None:
            value = value.replace(tzinfo=timezone.utc)
        return value.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    return str(value)


def _extract_objects(cur, cfg: dict[str, Any], warnings: list[str]) -> list[dict[str, Any]]:
    """Enumerate tables/views/dynamic tables for the configured databases."""
    include_views = _as_bool(cfg.get("include_views"), True)
    schemas_exclude = cfg.get("schemas_exclude") or []
    tables_exclude = cfg.get("tables_exclude") or []
    objects: list[dict[str, Any]] = []

    databases = _select_databases(cfg, cur)
    for db in databases:
        query = (
            f"SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE, ROW_COUNT, BYTES, CREATED, LAST_ALTERED, "
            f"COMMENT, TABLE_OWNER, CLUSTERING_KEY, RETENTION_TIME "
            f"FROM {db}.INFORMATION_SCHEMA.TABLES"
        )
        try:
            cur.execute(query)
            rows = _rows_as_dicts(cur)
        except Exception as exc:  # noqa: BLE001
            warnings.append(f"{db}: TABLES query failed: {_sanitize_error(str(exc))}")
            continue

        # Detect dynamic tables so table_type is accurate (INFORMATION_SCHEMA reports BASE TABLE).
        dynamic_names: set[tuple[str, str]] = set()
        try:
            cur.execute(f"SHOW DYNAMIC TABLES IN DATABASE {db}")
            for r in _rows_as_dicts(cur):
                dynamic_names.add((str(r.get("schema_name") or "").upper(), str(r.get("name") or "").upper()))
        except Exception:  # noqa: BLE001 - optional
            pass

        # Dynamic tables report rows/bytes in SHOW DYNAMIC TABLES; merge when useful.
        dt_stats: dict[tuple[str, str], dict[str, Any]] = {}
        if dynamic_names:
            try:
                cur.execute(f"SHOW DYNAMIC TABLES IN DATABASE {db}")
                for r in _rows_as_dicts(cur):
                    dt_stats[(str(r.get("schema_name") or "").upper(), str(r.get("name") or "").upper())] = r
            except Exception:  # noqa: BLE001
                pass

        for row in rows:
            schema = _norm(row.get("table_schema"))
            name = _norm(row.get("table_name"))
            if schema.upper() == "INFORMATION_SCHEMA":
                continue
            tt = _norm(row.get("table_type")).upper()
            if tt == "VIEW" and not include_views:
                continue
            if _matches_any(schema, schemas_exclude) or _matches_any(name, tables_exclude):
                continue
            is_dynamic = (schema.upper(), name.upper()) in dynamic_names
            table_type = "DYNAMIC TABLE" if is_dynamic else tt
            row_count = row.get("row_count")
            size = row.get("bytes")
            if is_dynamic:
                stat = dt_stats.get((schema.upper(), name.upper()))
                if stat:
                    if stat.get("rows") is not None:
                        row_count = stat.get("rows")
                    if stat.get("bytes") is not None:
                        size = stat.get("bytes")
            objects.append(
                {
                    "database": db.upper(),
                    "schema": schema.upper(),
                    "name": name.upper(),
                    "table_type": table_type,
                    "row_count": int(row_count) if isinstance(row_count, (int, float)) else None,
                    "bytes": int(size) if isinstance(size, (int, float)) else None,
                    "created_at": _iso(row.get("created")),
                    "last_altered_at": _iso(row.get("last_altered")),
                    "comment": _norm(row.get("comment")),
                    "owner": _norm(row.get("table_owner")),
                    "clustering_key": _norm(row.get("clustering_key")),
                    "retention_time": int(row["retention_time"]) if isinstance(row.get("retention_time"), (int, float)) else None,
                    "columns": {},
                    "pk": [],
                    "fk": {},
                    "tags": [],
                }
            )
    return objects


def _attach_columns(cur, cfg: dict[str, Any], objects: list[dict[str, Any]], warnings: list[str]) -> None:
    schemas_exclude = cfg.get("schemas_exclude") or []
    tables_exclude = cfg.get("tables_exclude") or []
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    databases = sorted({o["database"] for o in objects})
    for db in databases:
        try:
            cur.execute(
                f"SELECT TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, ORDINAL_POSITION, DATA_TYPE, "
                f"IS_NULLABLE, COLUMN_DEFAULT, COMMENT "
                f"FROM {db}.INFORMATION_SCHEMA.COLUMNS"
            )
            rows = _rows_as_dicts(cur)
        except Exception as exc:  # noqa: BLE001
            warnings.append(f"{db}: COLUMNS query failed: {_sanitize_error(str(exc))}")
            continue
        for r in rows:
            schema = _norm(r.get("table_schema")).upper()
            table = _norm(r.get("table_name")).upper()
            if schema == "INFORMATION_SCHEMA":
                continue
            if _matches_any(schema, schemas_exclude) or _matches_any(table, tables_exclude):
                continue
            obj = by_key.get((db, schema, table))
            if obj is None:
                continue
            cname = _norm(r.get("column_name")).upper()
            is_nullable = _norm(r.get("is_nullable")).upper()
            obj["columns"][cname] = {
                "name": cname,
                "ordinal_position": int(r["ordinal_position"]) if isinstance(r.get("ordinal_position"), (int, float)) else None,
                "data_type": _norm(r.get("data_type")),
                "is_nullable": None if is_nullable == "" else is_nullable == "YES",
                "default_value": _norm(r.get("column_default")),
                "comment": _norm(r.get("comment")),
            }


def _attach_constraints(cur, cfg: dict[str, Any], objects: list[dict[str, Any]], warnings: list[str]) -> None:
    if not _as_bool(cfg.get("include_constraints"), True):
        return
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    databases = sorted({o["database"] for o in objects})
    for db in databases:
        try:
            cur.execute(f"SHOW PRIMARY KEYS IN DATABASE {_quote_ident(db)}")
            for r in _rows_as_dicts(cur):
                key = (
                    _norm(r.get("database_name")).upper(),
                    _norm(r.get("schema_name")).upper(),
                    _norm(r.get("table_name")).upper(),
                )
                obj = by_key.get(key)
                if obj is not None:
                    col = _norm(r.get("column_name")).upper()
                    if col and col not in obj["pk"]:
                        obj["pk"].append(col)
        except Exception as exc:  # noqa: BLE001
            warnings.append(f"{db}: primary keys unavailable: {_sanitize_error(str(exc))}")
        try:
            cur.execute(f"SHOW IMPORTED KEYS IN DATABASE {_quote_ident(db)}")
            for r in _rows_as_dicts(cur):
                key = (
                    _norm(r.get("fk_database_name")).upper(),
                    _norm(r.get("fk_schema_name")).upper(),
                    _norm(r.get("fk_table_name")).upper(),
                )
                obj = by_key.get(key)
                if obj is None:
                    continue
                col = _norm(r.get("fk_column_name")).upper()
                if not col:
                    continue
                obj["fk"][col] = {
                    "database": _norm(r.get("pk_database_name")).upper(),
                    "schema": _norm(r.get("pk_schema_name")).upper(),
                    "table": _norm(r.get("pk_table_name")).upper(),
                    "column": _norm(r.get("pk_column_name")).upper(),
                }
        except Exception as exc:  # noqa: BLE001
            warnings.append(f"{db}: imported keys unavailable: {_sanitize_error(str(exc))}")


def _attach_ddl(cur, cfg: dict[str, Any], objects: list[dict[str, Any]], warnings: list[str]) -> None:
    if not _as_bool(cfg.get("include_ddl"), True):
        for o in objects:
            o["ddl"] = ""
        return
    failed = 0
    for obj in objects:
        otype = _norm(obj["table_type"]).upper()
        ddl_type = "VIEW" if ("VIEW" in otype and "MATERIALIZED" not in otype) else "TABLE"
        qualified = f"{_quote_ident(obj['database'])}.{_quote_ident(obj['schema'])}.{_quote_ident(obj['name'])}"
        try:
            cur.execute(f"SELECT GET_DDL('{ddl_type}', '{qualified}')")
            row = cur.fetchone()
            obj["ddl"] = str(row[0]) if row and row[0] else ""
        except Exception as exc:  # noqa: BLE001
            obj["ddl"] = ""
            failed += 1
            if failed <= 3:
                warnings.append(f"GET_DDL skipped for {qualified}: {_sanitize_error(str(exc))}")
    if failed > 3:
        warnings.append(f"GET_DDL skipped for {failed} objects due to insufficient privileges/timeouts")


def _attach_tags(cur, cfg: dict[str, Any], objects: list[dict[str, Any]], warnings: list[str]) -> None:
    if not _as_bool(cfg.get("include_object_tags"), True):
        return
    # Prefer per-object table function (immediate consistency, included in
    # INFORMATION_SCHEMA); fall back to ACCOUNT_USAGE.TAG_REFERENCES.
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    table_fn_ok = 0
    table_fn_failed = 0
    for obj in objects:
        qualified = f"{_quote_ident(obj['database'])}.{_quote_ident(obj['schema'])}.{_quote_ident(obj['name'])}"
        try:
            # OBJECT_TYPE accepts 'TABLE' for all table-like objects (incl. views/dynamic tables).
            cur.execute(
                f"SELECT TAG_NAME, TAG_VALUE, LEVEL, COLUMN_NAME "
                f"FROM TABLE({_quote_ident(obj['database'])}.INFORMATION_SCHEMA.TAG_REFERENCES('{qualified}', 'TABLE'))"
            )
            rows = _rows_as_dicts(cur)
            table_fn_ok += 1
            for r in rows:
                obj["tags"].append(
                    {
                        "tag_name": _norm(r.get("tag_name")),
                        "tag_value": _norm(r.get("tag_value")),
                        "level": _norm(r.get("level")).upper() or "TABLE",
                        "column_name": _norm(r.get("column_name")),
                    }
                )
        except Exception:  # noqa: BLE001 - try account usage fallback later
            table_fn_failed += 1
    if table_fn_ok > 0 and table_fn_failed == 0:
        return
    # Fallback: ACCOUNT_USAGE
    try:
        dbs = sorted({o["database"] for o in objects})
        in_list = ",".join("'" + d.replace("'", "''") + "'" for d in dbs) or "''"
        cur.execute(
            "SELECT TAG_NAME, TAG_VALUE, OBJECT_DATABASE, OBJECT_SCHEMA, OBJECT_NAME, DOMAIN, COLUMN_NAME, APPLY_METHOD "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.TAG_REFERENCES "
            f"WHERE OBJECT_DATABASE IN ({in_list}) AND OBJECT_DELETED IS NULL"
        )
        for r in _rows_as_dicts(cur):
            key = (
                _norm(r.get("object_database")).upper(),
                _norm(r.get("object_schema")).upper(),
                _norm(r.get("object_name")).upper(),
            )
            obj = by_key.get(key)
            if obj is None:
                continue
            obj["tags"].append(
                {
                    "tag_name": _norm(r.get("tag_name")),
                    "tag_value": _norm(r.get("tag_value")),
                    "level": _norm(r.get("domain")).upper() or "TABLE",
                    "column_name": _norm(r.get("column_name")),
                }
            )
    except Exception as exc:  # noqa: BLE001
        warnings.append(
            f"Object tags unavailable (ACCOUNT_USAGE.TAG_REFERENCES needs IMPORTED PRIVILEGES on SNOWFLAKE): {_sanitize_error(str(exc))}"
        )


def extract_metadata(cfg: dict[str, Any], service_name: str) -> tuple[list[dict[str, Any]], list[str]]:
    """Extract Snowflake objects and convert them to lowercase-FQN asset dicts."""
    assets, _edges, _col_edges, _queries, warnings = extract_metadata_full(cfg, service_name)
    return assets, warnings


def extract_query_history_lineage(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    warnings: list[str],
) -> list[Any]:
    """Optional: parse CTAS/INSERT/MERGE queries from ACCOUNT_USAGE.QUERY_HISTORY.

    Returns QueryLineage objects (query_history_parser). Disabled unless
    connection_config.include_query_history is true. Failures degrade to warnings.
    """
    from .query_history_parser import QueryLineage, QueryRecord, parse_query_record

    try:
        lookback = int(cfg.get("query_history_lookback_hours") or 24)
    except (TypeError, ValueError):
        lookback = 24
    lookback = max(1, min(lookback, 720))
    databases = [str(d).strip().upper() for d in (cfg.get("databases_include") or []) if str(d).strip()]
    base = (
        "SELECT QUERY_ID, QUERY_TEXT, QUERY_TYPE, START_TIME, DATABASE_NAME, SCHEMA_NAME "
        "FROM SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY "
        "WHERE EXECUTION_STATUS = 'SUCCESS' "
        f"AND START_TIME >= DATEADD(hour, -{lookback}, CURRENT_TIMESTAMP()) "
        "AND QUERY_TYPE IN ('CREATE_TABLE_AS_SELECT', 'INSERT', 'MERGE')"
    )
    domain_filter = (
        " AND QUERY_TEXT IS NOT NULL AND QUERY_TEXT NOT ILIKE 'SHOW %' AND QUERY_TEXT NOT ILIKE 'DESC%'"
    )
    rows: list[dict[str, Any]] = []
    try:
        # Inline the escaped database list instead of %s parameters: the query
        # contains literal '%' in ILIKE patterns, which the connector's
        # %-formatting would reject ("not enough arguments for format string").
        if databases:
            quoted = ", ".join("'" + d.replace("'", "''") + "'" for d in databases)
            sql = base + f" AND UPPER(DATABASE_NAME) IN ({quoted})" + domain_filter
        else:
            sql = base + domain_filter
        cur.execute(sql)
        rows = _rows_as_dicts(cur)
    except Exception as exc:  # noqa: BLE001 - optional
        warnings.append(f"QUERY_HISTORY unavailable (ACCOUNT_USAGE privileges?): {_sanitize_error(str(exc))}")
        return []

    svc = (service_name or "snowflake").strip().lower()
    seen_query_ids: set[str] = set()
    out: list[Any] = []
    for r in rows:
        qid = _norm(r.get("query_id"))
        qtext = str(r.get("query_text") or "")
        if not qid or not qtext or qid in seen_query_ids:
            continue
        seen_query_ids.add(qid)
        try:
            lineage = parse_query_record(
                QueryRecord(
                    query_id=qid,
                    query_text=qtext,
                    dialect="snowflake",
                    executed_at=_iso(r.get("start_time")) or None,
                    default_database=_norm(r.get("database_name")) or None,
                    default_schema=_norm(r.get("schema_name")) or None,
                ),
                default_platform=svc,
            )
        except Exception:  # noqa: BLE001 - best effort
            continue
        if isinstance(lineage, QueryLineage):
            out.append(lineage)
    return out


def extract_metadata_full(
    cfg: dict[str, Any],
    service_name: str,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]], list[dict[str, Any]], list[dict[str, Any]], list[str]]:
    """Extract Snowflake objects plus lineage (DDL + OBJECT_DEPENDENCIES + optional query history).

    Returns (assets, edges, column_edges, query_lineages, warnings).
    """
    warnings: list[str] = []
    log_event(
        "snowflake_connect_start",
        "info",
        account=str(cfg.get("account") or ""),
        username=str(cfg.get("username") or ""),
        role=str(cfg.get("role") or ""),
        warehouse=str(cfg.get("warehouse") or ""),
        auth_type=str(cfg.get("auth_type") or ""),
        databases_include=list(cfg.get("databases_include") or []),
        include_views=_as_bool(cfg.get("include_views"), True),
        include_ddl=_as_bool(cfg.get("include_ddl"), True),
        include_constraints=_as_bool(cfg.get("include_constraints"), True),
        include_object_tags=_as_bool(cfg.get("include_object_tags"), True),
        include_query_history=_as_bool(cfg.get("include_query_history"), False),
    )
    conn = build_connection(cfg)
    log_event("snowflake_connected", "info")
    try:
        cur = _LoggingCursor(conn.cursor())
        t0 = time.monotonic()
        objects = _extract_objects(cur, cfg, warnings)
        log_event("phase_done", "info", phase="tables", objects=len(objects), duration_ms=round((time.monotonic() - t0) * 1000, 1))
        t0 = time.monotonic()
        _attach_columns(cur, cfg, objects, warnings)
        log_event("phase_done", "info", phase="columns", columns=sum(len(o["columns"]) for o in objects), duration_ms=round((time.monotonic() - t0) * 1000, 1))
        t0 = time.monotonic()
        _attach_constraints(cur, cfg, objects, warnings)
        _attach_ddl(cur, cfg, objects, warnings)
        log_event("phase_done", "info", phase="constraints_ddl", duration_ms=round((time.monotonic() - t0) * 1000, 1))
        t0 = time.monotonic()
        _attach_tags(cur, cfg, objects, warnings)
        log_event("phase_done", "info", phase="tags", tags=sum(len(o["tags"]) for o in objects), duration_ms=round((time.monotonic() - t0) * 1000, 1))
        prefix = (service_name or _norm(cfg.get("service_name")) or _norm(cfg.get("account")) or "snowflake").lower()
        dep_edges = extract_object_dependencies(cur, prefix, cfg.get("databases_include") or [], warnings)
        log_event("phase_done", "info", phase="object_dependencies", edges=len(dep_edges))
        query_lineages: list[dict[str, Any]] = []
        if _as_bool(cfg.get("include_query_history"), False):
            query_lineages = extract_query_history_lineage(cur, cfg, prefix, warnings)
            log_event("phase_done", "info", phase="query_history", lineaged_queries=len(query_lineages))
    finally:
        try:
            conn.close()
        except Exception:  # noqa: BLE001
            pass

    assets: list[dict[str, Any]] = []
    prefix = (service_name or _norm(cfg.get("service_name")) or _norm(cfg.get("account")) or "snowflake").lower()
    for obj in objects:
        asset_key = build_fqn(prefix, obj["database"], obj["schema"], obj["name"])
        cols: list[dict[str, Any]] = []
        for cname in sorted(obj["columns"].keys(), key=lambda c: (obj["columns"][c]["ordinal_position"] or 9999, c)):
            c = obj["columns"][cname]
            cols.append(
                {
                    "name": c["name"].lower(),
                    "ordinal_position": c["ordinal_position"],
                    "data_type": c["data_type"],
                    "is_nullable": c["is_nullable"],
                    "default_value": c["default_value"],
                    "comment": c["comment"],
                    "is_primary_key": cname in obj["pk"],
                    "is_foreign_key": cname in obj["fk"],
                    "foreign_key_ref": obj["fk"].get(cname),
                }
            )
        assets.append(
            {
                "asset_key": asset_key,
                "database": obj["database"],
                "schema": obj["schema"],
                "name": obj["name"],
                "table_type": obj["table_type"],
                "asset_type": "view" if "VIEW" in obj["table_type"] else "table",
                "description": obj["comment"],
                "comment": obj["comment"],
                "row_count": obj["row_count"],
                "bytes": obj["bytes"],
                "created_at": obj["created_at"],
                "last_altered_at": obj["last_altered_at"],
                "ddl": obj.get("ddl") or "",
                "columns": cols,
                "object_tags": obj["tags"],
                "owner": obj["owner"],
                "clustering_key": obj["clustering_key"],
                "retention_time": obj["retention_time"],
            }
        )

    # --- DDL lineage (sqlglot) for views / materialized views / dynamic tables ---
    edges: list[dict[str, Any]] = list(dep_edges)
    column_edges: list[dict[str, Any]] = []
    seen_edge = {(e["source_asset_key"], e["target_asset_key"], e.get("edge_source", "snowflake_ddl")) for e in edges}
    seen_col = set()
    for asset in assets:
        ddl_edges, ddl_col_edges = extract_ddl_lineage(asset, prefix, warnings)
        for e in ddl_edges:
            key = (e["source_asset_key"], e["target_asset_key"], e.get("edge_source", "snowflake_ddl"))
            if key in seen_edge:
                continue
            seen_edge.add(key)
            edges.append(e)
        for ce in ddl_col_edges:
            key = (ce["source_asset_key"], ce["source_column"], ce["target_asset_key"], ce["target_column"], ce.get("edge_source", "snowflake_ddl"))
            if key in seen_col:
                continue
            seen_col.add(key)
            column_edges.append(ce)
    return assets, edges, column_edges, query_lineages, warnings


def _chunk_assets(assets: list[dict[str, Any]], scope: dict[str, Any], service_id: str, service_name: str,
                  chunk_bytes: int, chunk_assets: int, warnings: list[str]) -> list[dict[str, Any]]:
    """Split assets into batches each safely under the API 1 MiB body limit."""
    budget = max(2000, int(chunk_bytes))
    facets: list[dict[str, Any]] = []
    current: list[dict[str, Any]] = []
    used = 0
    for a in assets:
        size = len(json.dumps(a, ensure_ascii=False).encode("utf-8")) + 2
        if current and (used + size > budget or len(current) >= chunk_assets):
            facets.append({"assets": current})
            current = []
            used = 0
        # If a single asset exceeds the budget, strip DDL to keep the chunk sendable.
        if size > budget and a.get("ddl"):
            a = dict(a)
            a["ddl"] = (a["ddl"] or "")[:4000]
            size = len(json.dumps(a, ensure_ascii=False).encode("utf-8")) + 2
        current.append(a)
        used += size
    if current or not facets:
        facets.append({"assets": current})
    for f in facets:
        f["_scope"] = scope
        f["_service_id"] = service_id
        f["_service_name"] = service_name
        f["_warnings"] = warnings
    return facets


def _chunk_summary_edges(
    edges: list[dict[str, Any]],
    col_edges: list[dict[str, Any]],
    facet_budget: int,
) -> list[dict[str, Any]]:
    """Pack edges/column_edges into metadata-only facets whose JSON stays under facet_budget."""
    groups: list[dict[str, Any]] = []
    cur_edges: list[dict[str, Any]] = []
    cur_cols: list[dict[str, Any]] = []
    used = 2
    for edge in edges:
        size = len(json.dumps(edge, ensure_ascii=False).encode("utf-8")) + 2
        if (cur_edges or cur_cols) and used + size > facet_budget:
            groups.append({"edges": cur_edges, "column_edges": cur_cols})
            cur_edges, cur_cols, used = [], [], 2
        cur_edges.append(edge)
        used += size
    for ce in col_edges:
        size = len(json.dumps(ce, ensure_ascii=False).encode("utf-8")) + 2
        if (cur_edges or cur_cols) and used + size > facet_budget:
            groups.append({"edges": cur_edges, "column_edges": cur_cols})
            cur_edges, cur_cols, used = [], [], 2
        cur_cols.append(ce)
        used += size
    if cur_edges or cur_cols:
        groups.append({"edges": cur_edges, "column_edges": cur_cols})
    return groups


def build_snowflake_events(
    assets: list[dict[str, Any]],
    *,
    run_id: str,
    service_id: str,
    service_name: str,
    scope: dict[str, Any],
    event_time: str | None = None,
    producer: str = PRODUCER,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
    warnings: list[str] | None = None,
    event_type: str = "COMPLETE",
    edges: list[dict[str, Any]] | None = None,
    column_edges: list[dict[str, Any]] | None = None,
) -> list[dict[str, Any]]:
    """Build chunked ingestion events for metadata.lensadata_snowflake.

    Edges are attached to the chunk holding their target asset when they fit;
    any remaining edges/column_edges are emitted as metadata-only batches sharing
    the same run_id, so every event stays under the API's 1 MiB body limit.
    ``edges``/``column_edges`` are always arrays (never null).
    """
    event_time = event_time or datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    warns = list(warnings or [])
    facets = _chunk_assets(assets, scope, service_id, service_name, chunk_bytes, chunk_assets, warns)
    facet_budget = max(1000, int(chunk_bytes) - 1000)

    edges_by_target: dict[str, list[dict[str, Any]]] = {}
    for e in edges or []:
        edges_by_target.setdefault(_norm(e.get("target_asset_key")).lower(), []).append(e)
    col_edges_by_target: dict[str, list[dict[str, Any]]] = {}
    for ce in column_edges or []:
        col_edges_by_target.setdefault(_norm(ce.get("target_asset_key")).lower(), []).append(ce)

    raw_facets: list[dict[str, Any]] = []
    overflow_edges: list[dict[str, Any]] = []
    overflow_cols: list[dict[str, Any]] = []
    for f in facets:
        chunk_keys = {_norm(a.get("asset_key")).lower() for a in f["assets"]}
        kept_edges: list[dict[str, Any]] = []
        kept_cols: list[dict[str, Any]] = []
        # Target-asset chunk assignment for edges tied to an asset present in this chunk.
        for key in chunk_keys:
            kept_edges.extend(edges_by_target.pop(key, []))
            kept_cols.extend(col_edges_by_target.pop(key, []))
        # Re-attach remaining edges to this chunk only if their target is absent from
        # all assets (stub/external); otherwise their target's chunk will take them.
        facet = {
            "assets": f["assets"],
            "edges": kept_edges,
            "column_edges": kept_cols,
        }
        base_size = len(json.dumps({k: v for k, v in facet.items() if k in ("assets",)}, ensure_ascii=False).encode("utf-8"))
        kept_e2: list[dict[str, Any]] = []
        kept_c2: list[dict[str, Any]] = []
        used = base_size + 2
        for e in kept_edges:
            sz = len(json.dumps(e, ensure_ascii=False).encode("utf-8")) + 2
            if used + sz <= facet_budget:
                kept_e2.append(e)
                used += sz
            else:
                overflow_edges.append(e)
        for ce in kept_cols:
            sz = len(json.dumps(ce, ensure_ascii=False).encode("utf-8")) + 2
            if used + sz <= facet_budget:
                kept_c2.append(ce)
                used += sz
            else:
                overflow_cols.append(ce)
        facet["edges"] = kept_e2
        facet["column_edges"] = kept_c2
        raw_facets.append(facet)

    all_keys = {_norm(a.get("asset_key")).lower() for a in assets}
    for target_key, group in edges_by_target.items():
        if target_key not in all_keys:
            overflow_edges.extend(group)
    for target_key, group in col_edges_by_target.items():
        if target_key not in all_keys:
            overflow_cols.extend(group)
    # Dedupe overflow while preserving order.
    dedup_edges: list[dict[str, Any]] = []
    seen_e: set[tuple[str, str, str]] = set()
    for e in overflow_edges:
        k = (_norm(e.get("source_asset_key")).lower(), _norm(e.get("target_asset_key")).lower(), _norm(e.get("edge_source")) or "snowflake_ddl")
        if k in seen_e:
            continue
        seen_e.add(k)
        dedup_edges.append(e)
    dedup_cols: list[dict[str, Any]] = []
    seen_c: set[tuple[str, str, str, str, str]] = set()
    for ce in overflow_cols:
        k = (_norm(ce.get("source_asset_key")).lower(), _norm(ce.get("source_column")).lower(),
             _norm(ce.get("target_asset_key")).lower(), _norm(ce.get("target_column")).lower(), _norm(ce.get("edge_source")) or "snowflake_ddl")
        if k in seen_c:
            continue
        seen_c.add(k)
        dedup_cols.append(ce)
    for group in _chunk_summary_edges(dedup_edges, dedup_cols, facet_budget):
        raw_facets.append({"assets": [], "edges": group["edges"], "column_edges": group["column_edges"]})

    total = len(raw_facets)
    events: list[dict[str, Any]] = []
    for idx, facet in enumerate(raw_facets):
        events.append(
            {
                "event_type": event_type,
                "event_time": event_time,
                "producer": producer,
                "run_id": run_id,
                "job": {"namespace": "snowflake", "name": service_name or "ingest"},
                "metadata": {
                    "lensadata_snowflake": {
                        "batch_index": idx,
                        "batch_total": total,
                        "is_final": idx == total - 1,
                        "finalize": idx == total - 1,
                        "service_id": service_id,
                        "service_name": service_name,
                        "scope": scope,
                        "assets": facet["assets"],
                        "edges": facet["edges"],
                        "column_edges": facet["column_edges"],
                        "warnings": warns if idx == total - 1 else [],
                    }
                },
            }
        )
    return events


def run_ingest_snowflake(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator=None,
    dry_run: bool = False,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
) -> tuple[int, dict[str, Any]]:
    """Execute a full Snowflake extraction + chunked POST. Returns (exit_code, summary)."""
    from .client import IngestionClient

    cfg = dict(payload.get("connection_config") or {})
    run_id = _norm(payload.get("run_id")) or f"sf-{int(datetime.now(timezone.utc).timestamp())}"
    service_id = _norm(payload.get("service_id"))
    service_name = _norm(payload.get("service_name")) or _norm(cfg.get("service_name")) or "snowflake"

    with runlog.session(run_id, api_url=api_url, token=token):
        log_event(
            "snowflake_run_started",
            "info",
            run_id=run_id,
            service_id=service_id,
            service_name=service_name,
            databases_include=list(cfg.get("databases_include") or []),
        )
        try:
            assets, edges, column_edges, query_lineages, warnings = extract_metadata_full(cfg, service_name)
        except Exception as exc:  # noqa: BLE001 - logged then re-raised
            log_event("snowflake_extract_failed", "error", error=_sanitize_error(str(exc)), error_type=type(exc).__name__)
            raise
        log_event(
            "snowflake_extract_done",
            "info",
            assets=len(assets),
            edges=len(edges),
            column_edges=len(column_edges),
            query_lineages=len(query_lineages),
            warnings=len(warnings),
        )
        scope = {"databases": cfg.get("databases_include") or [], "schemas": cfg.get("schemas_exclude") or [],
                 "include_views": _as_bool(cfg.get("include_views"), True)}
        events = build_snowflake_events(
            assets,
            run_id=run_id,
            service_id=service_id,
            service_name=service_name,
            scope=scope,
            chunk_bytes=chunk_bytes,
            chunk_assets=chunk_assets,
            warnings=warnings,
            edges=edges,
            column_edges=column_edges,
        )
        query_events: list[dict[str, Any]] = []
        if query_lineages:
            from .query_history_parser import build_query_events

            query_events = build_query_events(
                query_lineages,
                platform="snowflake",
                event_time=datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
            )
        if validator is not None:
            for ev in events:
                validator.validate(ev)
            for ev in query_events:
                validator.validate(ev)
        summary = {
            "run_id": run_id,
            "assets": len(assets),
            "edges": len(edges),
            "column_edges": len(column_edges),
            "query_events": len(query_events),
            "events": len(events),
            "warnings": warnings,
        }
        if dry_run:
            return 0, summary

        client = IngestionClient(api_url, token, timeout=60.0)
        failures = 0
        for i, ev in enumerate(events):
            resp = client.send_raw_event(ev)
            if resp.status_code >= 300:
                failures += 1
                logger.error("snowflake_chunk_failed", extra={"batch_index": i, "status": resp.status_code, "body": resp.text[:300]})
            else:
                logger.debug("snowflake_chunk_sent", extra={"batch_index": i, "total": len(events), "status": resp.status_code})
        for i, ev in enumerate(query_events):
            resp = client.send_raw_event(ev)
            if resp.status_code >= 300:
                logger.warning("snowflake_query_chunk_failed", extra={"index": i, "status": resp.status_code, "body": resp.text[:300]})
            else:
                logger.debug("snowflake_query_chunk_sent", extra={"index": i, "total": len(query_events), "status": resp.status_code})
        summary["failures"] = failures
        return (1 if failures else 0), summary