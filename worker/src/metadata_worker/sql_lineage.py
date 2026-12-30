"""sqlglot-based SQL lineage extraction (table + column level).

Uses ``sqlglot.lineage`` / ``sqlglot.parse_one`` with a dialect derived from
the platform (snowflake / postgres / bigquery / duckdb; None = generic).

Public API:
  - ``extract_column_edges(sql, self_asset, resolve_base, dialect=None, schema=None)``
  - ``extract_table_edges(sql, self_asset, resolve_base, dialect=None)``
  - ``extract_lineage(sql, self_asset, resolve_base, dialect=None, schema=None)``

Schema-aware parsing: when ``schema`` (a sqlglot schema dict
``{database: {schema: {table: {column: type}}}}``) is supplied, unqualified
columns, aliases, CTEs and ``SELECT *`` are resolved with the sqlglot
optimizer/lineage engine so column lineage is produced even when the target
column list is not known up front.
"""

from __future__ import annotations

from typing import Any, Callable, Iterator

import sqlglot
from sqlglot import exp
from sqlglot.lineage import lineage
from sqlglot.optimizer.qualify import qualify
from sqlglot.optimizer.scope import build_scope

# Safety guards for pathological generated SQL (e.g. massive SAP/ETL statements)
# so column-level sqlglot analysis never hangs or explodes worker memory.
MAX_SQL_CHARS_FOR_COLUMN_LINEAGE = 65_536
MAX_TARGET_COLS_FOR_LINEAGE = 150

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


def _table_from_leaf(leaf: Any) -> exp.Table | None:
    src = getattr(leaf, "source", None)
    if isinstance(src, exp.Table):
        return src
    table = None
    stack = [leaf]
    while stack and table is None:
        cur = stack.pop()
        if isinstance(getattr(cur, "source", None), exp.Table):
            table = cur.source
            break
        stack.extend(getattr(cur, "downstream", None) or [])
    return table


def _select_of(parsed: exp.Expression) -> exp.Select | None:
    """Return the SELECT whose projections define the written target columns."""
    if isinstance(parsed, exp.Create):
        inner = parsed.expression
        if isinstance(inner, exp.Subquery):
            inner = inner.this
        return inner if isinstance(inner, exp.Select) else _find_select(parsed)
    if isinstance(parsed, exp.Insert):
        inner = parsed.expression
        if isinstance(inner, exp.Subquery):
            inner = inner.this
        if isinstance(inner, exp.Select):
            return inner
        return _find_select(parsed)
    if isinstance(parsed, (exp.Select,)):
        return parsed
    return _find_select(parsed)


def _find_select(parsed: exp.Expression) -> exp.Select | None:
    for node in parsed.walk():
        if isinstance(node, exp.Select):
            return node
    return None


def expand_target_columns(
    sql: str,
    dialect: str | None = None,
    schema: dict[str, Any] | None = None,
    target_table: exp.Table | None = None,
) -> list[str]:
    """Output column names of a written target, expanding ``SELECT *``.

    Uses explicit target column lists first (CTAS/INSERT/MERGE), then the SELECT
    projections, and falls back to schema-aware qualification when a wildcard is
    present. Returns [] when the columns cannot be determined.
    """
    parsed = _parse(sql or "", _resolve_dialect(dialect))
    if parsed is None:
        return []
    target = target_table or _target_table_expr(parsed)
    explicit: list[str] = []
    if target is not None:
        this = parsed.this
        if isinstance(this, exp.Schema):
            explicit = [c.name for c in this.expressions if isinstance(c, exp.Column) and c.name]
        elif isinstance(target, exp.Schema):
            explicit = [c.name for c in target.expressions if isinstance(c, exp.Column) and c.name]
    # MERGE INSERT/UPDATE columns (best effort)
    if isinstance(parsed, exp.Merge):
        cols: list[str] = []
        for when in parsed.args.get("whens") or []:
            then = when.args.get("then")
            if isinstance(then, exp.Update):
                for a in then.expressions:
                    nm = a.this.name if isinstance(a.this, exp.Column) else ""
                    if nm:
                        cols.append(nm)
            elif isinstance(then, exp.Insert):
                if isinstance(then.this, exp.Tuple):
                    cols.extend(e.name for e in then.this.expressions if e.name)
                elif isinstance(then.this, exp.Schema):
                    cols.extend(c.name for c in then.this.expressions if isinstance(c, exp.Column) and c.name)
        for c in explicit:
            if c not in cols:
                cols.append(c)
        return _dedupe(cols)
    select = _select_of(parsed)
    if select is not None:
        if explicit:
            return _dedupe(explicit)
        projections = list(select.expressions)
        out: list[str] = []
        has_star = False
        for projection in projections:
            if isinstance(projection, exp.Star):
                has_star = True
                continue
            out.append(projection.alias_or_name)
        if not has_star:
            return _dedupe([c for c in out if c])
    if schema:
        mini_schema = _subset_schema(parsed, schema)
        qualified = _qualify_select(select, mini_schema, _resolve_dialect(dialect))
        if qualified is not None:
            return _dedupe([p.alias_or_name for p in qualified.expressions if p.alias_or_name])
    if explicit:
        return _dedupe(explicit)
    return _dedupe([c for c in out if c])


def _dedupe(cols: list[str]) -> list[str]:
    seen: set[str] = set()
    out: list[str] = []
    for c in cols:
        key = c.lower()
        if not key or key in seen:
            continue
        seen.add(key)
        out.append(c)
    return out


def _target_table_expr(parsed: exp.Expression) -> exp.Table | None:
    if isinstance(parsed, (exp.Create, exp.Insert)):
        target = parsed.this
        if isinstance(target, exp.Schema):
            target = target.this
        return target if isinstance(target, exp.Table) else None
    if isinstance(parsed, exp.Merge):
        return parsed.this if isinstance(parsed.this, exp.Table) else None
    if isinstance(parsed, exp.Update):
        return parsed.this if isinstance(parsed.this, exp.Table) else None
    if isinstance(parsed, exp.Copy):
        target = parsed.this
        if isinstance(target, exp.Schema):
            target = target.this
        return target if isinstance(target, exp.Table) else None
    return None


def _subset_schema(parsed: exp.Expression, schema: dict[str, Any] | None) -> dict[str, Any] | None:
    """Slice a full catalog schema (potentially tens of thousands of columns) down
    to only the tables referenced in ``parsed``.

    This cuts ``sqlglot.optimizer.qualify`` time and memory by 10-100x on large
    warehouses (e.g. 585 tables / 28k+ columns -> 2-8 tables / ~100 columns).
    """
    if not schema or not isinstance(schema, dict):
        return schema
    referenced: set[str] = set()
    for t in parsed.find_all(exp.Table):
        name = (t.name or "").strip().upper()
        if name:
            referenced.add(name)
    if not referenced:
        return {}
    mini: dict[str, Any] = {}
    for db, schemas in schema.items():
        if not isinstance(schemas, dict):
            continue
        for sch, tables in schemas.items():
            if not isinstance(tables, dict):
                continue
            for tname, cols in tables.items():
                if str(tname).strip().upper() in referenced:
                    mini.setdefault(db, {}).setdefault(sch, {})[tname] = cols
    return mini


def _qualify_select(select: exp.Select | None, schema: dict[str, Any] | None, dialect: str | None) -> exp.Select | None:
    if select is None:
        return None
    try:
        q = qualify(
            select.copy(),
            schema=schema,
            dialect=dialect or "snowflake",
            quote_identifiers=False,
            validate_qualify_columns=False,
        )
        return q if isinstance(q, exp.Select) else None
    except Exception:  # noqa: BLE001 - best effort
        return None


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


def _edge_from_leaf(leaf: Any, self_asset: dict[str, Any], col_name: str, resolve_base, transform: str) -> dict[str, Any] | None:
    table = _table_from_leaf(leaf)
    if table is None:
        return None
    asset = _table_asset(table, resolve_base)
    if not asset or asset["unique_id"] == self_asset["unique_id"]:
        return None
    leaf_name = str(getattr(leaf, "name", "") or "")
    src_col = (leaf_name.rsplit(".", 1)[-1] if "." in leaf_name else leaf_name).strip().strip('"')
    if not src_col:
        return None
    return {
        "fromAsset": asset,
        "fromColumn": src_col,
        "toColumn": col_name,
        "transform": transform,
    }


def _merge_column_edges(
    parsed: exp.Merge,
    self_asset: dict[str, Any],
    resolve_base: Callable[[str], dict[str, Any] | None],
    dialect: str | None,
) -> list[dict[str, Any]]:
    """Column edges for MERGE: SET target = source and INSERT (cols) VALUES (src cols)."""
    edges: list[dict[str, Any]] = []
    seen: set[tuple[str, str, str]] = set()
    dialect = _resolve_dialect(dialect)

    def add(expr: exp.Expression, target_col: str) -> None:
        if not target_col:
            return
        # Resolve the expression's source columns via sqlglot lineage on a
        # synthetic SELECT that preserves the MERGE's USING scope.
        try:
            src_cols = [c for c in expr.find_all(exp.Column)]
        except Exception:  # noqa: BLE001
            src_cols = []
        for c in src_cols:
            tname = c.table or ""
            asset = None
            # Find a table in the merge matching the column qualifier.
            for t in parsed.find_all(exp.Table):
                if t.alias_or_name.lower() == tname.lower() or (not tname and len(list(parsed.find_all(exp.Table))) == 1):
                    asset = _table_asset(t, resolve_base)
                    if asset:
                        break
            if asset is None or asset["unique_id"] == self_asset["unique_id"]:
                continue
            key = (asset["unique_id"], c.name.lower(), target_col.lower())
            if key in seen:
                continue
            seen.add(key)
            transform = "Direct" if isinstance(expr, exp.Column) else "SQL"
            edges.append({
                "fromAsset": asset,
                "fromColumn": c.name,
                "toColumn": target_col,
                "transform": transform,
            })

    for when in parsed.args.get("whens") or []:
        then = when.args.get("then")
        if isinstance(then, exp.Update):
            for a in then.expressions:
                tgt = a.this.name if isinstance(a.this, exp.Column) else ""
                add(a.expression, tgt)
        elif isinstance(then, exp.Insert):
            tcols: list[str] = []
            if isinstance(then.this, exp.Tuple):
                tcols = [e.name for e in then.this.expressions]
            elif isinstance(then.this, exp.Schema):
                tcols = [c.name for c in then.this.expressions if isinstance(c, exp.Column)]
            vals: list[exp.Expression] = []
            inner = then.expression
            if isinstance(inner, exp.Values) and inner.expressions:
                first = inner.expressions[0]
                if isinstance(first, exp.Tuple):
                    vals = list(first.expressions)
            for i, val in enumerate(vals):
                tgt = tcols[i] if i < len(tcols) else ""
                add(val, tgt)
    return edges


def extract_column_edges(
    sql: str,
    self_asset: dict[str, Any],
    resolve_base: Callable[[str], dict[str, Any] | None],
    dialect: str | None = None,
    schema: dict[str, Any] | None = None,
) -> list[dict[str, Any]]:
    """Return column edges: [{fromAsset, fromColumn, toColumn, transform}].

    Parses and qualifies the query ONCE (against a schema subset limited to the
    tables referenced in the SQL) and reuses the compiled ``Scope`` across all
    target columns, avoiding O(columns * catalog_size) re-parsing and memory
    blow-ups on wide tables.
    """
    if not sql or len(sql) > MAX_SQL_CHARS_FOR_COLUMN_LINEAGE:
        return []
    resolved_dialect = _resolve_dialect(dialect)
    edges: list[dict[str, Any]] = []
    seen: set[tuple[str, str, str]] = set()

    parsed = _parse(sql, resolved_dialect)
    if parsed is None:
        return []

    mini_schema = _subset_schema(parsed, schema) if schema else None

    # Expand SELECT * / unknown target columns using the sliced schema map.
    target_cols = [str(c.get("name") or "").strip() for c in (self_asset.get("columns") or []) if str(c.get("name") or "").strip()]
    if not target_cols:
        target_cols = expand_target_columns(sql, dialect=resolved_dialect, schema=mini_schema)
    if len(target_cols) > MAX_TARGET_COLS_FOR_LINEAGE:
        target_cols = target_cols[:MAX_TARGET_COLS_FOR_LINEAGE]

    if isinstance(parsed, exp.Merge):
        for e in _merge_column_edges(parsed, self_asset, resolve_base, resolved_dialect):
            key = (e["fromAsset"]["unique_id"], e["fromColumn"].lower(), e["toColumn"].lower())
            if key in seen:
                continue
            seen.add(key)
            edges.append(e)
        # MERGE table lineage is covered separately; column edges only from SET/VALUES.
        return edges

    # Qualify and build the Scope ONCE per query instead of once per column.
    base_expr: exp.Expression = parsed
    root_scope = None
    select_expr = _select_of(parsed)
    if select_expr is not None:
        try:
            q_expr = qualify(
                select_expr.copy(),
                schema=mini_schema,
                dialect=resolved_dialect or "snowflake",
                quote_identifiers=False,
                validate_qualify_columns=False,
            )
            if isinstance(q_expr, exp.Expression):
                base_expr = q_expr
                root_scope = build_scope(q_expr)
        except Exception:  # noqa: BLE001 - fall back to unqualified expression
            try:
                root_scope = build_scope(select_expr)
                base_expr = select_expr
            except Exception:  # noqa: BLE001
                root_scope = None

    for col_name in target_cols:
        try:
            if root_scope is not None:
                root = lineage(
                    col_name,
                    base_expr,
                    schema=mini_schema,
                    dialect=resolved_dialect,
                    scope=root_scope,
                    copy=False,
                )
            else:
                root = lineage(
                    col_name,
                    parsed,
                    schema=mini_schema,
                    dialect=resolved_dialect,
                    copy=True,
                )
        except Exception:  # noqa: BLE001 - best effort
            continue

        leaves = list(_leaves(root))
        inner = root.expression.this if isinstance(root.expression, exp.Alias) else root.expression
        direct_expr = isinstance(inner, exp.Column)

        for leaf in leaves:
            e = _edge_from_leaf(leaf, self_asset, col_name, resolve_base, "Direct" if direct_expr else "SQL")
            if e is None:
                continue
            key = (e["fromAsset"]["unique_id"], e["fromColumn"].lower(), e["toColumn"].lower())
            if key in seen:
                continue
            seen.add(key)
            edges.append(e)
    return edges


def _qualify_statement(sql: str, schema: dict[str, Any], dialect: str | None) -> str | None:
    """Return the inner SELECT of a statement qualified against ``schema``."""
    try:
        parsed = sqlglot.parse_one(sql, read=dialect)
    except Exception:  # noqa: BLE001
        return None
    select = _select_of(parsed)
    q = _qualify_select(select, schema, dialect)
    if q is None:
        return None
    return q.sql(dialect=dialect)


def extract_lineage(
    sql: str,
    self_asset: dict[str, Any],
    resolve_base: Callable[[str], dict[str, Any] | None],
    dialect: str | None = None,
    schema: dict[str, Any] | None = None,
) -> dict[str, list[dict[str, Any]]]:
    return {
        "table_edges": extract_table_edges(sql, self_asset, resolve_base, dialect),
        "column_edges": extract_column_edges(sql, self_asset, resolve_base, dialect, schema=schema),
    }