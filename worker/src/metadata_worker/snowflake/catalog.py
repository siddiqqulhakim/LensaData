"""Snowflake catalog metadata extraction: tables, columns, constraints, DDL, tags, assets."""

from __future__ import annotations

from typing import Any

from ..runlog import log_event
from .common import (
    _as_bool,
    _iso,
    _matches_any,
    _norm,
    _quote_ident,
    _quote_sql_literal,
    _rows_as_dicts,
    _sanitize_error,
    _select_databases,
    build_fqn,
)


def _extract_objects(cur, cfg: dict[str, Any], warnings: list[str]) -> list[dict[str, Any]]:
    """Enumerate tables/views/dynamic tables for the configured databases."""
    include_views = _as_bool(cfg.get("include_views"), True)
    schemas_exclude = cfg.get("schemas_exclude") or []
    tables_exclude = cfg.get("tables_exclude") or []
    objects: list[dict[str, Any]] = []
    seen_keys: set[tuple[str, str, str]] = set()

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

        # Detect dynamic tables + capture their rows/bytes stats in a single query.
        dynamic_names: set[tuple[str, str]] = set()
        dt_stats: dict[tuple[str, str], dict[str, Any]] = {}
        try:
            cur.execute(f"SHOW DYNAMIC TABLES IN DATABASE {_quote_ident(db)}")
            for r in _rows_as_dicts(cur):
                dt_key = (str(r.get("schema_name") or "").upper(), str(r.get("name") or "").upper())
                dynamic_names.add(dt_key)
                dt_stats[dt_key] = r
        except Exception:  # noqa: BLE001 - optional
            pass

        # Detect secure views from SHOW VIEWS IN DATABASE (INFORMATION_SCHEMA does not expose IS_SECURE).
        secure_views: set[tuple[str, str]] = set()
        if include_views:
            try:
                cur.execute(f"SHOW VIEWS IN DATABASE {_quote_ident(db)}")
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
            key_upper = (schema.upper(), name.upper())
            seen_keys.add((db.upper(), schema.upper(), name.upper()))
            is_dynamic = key_upper in dynamic_names
            table_type = "DYNAMIC TABLE" if is_dynamic else tt
            row_count = row.get("row_count")
            size = row.get("bytes")
            if is_dynamic:
                stat = dt_stats.get(key_upper)
                if stat:
                    if stat.get("rows") is not None:
                        row_count = stat.get("rows")
                    if stat.get("bytes") is not None:
                        size = stat.get("bytes")
            is_secure = key_upper in secure_views
            objects.append(
                {
                    "database": db.upper(),
                    "schema": schema.upper(),
                    "name": name.upper(),
                    "raw_database": db,
                    "raw_schema": schema,
                    "raw_name": name,
                    "table_type": table_type,
                    "is_secure": is_secure,
                    "account_usage_only": False,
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

    # Supplement with SNOWFLAKE.ACCOUNT_USAGE.TABLES so objects without direct
    # table-level grants on the governance role (invisible to INFORMATION_SCHEMA)
    # are still discovered and enriched with Snowflake metadata.
    if databases:
        db_in = ", ".join("'" + d.upper().replace("'", "''") + "'" for d in databases)
        try:
            cur.execute(
                "SELECT TABLE_CATALOG, TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE, ROW_COUNT, BYTES, "
                "CREATED, LAST_ALTERED, COMMENT, TABLE_OWNER, CLUSTERING_KEY, RETENTION_TIME "
                "FROM SNOWFLAKE.ACCOUNT_USAGE.TABLES "
                f"WHERE DELETED IS NULL AND TABLE_SCHEMA <> 'INFORMATION_SCHEMA' "
                f"AND UPPER(TABLE_CATALOG) IN ({db_in})"
            )
            au_rows = _rows_as_dicts(cur)
        except Exception:  # noqa: BLE001 - optional when ACCOUNT_USAGE is unavailable
            au_rows = []
        supplemented = 0
        for row in au_rows:
            db_raw = _norm(row.get("table_catalog"))
            schema = _norm(row.get("table_schema"))
            name = _norm(row.get("table_name"))
            if not db_raw or not schema or not name or schema.upper() == "INFORMATION_SCHEMA":
                continue
            full_key = (db_raw.upper(), schema.upper(), name.upper())
            if full_key in seen_keys:
                continue
            tt = _norm(row.get("table_type")).upper()
            if tt == "VIEW" and not include_views:
                continue
            if _matches_any(schema, schemas_exclude) or _matches_any(name, tables_exclude):
                continue
            seen_keys.add(full_key)
            row_count = row.get("row_count")
            size = row.get("bytes")
            objects.append(
                {
                    "database": db_raw.upper(),
                    "schema": schema.upper(),
                    "name": name.upper(),
                    "raw_database": db_raw,
                    "raw_schema": schema,
                    "raw_name": name,
                    "table_type": tt,
                    "is_secure": False,
                    "account_usage_only": True,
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
            supplemented += 1
        if supplemented > 0:
            log_event("account_usage_tables_supplemented", "info", objects=supplemented)
    return objects


def _attach_columns(cur, cfg: dict[str, Any], objects: list[dict[str, Any]], warnings: list[str]) -> None:
    schemas_exclude = cfg.get("schemas_exclude") or []
    tables_exclude = cfg.get("tables_exclude") or []
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    databases = sorted({o["database"] for o in objects if not o.get("account_usage_only")})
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
            raw_cname = str(r.get("column_name") or "")
            cname = _norm(raw_cname).upper()
            is_nullable = _norm(r.get("is_nullable")).upper()
            obj["columns"][cname] = {
                "name": cname,
                "raw_name": raw_cname or cname,
                "ordinal_position": int(r["ordinal_position"]) if isinstance(r.get("ordinal_position"), (int, float)) else None,
                "data_type": _norm(r.get("data_type")),
                "is_nullable": None if is_nullable == "" else is_nullable == "YES",
                "default_value": _norm(r.get("column_default")),
                "comment": _norm(r.get("comment")),
            }

    # Supplement columns for objects discovered via ACCOUNT_USAGE.TABLES (or
    # whose INFORMATION_SCHEMA.COLUMNS returned empty).
    missing_dbs = sorted({o["database"] for o in objects if not o["columns"]})
    if missing_dbs:
        db_in = ", ".join("'" + d.upper().replace("'", "''") + "'" for d in missing_dbs)
        try:
            cur.execute(
                "SELECT TABLE_CATALOG, TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, ORDINAL_POSITION, "
                "DATA_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COMMENT "
                "FROM SNOWFLAKE.ACCOUNT_USAGE.COLUMNS "
                f"WHERE DELETED IS NULL AND TABLE_SCHEMA <> 'INFORMATION_SCHEMA' "
                f"AND UPPER(TABLE_CATALOG) IN ({db_in})"
            )
            au_cols = _rows_as_dicts(cur)
        except Exception:  # noqa: BLE001 - optional
            au_cols = []
        for r in au_cols:
            db = _norm(r.get("table_catalog")).upper()
            schema = _norm(r.get("table_schema")).upper()
            table = _norm(r.get("table_name")).upper()
            obj = by_key.get((db, schema, table))
            if obj is None:
                continue
            raw_cname = str(r.get("column_name") or "")
            cname = _norm(raw_cname).upper()
            if not cname or cname in obj["columns"]:
                continue
            is_nullable = _norm(r.get("is_nullable")).upper()
            obj["columns"][cname] = {
                "name": cname,
                "raw_name": raw_cname or cname,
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
        if obj.get("ddl") or obj.get("account_usage_only"):
            obj.setdefault("ddl", "")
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
            cur.execute(f"SELECT GET_DDL({_quote_sql_literal(ddl_type)}, {_quote_sql_literal(qualified)})")
            row = cur.fetchone()
            obj["ddl"] = str(row[0]) if row and row[0] else ""
        except Exception as exc:  # noqa: BLE001
            obj["ddl"] = ""
            if obj.get("is_secure"):
                log_event("secure_view_ddl_restricted", "info", object=qualified)
                warnings.append(
                    f"DDL restricted for secure view {obj['database']}.{obj['schema']}.{obj['name']}; lineage falls back to OBJECT_DEPENDENCIES."
                )
                continue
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
    has_au_only = False
    for obj in objects:
        if obj.get("account_usage_only"):
            has_au_only = True
            continue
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
    if table_fn_ok > 0 and table_fn_failed == 0 and not has_au_only:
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
            if obj["tags"] and not obj.get("account_usage_only"):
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
