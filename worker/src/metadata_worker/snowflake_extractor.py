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
from datetime import date, datetime, timedelta, timezone
from decimal import Decimal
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
            "get_lineage": False,
            "semantic_views_accessible": False,
            "policy_references_accessible": False,
            "grants_accessible": False,
            "internal_marketplace_accessible": False,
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

        # GET_LINEAGE probe (Snowflake CORE lineage, opt-in expensive feature)
        try:
            probe_db = (cfg.get("databases_include") or [None])[0]
            probe_target = ""
            if probe_db:
                cur.execute(
                    f"SELECT TABLE_SCHEMA, TABLE_NAME FROM {_quote_ident(str(probe_db))}.INFORMATION_SCHEMA.TABLES "
                    "WHERE TABLE_SCHEMA <> 'INFORMATION_SCHEMA' LIMIT 1"
                )
                probe_row = cur.fetchone()
                if probe_row:
                    probe_target = f"{str(probe_db).upper()}.{str(probe_row[0]).upper()}.{str(probe_row[1]).upper()}"
            if probe_target:
                cur.execute(
                    "SELECT * FROM TABLE(SNOWFLAKE.CORE.GET_LINEAGE("
                    f"object_name => '{probe_target}', object_domain => 'TABLE', "
                    "direction => 'DOWNSTREAM', max_distance => 1)) LIMIT 1"
                )
                cur.fetchall()
                caps["get_lineage"] = True
        except Exception as exc:  # noqa: BLE001 - optional capability
            caps["get_lineage"] = False
            caps.setdefault("warnings", []).append(
                f"GET_LINEAGE unavailable (SNOWFLAKE.CORE.GET_LINEAGE / warehouse privileges?): {_sanitize_error(str(exc))}"
            )

        # DDL + constraint + semantic views + policy + grants probes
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
            try:
                cur.execute(f"SHOW SEMANTIC VIEWS IN DATABASE {_quote_ident(target_db)}")
                cur.fetchall()
                caps["semantic_views_accessible"] = True
            except Exception as exc:  # noqa: BLE001
                caps["semantic_views_accessible"] = False
                caps.setdefault("warnings", []).append(
                    f"SHOW SEMANTIC VIEWS unavailable (Snowflake version/privileges?): {_sanitize_error(str(exc))}"
                )

        try:
            cur.execute("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.POLICY_REFERENCES WHERE 1=0")
            cur.fetchone()
            caps["policy_references_accessible"] = True
        except Exception as exc:  # noqa: BLE001
            caps["policy_references_accessible"] = False
            caps.setdefault("warnings", []).append(
                f"ACCOUNT_USAGE.POLICY_REFERENCES unavailable (IMPORTED PRIVILEGES on SNOWFLAKE?): {_sanitize_error(str(exc))}"
            )

        try:
            cur.execute("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_ROLES WHERE 1=0")
            cur.fetchone()
            caps["grants_accessible"] = True
        except Exception as exc:  # noqa: BLE001
            caps["grants_accessible"] = False
            caps.setdefault("warnings", []).append(
                f"ACCOUNT_USAGE.GRANTS_TO_ROLES unavailable (IMPORTED PRIVILEGES on SNOWFLAKE?): {_sanitize_error(str(exc))}"
            )

        # Internal Marketplace / Organizational Listings probe (Milestone 3)
        try:
            cur.execute("SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE")
            cur.fetchall()
            caps["internal_marketplace_accessible"] = True
        except Exception:  # noqa: BLE001 - try ACCOUNT_USAGE / INFORMATION_SCHEMA fallbacks
            try:
                cur.execute("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.LISTINGS WHERE 1=0")
                cur.fetchone()
                caps["internal_marketplace_accessible"] = True
            except Exception:  # noqa: BLE001
                try:
                    cur.execute("SELECT COUNT(*) FROM INFORMATION_SCHEMA.LISTINGS WHERE 1=0")
                    cur.fetchone()
                    caps["internal_marketplace_accessible"] = True
                except Exception as exc2:  # noqa: BLE001
                    caps["internal_marketplace_accessible"] = False
                    caps.setdefault("warnings", []).append(
                        f"Snowflake Internal Marketplace listings unavailable (Organizational Listings / privileges?): {_sanitize_error(str(exc2))}"
                    )
        try:
            cur.execute("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.LISTINGS WHERE 1=0")
            cur.fetchone()
            caps["marketplace_account_usage_accessible"] = True
        except Exception:  # noqa: BLE001
            caps["marketplace_account_usage_accessible"] = False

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
        ddl_schema = _schema_map_from_objects([asset]) if not self_columns else None
        col_edges = extract_column_edges(body, self_asset, resolve_base, dialect="snowflake", schema=ddl_schema)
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
# GET_LINEAGE (SNOWFLAKE.CORE.GET_LINEAGE) — opt-in, expensive
# ---------------------------------------------------------------------------

DEFAULT_GET_LINEAGE_MAX_DISTANCE = 10
DEFAULT_GET_LINEAGE_WORKERS = 8
GET_LINEAGE_WORKER_OBJECTS = 25  # objects per checkpoint chunk in stateful mode


def _get_lineage_row_to_edge(
    row: dict[str, Any],
    *,
    service_name: str,
    db_scope: set[str],
    allow_tmp: bool = False,
) -> tuple[dict[str, Any] | None, dict[str, Any] | None]:
    """Normalize one GET_LINEAGE row into (table_edge, column_edge).

    Returns (None, None) for self-edges, out-of-scope endpoints, masked targets
    (``***``) and temporary objects (``*__dbt_tmp`` / ``*_tmp``). Both endpoints
    must be inside ``db_scope`` when it is non-empty. Column edges are only
    produced when SOURCE_COLUMN_NAME/TARGET_COLUMN_NAME are both present.
    """
    # GET_LINEAGE with max_distance > 1 returns transitive rows (DISTANCE 2..N).
    # Those are paths from the queried object, not direct edges; only DISTANCE=1
    # rows are real edges (every object is queried, so the graph stays complete)
    # and keeping transitives would draw "shortcut" edges that look wrong.
    raw_dist = row.get("distance")
    if raw_dist is not None and _norm(raw_dist) != "":
        try:
            if int(float(str(raw_dist))) > 1:
                return None, None
        except (TypeError, ValueError):
            pass
    src_db = _norm(row.get("source_object_database")).upper()
    src_schema = _norm(row.get("source_object_schema"))
    src_name = _norm(row.get("source_object_name"))
    tgt_db = _norm(row.get("target_object_database")).upper()
    tgt_schema = _norm(row.get("target_object_schema"))
    tgt_name = _norm(row.get("target_object_name"))
    if not all((src_db, src_schema, src_name, tgt_db, tgt_schema, tgt_name)):
        return None, None
    if src_name == "***" or tgt_name == "***" or src_schema == "***" or tgt_schema == "***":
        return None, None
    # Skip placeholder/masked names ("***" and similar) and temp instrumentation.
    clean = re.compile(r"^[A-Za-z0-9_$-]+$")
    if not all(clean.match(p) for p in (src_db, src_schema, src_name, tgt_db, tgt_schema, tgt_name)):
        return None, None
    if db_scope and (src_db not in db_scope or tgt_db not in db_scope):
        return None, None
    tmp_re = re.compile(r"(?:__dbt_tmp|_dbt_tmp|_tmp|_temp)$", re.IGNORECASE)
    if not allow_tmp and (tmp_re.search(src_name) or tmp_re.search(tgt_name)):
        return None, None
    svc = (service_name or "snowflake").strip().lower()
    src_key = f"{svc}.{src_db}.{src_schema}.{src_name}".lower()
    tgt_key = f"{svc}.{tgt_db}.{tgt_schema}.{tgt_name}".lower()
    if src_key == tgt_key:
        return None, None
    table_edge = {
        "source_asset_key": src_key,
        "target_asset_key": tgt_key,
        "edge_source": "snowflake_get_lineage",
    }
    src_col = _norm(row.get("source_column_name")).lower()
    tgt_col = _norm(row.get("target_column_name")).lower()
    column_edge = None
    if src_col and tgt_col and src_col != "***" and tgt_col != "***":
        column_edge = {
            "source_asset_key": src_key,
            "source_column": src_col,
            "target_asset_key": tgt_key,
            "target_column": tgt_col,
            "transform": "SQL",
            "edge_source": "snowflake_get_lineage",
        }
    return table_edge, column_edge


def _fetch_get_lineage(
    cur,
    object_name: str,
    object_domain: str,
    *,
    direction: str,
    max_distance: int,
) -> list[dict[str, Any]]:
    """Run one SNOWFLAKE.CORE.GET_LINEAGE call and return rows as dicts."""
    safe_name = object_name.replace("'", "''")
    safe_domain = object_domain.replace("'", "''")
    safe_dir = direction.replace("'", "''")
    dist = max(1, min(int(max_distance or DEFAULT_GET_LINEAGE_MAX_DISTANCE), 100))
    # Snowflake named arguments are case-insensitive; uppercase names match the
    # documented form and make SQL inspection unambiguous.
    sql = (
        "SELECT * FROM TABLE(SNOWFLAKE.CORE.GET_LINEAGE("
        f"OBJECT_NAME => '{safe_name}', OBJECT_DOMAIN => '{safe_domain}', "
        f"DIRECTION => '{safe_dir}', MAX_DISTANCE => {dist}))"
    )
    cur.execute(sql)
    return _rows_as_dicts(cur)


def extract_get_lineage_for_objects(
    cfg: dict[str, Any],
    objects: list[dict[str, Any]],
    service_name: str,
    warnings: list[str],
    *,
    start_index: int = 0,
    on_chunk=None,
    connection_factory=None,
    initial_table_edges: list[dict[str, Any]] | None = None,
    initial_column_edges: list[dict[str, Any]] | None = None,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]], int]:
    """Run table-level (+ optional column-level) GET_LINEAGE over objects.

    Table-level: one call per object (UPSTREAM + DOWNSTREAM). Column-level (opt-in
    via ``include_get_lineage_column``): one call per column on that column's
    column list (object_name ``DB.SCHEMA.TABLE.COLUMN``, domain COLUMN), bounded
    by ``get_lineage_max_columns`` to keep cost predictable.

    Returns (table_edges, column_edges, processed_objects). ``on_chunk(done,
    total)`` is invoked every ``GET_LINEAGE_WORKER_OBJECTS`` objects so a
    stateful run can checkpoint progress and resume from the last chunk.
    """
    include_col = _as_bool(cfg.get("include_get_lineage_column"), False)
    max_dist = _parse_int(cfg.get("get_lineage_max_distance"), DEFAULT_GET_LINEAGE_MAX_DISTANCE, 1, 100)
    workers = _parse_int(cfg.get("get_lineage_workers"), DEFAULT_GET_LINEAGE_WORKERS, 1, 32)
    max_cols = _parse_int(cfg.get("get_lineage_max_columns"), 2000, 1, 100000)
    db_scope = {str(d).strip().upper() for d in (cfg.get("databases_include") or []) if str(d).strip()}
    svc = (service_name or "snowflake").strip().lower()
    total = len(objects)
    table_edges: list[dict[str, Any]] = list(initial_table_edges or [])
    column_edges: list[dict[str, Any]] = list(initial_column_edges or [])
    seen_t: set[tuple[str, str]] = {(e.get("source_asset_key", ""), e.get("target_asset_key", "")) for e in table_edges}
    seen_c: set[tuple[str, str, str, str]] = {
        (e.get("source_asset_key", ""), e.get("source_column", ""), e.get("target_asset_key", ""), e.get("target_column", ""))
        for e in column_edges
    }
    if start_index >= total:
        return table_edges, column_edges, total

    # Build the list of GET_LINEAGE calls: one (object, TABLE) pair per object, plus
    # optionally per-column calls capped by max_cols across the whole run.
    calls: list[tuple[int, str, str]] = []
    col_calls = 0
    for idx in range(start_index, total):
        obj = objects[idx]
        base = f"{obj['database']}.{obj['schema']}.{obj['name']}"
        calls.append((idx, base, "TABLE"))
        if include_col:
            for cname in sorted(obj.get("columns") or {}):
                if col_calls >= max_cols:
                    warnings.append(
                        f"GET_LINEAGE column calls capped at {max_cols}; remaining columns skipped"
                    )
                    include_col = False
                    break
                calls.append((idx, f"{base}.{cname}", "COLUMN"))
                col_calls += 1

    done_objects = 0
    current_chunk: list[tuple[int, str, str]] = []

    def _flush_chunk(batch: list[tuple[int, str, str]]) -> list[list[dict[str, Any]]]:
        """Run the calls in parallel, each with its own cursor (thread-local conn)."""
        results: list[list[dict[str, Any]]] = [[] for _ in batch]
        if not batch:
            return results

        def _run(job_idx: int, object_name: str, domain: str) -> tuple[int, list[dict[str, Any]]]:
            conn = None
            try:
                conn = connection_factory() if connection_factory else build_connection(cfg)
                cur = conn.cursor()
                rows: list[dict[str, Any]] = []
                for direction in ("UPSTREAM", "DOWNSTREAM"):
                    rows.extend(_fetch_get_lineage(cur, object_name, domain, direction=direction, max_distance=max_dist))
                return job_idx, rows
            except Exception as exc:  # noqa: BLE001 - one bad object must not fail the run
                warnings.append(f"GET_LINEAGE failed for {object_name} ({domain}): {_sanitize_error(str(exc))}")
                return job_idx, []
            finally:
                try:
                    if conn is not None:
                        conn.close()
                except Exception:  # noqa: BLE001
                    pass

        if workers <= 1 or len(batch) == 1:
            for i, (_oid, name, dom) in enumerate(batch):
                _, rows = _run(i, name, dom)
                results[i] = rows
            return results
        from concurrent.futures import ThreadPoolExecutor, as_completed

        with ThreadPoolExecutor(max_workers=min(workers, len(batch))) as ex:
            futs = [ex.submit(_run, i, name, dom) for i, (_oid, name, dom) in enumerate(batch)]
            for fut in as_completed(futs):
                try:
                    i, rows = fut.result()
                    results[i] = rows
                except Exception as exc:  # noqa: BLE001
                    warnings.append(f"GET_LINEAGE worker failed: {_sanitize_error(str(exc))}")
        return results

    def _consume(rows_list: list[list[dict[str, Any]]]) -> None:
        for rows in rows_list:
            for r in rows:
                te, ce = _get_lineage_row_to_edge(r, service_name=svc, db_scope=db_scope)
                if te is not None:
                    k = (te["source_asset_key"], te["target_asset_key"])
                    if k not in seen_t:
                        seen_t.add(k)
                        table_edges.append(te)
                if ce is not None:
                    kc = (ce["source_asset_key"], ce["source_column"], ce["target_asset_key"], ce["target_column"])
                    if kc not in seen_c:
                        seen_c.add(kc)
                        column_edges.append(ce)

    idx_in_calls = 0
    for obj_idx in range(start_index, total):
        # Collect calls belonging to this object (1 table call + N column calls).
        obj_calls: list[tuple[int, str, str]] = []
        while idx_in_calls < len(calls) and calls[idx_in_calls][0] == obj_idx:
            obj_calls.append(calls[idx_in_calls])
            idx_in_calls += 1
        current_chunk.extend(obj_calls)
        done_objects = obj_idx + 1
        is_chunk_boundary = bool(current_chunk) and (
            len(current_chunk) >= GET_LINEAGE_WORKER_OBJECTS or obj_idx == total - 1
        )
        if is_chunk_boundary:
            _consume(_flush_chunk(current_chunk))
            current_chunk = []
            if on_chunk is not None:
                on_chunk(done_objects, total, table_edges, column_edges)
    if current_chunk:
        _consume(_flush_chunk(current_chunk))
        if on_chunk is not None:
            on_chunk(total, total, table_edges, column_edges)
    log_event(
        "get_lineage_done", "info", objects=total - start_index,
        table_edges=len(table_edges), column_edges=len(column_edges),
        include_column=include_col,
    )
    return table_edges, column_edges, done_objects


def _parse_int(value: Any, default: int, lo: int, hi: int) -> int:
    raw = value
    if raw is None or raw == "":
        return default
    try:
        v = int(raw)
    except (TypeError, ValueError):
        return default
    return max(lo, min(v, hi))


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

        # Detect secure views from SHOW VIEWS IN DATABASE (INFORMATION_SCHEMA does not expose IS_SECURE).
        secure_views: set[tuple[str, str]] = set()
        if include_views:
            try:
                cur.execute(f"SHOW VIEWS IN DATABASE {db}")
                for r in _rows_as_dicts(cur):
                    is_sec = r.get("is_secure")
                    if is_sec is True or str(is_sec or "").strip().lower() == "true":
                        secure_views.add(
                            (str(r.get("schema_name") or "").upper(), str(r.get("name") or "").upper())
                        )
            except Exception as exc:  # noqa: BLE001 - optional
                warnings.append(f"{db}: SHOW VIEWS failed (secure view detection skipped): {_sanitize_error(str(exc))}")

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
            is_secure = (schema.upper(), name.upper()) in secure_views
            objects.append(
                {
                    "database": db.upper(),
                    "schema": schema.upper(),
                    "name": name.upper(),
                    "table_type": table_type,
                    "is_secure": is_secure,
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
                    "policies": [],
                    "grants": [],
                    "semantic_view": None,
                }
            )
    return objects


# ---------------------------------------------------------------------------
# Milestone 0: Semantic Views, Policies Applied, and Security Grants
# ---------------------------------------------------------------------------

_POLICY_KINDS = {
    "MASKING_POLICY",
    "ROW_ACCESS_POLICY",
    "AGGREGATION_POLICY",
    "PROJECTION_POLICY",
    "PRIVACY_POLICY",
}

_GRANTEE_TYPES = {"ROLE", "DATABASE_ROLE", "USER", "SHARE"}


def _unquote_fqn_parts(raw: str) -> list[str]:
    """Split a Snowflake object name like '"DB"."SCH"."TBL"' or 'DB.SCH.TBL' into parts."""
    text = _norm(raw)
    if not text:
        return []
    parts = [p.strip().strip('"') for p in text.split(".") if p.strip().strip('"')]
    return parts


def parse_describe_semantic_view(
    rows: list[dict[str, Any]],
    *,
    service_name: str,
    default_db: str,
    default_schema: str,
) -> dict[str, Any]:
    """Parse DESCRIBE SEMANTIC VIEW rows into a structured semantic_view dict.

    Snowflake returns rows with columns:
      object_kind, object_name, parent_entity, property, property_value
    We group properties per (object_kind, parent_entity, object_name) defensively.
    """
    from .query_history_parser import _is_tmp_name

    svc = (service_name or "snowflake").strip().lower()
    grouped: dict[tuple[str, str, str], dict[str, Any]] = {}
    order: list[tuple[str, str, str]] = []

    for r in rows:
        kind = _norm(r.get("object_kind") or r.get("kind")).upper()
        name = _norm(r.get("object_name") or r.get("name"))
        parent = _norm(r.get("parent_entity") or r.get("parent") or "")
        prop = _norm(r.get("property")).upper()
        val = r.get("property_value")
        val_str = "" if val is None else str(val).strip()
        if not kind or not name:
            continue
        key = (kind, parent, name)
        if key not in grouped:
            grouped[key] = {"kind": kind, "parent": parent, "name": name, "props": {}}
            order.append(key)
        if prop:
            grouped[key]["props"][prop] = val_str

    logical_tables: list[dict[str, Any]] = []
    dimensions: list[dict[str, Any]] = []
    facts: list[dict[str, Any]] = []
    metrics: list[dict[str, Any]] = []
    relationships: list[dict[str, Any]] = []
    source_tables: list[str] = []
    seen_sources: set[str] = set()

    def _add_source(raw_table: str) -> str:
        parts = _unquote_fqn_parts(raw_table)
        if not parts:
            return ""
        if len(parts) >= 3:
            db, sch, tbl = parts[-3], parts[-2], parts[-1]
        elif len(parts) == 2:
            db, sch, tbl = default_db, parts[0], parts[1]
        else:
            db, sch, tbl = default_db, default_schema, parts[0]
        if not all((db, sch, tbl)) or _is_tmp_name(tbl):
            return ""
        if not all(re.fullmatch(r"[A-Za-z0-9_$-]+", p) for p in (db, sch, tbl)):
            return ""
        fqn = build_fqn(svc, db, sch, tbl)
        if fqn not in seen_sources:
            seen_sources.add(fqn)
            source_tables.append(fqn)
        return f"{db}.{sch}.{tbl}".lower()

    def _parse_list_prop(raw: str) -> list[str]:
        s = _norm(raw)
        if not s:
            return []
        if s.startswith("["):
            try:
                parsed = json.loads(s)
                if isinstance(parsed, list):
                    return [str(x).strip().strip('"').lower() for x in parsed if str(x).strip()]
            except ValueError:
                pass
        return [p.strip().strip('"').lower() for p in s.split(",") if p.strip()]

    for key in order:
        item = grouped[key]
        kind = item["kind"]
        name = item["name"]
        parent = item["parent"]
        props = item["props"]
        if kind == "TABLE":
            base_raw = (
                props.get("BASE_TABLE_NAME")
                or props.get("BASE_TABLE")
                or props.get("TABLE_NAME")
                or ""
            )
            base_db = props.get("BASE_TABLE_DATABASE_NAME") or ""
            base_sch = props.get("BASE_TABLE_SCHEMA_NAME") or ""
            if base_raw and "." not in base_raw and base_db and base_sch:
                base_raw = f"{base_db}.{base_sch}.{base_raw}"
            base_norm = _add_source(base_raw) if base_raw else ""
            logical_tables.append(
                {
                    "name": name,
                    "base_table": base_norm,
                    "primary_key": _parse_list_prop(props.get("PRIMARY_KEY") or ""),
                    "synonyms": _parse_list_prop(props.get("SYNONYMS") or ""),
                    "comment": props.get("COMMENT") or "",
                }
            )
        elif kind == "DIMENSION":
            dimensions.append(
                {
                    "name": name,
                    "table": parent,
                    "expr": props.get("EXPRESSION") or props.get("EXPR") or "",
                    "data_type": props.get("DATA_TYPE") or "",
                    "comment": props.get("COMMENT") or "",
                }
            )
        elif kind == "FACT":
            facts.append(
                {
                    "name": name,
                    "table": parent,
                    "expr": props.get("EXPRESSION") or props.get("EXPR") or "",
                    "data_type": props.get("DATA_TYPE") or "",
                    "comment": props.get("COMMENT") or "",
                }
            )
        elif kind == "METRIC":
            metrics.append(
                {
                    "name": name,
                    "table": parent,
                    "expr": props.get("EXPRESSION") or props.get("EXPR") or "",
                    "data_type": props.get("DATA_TYPE") or "",
                    "comment": props.get("COMMENT") or "",
                    "filter": props.get("FILTER") or "",
                }
            )
        elif kind == "RELATIONSHIP":
            relationships.append(
                {
                    "name": name,
                    "from_table": parent or props.get("LEFT_TABLE") or props.get("TABLE") or "",
                    "to_table": props.get("REF_TABLE_NAME") or props.get("RIGHT_TABLE") or props.get("REF_TABLE") or "",
                    "join_keys": _parse_list_prop(props.get("COLUMNS") or props.get("JOIN_KEYS") or ""),
                    "ref_keys": _parse_list_prop(props.get("REF_COLUMNS") or ""),
                }
            )

    return {
        "logical_tables": logical_tables,
        "dimensions": dimensions,
        "facts": facts,
        "metrics": metrics,
        "relationships": relationships,
        "source_tables": source_tables,
    }


def _extract_semantic_views(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    warnings: list[str],
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Extract SEMANTIC VIEW objects and source_table -> semantic_view edges."""
    if not _as_bool(cfg.get("include_semantic_views"), True):
        return [], []
    from .query_history_parser import _is_tmp_name

    schemas_exclude = cfg.get("schemas_exclude") or []
    tables_exclude = cfg.get("tables_exclude") or []
    prefix = (service_name or _norm(cfg.get("service_name")) or "snowflake").strip().lower()
    databases = _select_databases(cfg, cur)
    sv_objects: list[dict[str, Any]] = []
    sv_edges: list[dict[str, Any]] = []
    seen_edges: set[tuple[str, str]] = set()
    warned_unsupported = False

    for db in databases:
        try:
            cur.execute(f"SHOW SEMANTIC VIEWS IN DATABASE {db}")
            rows = _rows_as_dicts(cur)
        except Exception as exc:  # noqa: BLE001 - optional/edition-gated
            if not warned_unsupported:
                warnings.append(
                    f"SEMANTIC VIEWS unavailable for {db} (Snowflake version or privileges?): {_sanitize_error(str(exc))}"
                )
                warned_unsupported = True
            continue

        for r in rows:
            schema = _norm(r.get("schema_name") or r.get("schema"))
            name = _norm(r.get("name"))
            if not schema or not name:
                continue
            if schema.upper() == "INFORMATION_SCHEMA":
                continue
            if _is_tmp_name(name):
                continue
            if _matches_any(schema, schemas_exclude) or _matches_any(name, tables_exclude):
                continue
            qualified = f"{_quote_ident(db)}.{_quote_ident(schema)}.{_quote_ident(name)}"
            sv_meta: dict[str, Any] = {
                "logical_tables": [],
                "dimensions": [],
                "facts": [],
                "metrics": [],
                "relationships": [],
                "source_tables": [],
            }
            try:
                cur.execute(f"DESCRIBE SEMANTIC VIEW {qualified}")
                desc_rows = _rows_as_dicts(cur)
                sv_meta = parse_describe_semantic_view(
                    desc_rows, service_name=prefix, default_db=db.upper(), default_schema=schema.upper(),
                )
            except Exception as exc:  # noqa: BLE001 - best effort
                warnings.append(f"DESCRIBE SEMANTIC VIEW skipped for {qualified}: {_sanitize_error(str(exc))}")

            ddl_text = ""
            if _as_bool(cfg.get("include_ddl"), True):
                try:
                    cur.execute(f"SELECT GET_DDL('SEMANTIC VIEW', '{qualified}')")
                    drow = cur.fetchone()
                    ddl_text = str(drow[0]) if drow and drow[0] else ""
                except Exception as exc:  # noqa: BLE001 - best effort
                    warnings.append(f"GET_DDL skipped for semantic view {qualified}: {_sanitize_error(str(exc))}")

            # Map dimensions, facts, metrics to columns for search & Data Dictionary.
            cols: dict[str, dict[str, Any]] = {}
            ordinal = 1
            for role, items in (
                ("dimension", sv_meta.get("dimensions") or []),
                ("fact", sv_meta.get("facts") or []),
                ("metric", sv_meta.get("metrics") or []),
            ):
                for it in items:
                    cname = _norm(it.get("name")).upper()
                    if not cname:
                        continue
                    cols[cname] = {
                        "name": cname,
                        "ordinal_position": ordinal,
                        "data_type": _norm(it.get("data_type")) or role.upper(),
                        "is_nullable": None,
                        "default_value": "",
                        "comment": _norm(it.get("comment")),
                        "meta": {
                            "semantic_role": role,
                            "semantic_table": _norm(it.get("table")),
                            "semantic_expr": _norm(it.get("expr")),
                        },
                    }
                    ordinal += 1

            sv_key = build_fqn(prefix, db, schema, name)
            for src_key in sv_meta.get("source_tables") or []:
                src = _norm(src_key).lower()
                if not src or src == sv_key or (src, sv_key) in seen_edges:
                    continue
                seen_edges.add((src, sv_key))
                sv_edges.append(
                    {
                        "source_asset_key": src,
                        "target_asset_key": sv_key,
                        "edge_source": "snowflake_semantic_view",
                    }
                )

            sv_objects.append(
                {
                    "database": db.upper(),
                    "schema": schema.upper(),
                    "name": name.upper(),
                    "table_type": "SEMANTIC VIEW",
                    "asset_type": "semantic_view",
                    "is_secure": False,
                    "row_count": None,
                    "bytes": None,
                    "created_at": _iso(r.get("created_on")),
                    "last_altered_at": _iso(r.get("created_on")),
                    "comment": _norm(r.get("comment")),
                    "owner": _norm(r.get("owner")),
                    "clustering_key": "",
                    "retention_time": None,
                    "ddl": ddl_text,
                    "columns": cols,
                    "pk": [],
                    "fk": {},
                    "tags": [],
                    "policies": [],
                    "grants": [],
                    "semantic_view": sv_meta,
                }
            )
    return sv_objects, sv_edges


def _normalize_policy_kind(raw: Any) -> str:
    k = _norm(raw).upper()
    return k if k in _POLICY_KINDS else "OTHER"


def _parse_arg_columns(raw: Any) -> list[str]:
    if raw is None:
        return []
    if isinstance(raw, list):
        return [_norm(x).lower() for x in raw if _norm(x)]
    text = _norm(raw)
    if not text:
        return []
    if text.startswith("["):
        try:
            parsed = json.loads(text)
            if isinstance(parsed, list):
                return [_norm(x).lower() for x in parsed if _norm(x)]
        except ValueError:
            pass
    return [_norm(x).strip('"').lower() for x in text.split(",") if _norm(x).strip('"')]


def _policy_ref_from_row(r: dict[str, Any]) -> dict[str, Any] | None:
    p_name = _norm(r.get("policy_name"))
    if not p_name:
        return None
    p_db = _norm(r.get("policy_db"))
    p_sch = _norm(r.get("policy_schema"))
    fqn_parts = [p for p in (p_db, p_sch, p_name) if p]
    p_fqn = ".".join(fqn_parts).lower()
    p_kind = _normalize_policy_kind(r.get("policy_kind"))
    ref_col = _norm(r.get("ref_column_name")).lower() or None
    args = _parse_arg_columns(r.get("ref_arg_column_names"))
    tag_db = _norm(r.get("tag_database") or r.get("tag_db")) or None
    tag_sch = _norm(r.get("tag_schema")) or None
    tag_name = _norm(r.get("tag_name")) or None
    tag_val = _norm(r.get("tag_value")) or None
    status = _norm(r.get("policy_status")).upper() or "ACTIVE"
    return {
        "policy_name": p_name,
        "policy_db": p_db,
        "policy_schema": p_sch,
        "policy_fqn": p_fqn,
        "policy_kind": p_kind,
        "ref_column_name": ref_col,
        "ref_arg_column_names": args,
        "tag_db": tag_db,
        "tag_schema": tag_sch,
        "tag_name": tag_name,
        "tag_value": tag_val,
        "policy_status": status,
    }


def _attach_policies(cur, cfg: dict[str, Any], objects: list[dict[str, Any]], warnings: list[str]) -> bool:
    """Attach Snowflake policies applied (masking/row access/aggregation/projection/tag-based).

    Returns True when policy extraction succeeded (so stale cleanup can run safely).
    """
    if not _as_bool(cfg.get("include_policies"), True):
        return False
    from .query_history_parser import _is_tmp_name

    for o in objects:
        o.setdefault("policies", [])
    if not objects:
        return True
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    dbs = sorted({o["database"] for o in objects})
    in_list = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)

    def _add_policy(obj: dict[str, Any], ref: dict[str, Any], seen: set[tuple[str, str, str]]) -> None:
        k = (ref["policy_fqn"], ref["policy_kind"], ref.get("ref_column_name") or "")
        if k in seen:
            return
        seen.add(k)
        obj["policies"].append(ref)
        if ref["policy_kind"] == "MASKING_POLICY" and ref.get("ref_column_name"):
            col_upper = ref["ref_column_name"].upper()
            if col_upper in (obj.get("columns") or {}):
                obj["columns"][col_upper]["is_masked"] = True

    seen_per_obj: dict[tuple[str, str, str], set[tuple[str, str, str]]] = {}
    # Primary path: ACCOUNT_USAGE.POLICY_REFERENCES (fast single batch query, no %s params)
    try:
        sql = (
            "SELECT POLICY_DB, POLICY_SCHEMA, POLICY_NAME, POLICY_KIND, POLICY_STATUS, "
            "REF_DATABASE_NAME, REF_SCHEMA_NAME, REF_ENTITY_NAME, REF_ENTITY_DOMAIN, "
            "REF_COLUMN_NAME, REF_ARG_COLUMN_NAMES, TAG_DATABASE, TAG_SCHEMA, TAG_NAME "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.POLICY_REFERENCES "
            f"WHERE UPPER(REF_DATABASE_NAME) IN ({in_list}) "
            "AND UPPER(REF_ENTITY_DOMAIN) IN ('TABLE', 'VIEW', 'DYNAMIC TABLE', 'MATERIALIZED VIEW')"
        )
        cur.execute(sql)
        for r in _rows_as_dicts(cur):
            ename = _norm(r.get("ref_entity_name")).upper()
            if not ename or _is_tmp_name(ename):
                continue
            key = (
                _norm(r.get("ref_database_name")).upper(),
                _norm(r.get("ref_schema_name")).upper(),
                ename,
            )
            obj = by_key.get(key)
            if obj is None:
                continue
            ref = _policy_ref_from_row(r)
            if ref is None:
                continue
            _add_policy(obj, ref, seen_per_obj.setdefault(key, set()))
        return True
    except Exception as exc:  # noqa: BLE001 - fall back to INFORMATION_SCHEMA.POLICY_REFERENCES
        warnings.append(
            f"ACCOUNT_USAGE.POLICY_REFERENCES unavailable, trying INFORMATION_SCHEMA fallback: {_sanitize_error(str(exc))}"
        )

    # Fallback: per-object INFORMATION_SCHEMA.POLICY_REFERENCES
    ok_count = 0
    fail_count = 0
    for obj in objects:
        if _norm(obj.get("table_type")).upper() == "SEMANTIC VIEW":
            continue
        qualified = f"{_quote_ident(obj['database'])}.{_quote_ident(obj['schema'])}.{_quote_ident(obj['name'])}"
        key = (obj["database"], obj["schema"], obj["name"])
        try:
            cur.execute(
                "SELECT POLICY_DB, POLICY_SCHEMA, POLICY_NAME, POLICY_KIND, POLICY_STATUS, "
                "REF_COLUMN_NAME, REF_ARG_COLUMN_NAMES, TAG_DATABASE, TAG_SCHEMA, TAG_NAME "
                f"FROM TABLE({_quote_ident(obj['database'])}.INFORMATION_SCHEMA.POLICY_REFERENCES("
                f"REF_ENTITY_NAME => '{qualified}', REF_ENTITY_DOMAIN => 'TABLE'))"
            )
            ok_count += 1
            for r in _rows_as_dicts(cur):
                ref = _policy_ref_from_row(r)
                if ref is not None:
                    _add_policy(obj, ref, seen_per_obj.setdefault(key, set()))
        except Exception:  # noqa: BLE001
            fail_count += 1
    if fail_count > 0:
        warnings.append(
            f"INFORMATION_SCHEMA.POLICY_REFERENCES skipped for {fail_count} object(s) (privileges?)"
        )
    return ok_count > 0 and fail_count == 0


def _normalize_grantee_type(raw: Any) -> str:
    gt = _norm(raw).upper()
    if not gt:
        return "ROLE"
    return gt if gt in _GRANTEE_TYPES else "OTHER"


def _attach_grants(cur, cfg: dict[str, Any], objects: list[dict[str, Any]], warnings: list[str]) -> bool:
    """Attach Snowflake security grants (GRANTS_TO_ROLES with limited SHOW GRANTS fallback).

    Returns True when grants extraction succeeded cleanly (safe for stale cleanup).
    """
    if not _as_bool(cfg.get("include_grants"), True):
        return False
    from .query_history_parser import _is_tmp_name

    for o in objects:
        o.setdefault("grants", [])
    if not objects:
        return True
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    dbs = sorted({o["database"] for o in objects})
    in_list = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    seen_per_obj: dict[tuple[str, str, str], set[tuple[str, str, str]]] = {}

    def _add_grant(obj: dict[str, Any], key: tuple[str, str, str], grantee: str, gtype: str, priv: str, grant_opt: bool, granted_by: str | None) -> None:
        if not grantee or not priv:
            return
        seen = seen_per_obj.setdefault(key, set())
        gk = (grantee.upper(), gtype.upper(), priv.upper())
        if gk in seen:
            return
        seen.add(gk)
        obj["grants"].append(
            {
                "grantee_name": grantee.upper(),
                "grantee_type": gtype,
                "privilege": priv.upper(),
                "grant_option": bool(grant_opt),
                "granted_by": granted_by or None,
            }
        )

    # Primary path: ACCOUNT_USAGE.GRANTS_TO_ROLES (single fast batch query)
    try:
        sql = (
            "SELECT TABLE_CATALOG, TABLE_SCHEMA, NAME, GRANTED_ON, "
            "PRIVILEGE, GRANTEE_NAME, GRANTED_TO, GRANT_OPTION, GRANTED_BY "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_ROLES "
            "WHERE DELETED_ON IS NULL "
            f"AND UPPER(TABLE_CATALOG) IN ({in_list}) "
            "AND UPPER(GRANTED_ON) IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW', 'DYNAMIC TABLE', 'SEMANTIC VIEW')"
        )
        cur.execute(sql)
        for r in _rows_as_dicts(cur):
            ename = _norm(r.get("name")).upper()
            if not ename or _is_tmp_name(ename):
                continue
            key = (
                _norm(r.get("table_catalog")).upper(),
                _norm(r.get("table_schema")).upper(),
                ename,
            )
            obj = by_key.get(key)
            if obj is None:
                continue
            gopt = r.get("grant_option")
            grant_opt = gopt is True or str(gopt or "").strip().lower() == "true"
            _add_grant(
                obj,
                key,
                _norm(r.get("grantee_name")),
                _normalize_grantee_type(r.get("granted_to")),
                _norm(r.get("privilege")),
                grant_opt,
                _norm(r.get("granted_by")) or None,
            )
        return True
    except Exception as exc:  # noqa: BLE001 - fall back to bounded SHOW GRANTS
        warnings.append(
            f"ACCOUNT_USAGE.GRANTS_TO_ROLES unavailable, using limited SHOW GRANTS fallback: {_sanitize_error(str(exc))}"
        )

    max_fallback = 50
    if len(objects) > max_fallback:
        warnings.append(
            f"SHOW GRANTS fallback capped at {max_fallback} of {len(objects)} objects; grant IMPORTED PRIVILEGES on SNOWFLAKE for full grants"
        )
    ok_count = 0
    for obj in objects[:max_fallback]:
        otype = _norm(obj.get("table_type")).upper()
        if otype == "SEMANTIC VIEW":
            obj_kind = "SEMANTIC VIEW"
        elif "VIEW" in otype and "MATERIALIZED" not in otype:
            obj_kind = "VIEW"
        else:
            obj_kind = "TABLE"
        qualified = f"{_quote_ident(obj['database'])}.{_quote_ident(obj['schema'])}.{_quote_ident(obj['name'])}"
        key = (obj["database"], obj["schema"], obj["name"])
        try:
            cur.execute(f"SHOW GRANTS ON {obj_kind} {qualified}")
            ok_count += 1
            for r in _rows_as_dicts(cur):
                gopt = r.get("grant_option")
                grant_opt = gopt is True or str(gopt or "").strip().lower() == "true"
                _add_grant(
                    obj,
                    key,
                    _norm(r.get("grantee_name")),
                    _normalize_grantee_type(r.get("granted_to")),
                    _norm(r.get("privilege")),
                    grant_opt,
                    _norm(r.get("granted_by")) or None,
                )
        except Exception:  # noqa: BLE001
            pass
    return ok_count > 0 and len(objects) <= max_fallback


# ---------------------------------------------------------------------------
# Milestone 1: Safe Sample Data & Sample Queries Extraction
# ---------------------------------------------------------------------------

_SENSITIVE_TAG_KEYWORDS = ("PII", "SENSITIVITY", "CONFIDENTIAL", "RESTRICTED")
_SECRET_QUERY_RE = re.compile(r"\b(?:password|secret|token|private_key|bearer)\b", re.IGNORECASE)
_MAX_SAMPLE_ROWS_BYTES = 512 * 1024
_MAX_SAMPLE_STR_CHARS = 500
_MAX_SAMPLE_VARIANT_CHARS = 2048
_MAX_SAMPLE_QUERY_CHARS = 4096


def _is_sensitive_column(obj: dict[str, Any], col_upper: str, col_meta: dict[str, Any]) -> tuple[bool, str]:
    """Return (is_sensitive, reason) for a column based on masking policy or Snowflake tags."""
    if col_meta.get("is_masked"):
        return True, "masked_policy"
    for p in obj.get("policies") or []:
        if _norm(p.get("policy_kind")).upper() == "MASKING_POLICY" and _norm(p.get("ref_column_name")).upper() == col_upper:
            return True, "masked_policy"
    for t in obj.get("tags") or []:
        tname = _norm(t.get("tag_name")).upper()
        tval = _norm(t.get("tag_value")).upper()
        tcol = _norm(t.get("column_name")).upper()
        if tcol and tcol != col_upper:
            continue
        if any(k in tname or k in tval for k in _SENSITIVE_TAG_KEYWORDS):
            # Ignore explicit non-sensitive markers like NON_SENSITIVE / PUBLIC
            if "NON_SENSITIVE" in tval or tval == "PUBLIC":
                continue
            return True, "pii_or_restricted_tag"
    return False, ""


def _sanitize_sample_value(val: Any) -> Any:
    """Safely convert a Snowflake cell value into a bounded JSON-serializable scalar."""
    if val is None or isinstance(val, bool):
        return val
    if isinstance(val, int):
        return val
    if isinstance(val, float):
        return val
    if isinstance(val, Decimal):
        try:
            f = float(val)
            return f if str(val).count(".") <= 1 and abs(f) < 1e15 else str(val)
        except Exception:  # noqa: BLE001
            return str(val)
    if isinstance(val, datetime):
        return _iso(val)
    if isinstance(val, date):
        return val.isoformat()
    if isinstance(val, (bytes, bytearray, memoryview)):
        return f"<binary {len(val)} bytes>"
    if isinstance(val, (dict, list)):
        try:
            raw = json.dumps(val, ensure_ascii=False, default=str)
        except Exception:  # noqa: BLE001
            raw = str(val)
        if len(raw) > _MAX_SAMPLE_VARIANT_CHARS:
            return raw[:_MAX_SAMPLE_VARIANT_CHARS] + "…[truncated]"
        return val
    text = str(val)
    if len(text) > _MAX_SAMPLE_STR_CHARS:
        return text[:_MAX_SAMPLE_STR_CHARS] + "…[truncated]"
    return text


def _extract_sample_data(
    cur,
    cfg: dict[str, Any],
    objects: list[dict[str, Any]],
    warnings: list[str],
) -> tuple[int, int]:
    """Opt-in safe sampling of rows from eligible Snowflake tables/views.

    NEVER logs row contents. Returns (sampled_count, skipped_count).
    """
    if not _as_bool(cfg.get("include_sample_data"), False):
        return 0, 0
    from .query_history_parser import _is_tmp_name

    sample_rows = _parse_int(cfg.get("sample_rows"), 10, 1, 50)
    include_views = _as_bool(cfg.get("sample_include_views"), False)
    max_assets = _parse_int(cfg.get("sample_max_assets"), 100, 1, 1000)
    skip_pii = _as_bool(cfg.get("sample_skip_pii_columns"), True)
    timeout_sec = _parse_int(cfg.get("sample_timeout_seconds"), 15, 5, 60)

    allowed_types = {"BASE TABLE", "DYNAMIC TABLE"}
    if include_views:
        allowed_types.update({"VIEW", "MATERIALIZED VIEW"})

    try:
        cur.execute(f"ALTER SESSION SET STATEMENT_TIMEOUT_IN_SECONDS = {timeout_sec}")
    except Exception:  # noqa: BLE001 - best effort
        pass

    sampled = 0
    skipped = 0
    truncated_cap = False
    for obj in objects:
        tt = _norm(obj.get("table_type")).upper()
        if tt not in allowed_types or _is_tmp_name(_norm(obj.get("name"))):
            skipped += 1
            continue
        if obj.get("row_count") == 0:
            skipped += 1
            continue
        if sampled >= max_assets:
            truncated_cap = True
            skipped += 1
            continue
        cols_dict = obj.get("columns") or {}
        if not cols_dict:
            skipped += 1
            continue

        ordered_cols = sorted(
            cols_dict.keys(),
            key=lambda c: ((cols_dict[c].get("ordinal_position") or 9999), c),
        )
        select_cols: list[str] = []
        redacted_cols: list[str] = []
        col_meta_out: list[dict[str, Any]] = []
        for cname in ordered_cols:
            cinfo = cols_dict[cname]
            is_sens, reason = _is_sensitive_column(obj, cname.upper(), cinfo)
            is_redacted = bool(skip_pii and is_sens)
            if is_redacted:
                redacted_cols.append(cname.lower())
            else:
                select_cols.append(cname)
            col_meta_out.append(
                {
                    "name": cname.lower(),
                    "data_type": _norm(cinfo.get("data_type")),
                    "is_masked": bool(cinfo.get("is_masked") or reason == "masked_policy"),
                    "redacted": is_redacted,
                    "redact_reason": reason if is_redacted else "",
                }
            )

        obj_warnings: list[str] = []
        rows_out: list[dict[str, Any]] = []
        if select_cols:
            col_expr = ", ".join(f'"{_quote_ident(c)}"' for c in select_cols)
            fqn_sql = f'"{_quote_ident(obj["database"])}"."{_quote_ident(obj["schema"])}"."{_quote_ident(obj["name"])}"'
            sql = f"SELECT {col_expr} FROM {fqn_sql} LIMIT {sample_rows}"
            try:
                cur.execute(sql)
                raw_rows = cur.fetchall() or []
            except Exception as exc:  # noqa: BLE001 - privilege/timeout degrades gracefully
                err_msg = _sanitize_error(str(exc))
                if obj.get("is_secure"):
                    warnings.append(f"Sample data skipped for secure object {obj['database']}.{obj['schema']}.{obj['name']}: {err_msg}")
                else:
                    warnings.append(f"Sample data skipped for {obj['database']}.{obj['schema']}.{obj['name']}: {err_msg}")
                skipped += 1
                continue
            for raw_row in raw_rows:
                row_obj: dict[str, Any] = {}
                for idx, cname in enumerate(select_cols):
                    val = raw_row[idx] if idx < len(raw_row) else None
                    row_obj[cname.lower()] = _sanitize_sample_value(val)
                for rcol in redacted_cols:
                    row_obj[rcol] = "[REDACTED]"
                rows_out.append(row_obj)
        else:
            # Every column is redacted; do not query data at all.
            obj_warnings.append("All columns are marked sensitive/masked; values redacted without querying raw data.")

        # Enforce 512 KB cap on serialized rows JSON.
        while rows_out and len(json.dumps(rows_out, ensure_ascii=False).encode("utf-8")) > _MAX_SAMPLE_ROWS_BYTES:
            rows_out.pop()
            if not any("512 KB" in w for w in obj_warnings):
                obj_warnings.append("Sample rows truncated to stay within the 512 KB per-asset size limit.")

        obj["sample_data_included"] = True
        obj["sample_data"] = {
            "columns": col_meta_out,
            "rows": rows_out,
            "row_limit": sample_rows,
            "row_count_sampled": len(rows_out),
            "redacted_columns": sorted(set(redacted_cols)),
            "warnings": obj_warnings,
            "sampled_at": _now_iso(),
        }
        sampled += 1

    if truncated_cap:
        warnings.append(f"Sample data capped at {max_assets} assets (sample_max_assets); remaining objects skipped.")
    return sampled, skipped


def extract_dq_current_scores(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    warnings: list[str],
) -> list[dict[str, Any]]:
    """Optional opt-in reader (include_dq_scores=False default) for an external Snowflake DQ score table."""
    if not _as_bool(cfg.get("include_dq_scores"), False):
        return []
    table_ref = _norm(cfg.get("dq_score_table"))
    if not table_ref:
        return []
    parts = _unquote_fqn_parts(table_ref)
    if len(parts) < 3:
        warnings.append(f"dq_score_table {table_ref!r} must be DB.SCHEMA.TABLE; skipped")
        return []
    quoted_table = ".".join(f'"{_quote_ident(p)}"' for p in parts[-3:])
    svc = (service_name or "snowflake").strip().lower()
    try:
        cur.execute(f"SELECT * FROM {quoted_table} LIMIT 2000")
        rows = _rows_as_dicts(cur)
    except Exception as exc:  # noqa: BLE001 - optional
        warnings.append(f"DQ score table {table_ref} unavailable: {_sanitize_error(str(exc))}")
        return []

    out: list[dict[str, Any]] = []
    for r in rows:
        raw_fqn = _norm(r.get("asset_fqn") or r.get("model_fqn") or r.get("fqn"))
        if not raw_fqn:
            continue
        fqn_parts = _unquote_fqn_parts(raw_fqn)
        if len(fqn_parts) == 3:
            asset_fqn = build_fqn(svc, fqn_parts[0], fqn_parts[1], fqn_parts[2])
        elif len(fqn_parts) == 4:
            asset_fqn = ".".join(p.lower() for p in fqn_parts)
        else:
            continue
        dim = _norm(r.get("dimension")).lower() or "overall"
        st = _norm(r.get("status")).lower()
        if st not in ("pass", "warn", "fail", "error", "not_run"):
            st = "not_run"
        raw_score = r.get("score_pct")
        score_val = round(float(raw_score), 2) if isinstance(raw_score, (int, float, Decimal)) else None
        out.append(
            {
                "asset_fqn": asset_fqn,
                "data_product_code": _norm(r.get("data_product_code")) or None,
                "dimension": dim,
                "score_pct": score_val,
                "status": st,
                "tests_total": int(r.get("tests_total") or 0),
                "tests_passed": int(r.get("tests_passed") or 0),
                "tests_failed": int(r.get("tests_failed") or 0),
                "tests_warned": int(r.get("tests_warned") or 0),
                "tests_error": int(r.get("tests_error") or 0),
                "tests_skipped": int(r.get("tests_skipped") or 0),
                "tests_not_run": int(r.get("tests_not_run") or 0),
                "run_id": _norm(r.get("run_id")) or None,
                "computed_at": _iso(r.get("computed_at")) or None,
            }
        )
    return out


# ---------------------------------------------------------------------------
# Milestone 3: Snowflake Internal Marketplace / Organizational Listings
# ---------------------------------------------------------------------------


def _unquote_yaml_scalar(val: str) -> str:
    s = val.strip()
    if len(s) >= 2 and ((s[0] == '"' and s[-1] == '"') or (s[0] == "'" and s[-1] == "'")):
        return s[1:-1]
    return s


def parse_listing_manifest(raw: Any) -> dict[str, Any]:
    """Parse a Snowflake listing manifest (YAML or JSON) safely without requiring pyyaml.

    Tries ``json.loads``, then ``yaml.safe_load`` if installed, and falls back to
    an indentation-aware parser for Snowflake listing manifest sections.
    """
    if isinstance(raw, dict):
        return dict(raw)
    text = str(raw or "").strip()
    if not text:
        return {}
    if text.startswith("{"):
        try:
            obj = json.loads(text)
            if isinstance(obj, dict):
                return obj
        except ValueError:
            pass
    try:
        import yaml  # type: ignore

        loaded = yaml.safe_load(text)
        if isinstance(loaded, dict):
            return loaded
    except Exception:  # noqa: BLE001
        pass

    lines = text.splitlines()
    out: dict[str, Any] = {}
    i = 0
    n = len(lines)

    def _read_block(start_idx: int, min_indent: int) -> tuple[str, int]:
        buf: list[str] = []
        j = start_idx
        block_indent: int | None = None
        while j < n:
            ln = lines[j]
            if not ln.strip():
                buf.append("")
                j += 1
                continue
            ind = len(ln) - len(ln.lstrip(" "))
            if ind < min_indent:
                break
            if block_indent is None:
                block_indent = ind
            buf.append(ln[block_indent:] if len(ln) >= block_indent else ln.lstrip())
            j += 1
        return "\n".join(buf).strip(), j

    while i < n:
        line = lines[i]
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            i += 1
            continue
        indent = len(line) - len(line.lstrip(" "))
        if indent > 0 or ":" not in stripped:
            i += 1
            continue
        key, _, rest = stripped.partition(":")
        key = key.strip().lower()
        rest = rest.strip()
        if rest in ("|", ">", "|-", ">-"):
            val, i = _read_block(i + 1, indent + 1)
            out[key] = val
            continue
        if rest.startswith("[") and rest.endswith("]"):
            inner = rest[1:-1].strip()
            out[key] = [_unquote_yaml_scalar(p) for p in inner.split(",") if _unquote_yaml_scalar(p)] if inner else []
            i += 1
            continue
        if rest != "":
            out[key] = _unquote_yaml_scalar(rest)
            i += 1
            continue

        i += 1
        list_items: list[Any] = []
        dict_items: dict[str, Any] = {}
        is_list = False
        cur_item: dict[str, Any] | None = None
        while i < n:
            sub = lines[i]
            s_strip = sub.strip()
            if not s_strip or s_strip.startswith("#"):
                i += 1
                continue
            s_ind = len(sub) - len(sub.lstrip(" "))
            if s_ind <= indent:
                break
            if s_strip.startswith("- "):
                is_list = True
                body = s_strip[2:].strip()
                if ":" in body and not body.startswith(("'", '"')):
                    k2, _, r2 = body.partition(":")
                    k2 = k2.strip().lower()
                    r2 = r2.strip()
                    cur_item = {}
                    list_items.append(cur_item)
                    if r2 in ("|", ">", "|-", ">-"):
                        blk, i = _read_block(i + 1, s_ind + 2)
                        cur_item[k2] = blk
                        continue
                    cur_item[k2] = _unquote_yaml_scalar(r2)
                else:
                    cur_item = None
                    list_items.append(_unquote_yaml_scalar(body))
                i += 1
                continue
            if ":" in s_strip:
                k2, _, r2 = s_strip.partition(":")
                k2 = k2.strip().lower()
                r2 = r2.strip()
                target = cur_item if (is_list and cur_item is not None) else dict_items
                if r2 in ("|", ">", "|-", ">-"):
                    blk, i = _read_block(i + 1, s_ind + 1)
                    target[k2] = blk
                    continue
                if r2.startswith("[") and r2.endswith("]"):
                    inner = r2[1:-1].strip()
                    target[k2] = [_unquote_yaml_scalar(p) for p in inner.split(",") if _unquote_yaml_scalar(p)] if inner else []
                else:
                    target[k2] = _unquote_yaml_scalar(r2)
            i += 1
        out[key] = list_items if is_list else dict_items
    return out


def _to_str_list(val: Any) -> list[str]:
    if val is None:
        return []
    if isinstance(val, str):
        raw = val.strip()
        if not raw:
            return []
        if raw.startswith("["):
            try:
                val = json.loads(raw)
            except ValueError:
                return [p.strip() for p in raw.split(",") if p.strip()]
        else:
            return [p.strip() for p in raw.split(",") if p.strip()]
    if isinstance(val, list):
        out: list[str] = []
        for x in val:
            if isinstance(x, dict):
                name = _norm(x.get("name") or x.get("title") or x.get("label"))
                desc = _norm(x.get("description") or x.get("value"))
                if name and desc and desc.lower() != name.lower():
                    out.append(f"{name}: {desc}")
                elif name:
                    out.append(name)
                elif desc:
                    out.append(desc)
            else:
                s = str(x).strip()
                if s:
                    out.append(s)
        return out
    return []


def _to_json_obj(val: Any) -> dict[str, Any]:
    if isinstance(val, dict):
        return dict(val)
    if isinstance(val, str) and val.strip().startswith("{"):
        try:
            parsed = json.loads(val)
            if isinstance(parsed, dict):
                return parsed
        except ValueError:
            pass
    return {}


def _to_json_arr(val: Any) -> list[Any]:
    if isinstance(val, list):
        return list(val)
    if isinstance(val, str) and val.strip().startswith("["):
        try:
            parsed = json.loads(val)
            if isinstance(parsed, list):
                return parsed
        except ValueError:
            pass
    return []


def _extract_usage_examples(raw_source: Any) -> list[dict[str, str]]:
    """Extract usage examples / quick start queries from a manifest dict, JSON string, or list."""
    raw: Any = raw_source
    if isinstance(raw_source, dict):
        raw = raw_source.get("usage_examples") or raw_source.get("quick_start_examples") or []
    elif isinstance(raw_source, str):
        text = raw_source.strip()
        if not text:
            return []
        try:
            raw = json.loads(text)
        except ValueError:
            return []
    if not isinstance(raw, list):
        return []
    out: list[dict[str, str]] = []
    seen_sql: set[str] = set()
    for idx, item in enumerate(raw):
        if not isinstance(item, dict):
            continue
        title = _norm(item.get("title") or item.get("name")) or f"Quick Start Example #{idx + 1}"
        sql_text = _norm(item.get("query") or item.get("sql") or item.get("sql_text") or item.get("code"))
        if not sql_text:
            continue
        norm_key = " ".join(sql_text.split()).lower()
        if norm_key in seen_sql:
            continue
        seen_sql.add(norm_key)
        desc = _norm(item.get("description"))
        out.append({"title": title, "description": desc, "sql_text": sql_text})
    return out


def _parse_data_dictionary(raw: Any) -> dict[str, Any]:
    """Parse Snowflake listing data_dictionary (JSON string, dict, or list) into normalized dict."""
    if raw is None:
        return {}
    if isinstance(raw, str):
        text = raw.strip()
        if not text:
            return {}
        try:
            raw = json.loads(text)
        except ValueError:
            return {}
    if isinstance(raw, dict):
        return dict(raw)
    if isinstance(raw, list):
        return {"objects": raw}
    return {}


_DD_FETCH_MAX_BYTES = 6_000_000
_DD_EMBED_MAX_CHARS = 150_000
_DD_EMBED_MAX_OBJECTS = 300


def _fetch_presigned_json(url: str, timeout: float = 15.0, max_bytes: int = _DD_FETCH_MAX_BYTES) -> Any:
    """Best-effort GET of a presigned Snowflake JSON document (data dictionary files)."""
    import urllib.request

    if not isinstance(url, str) or not url.lower().startswith(("https://", "http://")):
        return None
    try:
        req = urllib.request.Request(url, headers={"User-Agent": "LensaData-DictionaryFetcher"})
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read(max_bytes + 1)
        if len(raw) > max_bytes:
            return None
        return json.loads(raw.decode("utf-8", "replace"))
    except Exception:  # noqa: BLE001 - best-effort external fetch
        return None


def _normalize_dictionary_object(db: str, schema: str, kind: str, obj: dict[str, Any]) -> dict[str, Any]:
    """Normalize one Snowflake data-dictionary object into the manifest shape consumed by the API."""
    cols: list[dict[str, Any]] = []
    for c in obj.get("columns") or []:
        if not isinstance(c, dict):
            continue
        name = _norm(c.get("name"))
        if not name:
            continue
        entry: dict[str, Any] = {"name": name}
        dtype = _norm(c.get("type") or c.get("data_type"))
        if dtype:
            entry["data_type"] = dtype
        cdesc = _norm(c.get("comment") or c.get("description"))
        if cdesc:
            entry["description"] = cdesc
        cols.append(entry)
    out: dict[str, Any] = {
        "database": db,
        "schema": schema,
        "name": _norm(obj.get("name")),
        "domain": kind,
        "columns": cols,
    }
    desc = _norm(obj.get("comment") or obj.get("description"))
    if desc:
        out["description"] = desc
    return out


def _load_data_dictionary_from_url(raw: Any) -> dict[str, Any]:
    """Resolve Snowflake's presigned ``data_dictionary_url`` into ``manifest.data_dictionary``.

    DESCRIBE AVAILABLE LISTING exposes a ``data_dictionary_url`` JSON (presigned S3 URLs
    for featured/dictionary/objects JSON files) instead of a ``data_dictionary`` column.
    Fetch the documents best-effort and normalize to::

        {"database": "...",
         "featured": {"database": "...", "objects": [{database, schema, name, domain, description, columns}]},
         "objects": [...]}

    Embedded size is capped so a single listing never exceeds the API body limit.
    """
    if raw is None:
        return {}
    if isinstance(raw, str):
        text = raw.strip()
        if not text:
            return {}
        try:
            raw = json.loads(text)
        except ValueError:
            return {}
    if not isinstance(raw, dict):
        return {}
    url_map = raw.get("presigned_url_map")
    if not isinstance(url_map, dict) or not url_map:
        return {}

    db_name = ""
    featured_objs: list[dict[str, Any]] = []
    other_objs: list[dict[str, Any]] = []
    seen_f: set[str] = set()
    seen_o: set[str] = set()

    def _collect(doc: Any, into: list[dict[str, Any]], seen: set[str]) -> None:
        nonlocal db_name
        if not isinstance(doc, dict):
            return
        ddoc = doc.get("dataDictionaryObjects")
        if not isinstance(ddoc, dict):
            return
        doc_db = _norm(doc.get("database"))
        if doc_db and not db_name:
            db_name = doc_db
        for schema, kinds in ddoc.items():
            if not isinstance(kinds, dict):
                continue
            for kind, arr in kinds.items():
                if not isinstance(arr, list):
                    continue
                for obj in arr:
                    if not isinstance(obj, dict) or not _norm(obj.get("name")):
                        continue
                    key = f"{doc_db}|{schema}|{_norm(obj.get('name'))}".lower()
                    if key in seen or key in seen_o or key in seen_f:
                        continue
                    seen.add(key)
                    into.append(_normalize_dictionary_object(doc_db, _norm(schema), _norm(kind).replace("_", " ").upper(), obj))

    keys = sorted(str(k) for k in url_map.keys())

    def _fetch_key(key: str) -> Any:
        url = url_map.get(key)
        return _fetch_presigned_json(url) if isinstance(url, str) else None

    # Featured dictionary objects first (small file, always injected).
    for k in keys:
        if k.lower().endswith("featured.json"):
            _collect(_fetch_key(k), featured_objs, seen_f)

    # Prefer file order declared by the objects.json index, then remaining dictionary files.
    ordered_other: list[str] = []
    for k in keys:
        if not k.lower().endswith("objects.json"):
            continue
        idx_doc = _fetch_key(k)
        names = idx_doc.get("objectNames") if isinstance(idx_doc, dict) else None
        if isinstance(names, dict):
            for kinds in names.values():
                if not isinstance(kinds, dict):
                    continue
                for arr in kinds.values():
                    if not isinstance(arr, list):
                        continue
                    for o in arr:
                        fn = _norm(o.get("fileName")) if isinstance(o, dict) else ""
                        if not fn:
                            continue
                        for dk in keys:
                            if dk.split("/")[-1] == fn and dk not in ordered_other:
                                ordered_other.append(dk)
    for k in keys:
        low = k.lower()
        if low.endswith("dictionary") or "dictionary_" in low or "dictionary" in low.split("/")[-1]:
            if not low.endswith("featured.json") and not low.endswith("objects.json") and k not in ordered_other:
                ordered_other.append(k)

    for k in ordered_other:
        if len(other_objs) >= _DD_EMBED_MAX_OBJECTS:
            break
        _collect(_fetch_key(k), other_objs, seen_o)
        if len(other_objs) > _DD_EMBED_MAX_OBJECTS:
            del other_objs[_DD_EMBED_MAX_OBJECTS:]

    result: dict[str, Any] = {}
    if db_name:
        result["database"] = db_name
    if featured_objs:
        result["featured"] = {"database": db_name, "objects": featured_objs}
    if other_objs:
        result["objects"] = other_objs
    if not result:
        return {}

    # Enforce serialized size budget so a single listing never blows the API body limit.
    while len(json.dumps(result, ensure_ascii=False)) > _DD_EMBED_MAX_CHARS:
        if other_objs:
            del other_objs[-max(1, len(other_objs) // 4):]
            if other_objs:
                result["objects"] = other_objs
            else:
                result.pop("objects", None)
        elif featured_objs:
            del featured_objs[-max(1, len(featured_objs) // 4):]
            if featured_objs:
                result["featured"] = {"database": db_name, "objects": featured_objs}
            else:
                result.pop("featured", None)
        else:
            break
    return result


def _extract_dd_member_keys(data_dict: dict[str, Any], service_name: str) -> list[str]:
    """Extract 4-segment lowercase FQNs declared inside Snowflake listing data_dictionary."""
    from .query_history_parser import _is_tmp_name

    if not isinstance(data_dict, dict) or not data_dict:
        return []
    svc = (service_name or "snowflake").strip().lower()
    keys: list[str] = []
    seen: set[str] = set()

    def _collect(objs: Any, default_db: str) -> None:
        if not isinstance(objs, list):
            return
        for obj in objs:
            if not isinstance(obj, dict):
                continue
            db = _norm(obj.get("database") or obj.get("database_name") or default_db)
            sch = _norm(obj.get("schema") or obj.get("schema_name"))
            name = _norm(obj.get("name") or obj.get("object_name") or obj.get("table_name"))
            if not (db and sch and name):
                parts = _unquote_fqn_parts(_norm(obj.get("fqn") or obj.get("full_name") or obj.get("name")))
                if len(parts) >= 3:
                    db, sch, name = parts[-3], parts[-2], parts[-1]
            if db and sch and name and not _is_tmp_name(name):
                fqn = build_fqn(svc, db, sch, name)
                if fqn not in seen:
                    seen.add(fqn)
                    keys.append(fqn)

    featured = data_dict.get("featured")
    if isinstance(featured, dict):
        _collect(featured.get("objects"), _norm(featured.get("database") or featured.get("database_name")))
    _collect(data_dict.get("objects"), _norm(data_dict.get("database") or data_dict.get("database_name")))
    return keys


def _resolve_share_member_keys(
    cur,
    *,
    service_name: str,
    share_name: str,
    provider_account: str,
    imported_database: str,
    is_consumer: bool,
    objects: list[dict[str, Any]],
) -> list[str]:
    """Resolve member catalog asset keys (4-seg lowercase FQNs) for a Snowflake Share."""
    from .query_history_parser import _is_tmp_name

    svc = (service_name or "snowflake").strip().lower()
    keys: list[str] = []
    seen: set[str] = set()
    allowed_kinds = {"TABLE", "VIEW", "MATERIALIZED VIEW", "DYNAMIC TABLE", "SEMANTIC VIEW"}

    def _add_fqn(db: str, sch: str, tbl: str) -> None:
        if not db or not sch or not tbl or _is_tmp_name(tbl):
            return
        fqn = build_fqn(svc, db, sch, tbl)
        if fqn not in seen:
            seen.add(fqn)
            keys.append(fqn)

    def _add_from_account_usage_share_grants() -> None:
        """Fallback when SHOW GRANTS TO SHARE / DESC SHARE is not authorized for this role.

        SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_SHARES exposes the objects granted to a share
        for the whole account (requires IMPORTED PRIVILEGES on SNOWFLAKE).
        """
        if not share_name:
            return
        safe_share = share_name.replace("'", "''")
        try:
            cur.execute(
                "SELECT GRANTED_ON, OBJECT_NAME, OBJECT_DATABASE, OBJECT_SCHEMA "
                "FROM SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_SHARES "
                f"WHERE SHARE_NAME = '{safe_share}' AND DELETED_ON IS NULL"
            )
            for r in _rows_as_dicts(cur):
                kind = _norm(r.get("granted_on")).upper().replace("_", " ")
                if kind not in allowed_kinds:
                    continue
                _add_fqn(
                    _norm(r.get("object_database")),
                    _norm(r.get("object_schema")),
                    _norm(r.get("object_name")),
                )
        except Exception:  # noqa: BLE001 - best-effort fallback
            pass

    if is_consumer:
        # Prefer the share's granted objects: for intra-account internal listings the
        # provider database is also the local catalog database, so matching every
        # object in ``imported_database`` would over-capture unrelated assets.
        if share_name:
            target = f"{provider_account}.{share_name}" if provider_account and "." not in share_name else share_name
            try:
                cur.execute(f"DESC SHARE {target}")
                for r in _rows_as_dicts(cur):
                    kind = _norm(r.get("kind")).upper()
                    if kind not in allowed_kinds:
                        continue
                    parts = _unquote_fqn_parts(str(r.get("name") or ""))
                    if len(parts) >= 3:
                        _add_fqn(parts[-3], parts[-2], parts[-1])
            except Exception:  # noqa: BLE001
                pass
            if not keys:
                _add_from_account_usage_share_grants()
        if not keys:
            imp_db = _norm(imported_database).upper()
            if imp_db:
                for o in objects:
                    if _norm(o.get("database")).upper() == imp_db:
                        _add_fqn(o["database"], o["schema"], o["name"])
        return keys

    if share_name:
        try:
            cur.execute(f"SHOW GRANTS TO SHARE {_quote_ident(share_name)}")
            for r in _rows_as_dicts(cur):
                granted_on = _norm(r.get("granted_on")).upper()
                if granted_on not in allowed_kinds:
                    continue
                parts = _unquote_fqn_parts(str(r.get("name") or ""))
                if len(parts) >= 3:
                    _add_fqn(parts[-3], parts[-2], parts[-1])
        except Exception:  # noqa: BLE001
            pass
        if not keys:
            _add_from_account_usage_share_grants()
    return keys


def _extract_marketplace_listings(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    objects: list[dict[str, Any]],
    warnings: list[str],
) -> list[dict[str, Any]]:
    """Extract Snowflake Internal Marketplace / Organizational Listings (and opt-in tag fallback)."""
    if not _as_bool(cfg.get("include_marketplace_listings"), True):
        return []
    svc = (service_name or "snowflake").strip().lower()
    listings_by_global: dict[str, dict[str, Any]] = {}

    def _merge_listing(gname: str, patch: dict[str, Any]) -> dict[str, Any]:
        key = gname.strip().upper()
        cur_rec = listings_by_global.setdefault(
            key,
            {
                "global_name": gname.strip(),
                "listing_name": gname.strip(),
                "title": gname.strip(),
                "source_system": "snowflake_marketplace",
                "subtitle": "",
                "description": "",
                "state": "PUBLISHED",
                "distribution": "ORGANIZATION",
                "owner_name": None,
                "approver_contact": None,
                "support_contact": None,
                "share_name": None,
                "provider_account": "",
                "imported_database": "",
                "is_consumer": False,
                "categories": [],
                "business_needs": [],
                "data_attributes": {},
                "target_accounts": [],
                "manifest": {},
                "visibility": "public",
                "published_on": None,
                "source_updated_at": None,
                "member_asset_keys": [],
                "usage_examples": [],
            },
        )
        for k, v in patch.items():
            if v is None:
                continue
            if isinstance(v, str) and not v.strip():
                continue
            if isinstance(v, (list, dict)) and not v:
                continue
            cur_rec[k] = v
        return cur_rec

    def _apply_describe_row(rec: dict[str, Any], row: dict[str, Any]) -> None:
        manifest_raw = row.get("manifest_yaml") or row.get("manifest")
        manifest = parse_listing_manifest(manifest_raw)
        merged_manifest = dict(rec.get("manifest") or {})
        if manifest:
            merged_manifest.update(manifest)

        # Parse top-level data_dictionary (DESCRIBE AVAILABLE LISTING) or manifest.data_dictionary (DESCRIBE LISTING).
        dd_top = _parse_data_dictionary(row.get("data_dictionary"))
        dd_man = _parse_data_dictionary(manifest.get("data_dictionary"))
        dd = dd_top or dd_man
        if not dd and row.get("data_dictionary_url"):
            dd = _load_data_dictionary_from_url(row.get("data_dictionary_url"))
        if dd:
            merged_manifest["data_dictionary"] = dd
        if merged_manifest:
            rec["manifest"] = merged_manifest

        title = _norm(row.get("title") or manifest.get("title"))
        subtitle = _norm(row.get("subtitle") or manifest.get("subtitle"))
        desc = _norm(row.get("description") or row.get("overview") or manifest.get("description"))
        state = _norm(row.get("state")).upper()
        dist = _norm(
            row.get("distribution")
            or (manifest.get("organization_profile") if isinstance(manifest.get("organization_profile"), str) else "")
        ).upper()
        owner = (
            _norm(
                row.get("owner")
                or row.get("provider_name")
                or row.get("organization_profile_name")
                or row.get("profile")
                or manifest.get("owner")
            )
            or None
        )
        approver = _norm(row.get("approver_contact") or manifest.get("approver_contact")) or None
        support = _norm(row.get("support_contact") or row.get("contact_email") or manifest.get("support_contact")) or None
        share = _norm(row.get("share") or row.get("share_name") or manifest.get("share")) or None
        provider_acct = _norm(row.get("provider_account") or row.get("account"))
        imp_db = _norm(row.get("database_name") or row.get("imported_database") or row.get("mounted_database"))
        cats = _to_str_list(row.get("categories") or manifest.get("categories"))
        needs = _to_str_list(row.get("business_needs") or manifest.get("business_needs"))

        attrs = dict(rec.get("data_attributes") or {})
        attrs.update(_to_json_obj(manifest.get("data_attributes")))
        attrs.update(_to_json_obj(row.get("data_attributes")))
        custom_attrs = _to_json_obj(row.get("custom_attributes"))
        if custom_attrs:
            attrs.update(custom_attrs)
        for extra_k in ("regions", "profile", "organization_profile_name", "is_imported", "is_mountless_queryable", "is_by_request", "is_targeted", "unified_listing_locator"):
            if row.get(extra_k) not in (None, "", "[]", "{}"):
                attrs.setdefault(extra_k, row.get(extra_k))

        targets = _to_json_arr(row.get("target_accounts") or row.get("detailed_target_accounts") or manifest.get("target_accounts"))

        # Usage examples / Quick Start Examples: check BOTH top-level column (DESCRIBE AVAILABLE LISTING) AND manifest_yaml (DESCRIBE LISTING)!
        examples: list[dict[str, str]] = []
        seen_ex: set[str] = set()
        for src in (
            rec.get("usage_examples"),
            _extract_usage_examples(row.get("usage_examples")),
            _extract_usage_examples(row.get("quick_start_examples")),
            _extract_usage_examples(manifest),
        ):
            for ex in src or []:
                k = " ".join(str(ex.get("sql_text") or "").split()).lower()
                if k and k not in seen_ex:
                    seen_ex.add(k)
                    examples.append(ex)

        pub_on = (
            _iso(row.get("published_on"))
            or _iso(row.get("last_published_on"))
            or _iso(row.get("first_published_on"))
            or None
        )
        upd_on = _iso(row.get("updated_on") or row.get("last_altered")) or None

        non_empty_keys = sorted(k for k, v in row.items() if v not in (None, "", "[]", "{}"))
        log_event(
            "marketplace_listing_described",
            "debug",
            global_name=rec["global_name"],
            state=state or rec["state"],
            distribution=dist or rec["distribution"],
            columns_present=non_empty_keys,
            usage_examples=len(examples),
            has_data_dictionary=bool(dd),
        )

        _merge_listing(
            rec["global_name"],
            {
                "listing_name": _norm(row.get("name")) or rec["listing_name"],
                "title": title,
                "subtitle": subtitle,
                "description": desc,
                "state": state,
                "distribution": dist or rec["distribution"],
                "owner_name": owner,
                "approver_contact": approver,
                "support_contact": support,
                "share_name": share,
                "provider_account": provider_acct,
                "imported_database": imp_db,
                "categories": cats,
                "business_needs": needs,
                "data_attributes": attrs,
                "target_accounts": targets,
                "published_on": pub_on,
                "source_updated_at": upd_on,
                "usage_examples": examples,
            },
        )

    def _ingest_available_rows(rows: list[dict[str, Any]], mode: str) -> int:
        added = 0
        for r in rows:
            gname = _norm(r.get("global_name") or r.get("name"))
            if not gname:
                continue
            dist = _norm(r.get("distribution")).upper()
            is_org = _as_bool(r.get("is_organization"), False)
            is_targeted = _as_bool(r.get("is_targeted"), False)
            # For IS_IMPORTED, skip public third-party Marketplace listings (EXTERNAL & not targeted/org).
            if mode == "imported" and dist == "EXTERNAL" and not is_targeted and not is_org:
                continue
            rec = _merge_listing(
                gname,
                {
                    "listing_name": _norm(r.get("name")) or gname,
                    "title": _norm(r.get("title")) or _norm(r.get("name")) or gname,
                    "subtitle": _norm(r.get("subtitle")),
                    "state": _norm(r.get("state")).upper() or "PUBLISHED",
                    "distribution": dist or ("ORGANIZATION" if mode == "organization" else "INTERNAL"),
                    "owner_name": _norm(r.get("provider_name") or r.get("owner") or r.get("profile")) or None,
                    "share_name": _norm(r.get("share") or r.get("share_name")) or None,
                    "provider_account": _norm(r.get("provider_account")),
                    "imported_database": _norm(r.get("database_name") or r.get("imported_database")),
                    "is_consumer": True,
                    "published_on": _iso(r.get("published_on") or r.get("last_published_on") or r.get("first_published_on")) or None,
                },
            )
            added += 1
            try:
                cur.execute(f"DESCRIBE AVAILABLE LISTING {_quote_ident(gname)}")
                for dr in _rows_as_dicts(cur):
                    _apply_describe_row(rec, dr)
            except Exception as exc:  # noqa: BLE001
                warnings.append(f"DESCRIBE AVAILABLE LISTING {gname} skipped: {_sanitize_error(str(exc))}")
        return added

    # 1a. Consumer side — Internal Marketplace (Organizational Listings)
    avail_org_n = 0
    try:
        cur.execute("SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE")
        avail_org_n = _ingest_available_rows(_rows_as_dicts(cur), "organization")
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"SHOW AVAILABLE LISTINGS IS_ORGANIZATION unavailable: {_sanitize_error(str(exc))}")

    # 1b. Consumer side — Internal Sharing (privately/internally shared listings)
    avail_shared_n = 0
    try:
        cur.execute("SHOW AVAILABLE LISTINGS IS_SHARED_WITH_ME = TRUE")
        avail_shared_n = _ingest_available_rows(_rows_as_dicts(cur), "shared_with_me")
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"SHOW AVAILABLE LISTINGS IS_SHARED_WITH_ME unavailable: {_sanitize_error(str(exc))}")

    # 1c. Consumer side — Already-imported internal listings (captures mounted database_name)
    avail_imported_n = 0
    try:
        cur.execute("SHOW AVAILABLE LISTINGS IS_IMPORTED = TRUE")
        avail_imported_n = _ingest_available_rows(_rows_as_dicts(cur), "imported")
    except Exception:  # noqa: BLE001 - optional enrichment
        pass

    # 2. Provider side: SHOW LISTINGS (Internal Marketplace + Internal Sharing + Provider Studio listings)
    prov_n = 0
    try:
        cur.execute("SHOW LISTINGS")
        prov_rows = _rows_as_dicts(cur)
        for r in prov_rows:
            gname = _norm(r.get("global_name") or r.get("name"))
            lname = _norm(r.get("name")) or gname
            if not gname:
                continue
            dist = _norm(r.get("distribution")).upper()
            st = _norm(r.get("state")).upper()
            # Keep all internal / organizational / private listings (Snowflake uses 'INTERNAL' for internal sharing/marketplace).
            if dist == "EXTERNAL" and st != "PUBLISHED":
                continue
            rec = _merge_listing(
                gname,
                {
                    "listing_name": lname,
                    "title": _norm(r.get("title")) or lname,
                    "subtitle": _norm(r.get("subtitle")),
                    "state": st or "PUBLISHED",
                    "distribution": dist or "INTERNAL",
                    "owner_name": _norm(r.get("owner") or r.get("profile")) or None,
                    "share_name": _norm(r.get("share") or r.get("share_name")) or None,
                    "is_consumer": False,
                    "published_on": _iso(r.get("published_on") or r.get("last_published_on") or r.get("first_published_on")) or None,
                    "source_updated_at": _iso(r.get("updated_on")) or None,
                },
            )
            prov_n += 1
            try:
                cur.execute(f"DESCRIBE LISTING {_quote_ident(lname)}")
                for dr in _rows_as_dicts(cur):
                    _apply_describe_row(rec, dr)
            except Exception as exc:  # noqa: BLE001
                warnings.append(f"DESCRIBE LISTING {lname} skipped: {_sanitize_error(str(exc))}")
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"SHOW LISTINGS unavailable: {_sanitize_error(str(exc))}")

    log_event(
        "marketplace_discovery_counts",
        "info",
        avail_org=avail_org_n,
        avail_shared=avail_shared_n,
        avail_imported=avail_imported_n,
        provider_listings=prov_n,
        total_unique=len(listings_by_global),
    )

    # 3. Enrichment from <db>.INFORMATION_SCHEMA.LISTINGS & optional ORGANIZATION_USAGE.LISTINGS
    first_db = next((str(d).strip() for d in (cfg.get("databases_include") or []) if str(d).strip()), "")
    if not first_db and objects:
        first_db = _norm(objects[0].get("database"))
    info_schema_tbl = f"{_quote_ident(first_db)}.INFORMATION_SCHEMA.LISTINGS" if first_db else "INFORMATION_SCHEMA.LISTINGS"
    try:
        cur.execute(
            "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, CREATED_ON, PUBLISHED_ON "
            f"FROM {info_schema_tbl}"
        )
        for r in _rows_as_dicts(cur):
            gname = _norm(r.get("global_name") or r.get("name"))
            if not gname:
                continue
            dist = _norm(r.get("distribution")).upper()
            if dist == "EXTERNAL":
                continue
            _merge_listing(
                gname,
                {
                    "listing_name": _norm(r.get("name")) or gname,
                    "title": _norm(r.get("title")),
                    "state": _norm(r.get("state")).upper(),
                    "distribution": dist or "INTERNAL",
                    "published_on": _iso(r.get("published_on")) or None,
                },
            )
    except Exception:  # noqa: BLE001
        pass

    if _as_bool(cfg.get("include_org_usage_listings"), True):
        try:
            cur.execute(
                "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, PUBLISHED_ON "
                "FROM SNOWFLAKE.ORGANIZATION_USAGE.LISTINGS"
            )
            for r in _rows_as_dicts(cur):
                gname = _norm(r.get("global_name") or r.get("name"))
                if not gname:
                    continue
                _merge_listing(
                    gname,
                    {
                        "listing_name": _norm(r.get("name")) or gname,
                        "title": _norm(r.get("title")),
                        "state": _norm(r.get("state")).upper(),
                        "distribution": _norm(r.get("distribution")).upper() or "ORGANIZATION",
                        "published_on": _iso(r.get("published_on")) or None,
                    },
                )
        except Exception as exc:  # noqa: BLE001
            warnings.append(f"ORGANIZATION_USAGE.LISTINGS unavailable: {_sanitize_error(str(exc))}")

    # 3a. SNOWFLAKE.ACCOUNT_USAGE.LISTINGS: publisher/administrator view.
    # SHOW LISTINGS returns rows only for the current role's owned listings, while
    # ACCOUNT_USAGE.LISTINGS exposes every listing in the account (requires IMPORTED
    # PRIVILEGES on SNOWFLAKE). This is what surfaces Internal Sharing listings
    # published by another role (e.g. Provider Studio listing/internal) that never
    # appear in SHOW AVAILABLE LISTINGS for the ingestion role.
    try:
        cur.execute(
            "SELECT GLOBAL_NAME, NAME, TITLE, SUBTITLE, DESCRIPTION, STATE, DISTRIBUTION, "
            "SHARE, OWNER, PUBLISHED_ON, UPDATED_ON, DELETED_ON, DATA_ATTRIBUTES, CATEGORIES, TARGETS "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.LISTINGS"
        )
        for r in _rows_as_dicts(cur):
            gname = _norm(r.get("global_name") or r.get("name"))
            if not gname:
                continue
            if r.get("deleted_on") not in (None, "", "None"):
                continue
            state = _norm(r.get("state")).upper()
            dist = _norm(r.get("distribution")).upper()
            if dist == "EXTERNAL":
                continue
            targets = _to_json_obj(r.get("targets"))
            _merge_listing(
                gname,
                {
                    "listing_name": _norm(r.get("name")) or gname,
                    "title": _norm(r.get("title")) or gname,
                    "subtitle": _norm(r.get("subtitle")),
                    "description": _norm(r.get("description")),
                    "state": state or "PUBLISHED",
                    "distribution": dist or "ORGANIZATION",
                    "owner_name": _norm(r.get("owner")) or None,
                    "share_name": _norm(r.get("share")) or None,
                    "published_on": _iso(r.get("published_on")) or None,
                    "source_updated_at": _iso(r.get("updated_on")) or None,
                    "data_attributes": _to_json_obj(r.get("data_attributes")),
                    "categories": _to_str_list(r.get("categories")),
                    "target_accounts": targets.get("discovery", {}).get("accounts") if isinstance(targets.get("discovery"), dict) else [],
                },
            )
            # The listing exists in this account's ACCOUNT_USAGE: try DESCRIBE AVAILABLE
            # LISTING for description/usage_examples/data_dictionary_url. Unauthorized
            # for listings owned by other roles: best-effort, no warning spam.
            try:
                cur.execute(f"DESCRIBE AVAILABLE LISTING {_quote_ident(gname)}")
                for dr in _rows_as_dicts(cur):
                    _apply_describe_row(listings_by_global[gname.upper()], dr)
            except Exception:  # noqa: BLE001 - optional enrichment
                pass
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"ACCOUNT_USAGE.LISTINGS unavailable: {_sanitize_error(str(exc))}")

    # 3b. Map local mounted share databases via SHOW SHARES (best-effort) to resolve inbound share databases.
    share_to_db: dict[str, str] = {}
    listing_to_db: dict[str, str] = {}
    share_provider: dict[str, str] = {}
    try:
        cur.execute("SHOW SHARES")
        for r in _rows_as_dicts(cur):
            sname = _norm(r.get("name")).upper()
            dbname = _norm(r.get("database_name")).upper()
            lglobal = _norm(r.get("listing_global_name")).upper()
            if sname and dbname:
                share_to_db[sname] = dbname
                if "." in sname:
                    share_to_db[sname.rsplit(".", 1)[-1]] = dbname
            if lglobal and dbname:
                listing_to_db[lglobal] = dbname
    except Exception:  # noqa: BLE001 - optional
        pass
    try:
        cur.execute(
            "SELECT NAME, DATABASE_NAME, LISTING_GLOBAL_NAME, TARGET_ACCOUNTS "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.SHARES WHERE DELETED_ON IS NULL"
        )
        for r in _rows_as_dicts(cur):
            sname = _norm(r.get("name")).upper()
            dbname = _norm(r.get("database_name")).upper()
            lglobal = _norm(r.get("listing_global_name")).upper()
            if sname and dbname:
                share_to_db.setdefault(sname, dbname)
            if lglobal and dbname:
                listing_to_db.setdefault(lglobal, dbname)
    except Exception:  # noqa: BLE001 - optional
        pass

    # 4. Resolve member assets + visibility for every listing
    final_listings: list[dict[str, Any]] = []
    for rec in listings_by_global.values():
        imp_db = _norm(rec.get("imported_database"))
        if not imp_db:
            imp_db = listing_to_db.get(rec["global_name"].upper(), "")
        if not imp_db and rec.get("share_name"):
            imp_db = share_to_db.get(_norm(rec.get("share_name")).upper(), "")
        member_keys = _resolve_share_member_keys(
            cur,
            service_name=svc,
            share_name=_norm(rec.get("share_name")),
            provider_account=_norm(rec.get("provider_account")),
            imported_database=imp_db,
            is_consumer=bool(rec.get("is_consumer")),
            objects=objects,
        )
        manifest = rec.get("manifest") or {}
        # Also include member FQN candidates declared in Snowflake's data_dictionary or usage_examples SQL.
        dd_keys = _extract_dd_member_keys(manifest.get("data_dictionary") or {}, svc)
        seen_mk = set(member_keys)
        for dk in dd_keys:
            if dk not in seen_mk:
                seen_mk.add(dk)
                member_keys.append(dk)
        if not member_keys:
            for ex in rec.get("usage_examples") or []:
                sql_text = _norm(ex.get("sql_text"))
                if not sql_text:
                    continue
                try:
                    parsed_ex = sqlglot.parse_one(sql_text, read="snowflake")
                    ctes = {c.alias_or_name.upper() for c in parsed_ex.find_all(exp.CTE)}
                    for tbl in parsed_ex.find_all(exp.Table):
                        tdb = _norm(tbl.catalog)
                        tsch = _norm(tbl.db)
                        tname = _norm(tbl.name)
                        if tdb and tsch and tname and tname.upper() not in ctes:
                            fk = build_fqn(svc, tdb, tsch, tname)
                            if fk not in seen_mk:
                                seen_mk.add(fk)
                                member_keys.append(fk)
                except Exception:  # noqa: BLE001
                    continue

        dist = _norm(rec.get("distribution")).upper() or "ORGANIZATION"
        vis = _norm(manifest.get("visibility")).lower()
        if vis not in ("public", "internal", "restricted"):
            if dist in ("ORGANIZATION", "INTERNAL"):
                vis = "public"
            elif rec.get("target_accounts"):
                vis = "restricted"
            else:
                vis = "internal"
        final_listings.append(
            {
                "global_name": rec["global_name"],
                "listing_name": rec["listing_name"],
                "title": rec["title"] or rec["listing_name"],
                "source_system": "snowflake_marketplace",
                "subtitle": rec["subtitle"],
                "description": rec["description"],
                "state": rec["state"] or "PUBLISHED",
                "distribution": dist,
                "owner_name": rec["owner_name"],
                "approver_contact": rec["approver_contact"],
                "support_contact": rec["support_contact"],
                "share_name": rec["share_name"],
                "categories": rec["categories"],
                "business_needs": rec["business_needs"],
                "data_attributes": rec["data_attributes"],
                "target_accounts": rec["target_accounts"],
                "manifest": manifest,
                "visibility": vis,
                "published_on": rec["published_on"],
                "source_updated_at": rec["source_updated_at"],
                "member_asset_keys": member_keys,
                "usage_examples": rec["usage_examples"],
            }
        )

    # 5. Optional opt-in fallback ONLY when Organizational Listings returned empty
    if not final_listings and _as_bool(cfg.get("fallback_tag_data_product"), False):
        by_tag: dict[str, list[dict[str, Any]]] = {}
        for o in objects:
            for t in o.get("tags") or []:
                tname = _norm(t.get("tag_name")).upper()
                tval = _norm(t.get("tag_value"))
                if tname == "TAG_DATA_PRODUCT" and tval:
                    by_tag.setdefault(tval, []).append(o)
        if by_tag:
            warnings.append(
                "No Snowflake Organizational Listings found; generated virtual listings from Snowflake TAG_DATA_PRODUCT fallback."
            )
            for tag_val in sorted(by_tag.keys()):
                objs = by_tag[tag_val]
                members = sorted({build_fqn(svc, o["database"], o["schema"], o["name"]) for o in objs})
                final_listings.append(
                    {
                        "global_name": f"tag:{svc}:{tag_val}".lower(),
                        "listing_name": tag_val,
                        "title": tag_val.replace("_", " ").replace("-", " ").title(),
                        "source_system": "snowflake_tag_fallback",
                        "subtitle": f"Grouped via Snowflake TAG_DATA_PRODUCT={tag_val}",
                        "description": f"Curated Snowflake objects tagged with TAG_DATA_PRODUCT = '{tag_val}'.",
                        "state": "PUBLISHED",
                        "distribution": "ORGANIZATION",
                        "owner_name": None,
                        "approver_contact": None,
                        "support_contact": None,
                        "share_name": None,
                        "categories": [],
                        "business_needs": [],
                        "data_attributes": {"tag_name": "TAG_DATA_PRODUCT", "tag_value": tag_val},
                        "target_accounts": [],
                        "manifest": {},
                        "visibility": "public",
                        "published_on": None,
                        "source_updated_at": _now_iso(),
                        "member_asset_keys": members,
                        "usage_examples": [],
                    }
                )

    return final_listings


def _extract_sample_queries(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    objects: list[dict[str, Any]],
    warnings: list[str],
) -> tuple[int, int]:
    """Extract top popular SELECT queries per asset (SQL pushdown in Snowflake) + starter fallback.

    Returns (assets_with_history, starter_generated).
    """
    if not _as_bool(cfg.get("include_sample_queries"), True):
        return 0, 0
    from .query_history_parser import _is_tmp_name

    if not objects:
        return 0, 0
    lookback = _parse_int(cfg.get("query_history_lookback_hours"), 24, 1, 720)
    per_asset = _parse_int(cfg.get("sample_queries_per_asset"), 5, 1, 20)
    sql_limit = _parse_int(cfg.get("sample_queries_sql_limit"), 1000, 50, 5000)

    dbs = sorted({o["database"] for o in objects})
    in_list = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    history_rows: list[dict[str, Any]] = []
    if dbs:
        # All literals inlined (no %s params mixed with LIKE '%...%').
        sql = (
            "WITH filtered AS ("
            "  SELECT"
            "    COALESCE(TO_VARCHAR(QUERY_PARAMETERIZED_HASH), MD5(TRIM(QUERY_TEXT))) AS shape_hash,"
            "    QUERY_TEXT,"
            "    TOTAL_ELAPSED_TIME,"
            "    START_TIME"
            "  FROM SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY"
            "  WHERE EXECUTION_STATUS = 'SUCCESS'"
            "    AND QUERY_TYPE = 'SELECT'"
            f"    AND START_TIME >= DATEADD('hour', -{lookback}, CURRENT_TIMESTAMP())"
            f"    AND UPPER(DATABASE_NAME) IN ({in_list})"
            "    AND QUERY_TEXT IS NOT NULL"
            "    AND LENGTH(QUERY_TEXT) <= 8192"
            "    AND NOT REGEXP_LIKE(UPPER(LTRIM(QUERY_TEXT)), '^(SHOW|DESCRIBE|DESC)\\\\s.*')"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%INFORMATION_SCHEMA%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%ACCOUNT_USAGE%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%TAG_REFERENCES%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%POLICY_REFERENCES%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%GET_DDL%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%SYSTEM$%'"
            "), "
            "agg AS ("
            "  SELECT"
            "    shape_hash,"
            "    COUNT(*) AS execution_count,"
            "    ROUND(AVG(TOTAL_ELAPSED_TIME)) AS avg_duration_ms,"
            "    MAX(START_TIME) AS last_executed_at"
            "  FROM filtered"
            "  GROUP BY shape_hash"
            "), "
            "latest AS ("
            "  SELECT shape_hash, QUERY_TEXT"
            "  FROM filtered"
            "  QUALIFY ROW_NUMBER() OVER (PARTITION BY shape_hash ORDER BY START_TIME DESC) = 1"
            ") "
            "SELECT l.QUERY_TEXT, a.execution_count, a.avg_duration_ms, a.last_executed_at "
            "FROM agg a "
            "JOIN latest l ON l.shape_hash = a.shape_hash "
            "ORDER BY a.execution_count DESC "
            f"LIMIT {sql_limit}"
        )
        try:
            cur.execute(sql)
            history_rows = _rows_as_dicts(cur)
        except Exception as exc:  # noqa: BLE001 - optional
            warnings.append(f"Sample queries from QUERY_HISTORY unavailable: {_sanitize_error(str(exc))}")

    # Index objects by (db, schema, name), (schema, name), and name for fast SQL matching.
    by_full: dict[tuple[str, str, str], dict[str, Any]] = {}
    by_sch_name: dict[tuple[str, str], list[dict[str, Any]]] = {}
    by_name: dict[str, list[dict[str, Any]]] = {}
    for o in objects:
        o.setdefault("sample_queries", [])
        by_full[(o["database"], o["schema"], o["name"])] = o
        by_sch_name.setdefault((o["schema"], o["name"]), []).append(o)
        by_name.setdefault(o["name"], []).append(o)

    queries_per_obj: dict[tuple[str, str, str], list[dict[str, Any]]] = {}
    seen_sql_per_obj: dict[tuple[str, str, str], set[str]] = {}

    for row in history_rows:
        qtext = str(row.get("query_text") or "").strip()
        if not qtext:
            continue
        if _SECRET_QUERY_RE.search(qtext):
            continue
        if len(qtext) > _MAX_SAMPLE_QUERY_CHARS:
            qtext = qtext[:_MAX_SAMPLE_QUERY_CHARS]
        # Extract referenced table names via sqlglot (fallback regex).
        matched_objs: list[dict[str, Any]] = []
        seen_keys: set[tuple[str, str, str]] = set()
        try:
            parsed = sqlglot.parse_one(qtext, read="snowflake")
            cte_names = {cte.alias_or_name.upper() for cte in parsed.find_all(exp.CTE)}
            for tbl in parsed.find_all(exp.Table):
                tname = _norm(tbl.name).upper()
                if not tname or tname in cte_names or _is_tmp_name(tname):
                    continue
                tdb = _norm(tbl.catalog).upper()
                tsch = _norm(tbl.db).upper()
                cands: list[dict[str, Any]] = []
                if tdb and tsch and (tdb, tsch, tname) in by_full:
                    cands = [by_full[(tdb, tsch, tname)]]
                elif tsch and (tsch, tname) in by_sch_name:
                    cands = by_sch_name[(tsch, tname)]
                elif not tdb and not tsch and tname in by_name and len(by_name[tname]) == 1:
                    cands = by_name[tname]
                for c in cands:
                    k = (c["database"], c["schema"], c["name"])
                    if k not in seen_keys:
                        seen_keys.add(k)
                        matched_objs.append(c)
        except Exception:  # noqa: BLE001 - regex fallback
            upper_sql = qtext.upper()
            for (db, sch, name), o in by_full.items():
                if f"{sch}.{name}" in upper_sql and (db, sch, name) not in seen_keys:
                    seen_keys.add((db, sch, name))
                    matched_objs.append(o)

        exec_count = int(row.get("execution_count") or 0)
        raw_avg = row.get("avg_duration_ms")
        avg_ms = int(round(float(raw_avg))) if isinstance(raw_avg, (int, float, Decimal)) else None
        last_exec = _iso(row.get("last_executed_at")) or None
        norm_sql = " ".join(qtext.split()).lower()

        for o in matched_objs:
            k = (o["database"], o["schema"], o["name"])
            bucket = queries_per_obj.setdefault(k, [])
            if len(bucket) >= per_asset:
                continue
            seen_s = seen_sql_per_obj.setdefault(k, set())
            if norm_sql in seen_s:
                continue
            seen_s.add(norm_sql)
            bucket.append(
                {
                    "title": f"Popular SELECT #{len(bucket) + 1} on {o['name']}",
                    "description": f"Observed {exec_count} time(s) in Snowflake QUERY_HISTORY",
                    "sql_text": qtext,
                    "language": "sql",
                    "source": "query_history",
                    "execution_count": exec_count,
                    "avg_duration_ms": avg_ms,
                    "last_executed_at": last_exec,
                }
            )

    assets_with_history = 0
    starter_generated = 0
    for o in objects:
        k = (o["database"], o["schema"], o["name"])
        hist = queries_per_obj.get(k) or []
        if hist:
            o["sample_queries"] = hist
            o["sample_queries_included"] = True
            assets_with_history += 1
        else:
            # Generate 1 safe starter query using up to 10 non-sensitive columns.
            cols_dict = o.get("columns") or {}
            ordered_cols = sorted(
                cols_dict.keys(),
                key=lambda c: ((cols_dict[c].get("ordinal_position") or 9999), c),
            )
            safe_cols = [
                c.lower() for c in ordered_cols if not _is_sensitive_column(o, c.upper(), cols_dict[c])[0]
            ][:10]
            col_list = ", ".join(safe_cols) if safe_cols else "*"
            starter_sql = f"SELECT {col_list}\nFROM {o['database']}.{o['schema']}.{o['name']}\nLIMIT 100;"
            o["sample_queries"] = [
                {
                    "title": "Starter SELECT Query",
                    "description": "Auto-generated preview query selecting non-sensitive columns",
                    "sql_text": starter_sql,
                    "language": "sql",
                    "source": "auto_template",
                    "execution_count": 0,
                    "avg_duration_ms": None,
                    "last_executed_at": None,
                }
            ]
            o["sample_queries_included"] = True
            starter_generated += 1
    _ = service_name
    return assets_with_history, starter_generated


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
        if obj.get("ddl"):
            continue
        otype = _norm(obj["table_type"]).upper()
        if otype == "SEMANTIC VIEW":
            ddl_type = "SEMANTIC VIEW"
        elif "VIEW" in otype and "MATERIALIZED" not in otype:
            ddl_type = "VIEW"
        else:
            ddl_type = "TABLE"
        qualified = f"{_quote_ident(obj['database'])}.{_quote_ident(obj['schema'])}.{_quote_ident(obj['name'])}"
        try:
            cur.execute(f"SELECT GET_DDL('{ddl_type}', '{qualified}')")
            row = cur.fetchone()
            obj["ddl"] = str(row[0]) if row and row[0] else ""
        except Exception as exc:  # noqa: BLE001
            obj["ddl"] = ""
            if obj.get("is_secure"):
                log_event(
                    "secure_view_ddl_restricted",
                    "info",
                    object=qualified,
                )
                warnings.append(
                    f"DDL restricted for secure view {obj['database']}.{obj['schema']}.{obj['name']}; lineage falls back to OBJECT_DEPENDENCIES."
                )
                continue
            failed += 1
            if failed <= 3:
                warnings.append(f"GET_DDL skipped for {qualified}: {_sanitize_error(str(exc))}")
    if failed > 3:
        warnings.append(f"GET_DDL skipped for {failed} objects due to insufficient privileges/timeouts")


def _attach_ddl_progress(
    cur,
    cfg: dict[str, Any],
    objects: list[dict[str, Any]],
    warnings: list[str],
    start_index: int = 0,
    on_progress=None,
) -> int:
    """GET_DDL for objects[start_index:], invoking on_progress(done_index) every few objects.

    Returns the number of objects processed (for resuming a partial DDL phase).
    """
    if not _as_bool(cfg.get("include_ddl"), True):
        for o in objects:
            o["ddl"] = ""
        return len(objects) - start_index
    failed = 0
    processed = 0
    total = max(0, len(objects) - start_index)
    for i in range(start_index, len(objects)):
        obj = objects[i]
        if not obj.get("ddl"):
            otype = _norm(obj["table_type"]).upper()
            if otype == "SEMANTIC VIEW":
                ddl_type = "SEMANTIC VIEW"
            elif "VIEW" in otype and "MATERIALIZED" not in otype:
                ddl_type = "VIEW"
            else:
                ddl_type = "TABLE"
            qualified = f"{_quote_ident(obj['database'])}.{_quote_ident(obj['schema'])}.{_quote_ident(obj['name'])}"
            try:
                cur.execute(f"SELECT GET_DDL('{ddl_type}', '{qualified}')")
                row = cur.fetchone()
                obj["ddl"] = str(row[0]) if row and row[0] else ""
            except Exception as exc:  # noqa: BLE001
                obj["ddl"] = ""
                if obj.get("is_secure"):
                    log_event("secure_view_ddl_restricted", "info", object=qualified)
                    warnings.append(
                        f"DDL restricted for secure view {obj['database']}.{obj['schema']}.{obj['name']}; lineage falls back to OBJECT_DEPENDENCIES."
                    )
                else:
                    failed += 1
                    if failed <= 3:
                        warnings.append(f"GET_DDL skipped for {qualified}: {_sanitize_error(str(exc))}")
        processed += 1
        if on_progress is not None and ((i + 1) % 25 == 0 or i == len(objects) - 1):
            on_progress(i + 1, total)
    if failed > 3:
        warnings.append(f"GET_DDL skipped for {failed} objects due to insufficient privileges/timeouts")
    return processed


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


# ---------------------------------------------------------------------------
# QUERY_HISTORY helpers (windowed + cursor + bounded + parallel parse)
# ---------------------------------------------------------------------------

DEFAULT_QUERY_HISTORY_LIMIT = 1000
MAX_QUERY_HISTORY_LIMIT = 100000
DEFAULT_QUERY_BATCH_SIZE = 50
DEFAULT_QUERY_WINDOW_HOURS = 6
DEFAULT_QUERY_PARSE_WORKERS = 4


def _now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _qh_settings(cfg: dict[str, Any]) -> dict[str, Any]:
    """Clamp QUERY_HISTORY settings from connection_config.

    Defaults follow OpenMetadata (1-day lookback + resultLimit 1000) and DataHub
    (24h window): lookback=24h, limit=1000 queries, 6h windows, 50 queries/event,
    4 parse workers. ``incremental`` enables watermark-based fetching (only rows
    newer than the watermarks stored on the service).
    """
    def _int(key: str, default: int, lo: int, hi: int) -> int:
        raw = cfg.get(key)
        if raw is None or raw == "":
            v = default
        else:
            try:
                v = int(raw)
            except (TypeError, ValueError):
                v = default
        return max(lo, min(v, hi))

    return {
        "lookback_hours": _int("query_history_lookback_hours", 24, 1, 720),
        "limit": _int("query_history_limit", DEFAULT_QUERY_HISTORY_LIMIT, 1, MAX_QUERY_HISTORY_LIMIT),
        "window_hours": _int("query_history_window_hours", DEFAULT_QUERY_WINDOW_HOURS, 1, 24),
        "batch_size": _int("query_history_batch_size", DEFAULT_QUERY_BATCH_SIZE, 1, 200),
        "workers": _int("query_history_parse_workers", DEFAULT_QUERY_PARSE_WORKERS, 1, 16),
        "incremental": _as_bool(cfg.get("query_history_incremental"), False),
        "include_copy_unload": _as_bool(cfg.get("query_history_include_copy_unload"), False),
        "dedupe_sql": _as_bool(cfg.get("query_history_dedupe_sql", True), True),
        "prefilter_sql": _as_bool(cfg.get("query_history_prefilter", True), True),
    }


_QUERY_HISTORY_COLUMNS = (
    "QUERY_ID, QUERY_TEXT, QUERY_TYPE, START_TIME, DATABASE_NAME, SCHEMA_NAME, QUERY_PARAMETERIZED_HASH"
)

# COPY/UNLOAD (stage loads) almost never carry catalog lineage: 74k+ unique shapes
# in a month, all reading from @stage/python write_pandas. Opt-in only.
_QUERY_HISTORY_COPY_TYPES = ("COPY", "UNLOAD")

_QUERY_HISTORY_TYPES = (
    "CREATE_TABLE_AS_SELECT", "CREATE_VIEW", "INSERT", "MERGE", "UPDATE",
)

# Watermarks are stored by the API on the service row; the worker receives them
# in connection_config when a run is enqueued.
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


def windows_between(start: datetime, end: datetime, window_hours: int) -> list[tuple[datetime, datetime]]:
    """Split [start, end] (ascending, start exclusive / end inclusive) into windows."""
    windows: list[tuple[datetime, datetime]] = []
    cursor = start
    while cursor < end:
        nxt = min(cursor + timedelta(hours=window_hours), end)
        windows.append((cursor, nxt))
        cursor = nxt
    return windows or [(start, end)]


def query_history_windows(lookback_hours: int, window_hours: int, now: datetime) -> list[tuple[datetime, datetime]]:
    """Split [now - lookback, now] into ascending (start, end] windows."""
    return windows_between(now - timedelta(hours=lookback_hours), now, window_hours)


def effective_history_start(
    now: datetime,
    lookback_hours: int,
    incremental: bool,
    watermark: str | None,
) -> datetime:
    """Earliest timestamp to fetch history from.

    - ``incremental`` on: resume from the stored watermark even when it is older
      than the lookback (lets a truncated/backlog run continue from where it
      stopped; without a watermark the full lookback is used).
    - ``incremental`` off: start at the lookback start, but if the watermark is
      newer (a previous run was truncated or completed recently) resume from the
      watermark so repeated Run clicks continue instead of re-reading the oldest
      rows. A watermark older than the lookback is ignored here.
    """
    lookback_start = now - timedelta(hours=lookback_hours)
    wm = _parse_iso_ts(watermark)
    if wm is None:
        return lookback_start
    if incremental:
        return min(wm, now)
    return max(wm, lookback_start)


def _fmt_sf_ts(dt: datetime) -> str:
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def fetch_query_history_rows(
    cur,
    databases: list[str],
    *,
    window_start: datetime,
    window_end: datetime,
    limit: int,
    cursor: tuple[str, str] | None = None,
    include_copy_unload: bool = False,
    prefilter: bool = True,
    dedupe_sql: bool = True,
) -> list[dict[str, Any]]:
    """Fetch one page of QUERY_HISTORY rows for a window, ordered by (START_TIME, QUERY_ID).

    ``cursor`` is the last (start_time, query_id) already consumed in this window;
    rows at or after that composite key are skipped, so a resumed run continues
    exactly where it stopped. Query text is inlined (no %s params) because the
    WHERE clause contains literal '%' in the ILIKE patterns.

    Prefilter (default on): drops CTAS/INSERT/UPDATE statements without a SELECT
    (INSERT ... VALUES, plain UPDATE) and MERGE without SELECT; MERGE is always
    kept because ``MERGE USING table`` carries lineage without a SELECT. COPY and
    UNLOAD are excluded unless ``include_copy_unload`` is set.
    Dedupe (default on): `QUALIFY ROW_NUMBER() ... PARTITION BY hash` keeps one
    row (latest) per QUERY_PARAMETERIZED_HASH, cutting 3.9M rows -> 348k shapes
    before the data leaves Snowflake.
    """
    dbs = [str(d).strip().upper() for d in (databases or []) if str(d).strip()]
    quoted_dbs = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    cur_ts, cur_qid = (cursor or ("", ""))
    types = list(_QUERY_HISTORY_TYPES) + (list(_QUERY_HISTORY_COPY_TYPES) if include_copy_unload else [])
    sql = (
        f"SELECT {_QUERY_HISTORY_COLUMNS} "
        "FROM SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY "
        "WHERE EXECUTION_STATUS = 'SUCCESS' "
        f"AND START_TIME > '{_fmt_sf_ts(window_start)}' "
        f"AND START_TIME <= '{_fmt_sf_ts(window_end)}' "
        f"AND QUERY_TYPE IN ({', '.join(repr(t) for t in types)}) "
        "AND QUERY_TEXT IS NOT NULL AND QUERY_TEXT NOT ILIKE 'SHOW %' AND QUERY_TEXT NOT ILIKE 'DESC%'"
    )
    if prefilter:
        sql += (
            " AND (QUERY_TYPE = 'MERGE' OR QUERY_TYPE = 'CREATE_VIEW' "
            "OR QUERY_TYPE = 'CREATE_TABLE_AS_SELECT' OR QUERY_TEXT ILIKE '%SELECT%')"
            " AND QUERY_TEXT NOT ILIKE '%__dbt_tmp%'"
            " AND LENGTH(QUERY_TEXT) <= 65536"
        )
    if quoted_dbs:
        sql += f" AND UPPER(DATABASE_NAME) IN ({quoted_dbs})"
    if cur_ts and cur_qid:
        safe_ts = cur_ts.replace("'", "''")
        safe_qid = cur_qid.replace("'", "''")
        sql += f" AND (START_TIME > '{safe_ts}' OR (START_TIME = '{safe_ts}' AND QUERY_ID > '{safe_qid}'))"
    if dedupe_sql:
        # One row per shape (latest occurrence); rows without a hash fall back
        # to their query id so they are not collapsed together.
        sql += (
            " QUALIFY ROW_NUMBER() OVER ("
            "PARTITION BY COALESCE(QUERY_PARAMETERIZED_HASH, QUERY_ID) "
            "ORDER BY START_TIME DESC, QUERY_ID DESC) = 1"
        )
    sql += f" ORDER BY START_TIME ASC, QUERY_ID ASC LIMIT {int(max(1, limit))}"
    cur.execute(sql)
    return _rows_as_dicts(cur)


def _schema_map_from_objects(objects: list[dict[str, Any]] | None) -> dict[str, Any]:
    """Build a sqlglot schema dict from extracted objects: db -> schema -> table -> columns.

    Column types are taken from INFORMATION_SCHEMA DATA_TYPE; unknown types fall
    back to VARCHAR so sqlglot's optimizer can still qualify and expand ``*``.
    """
    schema: dict[str, Any] = {}
    for obj in objects or []:
        db = _norm(obj.get("database")).upper()
        sch = _norm(obj.get("schema")).upper()
        name = _norm(obj.get("name")).upper()
        if not db or not sch or not name:
            continue
        cols: dict[str, str] = {}
        for cname, col in (obj.get("columns") or {}).items():
            c = _norm(cname).upper()
            if not c:
                continue
            dtype = _norm((col or {}).get("data_type")) or "VARCHAR"
            cols[c] = dtype
        schema.setdefault(db, {}).setdefault(sch, {})[name] = cols
    return schema


_QH_WORKER_SVC: str = "snowflake"
_QH_WORKER_SCHEMA: dict[str, Any] | None = None


def _init_qh_worker(svc: str, schema: dict[str, Any] | None) -> None:
    """ProcessPoolExecutor initializer: transmit the catalog schema ONCE per
    worker process instead of pickling 28k+ columns into every task tuple."""
    global _QH_WORKER_SVC, _QH_WORKER_SCHEMA
    _QH_WORKER_SVC = svc
    _QH_WORKER_SCHEMA = schema


def _parse_query_record_pool_task(rec: Any) -> Any:
    """Module-level worker entry point reading process-local svc + schema."""
    try:
        from .query_history_parser import parse_query_record

        return parse_query_record(rec, default_platform=_QH_WORKER_SVC, schema=_QH_WORKER_SCHEMA)
    except Exception:  # noqa: BLE001 - best effort
        return None


def _parse_query_record_task(args: tuple[Any, str, dict[str, Any] | None]) -> Any:
    """Direct single-task wrapper kept for in-process fallback and tests."""
    rec, svc, schema = args
    try:
        from .query_history_parser import parse_query_record

        return parse_query_record(rec, default_platform=svc, schema=schema)
    except Exception:  # noqa: BLE001 - best effort
        return None


def parse_query_history_rows(
    rows: list[dict[str, Any]],
    service_name: str,
    *,
    workers: int = 1,
    schema: dict[str, Any] | None = None,
) -> list[Any]:
    """Parse fetched QUERY_HISTORY rows into QueryLineage objects (best-effort).

    Rows are deduplicated by ``QUERY_PARAMETERIZED_HASH`` (repeated ETL jobs with
    the same SQL shape are parsed once, keeping the latest occurrence) and by
    QUERY_ID. Rows are parsed with sqlglot in parallel when ``workers > 1``.
    """
    from .query_history_parser import QueryRecord

    # Dedupe repeated query shapes first: pick the latest row per parameterized
    # hash (fall back to the query text hash when the hash is absent).
    by_hash: dict[str, dict[str, Any]] = {}
    for r in rows:
        qid = _norm(r.get("query_id"))
        qtext = str(r.get("query_text") or "")
        if not qid or not qtext:
            continue
        h = _norm(r.get("query_parameterized_hash"))
        if not h:
            h = "text:" + str(hash(" ".join(qtext.split()).lower()))
        prev = by_hash.get(h)
        row_ts = _iso(r.get("start_time"))
        if prev is None or row_ts >= (_iso(prev.get("start_time")) or ""):
            by_hash[h] = r
    # Then dedupe by QUERY_ID (keeping the latest START_TIME).
    by_id: dict[str, dict[str, Any]] = {}
    for r in by_hash.values():
        qid = _norm(r.get("query_id"))
        if not qid:
            continue
        prev = by_id.get(qid)
        row_ts = _iso(r.get("start_time"))
        if prev is None or row_ts >= (_iso(prev.get("start_time")) or ""):
            by_id[qid] = r
    records = []
    for r in by_id.values():
        qid = _norm(r.get("query_id"))
        qtext = str(r.get("query_text") or "")
        if not qid or not qtext:
            continue
        records.append(QueryRecord(
            query_id=qid,
            query_text=qtext,
            dialect="snowflake",
            executed_at=_iso(r.get("start_time")) or None,
            default_database=_norm(r.get("database_name")) or None,
            default_schema=_norm(r.get("schema_name")) or None,
            query_type=_norm(r.get("query_type")) or None,
        ))
    if not records:
        return []

    svc = (service_name or "snowflake").strip().lower()

    workers = max(1, int(workers or 1))
    if workers > 1 and len(records) >= workers * 4:
        try:
            from concurrent.futures import ProcessPoolExecutor

            chunk = max(1, min(25, len(records) // (workers * 4)))
            with ProcessPoolExecutor(
                max_workers=workers,
                initializer=_init_qh_worker,
                initargs=(svc, schema),
                max_tasks_per_child=200,
            ) as ex:
                results = list(ex.map(_parse_query_record_pool_task, records, chunksize=chunk))
        except Exception:  # noqa: BLE001 - fall back to in-process parsing
            results = [_parse_query_record_task((rec, svc, schema)) for rec in records]
    else:
        results = [_parse_query_record_task((rec, svc, schema)) for rec in records]
    return [r for r in results if r is not None]


def extract_query_history_lineage(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    warnings: list[str],
    *,
    now: datetime | None = None,
    schema: dict[str, Any] | None = None,
) -> list[Any]:
    """Parse CTAS/INSERT/MERGE queries from ACCOUNT_USAGE.QUERY_HISTORY.

    Windowed (6h default) + bounded (``query_history_limit``, default 1000) +
    parallel parse. Disabled unless connection_config.include_query_history is
    true. Failures degrade to warnings.
    """
    settings = _qh_settings(cfg)
    databases = list(cfg.get("databases_include") or [])
    now = now or datetime.now(timezone.utc)
    rows: list[dict[str, Any]] = []
    try:
        for win_start, win_end in query_history_windows(settings["lookback_hours"], settings["window_hours"], now):
            remaining = settings["limit"] - len(rows)
            if remaining <= 0:
                break
            rows.extend(fetch_query_history_rows(
                cur, databases, window_start=win_start, window_end=win_end,
                limit=remaining, cursor=None,
                include_copy_unload=settings["include_copy_unload"],
                prefilter=settings["prefilter_sql"],
                dedupe_sql=settings["dedupe_sql"],
            ))
    except Exception as exc:  # noqa: BLE001 - optional
        warnings.append(f"QUERY_HISTORY unavailable (ACCOUNT_USAGE privileges?): {_sanitize_error(str(exc))}")
        return []
    return parse_query_history_rows(rows, service_name, workers=settings["workers"], schema=schema)


# ---------------------------------------------------------------------------
# ACCESS_HISTORY (native, edition-gated table + column lineage)
# ---------------------------------------------------------------------------

ACCESS_HISTORY_COLUMNS = (
    "QUERY_ID, QUERY_START_TIME, DIRECT_OBJECTS_ACCESSED, BASE_OBJECTS_ACCESSED, OBJECTS_MODIFIED"
)


def _parse_json_array(value: Any) -> list[dict[str, Any]]:
    if value is None:
        return []
    if isinstance(value, list):
        return [v for v in value if isinstance(v, dict)]
    if isinstance(value, str):
        try:
            data = json.loads(value)
        except ValueError:
            return []
        return [v for v in data if isinstance(v, dict)] if isinstance(data, list) else []
    return []


def _access_object_name(raw: Any) -> tuple[str, str, str] | None:
    """Parse ``DB.SCHEMA.TABLE`` (optionally quoted/with DB prefix) into parts."""
    text = _norm(raw).strip('"')
    if not text:
        return None
    parts = [p.strip().strip('"') for p in text.split(".") if p.strip()]
    if len(parts) < 3:
        return None
    db, schema, name = parts[-3], parts[-2], parts[-1]
    if not all(re.fullmatch(r"[A-Za-z0-9_$-]+", p) for p in (db, schema, name)):
        return None
    return db, schema, name


def fetch_access_history_rows(
    cur,
    databases: list[str],
    *,
    window_start: datetime,
    window_end: datetime,
    limit: int,
    cursor: tuple[str, str] | None = None,
) -> list[dict[str, Any]]:
    """Fetch one page of ACCOUNT_USAGE.ACCESS_HISTORY rows ordered by (QUERY_START_TIME, QUERY_ID)."""
    dbs = [str(d).strip().upper() for d in (databases or []) if str(d).strip()]
    quoted = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    cur_ts, cur_qid = (cursor or ("", ""))
    sql = (
        f"SELECT {ACCESS_HISTORY_COLUMNS} "
        "FROM SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY "
        f"WHERE QUERY_START_TIME > '{_fmt_sf_ts(window_start)}' "
        f"AND QUERY_START_TIME <= '{_fmt_sf_ts(window_end)}' "
        "AND ARRAY_SIZE(OBJECTS_MODIFIED) > 0"
    )
    if quoted:
        # A correlated FLATTEN subquery is not portable across Snowflake editions;
        # rows are scoped to databases_include in Python (parse_access_history_rows).
        _ = quoted
    if cur_ts and cur_qid:
        safe_ts = cur_ts.replace("'", "''")
        safe_qid = cur_qid.replace("'", "''")
        sql += f" AND (QUERY_START_TIME > '{safe_ts}' OR (QUERY_START_TIME = '{safe_ts}' AND QUERY_ID > '{safe_qid}'))"
    sql += f" ORDER BY QUERY_START_TIME ASC, QUERY_ID ASC LIMIT {int(max(1, limit))}"
    cur.execute(sql)
    return _rows_as_dicts(cur)


def fetch_access_history_edges_pushdown(
    cur,
    databases: list[str],
    *,
    window_start: datetime,
    window_end: datetime,
    service_name: str,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Extract deduplicated table + native column lineage directly in Snowflake SQL.

    Pushes ``LATERAL FLATTEN`` (over both ``directSources`` and ``baseSources``)
    + ``SELECT DISTINCT`` + ``INNER JOIN <db>.INFORMATION_SCHEMA.TABLES`` into
    Snowflake so millions of ACCESS_HISTORY rows and ephemeral/Spark/dbt_tmp
    objects collapse into only real, active catalog edges before leaving Snowflake.
    """
    from .query_history_parser import _is_tmp_name

    dbs = [str(d).strip().upper() for d in (databases or []) if str(d).strip()]
    if not dbs:
        return [], []
    svc = (service_name or "snowflake").strip().lower()
    real_selects = [
        (
            "SELECT UPPER(TABLE_CATALOG || '.' || TABLE_SCHEMA || '.' || TABLE_NAME) AS fqn "
            f'FROM "{d.replace(chr(34), chr(34) * 2)}".INFORMATION_SCHEMA.TABLES '
            "WHERE TABLE_SCHEMA <> 'INFORMATION_SCHEMA'"
        )
        for d in dbs
    ]
    real_objs_sql = " UNION ALL ".join(real_selects)
    sql = (
        f"WITH real_objs AS ({real_objs_sql}), "
        "ah AS ("
        " SELECT OBJECTS_MODIFIED"
        " FROM SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY"
        f" WHERE QUERY_START_TIME > '{_fmt_sf_ts(window_start)}'"
        f" AND QUERY_START_TIME <= '{_fmt_sf_ts(window_end)}'"
        " AND ARRAY_SIZE(OBJECTS_MODIFIED) > 0"
        "), "
        "direct_edges AS ("
        " SELECT"
        "  UPPER(src.value:objectName::STRING) AS src_obj,"
        "  UPPER(src.value:columnName::STRING) AS src_col,"
        "  UPPER(tgt.value:objectName::STRING) AS tgt_obj,"
        "  UPPER(tcol.value:columnName::STRING) AS tgt_col"
        " FROM ah,"
        "  LATERAL FLATTEN(input => ah.OBJECTS_MODIFIED) tgt,"
        "  LATERAL FLATTEN(input => tgt.value:columns) tcol,"
        "  LATERAL FLATTEN(input => tcol.value:directSources) src"
        " WHERE src.value:objectName IS NOT NULL AND tgt.value:objectName IS NOT NULL"
        "), "
        "base_edges AS ("
        " SELECT"
        "  UPPER(src.value:objectName::STRING) AS src_obj,"
        "  UPPER(src.value:columnName::STRING) AS src_col,"
        "  UPPER(tgt.value:objectName::STRING) AS tgt_obj,"
        "  UPPER(tcol.value:columnName::STRING) AS tgt_col"
        " FROM ah,"
        "  LATERAL FLATTEN(input => ah.OBJECTS_MODIFIED) tgt,"
        "  LATERAL FLATTEN(input => tgt.value:columns) tcol,"
        "  LATERAL FLATTEN(input => tcol.value:baseSources) src"
        " WHERE src.value:objectName IS NOT NULL AND tgt.value:objectName IS NOT NULL"
        "), "
        "unioned AS ("
        " SELECT src_obj, src_col, tgt_obj, tgt_col FROM direct_edges"
        " UNION ALL"
        " SELECT src_obj, src_col, tgt_obj, tgt_col FROM base_edges"
        ") "
        "SELECT DISTINCT e.src_obj, e.src_col, e.tgt_obj, e.tgt_col "
        "FROM unioned e "
        "JOIN real_objs rt ON rt.fqn = e.tgt_obj "
        "JOIN real_objs rs ON rs.fqn = e.src_obj "
        "WHERE e.src_obj <> e.tgt_obj"
    )
    cur.execute(sql)
    rows = _rows_as_dicts(cur)
    scope = set(dbs)
    table_edges: list[dict[str, Any]] = []
    column_edges: list[dict[str, Any]] = []
    seen_t: set[tuple[str, str]] = set()
    seen_c: set[tuple[str, str, str, str]] = set()
    for row in rows:
        src_parts = _access_object_name(row.get("src_obj"))
        tgt_parts = _access_object_name(row.get("tgt_obj"))
        if src_parts is None or tgt_parts is None:
            continue
        sdb, ssch, sname = src_parts
        tdb, tsch, tname = tgt_parts
        if sdb.upper() not in scope or tdb.upper() not in scope:
            continue
        if _is_tmp_name(sname) or _is_tmp_name(tname):
            continue
        if "***" in (sdb, ssch, sname, tdb, tsch, tname):
            continue
        src_key = build_fqn(svc, sdb, ssch, sname)
        tgt_key = build_fqn(svc, tdb, tsch, tname)
        if src_key == tgt_key:
            continue
        if (src_key, tgt_key) not in seen_t:
            seen_t.add((src_key, tgt_key))
            table_edges.append({
                "source_asset_key": src_key,
                "target_asset_key": tgt_key,
                "edge_source": "snowflake_access_history",
            })
        scol = _norm(row.get("src_col")).lower()
        tcol = _norm(row.get("tgt_col")).lower()
        if scol and tcol and "***" not in (scol, tcol):
            ck = (src_key, scol, tgt_key, tcol)
            if ck not in seen_c:
                seen_c.add(ck)
                column_edges.append({
                    "source_asset_key": src_key,
                    "source_column": scol,
                    "target_asset_key": tgt_key,
                    "target_column": tcol,
                    "transform": "Native",
                    "edge_source": "snowflake_access_history",
                })
    return table_edges, column_edges


def parse_access_history_rows(
    rows: list[dict[str, Any]],
    service_name: str,
    *,
    db_scope: set[str] | None = None,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Convert ACCESS_HISTORY rows into Snowflake edge dicts (table + native column edges)."""
    svc = (service_name or "snowflake").strip().lower()
    scope = {str(d).strip().upper() for d in (db_scope or set()) if str(d).strip()}
    table_edges: list[dict[str, Any]] = []
    column_edges: list[dict[str, Any]] = []
    seen_t: set[tuple[str, str]] = set()
    seen_c: set[tuple[str, str, str, str]] = set()

    def in_scope(parts: tuple[str, str, str] | None) -> tuple[str, str, str] | None:
        from .query_history_parser import _is_tmp_name

        if parts is None:
            return None
        db, schema, name = parts
        if scope and db.upper() not in scope:
            return None
        if _is_tmp_name(name):
            return None
        if "***" in (db, schema, name):
            return None
        return db, schema, name

    for row in rows:
        modified = _parse_json_array(row.get("objects_modified"))
        accessed: list[dict[str, Any]] = []
        accessed.extend(_parse_json_array(row.get("direct_objects_accessed")))
        accessed.extend(_parse_json_array(row.get("base_objects_accessed")))
        mod_objs: list[tuple[str, str, str, list[str]]] = []
        for m in modified:
            parts = in_scope(_access_object_name(m.get("objectName")))
            if parts is None:
                continue
            cols = [
                _norm(c.get("columnName")).lower() if isinstance(c, dict) else _norm(c).lower()
                for c in (m.get("columns") or [])
            ]
            cols = [c for c in cols if c]
            mod_objs.append((*parts, cols))
        src_objs: list[tuple[str, str, str, dict[str, str]]] = []
        for a in accessed:
            parts = in_scope(_access_object_name(a.get("objectName")))
            if parts is None:
                continue
            col_map: dict[str, str] = {}
            for c in a.get("columns") or []:
                if not isinstance(c, dict):
                    continue
                cname = _norm(c.get("columnName")).lower()
                if cname:
                    col_map[cname] = cname
            src_objs.append((*parts, col_map))
        for mdb, msch, mname, mcols in mod_objs:
            tgt_key = build_fqn(svc, mdb, msch, mname)
            mcols_set = set(mcols)
            for sdb, ssch, sname, scol_map in src_objs:
                src_key = build_fqn(svc, sdb, ssch, sname)
                if src_key == tgt_key:
                    continue
                if (src_key, tgt_key) not in seen_t:
                    seen_t.add((src_key, tgt_key))
                    table_edges.append({
                        "source_asset_key": src_key,
                        "target_asset_key": tgt_key,
                        "edge_source": "snowflake_access_history",
                    })
                # Native column lineage: a modified column derives from the same-named
                # accessed column when the source table exposes it.
                for tcol in mcols:
                    if scol_map and tcol in scol_map:
                        key = (src_key, tcol, tgt_key, tcol)
                        if key in seen_c:
                            continue
                        seen_c.add(key)
                        column_edges.append({
                            "source_asset_key": src_key,
                            "source_column": tcol,
                            "target_asset_key": tgt_key,
                            "target_column": tcol,
                            "transform": "Native",
                            "edge_source": "snowflake_access_history",
                        })
            # keep mcols_set referenced for clarity/debug
            _ = mcols_set
    return table_edges, column_edges


def extract_access_history_lineage(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    warnings: list[str],
    *,
    now: datetime | None = None,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Fetch + parse ACCOUNT_USAGE.ACCESS_HISTORY (Enterprise+); graceful warning on error."""
    settings = _qh_settings(cfg)
    databases = list(cfg.get("databases_include") or [])
    now = now or datetime.now(timezone.utc)
    rows: list[dict[str, Any]] = []
    try:
        for win_start, win_end in query_history_windows(settings["lookback_hours"], settings["window_hours"], now):
            remaining = settings["limit"] - len(rows)
            if remaining <= 0:
                break
            rows.extend(fetch_access_history_rows(
                cur, databases, window_start=win_start, window_end=win_end,
                limit=remaining, cursor=None,
            ))
    except Exception as exc:  # noqa: BLE001 - edition/privilege gated
        warnings.append(f"ACCESS_HISTORY unavailable (Enterprise edition / privileges?): {_sanitize_error(str(exc))}")
        return [], []
    scope = {str(d).strip().upper() for d in databases if str(d).strip()}
    return parse_access_history_rows(rows, service_name, db_scope=scope)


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
        prefix = (service_name or _norm(cfg.get("service_name")) or _norm(cfg.get("account")) or "snowflake").lower()
        t0 = time.monotonic()
        objects = _extract_objects(cur, cfg, warnings)
        log_event("phase_done", "info", phase="tables", objects=len(objects), duration_ms=round((time.monotonic() - t0) * 1000, 1))
        t0 = time.monotonic()
        sv_objects, sv_edges = _extract_semantic_views(cur, cfg, prefix, warnings)
        if sv_objects:
            objects.extend(sv_objects)
        log_event("phase_done", "info", phase="semantic_views", count=len(sv_objects), edges=len(sv_edges), duration_ms=round((time.monotonic() - t0) * 1000, 1))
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
        t0 = time.monotonic()
        policies_ok = _attach_policies(cur, cfg, objects, warnings)
        log_event("phase_done", "info", phase="policies", refs=sum(len(o.get("policies") or []) for o in objects), ok=policies_ok, duration_ms=round((time.monotonic() - t0) * 1000, 1))
        t0 = time.monotonic()
        grants_ok = _attach_grants(cur, cfg, objects, warnings)
        log_event("phase_done", "info", phase="grants", grants=sum(len(o.get("grants") or []) for o in objects), ok=grants_ok, duration_ms=round((time.monotonic() - t0) * 1000, 1))
        t0 = time.monotonic()
        sampled_n, skipped_n = _extract_sample_data(cur, cfg, objects, warnings)
        log_event("phase_done", "info", phase="sample_data", sampled=sampled_n, skipped=skipped_n, duration_ms=round((time.monotonic() - t0) * 1000, 1))
        t0 = time.monotonic()
        hist_n, starter_n = _extract_sample_queries(cur, cfg, prefix, objects, warnings)
        log_event("phase_done", "info", phase="sample_queries", assets_with_history=hist_n, starter_generated=starter_n, duration_ms=round((time.monotonic() - t0) * 1000, 1))
        dep_edges = extract_object_dependencies(cur, prefix, cfg.get("databases_include") or [], warnings)
        log_event("phase_done", "info", phase="object_dependencies", edges=len(dep_edges))
        query_lineages: list[dict[str, Any]] = []
        include_gl = _as_bool(cfg.get("include_get_lineage"), False)
        gl_table_edges: list[dict[str, Any]] = []
        gl_column_edges: list[dict[str, Any]] = []
        if include_gl:
            gl_table_edges, gl_column_edges, _ = extract_get_lineage_for_objects(
                cfg, objects, prefix, warnings,
            )
            log_event("phase_done", "info", phase="get_lineage",
                      table_edges=len(gl_table_edges), column_edges=len(gl_column_edges))
        if _as_bool(cfg.get("include_query_history"), False):
            query_lineages = extract_query_history_lineage(
                cur, cfg, prefix, warnings, schema=_schema_map_from_objects(objects),
            )
            log_event("phase_done", "info", phase="query_history", lineaged_queries=len(query_lineages))
    finally:
        try:
            conn.close()
        except Exception:  # noqa: BLE001
            pass

    assets = build_assets_from_objects(objects, prefix, policies_included=policies_ok, grants_included=grants_ok)
    edges, column_edges = build_snowflake_lineage(
        assets, prefix, list(dep_edges) + list(sv_edges) + gl_table_edges, warnings
    )
    if gl_column_edges:
        seen_col = {
            (c.get("source_asset_key"), c.get("source_column"), c.get("target_asset_key"), c.get("target_column"))
            for c in column_edges
        }
        for ce in gl_column_edges:
            key = (ce.get("source_asset_key"), ce.get("source_column"), ce.get("target_asset_key"), ce.get("target_column"))
            if key in seen_col:
                continue
            seen_col.add(key)
            column_edges.append(ce)
    return assets, edges, column_edges, query_lineages, warnings


def build_assets_from_objects(
    objects: list[dict[str, Any]],
    prefix: str,
    *,
    policies_included: bool = False,
    grants_included: bool = False,
) -> list[dict[str, Any]]:
    """Convert raw Snowflake objects into lowercase-FQN catalog asset dicts."""
    assets: list[dict[str, Any]] = []
    for obj in objects:
        asset_key = build_fqn(prefix, obj["database"], obj["schema"], obj["name"])
        cols: list[dict[str, Any]] = []
        for cname in sorted(obj["columns"].keys(), key=lambda c: (obj["columns"][c]["ordinal_position"] or 9999, c)):
            c = obj["columns"][cname]
            col_dict: dict[str, Any] = {
                "name": c["name"].lower(),
                "ordinal_position": c["ordinal_position"],
                "data_type": c["data_type"],
                "is_nullable": c["is_nullable"],
                "default_value": c["default_value"],
                "comment": c["comment"],
                "is_primary_key": cname in obj["pk"],
                "is_foreign_key": cname in obj["fk"],
                "foreign_key_ref": obj["fk"].get(cname),
                "is_masked": bool(c.get("is_masked", False)),
            }
            if c.get("meta"):
                col_dict["meta"] = c["meta"]
            cols.append(col_dict)
        tt = _norm(obj.get("table_type")).upper()
        if obj.get("asset_type") == "semantic_view" or tt == "SEMANTIC VIEW":
            asset_type = "semantic_view"
        elif "VIEW" in tt:
            asset_type = "view"
        else:
            asset_type = "table"
        owner_role = _norm(obj.get("owner"))
        asset_dict: dict[str, Any] = {
            "asset_key": asset_key,
            "database": obj["database"],
            "schema": obj["schema"],
            "name": obj["name"],
            "table_type": obj["table_type"],
            "asset_type": asset_type,
            "description": obj["comment"],
            "comment": obj["comment"],
            "row_count": obj["row_count"],
            "bytes": obj["bytes"],
            "created_at": obj["created_at"],
            "last_altered_at": obj["last_altered_at"],
            "ddl": obj.get("ddl") or "",
            "columns": cols,
            "object_tags": obj.get("tags") or [],
            "owner": owner_role,
            "snowflake_owner_role": owner_role,
            "is_secure": bool(obj.get("is_secure", False)),
            "policies": list(obj.get("policies") or []),
            "grants": list(obj.get("grants") or []),
            "policies_included": bool(policies_included),
            "grants_included": bool(grants_included),
            "clustering_key": obj["clustering_key"],
            "retention_time": obj["retention_time"],
        }
        if obj.get("semantic_view") is not None:
            asset_dict["semantic_view"] = obj["semantic_view"]
        if obj.get("sample_data_included") and obj.get("sample_data") is not None:
            asset_dict["sample_data_included"] = True
            asset_dict["sample_data"] = obj["sample_data"]
        if obj.get("sample_queries_included"):
            asset_dict["sample_queries_included"] = True
            asset_dict["sample_queries"] = list(obj.get("sample_queries") or [])
        assets.append(asset_dict)
    return assets


def build_snowflake_lineage(
    assets: list[dict[str, Any]],
    prefix: str,
    dep_edges: list[dict[str, Any]],
    warnings: list[str],
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Combine OBJECT_DEPENDENCIES edges with DDL (sqlglot) table/column lineage.

    ACCOUNT_USAGE.OBJECT_DEPENDENCIES is account-wide and includes dropped or
    privilege-inaccessible objects inside scanned databases. When ``assets`` is
    non-empty, any ``snowflake_dependency`` edge whose source or target belongs
    to a scanned database yet is absent from ``assets`` is dropped so ghost
    stub assets without schemas are not created.
    """
    known_keys = {_norm(a.get("asset_key")).lower() for a in assets if _norm(a.get("asset_key"))}
    known_dbs = {_norm(a.get("database")).lower() for a in assets if _norm(a.get("database"))}
    edges: list[dict[str, Any]] = []
    for e in dep_edges:
        if known_keys and e.get("edge_source") == "snowflake_dependency":
            src = _norm(e.get("source_asset_key")).lower()
            tgt = _norm(e.get("target_asset_key")).lower()
            src_parts = src.split(".")
            tgt_parts = tgt.split(".")
            src_in_scanned_db = len(src_parts) >= 2 and src_parts[1] in known_dbs
            tgt_in_scanned_db = len(tgt_parts) >= 2 and tgt_parts[1] in known_dbs
            if (src_in_scanned_db and src not in known_keys) or (tgt_in_scanned_db and tgt not in known_keys):
                continue
        edges.append(e)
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
    return edges, column_edges


def _split_oversized_security(asset: dict[str, Any], budget: int) -> list[dict[str, Any]]:
    """Split an asset whose policies/grants exceed schema caps or byte budget
    into a primary asset entry plus follow-up ``security_only: true`` chunks.
    """
    max_pols = 500
    max_grants = 1000
    policies = list(asset.get("policies") or [])
    grants = list(asset.get("grants") or [])
    raw_size = len(json.dumps(asset, ensure_ascii=False).encode("utf-8")) + 2
    if raw_size <= budget and len(policies) <= max_pols and len(grants) <= max_grants:
        return [asset]

    base = dict(asset)
    if raw_size > budget and base.get("ddl"):
        base["ddl"] = (base["ddl"] or "")[:4000]
    if (
        len(json.dumps(base, ensure_ascii=False).encode("utf-8")) + 2 <= budget
        and len(policies) <= max_pols
        and len(grants) <= max_grants
    ):
        return [base]

    # Separate policies/grants/sample_data/sample_queries into bounded follow-up chunks.
    sample_data = base.pop("sample_data", None)
    sample_data_inc = bool(base.pop("sample_data_included", False))
    sample_queries = list(base.pop("sample_queries", None) or [])
    sample_queries_inc = bool(base.pop("sample_queries_included", False))
    base["policies"] = []
    base["grants"] = []
    base["policies_included"] = False
    base["grants_included"] = False
    out: list[dict[str, Any]] = [base]

    if sample_data_inc and sample_data is not None:
        out.append(
            {
                "asset_key": asset["asset_key"],
                "database": asset["database"],
                "schema": asset["schema"],
                "name": asset["name"],
                "security_only": True,
                "sample_data_included": True,
                "sample_data": sample_data,
            }
        )
    if sample_queries_inc:
        out.append(
            {
                "asset_key": asset["asset_key"],
                "database": asset["database"],
                "schema": asset["schema"],
                "name": asset["name"],
                "security_only": True,
                "sample_queries_included": True,
                "sample_queries": sample_queries[:20],
            }
        )

    def _emit_security_chunks(items: list[dict[str, Any]], field: str, cap: int) -> None:
        chunk: list[dict[str, Any]] = []
        used = 256
        for item in items:
            sz = len(json.dumps(item, ensure_ascii=False).encode("utf-8")) + 2
            if chunk and (used + sz > budget or len(chunk) >= cap):
                out.append(
                    {
                        "asset_key": asset["asset_key"],
                        "database": asset["database"],
                        "schema": asset["schema"],
                        "name": asset["name"],
                        "security_only": True,
                        "policies": chunk if field == "policies" else [],
                        "grants": chunk if field == "grants" else [],
                        "policies_included": False,
                        "grants_included": False,
                    }
                )
                chunk = []
                used = 256
            chunk.append(item)
            used += sz
        if chunk:
            out.append(
                {
                    "asset_key": asset["asset_key"],
                    "database": asset["database"],
                    "schema": asset["schema"],
                    "name": asset["name"],
                    "security_only": True,
                    "policies": chunk if field == "policies" else [],
                    "grants": chunk if field == "grants" else [],
                    "policies_included": False,
                    "grants_included": False,
                }
            )

    if policies:
        _emit_security_chunks(policies, "policies", max_pols)
    if grants:
        _emit_security_chunks(grants, "grants", max_grants)
    return out


def _chunk_assets(assets: list[dict[str, Any]], scope: dict[str, Any], service_id: str, service_name: str,
                  chunk_bytes: int, chunk_assets: int, warnings: list[str]) -> list[dict[str, Any]]:
    """Split assets into batches each safely under the API 1 MiB body limit."""
    budget = max(2000, int(chunk_bytes))
    expanded: list[dict[str, Any]] = []
    for a in assets:
        expanded.extend(_split_oversized_security(a, budget))
    facets: list[dict[str, Any]] = []
    current: list[dict[str, Any]] = []
    used = 0
    for a in expanded:
        size = len(json.dumps(a, ensure_ascii=False).encode("utf-8")) + 2
        if current and (used + size > budget or len(current) >= chunk_assets):
            facets.append({"assets": current})
            current = []
            used = 0
        # If a single asset still exceeds the budget, strip DDL to keep the chunk sendable.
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
    max_edges: int = 2000,
    max_col_edges: int = 5000,
) -> list[dict[str, Any]]:
    """Pack edges/column_edges into metadata-only facets whose JSON stays under
    both facet_budget (bytes) and the API schema maxItems caps."""
    groups: list[dict[str, Any]] = []
    cur_edges: list[dict[str, Any]] = []
    cur_cols: list[dict[str, Any]] = []
    used = 2
    for edge in edges:
        size = len(json.dumps(edge, ensure_ascii=False).encode("utf-8")) + 2
        if (cur_edges or cur_cols) and (used + size > facet_budget or len(cur_edges) >= max_edges):
            groups.append({"edges": cur_edges, "column_edges": cur_cols})
            cur_edges, cur_cols, used = [], [], 2
        cur_edges.append(edge)
        used += size
    for ce in col_edges:
        size = len(json.dumps(ce, ensure_ascii=False).encode("utf-8")) + 2
        if (cur_edges or cur_cols) and (used + size > facet_budget or len(cur_cols) >= max_col_edges):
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
    finalize: bool = True,
    policies_included: bool = False,
    grants_included: bool = False,
    dq_scores: list[dict[str, Any]] | None = None,
    marketplace_listings: list[dict[str, Any]] | None = None,
    marketplace_listings_included: bool = False,
    batch_offset: int = 0,
    batch_total: int | None = None,
) -> list[dict[str, Any]]:
    """Build chunked ingestion events for metadata.lensadata_snowflake.

    Edges are attached to the chunk holding their target asset when they fit;
    any remaining edges/column_edges are emitted as metadata-only batches sharing
    the same run_id, so every event stays under the API's 1 MiB body limit.
    ``edges``/``column_edges`` are always arrays (never null).

    ``finalize`` marks the last emitted batch as is_final/finalize (stale
    detection); pass ``finalize=False`` when query-history batches follow and
    emit the finalize marker on the last of those. ``batch_offset``/``batch_total``
    let several build calls share one monotonically numbered batch sequence.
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
            if used + sz <= facet_budget and len(kept_e2) < 2000:
                kept_e2.append(e)
                used += sz
            else:
                overflow_edges.append(e)
        for ce in kept_cols:
            sz = len(json.dumps(ce, ensure_ascii=False).encode("utf-8")) + 2
            if used + sz <= facet_budget and len(kept_c2) < 5000:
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

    # Pack marketplace listings into dedicated metadata-only batches (<=200 items & under facet_budget).
    mp_list = list(marketplace_listings or [])
    if mp_list:
        cur_mp: list[dict[str, Any]] = []
        used_mp = 256
        for item in mp_list:
            sz = len(json.dumps(item, ensure_ascii=False).encode("utf-8")) + 2
            if cur_mp and (used_mp + sz > facet_budget or len(cur_mp) >= 200):
                raw_facets.append({"assets": [], "edges": [], "column_edges": [], "marketplace_listings": cur_mp})
                cur_mp = []
                used_mp = 256
            cur_mp.append(item)
            used_mp += sz
        if cur_mp:
            raw_facets.append({"assets": [], "edges": [], "column_edges": [], "marketplace_listings": cur_mp})

    local_total = len(raw_facets)
    total = max(local_total, int(batch_total or 0) + batch_offset)
    events: list[dict[str, Any]] = []
    for idx, facet in enumerate(raw_facets):
        abs_idx = batch_offset + idx
        is_last = finalize and idx == local_total - 1
        batch_mp = list(facet.get("marketplace_listings") or [])
        events.append(
            {
                "event_type": event_type,
                "event_time": event_time,
                "producer": producer,
                "run_id": run_id,
                "job": {"namespace": "snowflake", "name": service_name or "ingest"},
                "metadata": {
                    "lensadata_snowflake": {
                        "batch_index": abs_idx,
                        "batch_total": max(1, total),
                        "is_final": is_last,
                        "finalize": is_last,
                        "policies_included": bool(policies_included) if is_last else False,
                        "grants_included": bool(grants_included) if is_last else False,
                        "marketplace_listings_included": bool(marketplace_listings_included or batch_mp) if (is_last or batch_mp) else False,
                        "service_id": service_id,
                        "service_name": service_name,
                        "scope": scope,
                        "assets": facet["assets"],
                        "edges": facet["edges"],
                        "column_edges": facet["column_edges"],
                        "dq_scores": list(dq_scores or []) if is_last else [],
                        "marketplace_listings": batch_mp,
                        "warnings": warns if is_last else [],
                    }
                },
            }
        )
    return events


def _run_ingest_snowflake_legacy(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator=None,
    dry_run: bool = False,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
) -> tuple[int, dict[str, Any]]:
    """Non-resumable, non-checkpointed Snowflake ingest (kept for tests/CLI use)."""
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
                batch_size=_qh_settings(cfg)["batch_size"],
                run_id=run_id,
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
                logger.error("snowflake_chunk_failed", extra={"batch_index": i, "status": resp.status_code, "body": resp.text[:300], "kind": "snowflake_metadata"})
            else:
                logger.debug("snowflake_chunk_sent", extra={"batch_index": i, "total": len(events), "status": resp.status_code, "kind": "snowflake_metadata"})
        for i, ev in enumerate(query_events):
            resp = client.send_raw_event(ev)
            if resp.status_code >= 300:
                failures += 1
                logger.warning("snowflake_query_chunk_failed", extra={"index": i, "status": resp.status_code, "body": resp.text[:300]})
            else:
                logger.debug("snowflake_query_chunk_sent", extra={"index": i, "total": len(query_events), "status": resp.status_code})
        summary["failures"] = failures
        if failures:
            summary["error"] = "one or more chunks failed"
        return (1 if failures else 0), summary


def _post_progress(api_url: str, token: str, run_id: str, progress: dict[str, Any], *, status: str | None = None,
                   checkpoint_path: str | None = None, best_effort: bool = True,
                   query_history_watermark: str | None = None,
                   access_history_watermark: str | None = None) -> None:
    """Push progress (and optionally status) to the API control-plane endpoint."""
    import httpx

    if not api_url or not token or not run_id:
        return
    url = api_url.rstrip("/") + f"/api/v1/ingestion/runs/{run_id}/progress"
    body: dict[str, Any] = {"progress": progress}
    if status:
        body["status"] = status
    if checkpoint_path:
        body["checkpoint_path"] = checkpoint_path
    if query_history_watermark:
        body["query_history_watermark"] = query_history_watermark
    if access_history_watermark:
        body["access_history_watermark"] = access_history_watermark
    try:
        with httpx.Client(timeout=10.0) as client:
            resp = client.post(url, json=body, headers={"Authorization": f"Bearer {token}"})
            if resp.status_code >= 300 and not best_effort:
                logger.warning("snowflake_progress_failed", extra={"status": resp.status_code, "run_id": run_id})
    except Exception as exc:  # noqa: BLE001 - progress is advisory, never fail the run
        logger.debug("snowflake_progress_error %s", exc)


def run_ingest_snowflake(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator=None,
    dry_run: bool = False,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
    use_checkpoint: bool | None = None,
) -> tuple[int, dict[str, Any]]:
    """Execute a Snowflake extraction + chunked POST with resumable checkpoints.

    State is kept under <UPLOADS_DIR>/checkpoints/<run_id>/ (phase results and
    query-history cursor). A resumed run (same run_id, existing checkpoint) skips
    already-finished phases and continues query-history windows from the stored
    cursor. Set ``SNOWFLAKE_STATEFUL=0`` (or pass use_checkpoint=False) to disable.
    """
    if use_checkpoint is None:
        env = os.environ.get("SNOWFLAKE_STATEFUL", "1").strip().lower()
        use_checkpoint = env not in ("0", "false", "no", "off")
    if not use_checkpoint:
        return _run_ingest_snowflake_legacy(
            payload, api_url, token, validator=validator, dry_run=dry_run,
            chunk_bytes=chunk_bytes, chunk_assets=chunk_assets,
        )
    return _run_ingest_snowflake_stateful(
        payload, api_url, token, validator=validator, dry_run=dry_run,
        chunk_bytes=chunk_bytes, chunk_assets=chunk_assets,
    )


def _send_events(client, events: list[dict[str, Any]], *, kind: str, failures: list[dict[str, Any]]) -> int:
    """POST events sequentially; record failures. Returns count of accepted events."""
    accepted = 0
    for i, ev in enumerate(events):
        resp = client.send_raw_event(ev)
        if resp.status_code >= 300:
            failures.append({"kind": kind, "index": i, "status": resp.status_code, "body": resp.text[:300]})
            logger.error("snowflake_chunk_failed", extra={"kind": kind, "batch_index": i, "status": resp.status_code, "body": resp.text[:300]})
        else:
            accepted += 1
            logger.debug("snowflake_chunk_sent", extra={"kind": kind, "batch_index": i, "total": len(events), "status": resp.status_code})
    return accepted


def _lineage_to_dict(lin: Any) -> dict[str, Any]:
    return {
        "query_id": lin.query_id,
        "dialect": lin.dialect,
        "executed_at": lin.executed_at,
        "target_asset_key": lin.target_asset_key,
        "table_edges": list(lin.table_edges or []),
        "column_edges": list(lin.column_edges or []),
        "target_columns": list(lin.target_columns or []),
        "target_table": dict(lin.target_table or {}),
    }


def _lineage_from_dict(d: dict[str, Any]) -> Any:
    from .query_history_parser import QueryLineage

    return QueryLineage(
        query_id=str(d.get("query_id") or ""),
        dialect=str(d.get("dialect") or "snowflake"),
        executed_at=str(d.get("executed_at") or "1970-01-01T00:00:00Z"),
        target_asset_key=str(d.get("target_asset_key") or ""),
        table_edges=list(d.get("table_edges") or []),
        column_edges=list(d.get("column_edges") or []),
        target_columns=list(d.get("target_columns") or []),
        target_table=dict(d.get("target_table") or {}) or None,
    )


def _run_ingest_snowflake_stateful(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator=None,
    dry_run: bool = False,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
) -> tuple[int, dict[str, Any]]:
    """Stateful/resumable Snowflake ingest: checkpoint per phase, cursor per query window."""
    from . import snowflake_checkpoint as ckpt
    from .client import IngestionClient

    cfg = dict(payload.get("connection_config") or {})
    run_id = _norm(payload.get("run_id")) or f"sf-{int(datetime.now(timezone.utc).timestamp())}"
    service_id = _norm(payload.get("service_id"))
    service_name = _norm(payload.get("service_name")) or _norm(cfg.get("service_name")) or "snowflake"
    prefix = (service_name or "snowflake").lower()
    settings = _qh_settings(cfg)
    include_gl = _as_bool(cfg.get("include_get_lineage"), False)
    # QUERY_HISTORY now runs alongside GET_LINEAGE (they complement each other:
    # GET_LINEAGE catches MERGE/task/stream edges; query history adds parser
    # column lineage and non-DDL operations). Kept opt-in via the toggle.
    include_qh = _as_bool(cfg.get("include_query_history"), False)
    include_ah = _as_bool(cfg.get("include_access_history"), False)
    now = datetime.now(timezone.utc)
    qh_start = effective_history_start(now, settings["lookback_hours"], settings["incremental"], _norm(cfg.get("query_history_watermark")) or None)
    ah_start = effective_history_start(now, settings["lookback_hours"], True, _norm(cfg.get("access_history_watermark")) or None)

    with runlog.session(run_id, api_url=api_url, token=token):
        state = ckpt.load_state(run_id)
        if state.get("status") == "completed":
            ckpt.clear_run(run_id)
            state = {}
        resumed = bool(state)
        phases: list[str] = list(state.get("phases") or [])
        progress: dict[str, Any] = dict(state.get("progress") or {})
        warnings: list[str] = list(state.get("warnings") or [])

        def _persist(status: str = "running", progress_extra: dict[str, Any] | None = None) -> str:
            payload_state: dict[str, Any] = {
                "status": status, "phases": phases, "progress": progress, "warnings": warnings,
                "query_history": qh_state,
                "access_history": ah_state,
            }
            path = ckpt.save_state(run_id, payload_state)
            p = progress if progress_extra is None else {**progress, **progress_extra}
            _post_progress(
                api_url, token, run_id, p,
                status="completed" if status == "completed" else None,
                checkpoint_path=path,
                query_history_watermark=qh_state.get("completed_through") if qh_state.get("done") else None,
                access_history_watermark=ah_state.get("completed_through") if ah_state.get("done") else None,
            )
            return path

        def _mark(phase: str, **info: Any) -> None:
            if phase not in phases:
                phases.append(phase)
            progress["phase"] = phase
            progress["phases_done"] = list(phases)
            progress["updated_at"] = _now_iso()
            if info:
                progress.update(info)
            _persist()

        qh_state: dict[str, Any] = dict(state.get("query_history") or {})
        ah_state: dict[str, Any] = dict(state.get("access_history") or {})
        objects: list[dict[str, Any]] = ckpt.load_json(run_id, "objects.json", []) or []
        sv_edges: list[dict[str, Any]] = ckpt.load_json(run_id, "sv_edges.json", []) or []
        dep_edges: list[dict[str, Any]] = ckpt.load_json(run_id, "deps.json", []) or []
        dq_scores: list[dict[str, Any]] = ckpt.load_json(run_id, "dq_scores.json", []) or []
        marketplace_listings: list[dict[str, Any]] = ckpt.load_json(run_id, "marketplace_listings.json", []) or []
        policies_ok: bool = bool(progress.get("policies_ok", False))
        grants_ok: bool = bool(progress.get("grants_ok", False))
        mp_included: bool = bool(progress.get("marketplace_listings_included", False))
        gl_cached = ckpt.load_json(run_id, "get_lineage.json", {}) or {}
        gl_table_edges: list[dict[str, Any]] = list(gl_cached.get("table_edges") or [])
        gl_column_edges: list[dict[str, Any]] = list(gl_cached.get("column_edges") or [])
        ah_cached = ckpt.load_json(run_id, "access_history.json", {}) or {}
        ah_table_edges: list[dict[str, Any]] = list(ah_cached.get("table_edges") or [])
        ah_column_edges: list[dict[str, Any]] = list(ah_cached.get("column_edges") or [])
        cached_extract = ckpt.load_json(run_id, "extract.json", {}) or {}
        assets: list[dict[str, Any]] = cached_extract.get("assets") or []
        edges: list[dict[str, Any]] = cached_extract.get("edges") or []
        column_edges: list[dict[str, Any]] = cached_extract.get("column_edges") or []
        query_lineages: list[Any] = []
        if "query_history" in phases and include_qh:
            for line in ckpt.load_jsonl(run_id, "queries.jsonl"):
                lin = _lineage_from_dict(line)
                if lin.query_id:
                    query_lineages.append(lin)

        scope = {"databases": cfg.get("databases_include") or [], "schemas": cfg.get("schemas_exclude") or [],
                 "include_views": _as_bool(cfg.get("include_views"), True)}

        # --- Phase 1: metadata extract (resumable phase by phase) ------------------
        needs_metadata = ("extract" not in phases) and any(
            p not in phases
            for p in (
                "tables", "semantic_views", "columns", "constraints_ddl", "tags",
                "policies", "grants", "sample_data", "sample_queries", "object_dependencies",
            )
        )
        if needs_metadata:
            log_event("snowflake_run_started", "info", run_id=run_id, service_id=service_id,
                      service_name=service_name, resumed=resumed,
                      databases_include=list(cfg.get("databases_include") or []))
            progress["message"] = "extracting metadata"
            _persist()
            conn = build_connection(cfg)
            log_event("snowflake_connected", "info")
            try:
                cur = _LoggingCursor(conn.cursor())
                if "tables" not in phases:
                    t0 = time.monotonic()
                    objects = _extract_objects(cur, cfg, warnings)
                    log_event("phase_done", "info", phase="tables", objects=len(objects),
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("tables", tables_total=len(objects))
                else:
                    log_event("phase_resumed", "info", phase="tables", objects=len(objects))

                if "semantic_views" not in phases:
                    t0 = time.monotonic()
                    sv_objects, sv_edges = _extract_semantic_views(cur, cfg, prefix, warnings)
                    if sv_objects:
                        existing_keys = {(o["database"], o["schema"], o["name"]) for o in objects}
                        for sv in sv_objects:
                            k = (sv["database"], sv["schema"], sv["name"])
                            if k not in existing_keys:
                                objects.append(sv)
                                existing_keys.add(k)
                    log_event("phase_done", "info", phase="semantic_views", count=len(sv_objects),
                              edges=len(sv_edges), duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    ckpt.save_json(run_id, "sv_edges.json", sv_edges)
                    _mark("semantic_views", semantic_views_total=len(sv_objects))
                else:
                    log_event("phase_resumed", "info", phase="semantic_views", edges=len(sv_edges))

                if "columns" not in phases:
                    t0 = time.monotonic()
                    _attach_columns(cur, cfg, objects, warnings)
                    cols_total = sum(len(o["columns"]) for o in objects)
                    log_event("phase_done", "info", phase="columns", columns=cols_total,
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("columns", columns_total=cols_total)
                else:
                    log_event("phase_resumed", "info", phase="columns")

                if "constraints_ddl" not in phases:
                    t0 = time.monotonic()
                    _attach_constraints(cur, cfg, objects, warnings)
                    _attach_ddl(cur, cfg, objects, warnings)
                    log_event("phase_done", "info", phase="constraints_ddl",
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("constraints_ddl")
                else:
                    log_event("phase_resumed", "info", phase="constraints_ddl")

                if "tags" not in phases:
                    t0 = time.monotonic()
                    _attach_tags(cur, cfg, objects, warnings)
                    tags_total = sum(len(o["tags"]) for o in objects)
                    log_event("phase_done", "info", phase="tags", tags=tags_total,
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("tags", tags_total=tags_total)
                else:
                    log_event("phase_resumed", "info", phase="tags")

                if "policies" not in phases:
                    t0 = time.monotonic()
                    policies_ok = _attach_policies(cur, cfg, objects, warnings)
                    pol_total = sum(len(o.get("policies") or []) for o in objects)
                    log_event("phase_done", "info", phase="policies", refs=pol_total, ok=policies_ok,
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("policies", policies_total=pol_total, policies_ok=policies_ok)
                else:
                    log_event("phase_resumed", "info", phase="policies")

                if "grants" not in phases:
                    t0 = time.monotonic()
                    grants_ok = _attach_grants(cur, cfg, objects, warnings)
                    grants_total = sum(len(o.get("grants") or []) for o in objects)
                    log_event("phase_done", "info", phase="grants", grants=grants_total, ok=grants_ok,
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("grants", grants_total=grants_total, grants_ok=grants_ok)
                else:
                    log_event("phase_resumed", "info", phase="grants")

                if "sample_data" not in phases:
                    t0 = time.monotonic()
                    sampled_n, skipped_n = _extract_sample_data(cur, cfg, objects, warnings)
                    log_event("phase_done", "info", phase="sample_data", sampled=sampled_n, skipped=skipped_n,
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("sample_data", sampled_assets=sampled_n)
                else:
                    log_event("phase_resumed", "info", phase="sample_data")

                if "sample_queries" not in phases:
                    t0 = time.monotonic()
                    hist_n, starter_n = _extract_sample_queries(cur, cfg, prefix, objects, warnings)
                    log_event("phase_done", "info", phase="sample_queries", assets_with_history=hist_n,
                              starter_generated=starter_n, duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "objects.json", objects)
                    _mark("sample_queries", sample_queries_history=hist_n, sample_queries_starter=starter_n)
                else:
                    log_event("phase_resumed", "info", phase="sample_queries")

                if "object_dependencies" not in phases:
                    dep_edges = extract_object_dependencies(cur, prefix, cfg.get("databases_include") or [], warnings)
                    log_event("phase_done", "info", phase="object_dependencies", edges=len(dep_edges))
                    ckpt.save_json(run_id, "deps.json", dep_edges)
                    _mark("object_dependencies", dependencies_total=len(dep_edges))
                else:
                    log_event("phase_resumed", "info", phase="object_dependencies", edges=len(dep_edges))

                if _as_bool(cfg.get("include_dq_scores"), False) and "dq_scores" not in phases:
                    t0 = time.monotonic()
                    dq_scores = extract_dq_current_scores(cur, cfg, prefix, warnings)
                    log_event("phase_done", "info", phase="dq_scores", count=len(dq_scores),
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "dq_scores.json", dq_scores)
                    _mark("dq_scores", dq_scores_total=len(dq_scores))

                if _as_bool(cfg.get("include_marketplace_listings"), True) and "marketplace_listings" not in phases:
                    t0 = time.monotonic()
                    marketplace_listings = _extract_marketplace_listings(cur, cfg, prefix, objects, warnings)
                    mp_included = True
                    members_total = sum(len(x.get("member_asset_keys") or []) for x in marketplace_listings)
                    log_event("phase_done", "info", phase="marketplace_listings", count=len(marketplace_listings),
                              members=members_total, warnings=len(warnings),
                              duration_ms=round((time.monotonic() - t0) * 1000, 1))
                    ckpt.save_json(run_id, "marketplace_listings.json", marketplace_listings)
                    _mark("marketplace_listings", marketplace_listings_total=len(marketplace_listings),
                          marketplace_listings_included=True)
                elif "marketplace_listings" in phases:
                    log_event("phase_resumed", "info", phase="marketplace_listings", count=len(marketplace_listings))
            finally:
                try:
                    conn.close()
                except Exception:  # noqa: BLE001
                    pass

        # --- Phase 1b: GET_LINEAGE (opt-in, expensive; chunked checkpoint) ----------
        if include_gl and "get_lineage" not in phases and "get_lineage_unavailable" not in phases:
            gl_state = dict(state.get("get_lineage") or {})
            start_index = int(gl_state.get("next_index", 0) or 0)
            progress["phase"] = "get_lineage"
            progress["get_lineage_done"] = start_index
            progress["get_lineage_total"] = len(objects)
            progress["updated_at"] = _now_iso()
            _persist()

            def _on_gl_chunk(done: int, total: int, t_edges: list[dict[str, Any]], c_edges: list[dict[str, Any]]) -> None:
                ckpt.save_json(run_id, "get_lineage.json", {
                    "next_index": done, "table_edges": t_edges, "column_edges": c_edges,
                })
                progress["get_lineage_done"] = done
                progress["get_lineage_total"] = total
                progress["get_lineage_table_edges"] = len(t_edges)
                progress["get_lineage_column_edges"] = len(c_edges)
                progress["updated_at"] = _now_iso()
                _persist()

            try:
                if not objects:
                    _mark("get_lineage", get_lineage_done=0, get_lineage_total=0)
                else:
                    t_edges, c_edges, _done = extract_get_lineage_for_objects(
                        cfg, objects, prefix, warnings,
                        start_index=start_index,
                        on_chunk=_on_gl_chunk,
                        initial_table_edges=gl_table_edges,
                        initial_column_edges=gl_column_edges,
                    )
                    gl_table_edges, gl_column_edges = t_edges, c_edges
                    ckpt.save_json(run_id, "get_lineage.json", {
                        "next_index": len(objects), "table_edges": t_edges, "column_edges": c_edges,
                    })
                    log_event("phase_done", "info", phase="get_lineage", objects=len(objects),
                              table_edges=len(t_edges), column_edges=len(c_edges))
                    _mark("get_lineage", get_lineage_done=len(objects), get_lineage_total=len(objects),
                          get_lineage_table_edges=len(t_edges), get_lineage_column_edges=len(c_edges))
            except Exception as exc:  # noqa: BLE001 - opt-in capability degrades to warning
                warnings.append(f"GET_LINEAGE unavailable: {_sanitize_error(str(exc))}")
                log_event("get_lineage_failed", "warning", error=_sanitize_error(str(exc)))
                _mark("get_lineage_unavailable")
        elif include_gl and "get_lineage" in phases:
            log_event("phase_resumed", "info", phase="get_lineage", table_edges=len(gl_table_edges),
                      column_edges=len(gl_column_edges))

        if "extract" not in phases:
            t0 = time.monotonic()
            assets = build_assets_from_objects(objects, prefix, policies_included=policies_ok, grants_included=grants_ok)
            edges, column_edges = build_snowflake_lineage(
                assets, prefix, list(dep_edges) + list(sv_edges) + gl_table_edges, warnings
            )
            # GET_LINEAGE / ACCESS_HISTORY table edges are additive (supplement DDL).
            if gl_table_edges:
                seen_edge = {
                    (e.get("source_asset_key"), e.get("target_asset_key"), e.get("edge_source", "snowflake_ddl"))
                    for e in edges
                }
                for te in gl_table_edges:
                    key = (te.get("source_asset_key"), te.get("target_asset_key"), te.get("edge_source", "snowflake_ddl"))
                    if key in seen_edge:
                        continue
                    seen_edge.add(key)
                    edges.append(te)
            # GET_LINEAGE / ACCESS_HISTORY column edges (from COLUMN calls) supplement DDL column lineage.
            if gl_column_edges:
                seen_col = {
                    (c.get("source_asset_key"), c.get("source_column"), c.get("target_asset_key"), c.get("target_column"), c.get("edge_source", "snowflake_ddl"))
                    for c in column_edges
                }
                for ce in gl_column_edges:
                    key = (ce.get("source_asset_key"), ce.get("source_column"), ce.get("target_asset_key"), ce.get("target_column"), ce.get("edge_source", "snowflake_ddl"))
                    if key in seen_col:
                        continue
                    seen_col.add(key)
                    column_edges.append(ce)
            ckpt.save_json(run_id, "extract.json", {
                "assets": assets, "edges": edges, "column_edges": column_edges,
            })
            log_event("snowflake_extract_done", "info", assets=len(assets), edges=len(edges),
                      column_edges=len(column_edges), warnings=len(warnings),
                      duration_ms=round((time.monotonic() - t0) * 1000, 1))
            _mark("extract", assets_total=len(assets), edges_total=len(edges),
                  column_edges_total=len(column_edges))
        else:
            log_event("phase_resumed", "info", phase="extract", assets=len(assets), edges=len(edges))

        # --- Phase 2: query history (windowed + cursor + checkpoint) ---------------
        # Incremental: start from the stored watermark (or lookback when absent).
        # The watermark only advances when every window was fully consumed; if the
        # query `limit` stopped early, the next run re-reads the remaining window.
        qh_done = ("query_history" in phases) or ("query_history_unavailable" in phases) or (not include_qh)
        if not qh_done:
            if not qh_state:
                qh_state = {
                    "lookback_hours": settings["lookback_hours"],
                    "window_hours": settings["window_hours"],
                    "limit": settings["limit"],
                    "batch_size": settings["batch_size"],
                    "workers": settings["workers"],
                    "incremental": settings["incremental"],
                    "windows": [
                        {"start": _fmt_sf_ts(ws), "end": _fmt_sf_ts(we)}
                        for ws, we in windows_between(qh_start, now, settings["window_hours"])
                    ],
                    "window_index": 0,
                    "cursor": None,
                    "fetched": 0,
                    "parsed_shapes": [],
                    "done": False,
                    "completed_through": None,
                    "truncated": False,
                }
                progress["message"] = "query history"
                progress["phase"] = "query_history"
                progress["updated_at"] = _now_iso()
                _persist()
            if not qh_state.get("done"):
                qconn = None
                qcur = None
                try:
                    qconn = build_connection(cfg)
                    qcur = _LoggingCursor(qconn.cursor())
                except Exception as exc:  # noqa: BLE001
                    warnings.append(f"QUERY_HISTORY connection failed: {_sanitize_error(str(exc))}")
                    log_event("query_history_connection_failed", "warning", error=_sanitize_error(str(exc)))
                if qcur is not None:
                    try:
                        windows = qh_state.get("windows") or []
                        schema = _schema_map_from_objects(objects)
                        seen_shapes = set(qh_state.get("parsed_shapes") or [])
                        last_seen_ts: str | None = None
                        while qh_state["window_index"] < len(windows) and qh_state["fetched"] < qh_state["limit"]:
                            win = windows[qh_state["window_index"]]
                            win_start = datetime.fromisoformat(win["start"].replace("Z", "+00:00"))
                            win_end = datetime.fromisoformat(win["end"].replace("Z", "+00:00"))
                            remaining = qh_state["limit"] - qh_state["fetched"]
                            rows = fetch_query_history_rows(
                                qcur, cfg.get("databases_include") or [],
                                window_start=win_start, window_end=win_end,
                                limit=remaining,
                                cursor=tuple(qh_state["cursor"]) if qh_state.get("cursor") else None,
                                include_copy_unload=settings["include_copy_unload"],
                                prefilter=settings["prefilter_sql"],
                                dedupe_sql=settings["dedupe_sql"],
                            )
                            if not rows:
                                qh_state["window_index"] += 1
                                qh_state["cursor"] = None
                            else:
                                last = rows[-1]
                                qh_state["cursor"] = [_iso(last.get("start_time")), _norm(last.get("query_id"))]
                                last_seen_ts = _iso(last.get("start_time")) or None
                                qh_state["fetched"] += len(rows)
                                if len(rows) < remaining:
                                    qh_state["window_index"] += 1
                                    qh_state["cursor"] = None
                                # Cross-window shape dedupe: a shape already parsed
                                # earlier in this run is skipped (the SQL QUALIFY
                                # already collapses repeated shapes inside a window).
                                fresh = []
                                for r in rows:
                                    h = _norm(r.get("query_parameterized_hash")) or ("text:" + str(hash(" ".join(str(r.get("query_text") or "").split()).lower())))
                                    if h in seen_shapes:
                                        continue
                                    seen_shapes.add(h)
                                    fresh.append(r)
                                if fresh:
                                    batch_lineages = parse_query_history_rows(
                                        fresh, prefix, workers=qh_state.get("workers", 1), schema=schema,
                                    )
                                    query_lineages.extend(batch_lineages)
                                    ckpt.append_jsonl(run_id, "queries.jsonl", [_lineage_to_dict(l) for l in batch_lineages])
                            progress["query_history"] = {
                                "fetched": qh_state.get("fetched", 0),
                                "limit": qh_state.get("limit", settings["limit"]),
                                "window_index": qh_state.get("window_index", 0),
                                "windows_total": len(windows),
                                "parsed": len(query_lineages),
                                "distinct_shapes": len(seen_shapes),
                                "incremental": bool(qh_state.get("incremental")),
                            }
                            progress["updated_at"] = _now_iso()
                            _persist(progress_extra={})
                        qh_state["parsed_shapes"] = sorted(seen_shapes)
                        qh_state["done"] = True
                        if qh_state["window_index"] >= len(windows):
                            # All windows consumed: advance the watermark to the run's end.
                            qh_state["completed_through"] = _fmt_sf_ts(now)
                        else:
                            # Truncated by the shape limit: advance the watermark to the
                            # last processed row so the next run continues from there
                            # instead of re-reading the same oldest rows.
                            qh_state["truncated"] = True
                            qh_state["completed_through"] = last_seen_ts or _fmt_sf_ts(now)
                            warnings.append(
                                f"QUERY_HISTORY hit the limit ({qh_state['limit']} shapes); "
                                "watermark advanced to the last processed query — run again to continue"
                            )
                    except Exception as exc:  # noqa: BLE001 - degrade gracefully
                        warnings.append(f"QUERY_HISTORY unavailable (ACCOUNT_USAGE privileges?): {_sanitize_error(str(exc))}")
                        log_event("query_history_failed", "warning", error=_sanitize_error(str(exc)))
                        qh_state["done"] = True
                        _mark("query_history_unavailable")
                    finally:
                        try:
                            if qconn is not None:
                                qconn.close()
                        except Exception:  # noqa: BLE001
                            pass
                else:
                    qh_state["done"] = True
                if qh_state.get("done") and "query_history" not in phases and "query_history_unavailable" not in phases:
                    log_event("phase_done", "info", phase="query_history", lineaged_queries=len(query_lineages),
                              fetched=qh_state.get("fetched", 0), limit=qh_state.get("limit", settings["limit"]),
                              watermark=qh_state.get("completed_through"))
                    _mark("query_history", lineaged_queries_total=len(query_lineages))
        _persist(progress_extra={})

        # --- Phase 2b: ACCESS_HISTORY (SQL pushdown native table + column lineage) --
        ah_done = ("access_history" in phases) or ("access_history_unavailable" in phases) or (not include_ah)
        if not ah_done:
            if not ah_state:
                ah_state = {
                    "lookback_hours": settings["lookback_hours"],
                    "mode": "sql_pushdown",
                    "start": _fmt_sf_ts(ah_start),
                    "end": _fmt_sf_ts(now),
                    "table_edges": 0,
                    "column_edges": 0,
                    "done": False,
                    "completed_through": None,
                }
                progress["message"] = "access history"
                progress["phase"] = "access_history"
                progress["updated_at"] = _now_iso()
                _persist()
            if not ah_state.get("done"):
                aconn = None
                acur = None
                try:
                    aconn = build_connection(cfg)
                    acur = _LoggingCursor(aconn.cursor())
                except Exception as exc:  # noqa: BLE001
                    warnings.append(f"ACCESS_HISTORY connection failed: {_sanitize_error(str(exc))}")
                if acur is not None:
                    try:
                        dbs_inc = list(cfg.get("databases_include") or [])
                        t_ah = time.monotonic()
                        if dbs_inc:
                            t_edges, c_edges = fetch_access_history_edges_pushdown(
                                acur, dbs_inc, window_start=ah_start, window_end=now, service_name=prefix,
                            )
                        else:
                            raw_rows = fetch_access_history_rows(
                                acur, dbs_inc, window_start=ah_start, window_end=now,
                                limit=settings["limit"], cursor=None,
                            )
                            t_edges, c_edges = parse_access_history_rows(raw_rows, prefix, db_scope=set())
                        ah_table_edges = list(t_edges)
                        ah_column_edges = list(c_edges)
                        ckpt.save_json(run_id, "access_history.json", {
                            "table_edges": ah_table_edges,
                            "column_edges": ah_column_edges,
                        })
                        ah_state["table_edges"] = len(ah_table_edges)
                        ah_state["column_edges"] = len(ah_column_edges)
                        ah_state["done"] = True
                        ah_state["completed_through"] = _fmt_sf_ts(now)
                        progress["access_history"] = {
                            "mode": "sql_pushdown" if dbs_inc else "row_scan",
                            "table_edges": len(ah_table_edges),
                            "column_edges": len(ah_column_edges),
                            "duration_ms": round((time.monotonic() - t_ah) * 1000, 1),
                        }
                        progress["updated_at"] = _now_iso()
                        _persist(progress_extra={})
                    except Exception as exc:  # noqa: BLE001
                        warnings.append(f"ACCESS_HISTORY unavailable (Enterprise edition / privileges?): {_sanitize_error(str(exc))}")
                        log_event("access_history_failed", "warning", error=_sanitize_error(str(exc)))
                        ah_state["done"] = True
                        _mark("access_history_unavailable")
                    finally:
                        try:
                            if aconn is not None:
                                aconn.close()
                        except Exception:  # noqa: BLE001
                            pass
                else:
                    ah_state["done"] = True
                if ah_state.get("done") and "access_history" not in phases and "access_history_unavailable" not in phases:
                    log_event("phase_done", "info", phase="access_history",
                              table_edges=len(ah_table_edges), column_edges=len(ah_column_edges),
                              watermark=ah_state.get("completed_through"))
                    _mark("access_history")
        _persist(progress_extra={})

        # Merge ACCESS_HISTORY edges into the outbound snowflake edge lists (deduped).
        if ah_table_edges:
            seen_e = {
                (e.get("source_asset_key"), e.get("target_asset_key"), e.get("edge_source", "snowflake_ddl"))
                for e in edges
            }
            for te in ah_table_edges:
                k = (te.get("source_asset_key"), te.get("target_asset_key"), te.get("edge_source", "snowflake_access_history"))
                if k not in seen_e:
                    seen_e.add(k)
                    edges.append(te)
            progress["edges_total"] = len(edges)
        if ah_column_edges:
            seen_c = {
                (c.get("source_asset_key"), c.get("source_column"), c.get("target_asset_key"), c.get("target_column"), c.get("edge_source", "snowflake_ddl"))
                for c in column_edges
            }
            for ce in ah_column_edges:
                k = (ce.get("source_asset_key"), ce.get("source_column"), ce.get("target_asset_key"), ce.get("target_column"), ce.get("edge_source", "snowflake_access_history"))
                if k not in seen_c:
                    seen_c.add(k)
                    column_edges.append(ce)
            progress["column_edges_total"] = len(column_edges)

        # --- Phase 3: POST all events (idempotent on resume) ------------------------
        if "send" not in phases:
            from .query_history_parser import build_query_events

            total_qh_batches = 0
            if query_lineages:
                total_qh_batches = len(build_query_events(
                    query_lineages, platform="snowflake",
                    event_time=_now_iso(), batch_size=settings["batch_size"], run_id=run_id,
                ))
            snow_events = build_snowflake_events(
                assets, run_id=run_id, service_id=service_id, service_name=service_name,
                scope=scope, chunk_bytes=chunk_bytes, chunk_assets=chunk_assets,
                warnings=warnings, edges=edges, column_edges=column_edges,
                finalize=total_qh_batches == 0,
                policies_included=policies_ok,
                grants_included=grants_ok,
                dq_scores=dq_scores if total_qh_batches == 0 else None,
                marketplace_listings=marketplace_listings,
                marketplace_listings_included=mp_included,
            )
            all_events = list(snow_events)
            if total_qh_batches > 0:
                q_events = build_query_events(
                    query_lineages, platform="snowflake",
                    event_time=_now_iso(), batch_size=settings["batch_size"], run_id=run_id,
                )
                all_events.extend(q_events)
                all_events.append({
                    "event_type": "COMPLETE",
                    "event_time": _now_iso(),
                    "producer": PRODUCER,
                    "run_id": run_id,
                    "job": {"namespace": "snowflake", "name": service_name or "ingest"},
                    "metadata": {
                        "lensadata_snowflake": {
                            "batch_index": len(snow_events) + len(q_events),
                            "batch_total": len(snow_events) + len(q_events) + 1,
                            "is_final": True,
                            "finalize": True,
                            "policies_included": policies_ok,
                            "grants_included": grants_ok,
                            "marketplace_listings_included": mp_included,
                            "service_id": service_id,
                            "service_name": service_name,
                            "scope": scope,
                            "assets": [],
                            "edges": [],
                            "column_edges": [],
                            "dq_scores": dq_scores,
                            "marketplace_listings": [],
                            "warnings": warnings,
                        }
                    },
                })
            if validator is not None:
                for ev in all_events:
                    validator.validate(ev)
            if dry_run:
                return 0, {
                    "run_id": run_id, "assets": len(assets), "edges": len(edges),
                    "column_edges": len(column_edges), "query_lineages": len(query_lineages),
                    "events": len(all_events), "warnings": warnings, "failures": 0,
                }

            progress["events_total"] = len(all_events)
            progress["events_sent"] = 0
            progress["message"] = "sending events"
            progress["updated_at"] = _now_iso()
            _persist()
            client = IngestionClient(api_url, token, timeout=60.0)
            failures: list[dict[str, Any]] = []
            for idx, ev in enumerate(all_events):
                resp = client.send_raw_event(ev)
                if resp.status_code >= 300:
                    failures.append({"index": idx, "status": resp.status_code, "body": resp.text[:300]})
                    logger.error("snowflake_chunk_failed", extra={"batch_index": idx, "status": resp.status_code, "body": resp.text[:300]})
                else:
                    logger.debug("snowflake_chunk_sent", extra={"batch_index": idx, "total": len(all_events), "status": resp.status_code})
                progress["events_sent"] = idx + 1
                if (idx + 1) % 5 == 0 or idx == len(all_events) - 1:
                    progress["updated_at"] = _now_iso()
                    _persist()
            if failures:
                err = "; ".join(f"#{f['index']} HTTP {f['status']}: {f['body']}" for f in failures[:5])
                log_event("snowflake_send_failed", "error", failures=len(failures), error=err)
                progress["message"] = "send failed"
                progress["send_failures"] = len(failures)
                progress["updated_at"] = _now_iso()
                _persist()
                return 1, {
                    "run_id": run_id, "assets": len(assets), "edges": len(edges),
                    "column_edges": len(column_edges), "query_lineages": len(query_lineages),
                    "events": len(all_events), "warnings": warnings, "failures": failures,
                    "error": "one or more chunks failed",
                }
            phases.append("send")
            phases.append("finalize")
            progress["phase"] = "completed"
            progress["phases_done"] = list(phases)
            progress["message"] = "completed"
            progress["updated_at"] = _now_iso()
            _persist(status="completed")
            return 0, {
                "run_id": run_id, "assets": len(assets), "edges": len(edges),
                "column_edges": len(column_edges), "query_lineages": len(query_lineages),
                "events": len(all_events), "warnings": warnings, "failures": 0,
            }

        # Resume path: send+finalize already completed.
        progress["phase"] = "completed"
        progress["message"] = "completed"
        progress["updated_at"] = _now_iso()
        _persist(status="completed")
        return 0, {
            "run_id": run_id, "assets": len(assets), "edges": len(edges),
            "column_edges": len(column_edges), "query_lineages": len(query_lineages),
            "events": int(progress.get("events_total", 0) or 0),
            "warnings": warnings, "failures": 0,
        }
