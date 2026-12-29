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
from datetime import datetime, timezone
from typing import Any, Iterable

logger = logging.getLogger("metadata_worker.snowflake")

DEFAULT_CHUNK_BYTES = 700_000
DEFAULT_CHUNK_ASSETS = 150
PRODUCER = "https://lensadata.local/ingestion-worker"
SYSTEM_DATABASES = {"SNOWFLAKE", "SNOWFLAKE_SAMPLE_DATA", "SNOWFLAKE_LEARNING_DB"}


class SnowflakeConfigError(RuntimeError):
    """Raised when a referenced env var / private key is missing or invalid."""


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


def _env_ref(cfg: dict[str, Any], key: str, required: bool = True) -> str:
    """Return the NAME of the referenced env var (never the value)."""
    name = _norm(cfg.get(key))
    if not name:
        if required:
            raise SnowflakeConfigError(f"connection_config.{key} is not configured")
        return ""
    return name


def _env_value(cfg: dict[str, Any], key: str, required: bool = True) -> str:
    name = _env_ref(cfg, key, required=required)
    if not name:
        return ""
    value = os.environ.get(name, "")
    if not value:
        raise SnowflakeConfigError(f"Environment variable {name} is not set or empty")
    return value


def _load_private_key_der(cfg: dict[str, Any]) -> bytes:
    """Load an RSA private key (PEM inline in env or from a file path) -> DER bytes."""
    from cryptography.hazmat.primitives import serialization

    key_env = _env_ref(cfg, "private_key_env", required=False)
    path_env = _env_ref(cfg, "private_key_path_env", required=False)
    if not key_env and not path_env:
        raise SnowflakeConfigError(
            "Key-pair auth requires connection_config.private_key_env or private_key_path_env"
        )

    raw = ""
    source = ""
    if key_env:
        raw = os.environ.get(key_env, "")
        source = key_env
    if not raw and path_env:
        key_path = os.environ.get(path_env, "")
        if not key_path:
            raise SnowflakeConfigError(f"Environment variable {path_env} (private key path) is not set or empty")
        try:
            with open(key_path, "r", encoding="utf-8") as fh:
                raw = fh.read()
        except OSError as exc:
            raise SnowflakeConfigError(f"Unable to read private key file referenced by {path_env}: {exc}") from exc
        source = path_env
    if not raw.strip():
        raise SnowflakeConfigError(f"Environment variable {source} is empty")

    raw = raw.strip()
    if "BEGIN" not in raw:
        # Allow base64-encoded PEM.
        try:
            decoded = base64.b64decode(raw, validate=True).decode("utf-8")
            if "BEGIN" in decoded:
                raw = decoded
        except Exception:  # noqa: BLE001 - not base64; treat as raw
            pass

    passphrase = ""
    pass_env = _env_ref(cfg, "private_key_passphrase_env", required=False)
    if pass_env:
        passphrase = os.environ.get(pass_env, "")
        if not passphrase:
            raise SnowflakeConfigError(f"Environment variable {pass_env} (private key passphrase) is not set or empty")

    try:
        key = serialization.load_pem_private_key(
            raw.encode("utf-8"),
            password=passphrase.encode("utf-8") if passphrase else None,
        )
    except Exception as exc:  # noqa: BLE001
        raise SnowflakeConfigError(
            f"Failed to parse RSA private key from {source}: {type(exc).__name__}"
        ) from exc
    return key.private_bytes(
        encoding=serialization.Encoding.DER,
        format=serialization.PrivateFormat.PKCS8,
        encryption_algorithm=serialization.NoEncryption(),
    )


def build_connection_params(cfg: dict[str, Any]) -> dict[str, Any]:
    """Build snowflake.connector.connect() kwargs from a service connection_config.

    Only env var names are stored in connection_config; values are read from os.environ.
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
        params["password"] = _env_value(cfg, "password_env", required=True)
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

    caps = result["capabilities"]
    try:
        cur = conn.cursor()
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
    warnings: list[str] = []
    conn = build_connection(cfg)
    try:
        cur = conn.cursor()
        objects = _extract_objects(cur, cfg, warnings)
        _attach_columns(cur, cfg, objects, warnings)
        _attach_constraints(cur, cfg, objects, warnings)
        _attach_ddl(cur, cfg, objects, warnings)
        _attach_tags(cur, cfg, objects, warnings)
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
    return assets, warnings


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
) -> list[dict[str, Any]]:
    """Build chunked ingestion events for metadata.lensadata_snowflake."""
    event_time = event_time or datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    warns = list(warnings or [])
    facets = _chunk_assets(assets, scope, service_id, service_name, chunk_bytes, chunk_assets, warns)
    total = len(facets)
    events: list[dict[str, Any]] = []
    for idx, facet in enumerate(facets):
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

    assets, warnings = extract_metadata(cfg, service_name)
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
    )
    if validator is not None:
        for ev in events:
            validator.validate(ev)
    summary = {"run_id": run_id, "assets": len(assets), "events": len(events), "warnings": warnings}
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
            logger.info("snowflake_chunk_sent", extra={"batch_index": i, "total": len(events), "status": resp.status_code})
    summary["failures"] = failures
    return (1 if failures else 0), summary