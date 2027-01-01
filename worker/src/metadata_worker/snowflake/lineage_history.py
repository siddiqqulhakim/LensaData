"""Snowflake QUERY_HISTORY and ACCESS_HISTORY lineage extraction & parallel parsing."""

from __future__ import annotations

import json
from datetime import datetime, timedelta, timezone
from typing import Any

from ..query_history_parser import _is_tmp_name
from .common import (
    ACCESS_HISTORY_COLUMNS,
    DEFAULT_QUERY_BATCH_SIZE,
    DEFAULT_QUERY_HISTORY_LIMIT,
    DEFAULT_QUERY_PARSE_WORKERS,
    DEFAULT_QUERY_WINDOW_HOURS,
    MAX_QUERY_HISTORY_LIMIT,
    _IDENT_RE,
    _as_bool,
    _fmt_sf_ts,
    _iso,
    _norm,
    _parse_int,
    _parse_iso_ts,
    _rows_as_dicts,
    _sanitize_error,
    build_fqn,
)

_QUERY_HISTORY_COLUMNS = (
    "QUERY_ID, QUERY_TEXT, QUERY_TYPE, START_TIME, DATABASE_NAME, SCHEMA_NAME, QUERY_PARAMETERIZED_HASH"
)

# COPY/UNLOAD (stage loads) almost never carry catalog lineage; opt-in only.
_QUERY_HISTORY_COPY_TYPES = ("COPY", "UNLOAD")

_QUERY_HISTORY_TYPES = (
    "CREATE_TABLE_AS_SELECT", "CREATE_VIEW", "INSERT", "MERGE", "UPDATE",
)


def _qh_settings(cfg: dict[str, Any]) -> dict[str, Any]:
    """Clamp QUERY_HISTORY settings from connection_config."""
    return {
        "lookback_hours": _parse_int(cfg.get("query_history_lookback_hours"), 24, 1, 720),
        "limit": _parse_int(cfg.get("query_history_limit"), DEFAULT_QUERY_HISTORY_LIMIT, 1, MAX_QUERY_HISTORY_LIMIT),
        "window_hours": _parse_int(cfg.get("query_history_window_hours"), DEFAULT_QUERY_WINDOW_HOURS, 1, 24),
        "batch_size": _parse_int(cfg.get("query_history_batch_size"), DEFAULT_QUERY_BATCH_SIZE, 1, 200),
        "workers": _parse_int(cfg.get("query_history_parse_workers"), DEFAULT_QUERY_PARSE_WORKERS, 1, 16),
        "incremental": _as_bool(cfg.get("query_history_incremental"), False),
        "include_copy_unload": _as_bool(cfg.get("query_history_include_copy_unload"), False),
        "dedupe_sql": _as_bool(cfg.get("query_history_dedupe_sql", True), True),
        "prefilter_sql": _as_bool(cfg.get("query_history_prefilter", True), True),
    }


def windows_between(start: datetime, end: datetime, window_hours: int) -> list[tuple[datetime, datetime]]:
    """Split [start, end] (ascending, start exclusive / end inclusive) into windows."""
    windows: list[tuple[datetime, datetime]] = []
    cursor = start
    while cursor < end:
        nxt = min(cursor + timedelta(hours=window_hours), end)
        windows.append((cursor, nxt))
        cursor = nxt
    return windows or [(start, end)]


def query_history_windows(lookback_hours: int, window_hours: int, now: datetime) -> list[tuple[datetime, datetime]]:
    """Split [now - lookback, now] into ascending (start, end] windows."""
    return windows_between(now - timedelta(hours=lookback_hours), now, window_hours)


def effective_history_start(
    now: datetime,
    lookback_hours: int,
    incremental: bool,
    watermark: str | None,
) -> datetime:
    """Earliest timestamp to fetch history from."""
    lookback_start = now - timedelta(hours=lookback_hours)
    wm = _parse_iso_ts(watermark)
    if wm is None:
        return lookback_start
    if incremental:
        return min(wm, now)
    return max(wm, lookback_start)


def fetch_query_history_rows(
    cur,
    databases: list[str],
    *,
    window_start: datetime,
    window_end: datetime,
    limit: int,
    cursor: tuple[str, str] | None = None,
    include_copy_unload: bool = False,
    prefilter: bool = True,
    dedupe_sql: bool = True,
) -> list[dict[str, Any]]:
    """Fetch one page of QUERY_HISTORY rows for a window, ordered by (START_TIME, QUERY_ID)."""
    dbs = [str(d).strip().upper() for d in (databases or []) if str(d).strip()]
    quoted_dbs = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    cur_ts, cur_qid = (cursor or ("", ""))
    types = list(_QUERY_HISTORY_TYPES) + (list(_QUERY_HISTORY_COPY_TYPES) if include_copy_unload else [])
    sql = (
        f"SELECT {_QUERY_HISTORY_COLUMNS} "
        "FROM SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY "
        "WHERE EXECUTION_STATUS = 'SUCCESS' "
        f"AND START_TIME > '{_fmt_sf_ts(window_start)}' "
        f"AND START_TIME <= '{_fmt_sf_ts(window_end)}' "
        f"AND QUERY_TYPE IN ({', '.join(repr(t) for t in types)}) "
        "AND QUERY_TEXT IS NOT NULL AND QUERY_TEXT NOT ILIKE 'SHOW %' AND QUERY_TEXT NOT ILIKE 'DESC%'"
    )
    if prefilter:
        sql += (
            " AND (QUERY_TYPE = 'MERGE' OR QUERY_TYPE = 'CREATE_VIEW' "
            "OR QUERY_TYPE = 'CREATE_TABLE_AS_SELECT' OR QUERY_TEXT ILIKE '%SELECT%')"
            " AND QUERY_TEXT NOT ILIKE '%__dbt_tmp%'"
            " AND LENGTH(QUERY_TEXT) <= 65536"
        )
    if quoted_dbs:
        sql += f" AND UPPER(DATABASE_NAME) IN ({quoted_dbs})"
    if cur_ts and cur_qid:
        safe_ts = cur_ts.replace("'", "''")
        safe_qid = cur_qid.replace("'", "''")
        sql += f" AND (START_TIME > '{safe_ts}' OR (START_TIME = '{safe_ts}' AND QUERY_ID > '{safe_qid}'))"
    if dedupe_sql:
        sql += (
            " QUALIFY ROW_NUMBER() OVER ("
            "PARTITION BY COALESCE(QUERY_PARAMETERIZED_HASH, QUERY_ID) "
            "ORDER BY START_TIME DESC, QUERY_ID DESC) = 1"
        )
    sql += f" ORDER BY START_TIME ASC, QUERY_ID ASC LIMIT {int(max(1, limit))}"
    cur.execute(sql)
    return _rows_as_dicts(cur)


_QH_WORKER_SVC: str = "snowflake"
_QH_WORKER_SCHEMA: dict[str, Any] | None = None


def _init_qh_worker(svc: str, schema: dict[str, Any] | None) -> None:
    """ProcessPoolExecutor initializer: transmit the catalog schema ONCE per
    worker process instead of pickling 28k+ columns into every task tuple."""
    global _QH_WORKER_SVC, _QH_WORKER_SCHEMA
    _QH_WORKER_SVC = svc
    _QH_WORKER_SCHEMA = schema


def _parse_query_record_pool_task(rec: Any) -> Any:
    """Module-level worker entry point reading process-local svc + schema."""
    try:
        from ..query_history_parser import parse_query_record

        return parse_query_record(rec, default_platform=_QH_WORKER_SVC, schema=_QH_WORKER_SCHEMA)
    except Exception:  # noqa: BLE001 - best effort
        return None


def _parse_query_record_task(args: tuple[Any, str, dict[str, Any] | None]) -> Any:
    """Direct single-task wrapper kept for in-process fallback and tests."""
    rec, svc, schema = args
    try:
        from ..query_history_parser import parse_query_record

        return parse_query_record(rec, default_platform=svc, schema=schema)
    except Exception:  # noqa: BLE001 - best effort
        return None


def parse_query_history_rows(
    rows: list[dict[str, Any]],
    service_name: str,
    *,
    workers: int = 1,
    schema: dict[str, Any] | None = None,
) -> list[Any]:
    """Parse fetched QUERY_HISTORY rows into QueryLineage objects (best-effort)."""
    from ..query_history_parser import QueryRecord

    by_hash: dict[str, dict[str, Any]] = {}
    for r in rows:
        qid = _norm(r.get("query_id"))
        qtext = str(r.get("query_text") or "")
        if not qid or not qtext:
            continue
        h = _norm(r.get("query_parameterized_hash"))
        if not h:
            h = "text:" + str(hash(" ".join(qtext.split()).lower()))
        prev = by_hash.get(h)
        row_ts = _iso(r.get("start_time"))
        if prev is None or row_ts >= (_iso(prev.get("start_time")) or ""):
            by_hash[h] = r

    by_id: dict[str, dict[str, Any]] = {}
    for r in by_hash.values():
        qid = _norm(r.get("query_id"))
        if not qid:
            continue
        prev = by_id.get(qid)
        row_ts = _iso(r.get("start_time"))
        if prev is None or row_ts >= (_iso(prev.get("start_time")) or ""):
            by_id[qid] = r

    records = []
    for r in by_id.values():
        qid = _norm(r.get("query_id"))
        qtext = str(r.get("query_text") or "")
        if not qid or not qtext:
            continue
        records.append(QueryRecord(
            query_id=qid,
            query_text=qtext,
            dialect="snowflake",
            executed_at=_iso(r.get("start_time")) or None,
            default_database=_norm(r.get("database_name")) or None,
            default_schema=_norm(r.get("schema_name")) or None,
            query_type=_norm(r.get("query_type")) or None,
        ))
    if not records:
        return []

    svc = (service_name or "snowflake").strip().lower()
    workers = max(1, int(workers or 1))
    if workers > 1 and len(records) >= workers * 4:
        try:
            from concurrent.futures import ProcessPoolExecutor

            chunk = max(1, min(25, len(records) // (workers * 4)))
            with ProcessPoolExecutor(
                max_workers=workers,
                initializer=_init_qh_worker,
                initargs=(svc, schema),
                max_tasks_per_child=200,
            ) as ex:
                results = list(ex.map(_parse_query_record_pool_task, records, chunksize=chunk))
        except Exception:  # noqa: BLE001 - fall back to in-process parsing
            results = [_parse_query_record_task((rec, svc, schema)) for rec in records]
    else:
        results = [_parse_query_record_task((rec, svc, schema)) for rec in records]
    return [r for r in results if r is not None]


def extract_query_history_lineage(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    warnings: list[str],
    *,
    now: datetime | None = None,
    schema: dict[str, Any] | None = None,
) -> list[Any]:
    """Parse CTAS/INSERT/MERGE queries from ACCOUNT_USAGE.QUERY_HISTORY."""
    settings = _qh_settings(cfg)
    databases = list(cfg.get("databases_include") or [])
    now = now or datetime.now(timezone.utc)
    rows: list[dict[str, Any]] = []
    try:
        for win_start, win_end in query_history_windows(settings["lookback_hours"], settings["window_hours"], now):
            remaining = settings["limit"] - len(rows)
            if remaining <= 0:
                break
            rows.extend(fetch_query_history_rows(
                cur, databases, window_start=win_start, window_end=win_end,
                limit=remaining, cursor=None,
                include_copy_unload=settings["include_copy_unload"],
                prefilter=settings["prefilter_sql"],
                dedupe_sql=settings["dedupe_sql"],
            ))
    except Exception as exc:  # noqa: BLE001 - optional
        warnings.append(f"QUERY_HISTORY unavailable (ACCOUNT_USAGE privileges?): {_sanitize_error(str(exc))}")
        return []
    return parse_query_history_rows(rows, service_name, workers=settings["workers"], schema=schema)


# ---------------------------------------------------------------------------
# ACCESS_HISTORY (native, edition-gated table + column lineage)
# ---------------------------------------------------------------------------

def _parse_json_array(value: Any) -> list[dict[str, Any]]:
    if value is None:
        return []
    if isinstance(value, list):
        return [v for v in value if isinstance(v, dict)]
    if isinstance(value, str):
        try:
            data = json.loads(value)
        except ValueError:
            return []
        return [v for v in data if isinstance(v, dict)] if isinstance(data, list) else []
    return []


def _access_object_name(raw: Any) -> tuple[str, str, str] | None:
    """Parse ``DB.SCHEMA.TABLE`` (optionally quoted/with DB prefix) into parts."""
    text = _norm(raw).strip('"')
    if not text:
        return None
    parts = [p.strip().strip('"') for p in text.split(".") if p.strip()]
    if len(parts) < 3:
        return None
    db, schema, name = parts[-3], parts[-2], parts[-1]
    if not all(_IDENT_RE.fullmatch(p) for p in (db, schema, name)):
        return None
    return db, schema, name


def fetch_access_history_rows(
    cur,
    databases: list[str],
    *,
    window_start: datetime,
    window_end: datetime,
    limit: int,
    cursor: tuple[str, str] | None = None,
) -> list[dict[str, Any]]:
    """Fetch one page of ACCOUNT_USAGE.ACCESS_HISTORY rows ordered by (QUERY_START_TIME, QUERY_ID)."""
    del databases  # Scoped in Python via parse_access_history_rows for Snowflake edition portability.
    cur_ts, cur_qid = (cursor or ("", ""))
    sql = (
        f"SELECT {ACCESS_HISTORY_COLUMNS} "
        "FROM SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY "
        f"WHERE QUERY_START_TIME > '{_fmt_sf_ts(window_start)}' "
        f"AND QUERY_START_TIME <= '{_fmt_sf_ts(window_end)}' "
        "AND ARRAY_SIZE(OBJECTS_MODIFIED) > 0"
    )
    if cur_ts and cur_qid:
        safe_ts = cur_ts.replace("'", "''")
        safe_qid = cur_qid.replace("'", "''")
        sql += f" AND (QUERY_START_TIME > '{safe_ts}' OR (QUERY_START_TIME = '{safe_ts}' AND QUERY_ID > '{safe_qid}'))"
    sql += f" ORDER BY QUERY_START_TIME ASC, QUERY_ID ASC LIMIT {int(max(1, limit))}"
    cur.execute(sql)
    return _rows_as_dicts(cur)


def fetch_access_history_edges_pushdown(
    cur,
    databases: list[str],
    *,
    window_start: datetime,
    window_end: datetime,
    service_name: str,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Extract deduplicated table + native column lineage directly in Snowflake SQL."""
    dbs = [str(d).strip().upper() for d in (databases or []) if str(d).strip()]
    if not dbs:
        return [], []
    svc = (service_name or "snowflake").strip().lower()
    db_in = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    real_objs_sql = (
        "SELECT UPPER(TABLE_CATALOG || '.' || TABLE_SCHEMA || '.' || TABLE_NAME) AS fqn "
        "FROM SNOWFLAKE.ACCOUNT_USAGE.TABLES "
        f"WHERE DELETED IS NULL AND TABLE_SCHEMA <> 'INFORMATION_SCHEMA' "
        f"AND UPPER(TABLE_CATALOG) IN ({db_in})"
    )
    sql = (
        f"WITH real_objs AS ({real_objs_sql}), "
        "ah AS ("
        " SELECT OBJECTS_MODIFIED"
        " FROM SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY"
        f" WHERE QUERY_START_TIME > '{_fmt_sf_ts(window_start)}'"
        f" AND QUERY_START_TIME <= '{_fmt_sf_ts(window_end)}'"
        " AND ARRAY_SIZE(OBJECTS_MODIFIED) > 0"
        "), "
        "direct_edges AS ("
        " SELECT"
        "  UPPER(src.value:objectName::STRING) AS src_obj,"
        "  UPPER(src.value:columnName::STRING) AS src_col,"
        "  UPPER(tgt.value:objectName::STRING) AS tgt_obj,"
        "  UPPER(tcol.value:columnName::STRING) AS tgt_col"
        " FROM ah,"
        "  LATERAL FLATTEN(input => ah.OBJECTS_MODIFIED) tgt,"
        "  LATERAL FLATTEN(input => tgt.value:columns) tcol,"
        "  LATERAL FLATTEN(input => tcol.value:directSources) src"
        " WHERE src.value:objectName IS NOT NULL AND tgt.value:objectName IS NOT NULL"
        "), "
        "base_edges AS ("
        " SELECT"
        "  UPPER(src.value:objectName::STRING) AS src_obj,"
        "  UPPER(src.value:columnName::STRING) AS src_col,"
        "  UPPER(tgt.value:objectName::STRING) AS tgt_obj,"
        "  UPPER(tcol.value:columnName::STRING) AS tgt_col"
        " FROM ah,"
        "  LATERAL FLATTEN(input => ah.OBJECTS_MODIFIED) tgt,"
        "  LATERAL FLATTEN(input => tgt.value:columns) tcol,"
        "  LATERAL FLATTEN(input => tcol.value:baseSources) src"
        " WHERE src.value:objectName IS NOT NULL AND tgt.value:objectName IS NOT NULL"
        "), "
        "unioned AS ("
        " SELECT src_obj, src_col, tgt_obj, tgt_col FROM direct_edges"
        " UNION ALL"
        " SELECT src_obj, src_col, tgt_obj, tgt_col FROM base_edges"
        ") "
        "SELECT DISTINCT e.src_obj, e.src_col, e.tgt_obj, e.tgt_col "
        "FROM unioned e "
        "JOIN real_objs rt ON rt.fqn = e.tgt_obj "
        "JOIN real_objs rs ON rs.fqn = e.src_obj "
        "WHERE e.src_obj <> e.tgt_obj"
    )
    cur.execute(sql)
    rows = _rows_as_dicts(cur)
    scope = set(dbs)
    table_edges: list[dict[str, Any]] = []
    column_edges: list[dict[str, Any]] = []
    seen_t: set[tuple[str, str]] = set()
    seen_c: set[tuple[str, str, str, str]] = set()
    for row in rows:
        src_parts = _access_object_name(row.get("src_obj"))
        tgt_parts = _access_object_name(row.get("tgt_obj"))
        if src_parts is None or tgt_parts is None:
            continue
        sdb, ssch, sname = src_parts
        tdb, tsch, tname = tgt_parts
        if sdb.upper() not in scope or tdb.upper() not in scope:
            continue
        if _is_tmp_name(sname) or _is_tmp_name(tname):
            continue
        if "***" in (sdb, ssch, sname, tdb, tsch, tname):
            continue
        src_key = build_fqn(svc, sdb, ssch, sname)
        tgt_key = build_fqn(svc, tdb, tsch, tname)
        if src_key == tgt_key:
            continue
        if (src_key, tgt_key) not in seen_t:
            seen_t.add((src_key, tgt_key))
            table_edges.append({
                "source_asset_key": src_key,
                "target_asset_key": tgt_key,
                "edge_source": "snowflake_access_history",
            })
        scol = _norm(row.get("src_col")).lower()
        tcol = _norm(row.get("tgt_col")).lower()
        if scol and tcol and "***" not in (scol, tcol):
            ck = (src_key, scol, tgt_key, tcol)
            if ck not in seen_c:
                seen_c.add(ck)
                column_edges.append({
                    "source_asset_key": src_key,
                    "source_column": scol,
                    "target_asset_key": tgt_key,
                    "target_column": tcol,
                    "transform": "Native",
                    "edge_source": "snowflake_access_history",
                })
    return table_edges, column_edges


def parse_access_history_rows(
    rows: list[dict[str, Any]],
    service_name: str,
    *,
    db_scope: set[str] | None = None,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Convert ACCESS_HISTORY rows into Snowflake edge dicts (table + native column edges)."""
    svc = (service_name or "snowflake").strip().lower()
    scope = {str(d).strip().upper() for d in (db_scope or set()) if str(d).strip()}
    table_edges: list[dict[str, Any]] = []
    column_edges: list[dict[str, Any]] = []
    seen_t: set[tuple[str, str]] = set()
    seen_c: set[tuple[str, str, str, str]] = set()

    def in_scope(parts: tuple[str, str, str] | None) -> tuple[str, str, str] | None:
        if parts is None:
            return None
        db, schema, name = parts
        if scope and db.upper() not in scope:
            return None
        if _is_tmp_name(name):
            return None
        if "***" in (db, schema, name):
            return None
        return db, schema, name

    for row in rows:
        modified = _parse_json_array(row.get("objects_modified"))
        accessed: list[dict[str, Any]] = []
        accessed.extend(_parse_json_array(row.get("direct_objects_accessed")))
        accessed.extend(_parse_json_array(row.get("base_objects_accessed")))
        mod_objs: list[tuple[str, str, str, list[str]]] = []
        for m in modified:
            parts = in_scope(_access_object_name(m.get("objectName")))
            if parts is None:
                continue
            cols = [
                _norm(c.get("columnName")).lower() if isinstance(c, dict) else _norm(c).lower()
                for c in (m.get("columns") or [])
            ]
            cols = [c for c in cols if c]
            mod_objs.append((*parts, cols))
        src_objs: list[tuple[str, str, str, dict[str, str]]] = []
        for a in accessed:
            parts = in_scope(_access_object_name(a.get("objectName")))
            if parts is None:
                continue
            col_map: dict[str, str] = {}
            for c in a.get("columns") or []:
                if not isinstance(c, dict):
                    continue
                cname = _norm(c.get("columnName")).lower()
                if cname:
                    col_map[cname] = cname
            src_objs.append((*parts, col_map))
        for mdb, msch, mname, mcols in mod_objs:
            tgt_key = build_fqn(svc, mdb, msch, mname)
            for sdb, ssch, sname, scol_map in src_objs:
                src_key = build_fqn(svc, sdb, ssch, sname)
                if src_key == tgt_key:
                    continue
                if (src_key, tgt_key) not in seen_t:
                    seen_t.add((src_key, tgt_key))
                    table_edges.append({
                        "source_asset_key": src_key,
                        "target_asset_key": tgt_key,
                        "edge_source": "snowflake_access_history",
                    })
                for tcol in mcols:
                    if scol_map and tcol in scol_map:
                        key = (src_key, tcol, tgt_key, tcol)
                        if key in seen_c:
                            continue
                        seen_c.add(key)
                        column_edges.append({
                            "source_asset_key": src_key,
                            "source_column": tcol,
                            "target_asset_key": tgt_key,
                            "target_column": tcol,
                            "transform": "Native",
                            "edge_source": "snowflake_access_history",
                        })
    return table_edges, column_edges
