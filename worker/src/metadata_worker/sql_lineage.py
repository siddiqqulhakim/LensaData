"""sqlglot-based SQL lineage extraction (table + column level).

Uses ``sqlglot.lineage`` and ``sqlglot.parse_one`` with a dialect derived from
the platform (snowflake / postgres / bigquery / duckdb; None = generic).

Public API:
  - ``extract_column_edges(sql, self_asset, resolve_base, dialect=None)``
  - ``extract_table_edges(sql, self_asset, resolve_base, dialect=None)``
  - ``extract_lineage(sql, self_asset, resolve_base, dialect=None)``
"""

from __future__ import annotations

from typing import Any, Callable, Iterator

import sqlglot
from sqlglot import exp
from sqlglot.lineage import lineage

_DIALECT_MAP = {
    "snowflake": "snowflake",
    "postgres": "postgres",
    "postgresql": "postgres",
    "bigquery": "bigquery",
    "duckdb": "duckdb",
    "mysql": "mysql",
    "sqlite": "sqlite",
    "redshift": "redshift",
    "spark": "spark",
    "databricks": "databricks",
}


def _resolve_dialect(dialect: str | None) -> str | None:
    if not dialect:
        return None
    return _DIALECT_MAP.get(str(dialect).strip().lower())


def _table_asset(table: exp.Table, resolve_base: Callable[[str], dict[str, Any] | None]) -> dict[str, Any] | None:
    """Resolve a sqlglot Table expression to a catalog asset via resolve_base."""
    name = (table.name or "").strip().lower()
    db = (table.db or "").strip().lower()
    catalog = (table.catalog or "").strip().lower()
    candidates = [name]
    if db:
        candidates.append(f"{db}.{name}")
    if catalog and db:
        candidates.append(f"{catalog}.{db}.{name}")
    for candidate in candidates:
        asset = resolve_base(candidate)
        if asset:
            return asset
    return None


def _parse(sql: str, dialect: str | None) -> exp.Expression | None:
    try:
        return sqlglot.parse_one(sql, read=dialect)
    except Exception:  # noqa: BLE001 - best effort
        return None


def _leaves(node: Any) -> Iterator[Any]:
    """Yield leaf lineage nodes (nodes with no downstream)."""
    if not node.downstream:
        yield node
        return
    for d in node.downstream:
        yield from _leaves(d)


def extract_table_edges(
    sql: str,
    self_asset: dict[str, Any],
    resolve_base: Callable[[str], dict[str, Any] | None],
    dialect: str | None = None,
) -> list[dict[str, Any]]:
    """Return table-level edges: [{fromAsset, toAsset}]."""
    parsed = _parse(sql or "", _resolve_dialect(dialect))
    if parsed is None:
        return []
    cte_names = {cte.alias_or_name.lower() for cte in parsed.find_all(exp.CTE)}
    found: dict[str, dict[str, Any]] = {}
    for table in parsed.find_all(exp.Table):
        if not table.db and not table.catalog and (table.name or "").lower() in cte_names:
            continue
        asset = _table_asset(table, resolve_base)
        if asset and asset["unique_id"] != self_asset["unique_id"]:
            found[asset["asset_key"]] = asset
    return [{"fromAsset": a, "toAsset": self_asset} for a in found.values()]


def extract_column_edges(
    sql: str,
    self_asset: dict[str, Any],
    resolve_base: Callable[[str], dict[str, Any] | None],
    dialect: str | None = None,
) -> list[dict[str, Any]]:
    """Return column edges: [{fromAsset, fromColumn, toColumn, transform}]."""
    if not sql or not self_asset.get("columns"):
        return []
    resolved_dialect = _resolve_dialect(dialect)
    edges: list[dict[str, Any]] = []
    seen: set[tuple[str, str, str]] = set()

    for target_col in self_asset["columns"]:
        col_name = str(target_col.get("name") or "").strip()
        if not col_name:
            continue
        try:
            root = lineage(col_name, sql, schema=None, dialect=resolved_dialect)
        except Exception:  # noqa: BLE001 - best effort
            continue

        # Transform classification: a plain column reference (optionally aliased) => Direct;
        # any expression (arithmetic, function, ...) => SQL.
        leaves = list(_leaves(root))
        inner = root.expression.this if isinstance(root.expression, exp.Alias) else root.expression
        direct_expr = isinstance(inner, exp.Column)

        for leaf in leaves:
            src = leaf.source
            if isinstance(src, exp.Table):
                table = src
            else:
                # Walk the leaf's subtree for a Table source if needed.
                table = None
                stack = [leaf]
                while stack and table is None:
                    cur = stack.pop()
                    if isinstance(cur.source, exp.Table):
                        table = cur.source
                        break
                    stack.extend(cur.downstream)
            if table is None:
                continue
            asset = _table_asset(table, resolve_base)
            if not asset or asset["unique_id"] == self_asset["unique_id"]:
                continue
            leaf_name = str(getattr(leaf, "name", "") or "")
            src_col = leaf_name.rsplit(".", 1)[-1] if "." in leaf_name else leaf_name
            if not src_col:
                continue
            key = (asset["unique_id"], src_col.lower(), col_name.lower())
            if key in seen:
                continue
            seen.add(key)
            transform = "Direct" if direct_expr else "SQL"
            edges.append(
                {
                    "fromAsset": asset,
                    "fromColumn": src_col,
                    "toColumn": col_name,
                    "transform": transform,
                }
            )
    return edges


def extract_lineage(
    sql: str,
    self_asset: dict[str, Any],
    resolve_base: Callable[[str], dict[str, Any] | None],
    dialect: str | None = None,
) -> dict[str, list[dict[str, Any]]]:
    return {
        "table_edges": extract_table_edges(sql, self_asset, resolve_base, dialect),
        "column_edges": extract_column_edges(sql, self_asset, resolve_base, dialect),
    }
