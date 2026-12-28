"""Query history (JSONL) -> LensaData ingestion events.

Each JSONL line:
  {query_id, query_text, dialect?, executed_at?, default_database?, default_schema?, target_asset_key?}

Extracts table-level and column-level lineage from CTAS / INSERT INTO SELECT /
MERGE statements using sqlglot, producing ``lensadata_queries`` facets.
"""

from __future__ import annotations

import json
import logging
import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

import sqlglot
from sqlglot import exp

from .sql_lineage import extract_column_edges, extract_table_edges

logger = logging.getLogger("metadata_worker.queries")

DEFAULT_PLATFORM = "snowflake"


@dataclass
class QueryRecord:
    query_id: str
    query_text: str
    dialect: str | None = None
    executed_at: str | None = None
    default_database: str | None = None
    default_schema: str | None = None
    target_asset_key: str | None = None


@dataclass
class QueryLineage:
    """Normalized lineage from one query."""

    query_id: str
    dialect: str
    executed_at: str
    target_asset_key: str
    table_edges: list[dict[str, Any]] = field(default_factory=list)
    column_edges: list[dict[str, Any]] = field(default_factory=list)
    target_columns: list[str] = field(default_factory=list)
    target_table: dict[str, str] | None = None


def _key(platform: str, catalog: str, db: str, name: str) -> str:
    return f"{platform}.{catalog}.{db}.{name}".lower()


def _extract_target_table(parsed: exp.Expression) -> exp.Table | None:
    """Find the table written to by CTAS / INSERT / MERGE."""
    if isinstance(parsed, exp.Create):
        target = parsed.this
        if isinstance(target, exp.Schema):
            target = target.this
        return target if isinstance(target, exp.Table) else None
    if isinstance(parsed, exp.Insert):
        target = parsed.this
        if isinstance(target, exp.Schema):
            target = target.this
        return target if isinstance(target, exp.Table) else None
    if isinstance(parsed, exp.Merge):
        return parsed.this if isinstance(parsed.this, exp.Table) else None
    if isinstance(parsed, exp.Command):
        return None
    return None


def _target_columns(parsed: exp.Expression) -> list[str]:
    """Output columns of the written table (explicit target list or SELECT projection)."""
    target = parsed.this
    if isinstance(target, exp.Schema):
        cols = [c.name for c in target.expressions if isinstance(c, exp.Column) and c.name]
        if cols:
            return cols
    select = parsed.find(exp.Select) if isinstance(parsed, exp.Select) else parsed.find(exp.Select)
    if select is None:
        return []
    out: list[str] = []
    for projection in select.expressions:
        if isinstance(projection, exp.Star):
            return []
        out.append(projection.alias_or_name)
    return [c for c in out if c]


def parse_query_record(record: QueryRecord, default_platform: str = DEFAULT_PLATFORM) -> QueryLineage | None:
    dialect = (record.dialect or default_platform or DEFAULT_PLATFORM).lower()
    try:
        parsed = sqlglot.parse_one(record.query_text, read=dialect)
    except Exception:  # noqa: BLE001 - best effort
        logger.warning("query parse failed: %s", record.query_id)
        return None

    target_table = _extract_target_table(parsed)
    target_columns = _target_columns(parsed)
    if target_table is None or not target_table.name:
        logger.info("query %s has no writable target table; skipped", record.query_id)
        return None

    platform = default_platform.lower() if default_platform else DEFAULT_PLATFORM
    target_key = (record.target_asset_key or "").strip().lower()
    if not target_key:
        catalog = (target_table.catalog or record.default_database or "").strip()
        db = (target_table.db or record.default_schema or "").strip()
        if not catalog or not db:
            logger.warning("query %s target table lacks catalog/db: %s", record.query_id, target_table.sql())
            return None
        target_key = _key(platform, catalog, db, target_table.name)

    # Build upstream table/column map: lower(name) and db.name and catalog.db.name -> pseudo assets.
    upstream: dict[str, dict[str, Any]] = {}
    cte_names = {cte.alias_or_name.lower() for cte in parsed.find_all(exp.CTE)}
    for table in parsed.find_all(exp.Table):
        name = (table.name or "").strip()
        if not name:
            continue
        if not table.db and not table.catalog and name.lower() in cte_names:
            continue
        catalog = (table.catalog or record.default_database or "").strip()
        db = (table.db or record.default_schema or "").strip()
        if not catalog or not db:
            continue
        key = _key(platform, catalog, db, name)
        cols = [{"name": c} for c in target_columns]  # provisional; discovered from sqlglot leaves
        asset = {"unique_id": key, "asset_key": key, "name": name.lower(), "columns": cols}
        upstream.setdefault(name.lower(), asset)
        upstream.setdefault(f"{db.lower()}.{name.lower()}", asset)
        if catalog:
            upstream.setdefault(f"{catalog.lower()}.{db.lower()}.{name.lower()}", asset)

    def resolve_base(table_name: str) -> dict[str, Any] | None:
        return upstream.get(str(table_name or "").strip().lower())

    self_asset = {
        "unique_id": target_key,
        "asset_key": target_key,
        "name": target_table.name.lower(),
        "columns": [{"name": c} for c in target_columns],
    }

    table_edges = extract_table_edges(record.query_text, self_asset, resolve_base, dialect=dialect)
    col_edges = extract_column_edges(record.query_text, self_asset, resolve_base, dialect=dialect)

    out_table_edges: list[dict[str, Any]] = []
    for e in table_edges:
        src = e["fromAsset"]["asset_key"]
        out_table_edges.append({"source_asset_key": src, "target_asset_key": target_key})

    out_col_edges: list[dict[str, Any]] = []
    for e in col_edges:
        src_key = e["fromAsset"]["asset_key"]
        out_col_edges.append(
            {
                "source_asset_key": src_key,
                "source_column": e["fromColumn"].lower(),
                "target_asset_key": target_key,
                "target_column": e["toColumn"],
                "transform": e["transform"],
            }
        )

    return QueryLineage(
        query_id=record.query_id,
        dialect=dialect,
        executed_at=record.executed_at or "1970-01-01T00:00:00Z",
        target_asset_key=target_key,
        table_edges=out_table_edges,
        column_edges=out_col_edges,
        target_columns=target_columns,
        target_table={"catalog": (target_table.catalog or record.default_database or ""), "db": (target_table.db or record.default_schema or ""), "name": target_table.name},
    )


def parse_query_history(file_path: str | Path, platform: str = DEFAULT_PLATFORM) -> list[QueryLineage]:
    """Parse a JSONL query-history file into normalized lineages."""
    records: list[QueryRecord] = []
    with Path(file_path).open(encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if not line:
                continue
            raw = json.loads(line)
            records.append(
                QueryRecord(
                    query_id=str(raw.get("query_id") or ""),
                    query_text=str(raw.get("query_text") or ""),
                    dialect=raw.get("dialect"),
                    executed_at=raw.get("executed_at"),
                    default_database=raw.get("default_database"),
                    default_schema=raw.get("default_schema"),
                    target_asset_key=raw.get("target_asset_key"),
                )
            )
    out: list[QueryLineage] = []
    for rec in records:
        lineage = parse_query_record(rec, default_platform=platform)
        if lineage is not None:
            out.append(lineage)
    return out


def build_query_events(
    lineages: list[QueryLineage],
    platform: str = DEFAULT_PLATFORM,
    producer: str = "https://lensadata.local/ingestion-worker",
    event_time: str = "2026-01-01T00:00:00Z",
) -> list[dict[str, Any]]:
    """Build ingestion events carrying ``metadata.lensadata_queries`` facets."""
    events: list[dict[str, Any]] = []
    for lineage in lineages:
        target = lineage.target_table or {}
        events.append(
            {
                "event_type": "COMPLETE",
                "event_time": event_time,
                "producer": producer,
                "run_id": f"query-{lineage.query_id}",
                "job": {"namespace": "query_history", "name": lineage.query_id},
                "metadata": {
                    "lensadata_queries": {
                        "batch_index": 0,
                        "batch_total": 1,
                        "is_final": True,
                        "queries": [
                            {
                                "query_id": lineage.query_id,
                                "dialect": lineage.dialect,
                                "executed_at": lineage.executed_at,
                                "target_asset_key": lineage.target_asset_key,
                                "target_asset": {
                                    "asset_key": lineage.target_asset_key,
                                    "platform": platform.lower(),
                                    "database": str(target.get("catalog", "")).lower(),
                                    "schema": str(target.get("db", "")).lower(),
                                    "name": str(target.get("name", "")).lower(),
                                    "asset_type": "table",
                                    "columns": [{"name": c} for c in lineage.target_columns],
                                },
                                "table_edges": lineage.table_edges,
                                "column_edges": lineage.column_edges,
                            }
                        ],
                    }
                },
            }
        )
    return events