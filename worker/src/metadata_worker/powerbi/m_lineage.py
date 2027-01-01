"""Extract upstream warehouse table references from Power BI M expressions and datasources."""

from __future__ import annotations

import re
from dataclasses import dataclass
from typing import Any

import sqlglot
from sqlglot import exp

from .common import slugify_segment


@dataclass(frozen=True)
class UpstreamTableRef:
    platform: str
    database: str
    schema: str
    table: str

    def to_asset_key(self, target_service_name: str = "") -> str:
        svc = slugify_segment(target_service_name or self.platform, fallback=self.platform or "snowflake")
        return ".".join(
            [
                svc,
                slugify_segment(self.database, fallback="unknown_db"),
                slugify_segment(self.schema, fallback="public"),
                slugify_segment(self.table, fallback="unknown_table"),
            ]
        )


_SNOWFLAKE_FN_RE = re.compile(r"Snowflake\.Databases\s*\(", re.IGNORECASE)
_POSTGRES_FN_RE = re.compile(r"PostgreSQL\.Database\s*\(\s*\"[^\"]*\"\s*,\s*\"([^\"]+)\"", re.IGNORECASE)
_SQLSERVER_FN_RE = re.compile(r"Sql\.Database(?:s)?\s*\(\s*\"[^\"]*\"(?:\s*,\s*\"([^\"]+)\")?", re.IGNORECASE)
_BIGQUERY_FN_RE = re.compile(r"GoogleBigQuery\.Database\s*\(", re.IGNORECASE)
_DATABRICKS_FN_RE = re.compile(r"Databricks\.Catalogs\s*\(", re.IGNORECASE)

_NAV_KIND_RE = re.compile(
    r'\[\s*Name\s*=\s*"([^"]+)"\s*,\s*Kind\s*=\s*"(Database|Schema|Table|View|Catalog)"\s*\]',
    re.IGNORECASE,
)
_NAV_SCHEMA_ITEM_RE = re.compile(
    r'\[\s*Schema\s*=\s*"([^"]+)"\s*,\s*Item\s*=\s*"([^"]+)"\s*\]',
    re.IGNORECASE,
)
_NATIVE_QUERY_RE = re.compile(
    r'Value\.NativeQuery\s*\([^,]+,\s*"((?:[^"]|"")*)"',
    re.IGNORECASE | re.DOTALL,
)
_QUERY_OPTION_RE = re.compile(
    r'\[\s*Query\s*=\s*"((?:[^"]|"")*)"\s*\]',
    re.IGNORECASE | re.DOTALL,
)


def _detect_platform_from_m(expr: str) -> str:
    if _SNOWFLAKE_FN_RE.search(expr):
        return "snowflake"
    if _POSTGRES_FN_RE.search(expr):
        return "postgres"
    if _SQLSERVER_FN_RE.search(expr):
        return "sqlserver"
    if _BIGQUERY_FN_RE.search(expr):
        return "bigquery"
    if _DATABRICKS_FN_RE.search(expr):
        return "databricks"
    return ""


def _dialect_for_platform(platform: str) -> str:
    return {
        "snowflake": "snowflake",
        "postgres": "postgres",
        "sqlserver": "tsql",
        "bigquery": "bigquery",
        "databricks": "databricks",
    }.get(platform, "snowflake")


def _extract_tables_from_sql(sql_text: str, platform: str, default_db: str = "", default_schema: str = "") -> list[UpstreamTableRef]:
    cleaned = sql_text.replace('""', '"').replace("#(lf)", "\n").replace("#(cr)", "\r").replace("#(tab)", "\t")
    refs: list[UpstreamTableRef] = []
    dialect = _dialect_for_platform(platform)
    try:
        parsed_list = sqlglot.parse(cleaned, read=dialect)
    except Exception:  # noqa: BLE001
        return refs
    for stmt in parsed_list:
        if stmt is None:
            continue
        cte_names = {c.alias_or_name.lower() for c in stmt.find_all(exp.CTE) if c.alias_or_name}
        for tbl in stmt.find_all(exp.Table):
            name = (tbl.name or "").strip()
            if not name or name.lower() in cte_names:
                continue
            db = (tbl.catalog or default_db or "").strip()
            schema = (tbl.db or default_schema or "").strip()
            if db and schema:
                refs.append(UpstreamTableRef(platform=platform or "snowflake", database=db, schema=schema, table=name))
    return refs


def parse_m_expression_lineage(expr: str, default_platform: str = "", default_db: str = "") -> list[UpstreamTableRef]:
    """Parse a Power Query M expression to extract upstream table/view references."""
    if not expr or not isinstance(expr, str):
        return []
    platform = _detect_platform_from_m(expr) or default_platform
    if not platform:
        return []

    found: dict[tuple[str, str, str, str], UpstreamTableRef] = {}
    db_hint = default_db
    schema_hint = ""

    # 1. Database hint from PostgreSQL.Database / Sql.Database args
    if not db_hint:
        m_pg = _POSTGRES_FN_RE.search(expr)
        if m_pg and m_pg.group(1):
            db_hint = m_pg.group(1).strip()
        else:
            m_sql = _SQLSERVER_FN_RE.search(expr)
            if m_sql and m_sql.group(1):
                db_hint = m_sql.group(1).strip()

    # 2. Navigation chain: {[Name="DB", Kind="Database"]} -> {[Name="SCH", Kind="Schema"]} -> {[Name="TBL", Kind="Table"|"View"]}
    cur_db = db_hint
    cur_schema = ""
    for name, kind in _NAV_KIND_RE.findall(expr):
        k = kind.lower()
        if k in ("database", "catalog"):
            cur_db = name.strip()
        elif k == "schema":
            cur_schema = name.strip()
        elif k in ("table", "view") and cur_db and cur_schema:
            ref = UpstreamTableRef(platform=platform, database=cur_db, schema=cur_schema, table=name.strip())
            found[(ref.platform, ref.database.lower(), ref.schema.lower(), ref.table.lower())] = ref

    if cur_db and not db_hint:
        db_hint = cur_db
    if cur_schema:
        schema_hint = cur_schema

    # 3. Direct {[Schema="...", Item="..."]} navigation (common in SQL Server / Postgres)
    for sch, item in _NAV_SCHEMA_ITEM_RE.findall(expr):
        if db_hint and sch.strip() and item.strip():
            ref = UpstreamTableRef(platform=platform, database=db_hint, schema=sch.strip(), table=item.strip())
            found[(ref.platform, ref.database.lower(), ref.schema.lower(), ref.table.lower())] = ref

    # 4. Value.NativeQuery(..., "SELECT ...") and [Query="SELECT ..."]
    for pattern in (_NATIVE_QUERY_RE, _QUERY_OPTION_RE):
        for sql_raw in pattern.findall(expr):
            for ref in _extract_tables_from_sql(sql_raw, platform, default_db=db_hint, default_schema=schema_hint):
                found[(ref.platform, ref.database.lower(), ref.schema.lower(), ref.table.lower())] = ref

    return list(found.values())


def infer_platform_from_datasource(ds: dict[str, Any]) -> tuple[str, str]:
    """Infer (platform, database_hint) from a Power BI datasource instance dict."""
    ds_type = str(ds.get("datasourceType") or "").strip().lower()
    conn = ds.get("connectionDetails") or {}
    if not isinstance(conn, dict):
        conn = {}
    db = str(conn.get("database") or "").strip()
    server = str(conn.get("server") or "").strip().lower()

    if "snowflake" in ds_type or "snowflakecomputing.com" in server:
        return "snowflake", db
    if "postgres" in ds_type:
        return "postgres", db
    if "bigquery" in ds_type:
        return "bigquery", db
    if "databricks" in ds_type or "spark" in ds_type:
        return "databricks", db
    if ds_type in ("sql", "sqlserver", "azuresql", "synapse"):
        return "sqlserver", db
    return "", db
