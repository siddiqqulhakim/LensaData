"""Snowflake authentication, connection factory, and capability test probe."""

from __future__ import annotations

import base64
from typing import Any

from ..runlog import log_event
from .common import (
    SYSTEM_DATABASES,
    SnowflakeConfigError,
    _LoggingCursor,
    _norm,
    _quote_ident,
    _quote_sql_literal,
    _resolve_facade_attr,
    _sanitize_error,
)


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

    connect_fn = _resolve_facade_attr("build_connection", build_connection)
    try:
        conn = connect_fn(cfg)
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
        with _LoggingCursor(conn.cursor()) as cur:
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

            # databases probe (check each configured database independently so one failure does not block others)
            databases: list[str] = []
            cfg_dbs = [str(d).strip() for d in (cfg.get("databases_include") or []) if str(d).strip()]
            if cfg_dbs:
                for db in cfg_dbs:
                    try:
                        cur.execute(
                            "SELECT COUNT(*) FROM {db}.INFORMATION_SCHEMA.SCHEMATA".format(db=_quote_ident(db))
                        )
                        cur.fetchone()
                        databases.append(db)
                    except Exception as exc:  # noqa: BLE001
                        caps.setdefault("warnings", []).append(
                            f"database {db} probe failed: {_sanitize_error(str(exc))}"
                        )
            else:
                try:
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

            # OBJECT_DEPENDENCIES probe (WHERE 1=0 verifies view compilation & privileges without scanning rows)
            try:
                cur.execute("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES WHERE 1=0")
                cur.fetchone()
                caps["object_dependencies"] = True
            except Exception as exc:  # noqa: BLE001
                caps.setdefault("warnings", []).append(
                    f"ACCOUNT_USAGE.OBJECT_DEPENDENCIES unavailable (IMPORTED PRIVILEGES on SNOWFLAKE?): {_sanitize_error(str(exc))}"
                )

            # Fetch one sample table ONCE for both GET_LINEAGE and GET_DDL probes.
            target_db = (databases or cfg_dbs or [None])[0]
            probe_db = target_db if cfg_dbs else None
            sample_table_row: tuple[Any, ...] | None = None
            sample_table_err: Exception | None = None
            if target_db:
                try:
                    cur.execute(
                        f"SELECT TABLE_SCHEMA, TABLE_NAME FROM {_quote_ident(str(target_db))}.INFORMATION_SCHEMA.TABLES "
                        "WHERE TABLE_SCHEMA <> 'INFORMATION_SCHEMA' LIMIT 1"
                    )
                    sample_table_row = cur.fetchone()
                except Exception as exc:  # noqa: BLE001
                    sample_table_err = exc

            # GET_LINEAGE probe (Snowflake CORE lineage, opt-in expensive feature)
            if probe_db:
                try:
                    if sample_table_err is not None:
                        raise sample_table_err
                    if sample_table_row:
                        probe_target = f"{str(probe_db).upper()}.{str(sample_table_row[0]).upper()}.{str(sample_table_row[1]).upper()}"
                        # nosemgrep: python.lang.security.audit.formatted-sql-query, python.sqlalchemy.security.sqlalchemy-execute-raw-query
                        cur.execute(
                            "SELECT * FROM TABLE(SNOWFLAKE.CORE.GET_LINEAGE("
                            f"object_name => {_quote_sql_literal(probe_target)}, object_domain => 'TABLE', "
                            "direction => 'DOWNSTREAM', max_distance => 1)) LIMIT 1"
                        )
                        cur.fetchall()
                        caps["get_lineage"] = True
                except Exception as exc:  # noqa: BLE001 - optional capability
                    caps["get_lineage"] = False
                    caps.setdefault("warnings", []).append(
                        f"GET_LINEAGE unavailable (SNOWFLAKE.CORE.GET_LINEAGE / warehouse privileges?): {_sanitize_error(str(exc))}"
                    )

            # DDL + constraint + semantic views probes
            if target_db:
                try:
                    cur.execute(f"SHOW PRIMARY KEYS IN DATABASE {_quote_ident(target_db)}")
                    cur.fetchall()
                    caps["constraints_accessible"] = True
                except Exception as exc:  # noqa: BLE001
                    caps.setdefault("warnings", []).append(f"constraint probe failed: {_sanitize_error(str(exc))}")
                try:
                    if sample_table_err is not None:
                        raise sample_table_err
                    if sample_table_row:
                        qualified = f"{_quote_ident(target_db)}.{_quote_ident(sample_table_row[0])}.{_quote_ident(sample_table_row[1])}"
                        # nosemgrep: python.lang.security.audit.formatted-sql-query, python.sqlalchemy.security.sqlalchemy-execute-raw-query
                        cur.execute(f"SELECT GET_DDL('TABLE', {_quote_sql_literal(qualified)})")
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

            # Probe ACCOUNT_USAGE.LISTINGS once and reuse for both capability flags.
            au_listings_ok = False
            try:
                cur.execute("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.LISTINGS WHERE 1=0")
                cur.fetchone()
                au_listings_ok = True
            except Exception:  # noqa: BLE001
                au_listings_ok = False
            caps["marketplace_account_usage_accessible"] = au_listings_ok

            # Internal Marketplace / Organizational Listings probe (Milestone 3)
            try:
                cur.execute("SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE")
                cur.fetchall()
                caps["internal_marketplace_accessible"] = True
            except Exception:  # noqa: BLE001 - try ACCOUNT_USAGE / INFORMATION_SCHEMA fallbacks
                if au_listings_ok:
                    caps["internal_marketplace_accessible"] = True
                else:
                    try:
                        cur.execute("SELECT COUNT(*) FROM INFORMATION_SCHEMA.LISTINGS WHERE 1=0")
                        cur.fetchone()
                        caps["internal_marketplace_accessible"] = True
                    except Exception as exc2:  # noqa: BLE001
                        caps["internal_marketplace_accessible"] = False
                        caps.setdefault("warnings", []).append(
                            f"Snowflake Internal Marketplace listings unavailable (Organizational Listings / privileges?): {_sanitize_error(str(exc2))}"
                        )

            result["ok"] = True
            if not result["message"]:
                result["message"] = f"Connected as {caps.get('user', '')} with role {caps.get('role', '')}"
    finally:
        try:
            conn.close()
        except Exception:  # noqa: BLE001
            pass
    return result
