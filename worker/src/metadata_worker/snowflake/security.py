"""Snowflake semantic views, governance policies, and security grants extraction."""

from __future__ import annotations

import json
from typing import Any

from ..query_history_parser import _is_tmp_name
from .common import (
    _IDENT_RE,
    _as_bool,
    _iso,
    _matches_any,
    _norm,
    _quote_ident,
    _quote_sql_literal,
    _rows_as_dicts,
    _sanitize_error,
    _select_databases,
    _unquote_fqn_parts,
    build_fqn,
)

_POLICY_KINDS = {
    "MASKING_POLICY",
    "ROW_ACCESS_POLICY",
    "AGGREGATION_POLICY",
    "PROJECTION_POLICY",
    "PRIVACY_POLICY",
}

_GRANTEE_TYPES = {"ROLE", "DATABASE_ROLE", "USER", "SHARE"}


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
        if not all(_IDENT_RE.fullmatch(p) for p in (db, sch, tbl)):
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
            cur.execute(f"SHOW SEMANTIC VIEWS IN DATABASE {_quote_ident(db)}")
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
                    cur.execute(f"SELECT GET_DDL('SEMANTIC VIEW', {_quote_sql_literal(qualified)})")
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

    for o in objects:
        o.setdefault("grants", [])
    if not objects:
        return True
    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    dbs = sorted({o["database"] for o in objects})
    in_list = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    seen_per_obj: dict[tuple[str, str, str], set[tuple[str, str, str]]] = {}

    def _add_grant(
        obj: dict[str, Any],
        key: tuple[str, str, str],
        grantee: str,
        gtype: str,
        priv: str,
        grant_opt: bool,
        granted_by: str | None,
    ) -> None:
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
