"""Snowflake DDL sqlglot lineage, OBJECT_DEPENDENCIES, and schema-map builders."""

from __future__ import annotations

import re
from typing import Any, Iterable

import sqlglot
from sqlglot import exp

from ..sql_lineage import extract_column_edges, extract_table_edges
from .common import _IDENT_RE, _norm, _rows_as_dicts, _sanitize_error

_HAS_SELECT_RE = re.compile(r"\b(?:SELECT|WITH)\b", re.IGNORECASE)
_LINEAGE_TABLE_TYPES = ("VIEW", "MATERIALIZED VIEW", "DYNAMIC TABLE")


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
        raw_cols = obj.get("columns")
        if isinstance(raw_cols, dict):
            for cname, col in raw_cols.items():
                c = _norm(cname).upper()
                if not c:
                    continue
                dtype = _norm((col or {}).get("data_type")) or "VARCHAR"
                cols[c] = dtype
        elif isinstance(raw_cols, list):
            for col in raw_cols:
                if not isinstance(col, dict):
                    continue
                c = _norm(col.get("name")).upper()
                if not c:
                    continue
                dtype = _norm(col.get("data_type")) or "VARCHAR"
                cols[c] = dtype
        schema.setdefault(db, {}).setdefault(sch, {})[name] = cols
    return schema


def strip_ddl_to_select(ddl: str) -> str:
    """Return the query body (WITH/SELECT...) of a CREATE VIEW/DYNAMIC TABLE DDL.

    Snowflake GET_DDL returns e.g. ``CREATE OR REPLACE DYNAMIC TABLE X
    TARGET_LAG = '1 minute' WAREHOUSE = WH AS select ...``; sqlglot needs the
    body only. Only the top-level ``AS`` (paren depth 0, outside quotes)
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
    """Convert a Snowflake SELECT body into a parseable standalone query."""
    return body.strip().rstrip(";").strip()


def _ddl_resolver(service_name: str, asset_database: str, asset_schema: str, self_asset_key: str, parsed):
    """Build a resolve_base(table_ref) that maps parsed table refs to lowercase 4-seg FQNs."""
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
        table_edges = extract_table_edges(body, self_asset, resolve_base, dialect="snowflake", parsed=parsed)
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
        col_edges = extract_column_edges(
            body, self_asset, resolve_base, dialect="snowflake", schema=ddl_schema, parsed=parsed,
        )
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


def extract_object_dependencies(
    cur,
    service_name: str,
    include_databases: Iterable[str] | None,
    warnings: list[str],
) -> list[dict[str, Any]]:
    """Read SNOWFLAKE.ACCOUNT_USAGE.OBJECT_DEPENDENCIES and return edge dicts."""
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
        if db_scope and (ref_db not in db_scope or ring_db not in db_scope):
            continue
        parts = (ref_schema, ref_name, ring_schema, ring_name)
        if any(not _IDENT_RE.fullmatch(p) for p in parts):
            continue
        src = f"{svc}.{ref_db}.{ref_schema}.{ref_name}".lower()
        tgt = f"{svc}.{ring_db}.{ring_schema}.{ring_name}".lower()
        if src == tgt or (src, tgt) in seen:
            continue
        seen.add((src, tgt))
        edges.append({"source_asset_key": src, "target_asset_key": tgt, "edge_source": "snowflake_dependency"})
    return edges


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
    seen_col: set[tuple[str, str, str, str, str]] = set()
    for asset in assets:
        ddl_edges, ddl_col_edges = extract_ddl_lineage(asset, prefix, warnings)
        for e in ddl_edges:
            key = (e["source_asset_key"], e["target_asset_key"], e.get("edge_source", "snowflake_ddl"))
            if key in seen_edge:
                continue
            seen_edge.add(key)
            edges.append(e)
        for ce in ddl_col_edges:
            key = (
                ce["source_asset_key"],
                ce["source_column"],
                ce["target_asset_key"],
                ce["target_column"],
                ce.get("edge_source", "snowflake_ddl"),
            )
            if key in seen_col:
                continue
            seen_col.add(key)
            column_edges.append(ce)
    return edges, column_edges
