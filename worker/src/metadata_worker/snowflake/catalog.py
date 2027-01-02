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
    # Prefer per-object INFORMATION_SCHEMA table functions (immediate consistency
    # + inherited table tags + direct/classified column tags); fall back to
    # ACCOUNT_USAGE.TAG_REFERENCES for account_usage_only objects or failures.
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    seen_per_obj: dict[tuple[str, str, str], set[tuple[str, str, str, str]]] = {}

    def _append_tag(obj: dict[str, Any], tag_name: str, tag_value: str, level: str, col_name: str) -> None:
        if not tag_name:
            return
        k = (obj["database"], obj["schema"], obj["name"])
        dedup = seen_per_obj.setdefault(k, set())
        sig = (tag_name.upper(), tag_value, level.upper(), col_name.upper())
        if sig in dedup:
            return
        dedup.add(sig)
        obj["tags"].append(
            {
                "tag_name": tag_name,
                "tag_value": tag_value,
                "level": level.upper() or ("COLUMN" if col_name else "TABLE"),
                "column_name": col_name,
            }
        )

    info_schema_ok: set[tuple[str, str, str]] = set()
    table_fn_failed = 0
    has_au_only = False
    for obj in objects:
        if obj.get("account_usage_only"):
            has_au_only = True
            continue
        db_ident = _quote_ident(obj["database"])
        qualified = f"{db_ident}.{_quote_ident(obj['schema'])}.{_quote_ident(obj['name'])}"
        obj_key = (obj["database"], obj["schema"], obj["name"])
        rows = None
        try:
            # Fetch table-level tags (direct + inherited) and direct/classified column tags
            # (e.g. PRIVACY_CATEGORY, SEMANTIC_CATEGORY) in a single round-trip.
            # OBJECT_TYPE accepts 'TABLE' for all table-like objects (incl. views/dynamic tables).
            cur.execute(
                f"SELECT TAG_NAME, TAG_VALUE, LEVEL, COLUMN_NAME "
                f"FROM TABLE({db_ident}.INFORMATION_SCHEMA.TAG_REFERENCES('{qualified}', 'TABLE')) "
                f"UNION ALL "
                f"SELECT TAG_NAME, TAG_VALUE, LEVEL, COLUMN_NAME "
                f"FROM TABLE({db_ident}.INFORMATION_SCHEMA.TAG_REFERENCES_ALL_COLUMNS('{qualified}', 'TABLE')) "
                f"WHERE UPPER(LEVEL) = 'COLUMN' AND COLUMN_NAME IS NOT NULL"
            )
            rows = _rows_as_dicts(cur)
        except Exception:  # noqa: BLE001 - retry table-level only before ACCOUNT_USAGE fallback
            try:
                cur.execute(
                    f"SELECT TAG_NAME, TAG_VALUE, LEVEL, COLUMN_NAME "
                    f"FROM TABLE({db_ident}.INFORMATION_SCHEMA.TAG_REFERENCES('{qualified}', 'TABLE'))"
                )
                rows = _rows_as_dicts(cur)
            except Exception:  # noqa: BLE001 - try account usage fallback later
                table_fn_failed += 1
                continue
        info_schema_ok.add(obj_key)
        for r in rows or []:
            col_name = _norm(r.get("column_name"))
            lvl = _norm(r.get("level")).upper() or ("COLUMN" if col_name else "TABLE")
            _append_tag(obj, _norm(r.get("tag_name")), _norm(r.get("tag_value")), lvl, col_name)

    if len(info_schema_ok) > 0 and table_fn_failed == 0 and not has_au_only:
        return

    # Fallback: ACCOUNT_USAGE (for account_usage_only objects or when INFORMATION_SCHEMA failed).
    by_schema: dict[tuple[str, str], list[dict[str, Any]]] = {}
    by_db: dict[str, list[dict[str, Any]]] = {}
    for k, o in by_key.items():
        if k in info_schema_ok:
            continue
        by_schema.setdefault((o["database"], o["schema"]), []).append(o)
        by_db.setdefault(o["database"], []).append(o)

    if not by_db:
        return

    try:
        dbs = sorted(by_db.keys())
        in_list = ",".join("'" + d.upper().replace("'", "''") + "'" for d in dbs) or "''"
        cur.execute(
            "SELECT TAG_NAME, TAG_VALUE, OBJECT_DATABASE, OBJECT_SCHEMA, OBJECT_NAME, DOMAIN, COLUMN_NAME, APPLY_METHOD "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.TAG_REFERENCES "
            f"WHERE (UPPER(OBJECT_DATABASE) IN ({in_list}) OR (UPPER(DOMAIN) = 'DATABASE' AND UPPER(OBJECT_NAME) IN ({in_list}))) "
            "AND OBJECT_DELETED IS NULL"
        )
        for r in _rows_as_dicts(cur):
            tag_name = _norm(r.get("tag_name"))
            tag_value = _norm(r.get("tag_value"))
            domain = _norm(r.get("domain")).upper()
            obj_db = _norm(r.get("object_database")).upper()
            obj_schema = _norm(r.get("object_schema")).upper()
            obj_name = _norm(r.get("object_name")).upper()
            col_name = _norm(r.get("column_name"))

            if domain == "SCHEMA":
                for target in by_schema.get((obj_db, obj_name), []):
                    _append_tag(target, tag_name, tag_value, "SCHEMA", "")
                continue
            if domain == "DATABASE":
                for target in by_db.get(obj_name or obj_db, []):
                    _append_tag(target, tag_name, tag_value, "DATABASE", "")
                continue

            key = (obj_db, obj_schema, obj_name)
            if key in info_schema_ok:
                continue
            obj = by_key.get(key)
            if obj is None:
                continue
            lvl = "COLUMN" if col_name else (domain or "TABLE")
            _append_tag(obj, tag_name, tag_value, lvl, col_name)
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
