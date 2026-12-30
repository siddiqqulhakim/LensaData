"""Snowflake CORE.GET_LINEAGE extraction with thread-local connection pooling."""

from __future__ import annotations

import threading
from concurrent.futures import ThreadPoolExecutor, as_completed
from typing import Any

from ..runlog import log_event
from .common import (
    DEFAULT_GET_LINEAGE_MAX_DISTANCE,
    DEFAULT_GET_LINEAGE_WORKERS,
    GET_LINEAGE_WORKER_OBJECTS,
    _GET_LINEAGE_TMP_RE,
    _IDENT_RE,
    _as_bool,
    _norm,
    _parse_int,
    _resolve_facade_attr,
    _rows_as_dicts,
    _sanitize_error,
)
from .connection import build_connection


def _get_lineage_row_to_edge(
    row: dict[str, Any],
    *,
    service_name: str,
    db_scope: set[str],
    allow_tmp: bool = False,
) -> tuple[dict[str, Any] | None, dict[str, Any] | None]:
    """Normalize one GET_LINEAGE row into (table_edge, column_edge).

    Returns (None, None) for self-edges, out-of-scope endpoints, masked targets
    (``***``) and temporary objects (``*__dbt_tmp`` / ``*_tmp``). Both endpoints
    must be inside ``db_scope`` when it is non-empty. Column edges are only
    produced when SOURCE_COLUMN_NAME/TARGET_COLUMN_NAME are both present.
    """
    raw_dist = row.get("distance")
    if raw_dist is not None and _norm(raw_dist) != "":
        try:
            if int(float(str(raw_dist))) > 1:
                return None, None
        except (TypeError, ValueError):
            pass
    src_db = _norm(row.get("source_object_database")).upper()
    src_schema = _norm(row.get("source_object_schema"))
    src_name = _norm(row.get("source_object_name"))
    tgt_db = _norm(row.get("target_object_database")).upper()
    tgt_schema = _norm(row.get("target_object_schema"))
    tgt_name = _norm(row.get("target_object_name"))
    if not all((src_db, src_schema, src_name, tgt_db, tgt_schema, tgt_name)):
        return None, None
    if src_name == "***" or tgt_name == "***" or src_schema == "***" or tgt_schema == "***":
        return None, None
    if not all(_IDENT_RE.fullmatch(p) for p in (src_db, src_schema, src_name, tgt_db, tgt_schema, tgt_name)):
        return None, None
    if db_scope and (src_db not in db_scope or tgt_db not in db_scope):
        return None, None
    if not allow_tmp and (_GET_LINEAGE_TMP_RE.search(src_name) or _GET_LINEAGE_TMP_RE.search(tgt_name)):
        return None, None
    svc = (service_name or "snowflake").strip().lower()
    src_key = f"{svc}.{src_db}.{src_schema}.{src_name}".lower()
    tgt_key = f"{svc}.{tgt_db}.{tgt_schema}.{tgt_name}".lower()
    if src_key == tgt_key:
        return None, None
    table_edge = {
        "source_asset_key": src_key,
        "target_asset_key": tgt_key,
        "edge_source": "snowflake_get_lineage",
    }
    src_col = _norm(row.get("source_column_name")).lower()
    tgt_col = _norm(row.get("target_column_name")).lower()
    column_edge = None
    if src_col and tgt_col and src_col != "***" and tgt_col != "***":
        column_edge = {
            "source_asset_key": src_key,
            "source_column": src_col,
            "target_asset_key": tgt_key,
            "target_column": tgt_col,
            "transform": "SQL",
            "edge_source": "snowflake_get_lineage",
        }
    return table_edge, column_edge


def _fetch_get_lineage(
    cur,
    object_name: str,
    object_domain: str,
    *,
    direction: str,
    max_distance: int,
) -> list[dict[str, Any]]:
    """Run one SNOWFLAKE.CORE.GET_LINEAGE call and return rows as dicts."""
    safe_name = object_name.replace("'", "''")
    safe_domain = object_domain.replace("'", "''")
    safe_dir = direction.replace("'", "''")
    dist = max(1, min(int(max_distance or DEFAULT_GET_LINEAGE_MAX_DISTANCE), 100))
    sql = (
        "SELECT * FROM TABLE(SNOWFLAKE.CORE.GET_LINEAGE("
        f"OBJECT_NAME => '{safe_name}', OBJECT_DOMAIN => '{safe_domain}', "
        f"DIRECTION => '{safe_dir}', MAX_DISTANCE => {dist}))"
    )
    cur.execute(sql)
    return _rows_as_dicts(cur)


def extract_get_lineage_for_objects(
    cfg: dict[str, Any],
    objects: list[dict[str, Any]],
    service_name: str,
    warnings: list[str],
    *,
    start_index: int = 0,
    on_chunk=None,
    connection_factory=None,
    initial_table_edges: list[dict[str, Any]] | None = None,
    initial_column_edges: list[dict[str, Any]] | None = None,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]], int]:
    """Run table-level (+ optional column-level) GET_LINEAGE over objects.

    Reuses one thread-local Snowflake connection + cursor per worker thread across
    a single ``ThreadPoolExecutor`` for the entire phase, closing all pooled
    resources cleanly in ``finally``.
    """
    include_col = _as_bool(cfg.get("include_get_lineage_column"), False)
    max_dist = _parse_int(cfg.get("get_lineage_max_distance"), DEFAULT_GET_LINEAGE_MAX_DISTANCE, 1, 100)
    workers = _parse_int(cfg.get("get_lineage_workers"), DEFAULT_GET_LINEAGE_WORKERS, 1, 32)
    max_cols = _parse_int(cfg.get("get_lineage_max_columns"), 2000, 1, 100000)
    db_scope = {str(d).strip().upper() for d in (cfg.get("databases_include") or []) if str(d).strip()}
    svc = (service_name or "snowflake").strip().lower()
    total = len(objects)
    table_edges: list[dict[str, Any]] = list(initial_table_edges or [])
    column_edges: list[dict[str, Any]] = list(initial_column_edges or [])
    seen_t: set[tuple[str, str]] = {(e.get("source_asset_key", ""), e.get("target_asset_key", "")) for e in table_edges}
    seen_c: set[tuple[str, str, str, str]] = {
        (e.get("source_asset_key", ""), e.get("source_column", ""), e.get("target_asset_key", ""), e.get("target_column", ""))
        for e in column_edges
    }
    if start_index >= total:
        return table_edges, column_edges, total

    calls: list[tuple[int, str, str]] = []
    col_calls = 0
    for idx in range(start_index, total):
        obj = objects[idx]
        base = f"{obj['database']}.{obj['schema']}.{obj['name']}"
        calls.append((idx, base, "TABLE"))
        if include_col:
            for cname in sorted(obj.get("columns") or {}):
                if col_calls >= max_cols:
                    warnings.append(
                        f"GET_LINEAGE column calls capped at {max_cols}; remaining columns skipped"
                    )
                    include_col = False
                    break
                calls.append((idx, f"{base}.{cname}", "COLUMN"))
                col_calls += 1

    connect_fn = _resolve_facade_attr("build_connection", build_connection)

    def _open_conn():
        return connection_factory() if connection_factory else connect_fn(cfg)

    thread_local = threading.local()
    pool_lock = threading.Lock()
    warn_lock = threading.Lock()
    pooled_resources: list[tuple[Any, Any]] = []

    def _get_thread_cursor():
        cur = getattr(thread_local, "cur", None)
        if cur is None:
            conn = _open_conn()
            cur = conn.cursor()
            thread_local.conn = conn
            thread_local.cur = cur
            with pool_lock:
                pooled_resources.append((conn, cur))
        return cur

    def _run_call(job_idx: int, object_name: str, domain: str) -> tuple[int, list[dict[str, Any]]]:
        try:
            cur = _get_thread_cursor()
            rows: list[dict[str, Any]] = []
            for direction in ("UPSTREAM", "DOWNSTREAM"):
                rows.extend(_fetch_get_lineage(cur, object_name, domain, direction=direction, max_distance=max_dist))
            return job_idx, rows
        except Exception as exc:  # noqa: BLE001 - one bad object must not fail the run
            with warn_lock:
                warnings.append(f"GET_LINEAGE failed for {object_name} ({domain}): {_sanitize_error(str(exc))}")
            return job_idx, []

    def _consume(rows_list: list[list[dict[str, Any]]]) -> None:
        for rows in rows_list:
            for r in rows:
                te, ce = _get_lineage_row_to_edge(r, service_name=svc, db_scope=db_scope)
                if te is not None:
                    k = (te["source_asset_key"], te["target_asset_key"])
                    if k not in seen_t:
                        seen_t.add(k)
                        table_edges.append(te)
                if ce is not None:
                    kc = (ce["source_asset_key"], ce["source_column"], ce["target_asset_key"], ce["target_column"])
                    if kc not in seen_c:
                        seen_c.add(kc)
                        column_edges.append(ce)

    executor: ThreadPoolExecutor | None = None
    if workers > 1 and len(calls) > 1:
        executor = ThreadPoolExecutor(max_workers=min(workers, len(calls)))

    def _flush_chunk(batch: list[tuple[int, str, str]]) -> list[list[dict[str, Any]]]:
        results: list[list[dict[str, Any]]] = [[] for _ in batch]
        if not batch:
            return results
        if executor is None or len(batch) == 1:
            for i, (_oid, name, dom) in enumerate(batch):
                _, rows = _run_call(i, name, dom)
                results[i] = rows
            return results
        futs = [executor.submit(_run_call, i, name, dom) for i, (_oid, name, dom) in enumerate(batch)]
        for fut in as_completed(futs):
            try:
                i, rows = fut.result()
                results[i] = rows
            except Exception as exc:  # noqa: BLE001
                with warn_lock:
                    warnings.append(f"GET_LINEAGE worker failed: {_sanitize_error(str(exc))}")
        return results

    done_objects = 0
    current_chunk: list[tuple[int, str, str]] = []
    try:
        idx_in_calls = 0
        for obj_idx in range(start_index, total):
            obj_calls: list[tuple[int, str, str]] = []
            while idx_in_calls < len(calls) and calls[idx_in_calls][0] == obj_idx:
                obj_calls.append(calls[idx_in_calls])
                idx_in_calls += 1
            current_chunk.extend(obj_calls)
            done_objects = obj_idx + 1
            is_chunk_boundary = bool(current_chunk) and (
                len(current_chunk) >= GET_LINEAGE_WORKER_OBJECTS or obj_idx == total - 1
            )
            if is_chunk_boundary:
                _consume(_flush_chunk(current_chunk))
                current_chunk = []
                if on_chunk is not None:
                    on_chunk(done_objects, total, table_edges, column_edges)
        if current_chunk:
            _consume(_flush_chunk(current_chunk))
            if on_chunk is not None:
                on_chunk(total, total, table_edges, column_edges)
    finally:
        if executor is not None:
            executor.shutdown(wait=True)
        for conn, cur in pooled_resources:
            try:
                close_cur = getattr(cur, "close", None)
                if callable(close_cur):
                    close_cur()
            except Exception:  # noqa: BLE001
                pass
            try:
                conn.close()
            except Exception:  # noqa: BLE001
                pass

    log_event(
        "get_lineage_done", "info", objects=total - start_index,
        table_edges=len(table_edges), column_edges=len(column_edges),
        include_column=include_col,
    )
    return table_edges, column_edges, done_objects
