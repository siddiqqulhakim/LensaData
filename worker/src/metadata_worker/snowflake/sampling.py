"""Snowflake safe sample data, popular sample queries, and optional DQ score extraction."""

from __future__ import annotations

import json
import re
from datetime import date, datetime
from decimal import Decimal
from typing import Any

import sqlglot
from sqlglot import exp

from ..query_history_parser import _is_tmp_name
from .common import (
    _as_bool,
    _iso,
    _norm,
    _now_iso,
    _parse_int,
    _quote_ident,
    _quote_sql_ident,
    _rows_as_dicts,
    _sanitize_error,
    _unquote_fqn_parts,
    build_fqn,
)

_SENSITIVE_TAG_KEYWORDS = ("PII", "SENSITIVITY", "CONFIDENTIAL", "RESTRICTED")
_SECRET_QUERY_RE = re.compile(r"\b(?:password|secret|token|private_key|bearer)\b", re.IGNORECASE)
_MAX_SAMPLE_ROWS_BYTES = 512 * 1024
_MAX_SAMPLE_STR_CHARS = 500
_MAX_SAMPLE_VARIANT_CHARS = 2048
_MAX_SAMPLE_QUERY_CHARS = 4096


def _is_sensitive_column(obj: dict[str, Any], col_upper: str, col_meta: dict[str, Any]) -> tuple[bool, str]:
    """Return (is_sensitive, reason) for a column based on masking policy or Snowflake tags."""
    if col_meta.get("is_masked"):
        return True, "masked_policy"
    for p in obj.get("policies") or []:
        if _norm(p.get("policy_kind")).upper() == "MASKING_POLICY" and _norm(p.get("ref_column_name")).upper() == col_upper:
            return True, "masked_policy"
    for t in obj.get("tags") or []:
        tname = _norm(t.get("tag_name")).upper()
        tval = _norm(t.get("tag_value")).upper()
        tcol = _norm(t.get("column_name")).upper()
        if tcol and tcol != col_upper:
            continue
        if any(k in tname or k in tval for k in _SENSITIVE_TAG_KEYWORDS):
            # Ignore explicit non-sensitive markers like NON_SENSITIVE / PUBLIC
            if "NON_SENSITIVE" in tval or tval == "PUBLIC":
                continue
            return True, "pii_or_restricted_tag"
    return False, ""


def _sanitize_sample_value(val: Any) -> Any:
    """Safely convert a Snowflake cell value into a bounded JSON-serializable scalar."""
    if val is None or isinstance(val, (bool, int, float)):
        return val
    if isinstance(val, Decimal):
        try:
            f = float(val)
            return f if str(val).count(".") <= 1 and abs(f) < 1e15 else str(val)
        except Exception:  # noqa: BLE001
            return str(val)
    if isinstance(val, datetime):
        return _iso(val)
    if isinstance(val, date):
        return val.isoformat()
    if isinstance(val, (bytes, bytearray, memoryview)):
        return f"<binary {len(val)} bytes>"
    if isinstance(val, (dict, list)):
        try:
            raw = json.dumps(val, ensure_ascii=False, default=str)
        except Exception:  # noqa: BLE001
            raw = str(val)
        if len(raw) > _MAX_SAMPLE_VARIANT_CHARS:
            return raw[:_MAX_SAMPLE_VARIANT_CHARS] + "…[truncated]"
        return val
    text = str(val)
    if len(text) > _MAX_SAMPLE_STR_CHARS:
        return text[:_MAX_SAMPLE_STR_CHARS] + "…[truncated]"
    return text


def _extract_sample_data(
    cur,
    cfg: dict[str, Any],
    objects: list[dict[str, Any]],
    warnings: list[str],
) -> tuple[int, int]:
    """Opt-in safe sampling of rows from eligible Snowflake tables/views.

    NEVER logs row contents. Returns (sampled_count, skipped_count).
    """
    if not _as_bool(cfg.get("include_sample_data"), False):
        return 0, 0

    sample_rows = _parse_int(cfg.get("sample_rows"), 10, 1, 50)
    include_views = _as_bool(cfg.get("sample_include_views"), False)
    max_assets = _parse_int(cfg.get("sample_max_assets"), 100, 1, 1000)
    skip_pii = _as_bool(cfg.get("sample_skip_pii_columns"), True)
    timeout_sec = _parse_int(cfg.get("sample_timeout_seconds"), 15, 5, 60)

    allowed_types = {"BASE TABLE", "DYNAMIC TABLE"}
    if include_views:
        allowed_types.update({"VIEW", "MATERIALIZED VIEW"})

    try:
        cur.execute(f"ALTER SESSION SET STATEMENT_TIMEOUT_IN_SECONDS = {timeout_sec}")
    except Exception:  # noqa: BLE001 - best effort
        pass

    sampled = 0
    skipped = 0
    capped_remaining = 0
    for obj in objects:
        if obj.get("account_usage_only"):
            skipped += 1
            continue
        tt = _norm(obj.get("table_type")).upper()
        if tt not in allowed_types or _is_tmp_name(_norm(obj.get("name"))):
            skipped += 1
            continue
        if obj.get("row_count") == 0:
            skipped += 1
            continue
        if sampled >= max_assets:
            capped_remaining += 1
            skipped += 1
            continue
        cols_dict = obj.get("columns") or {}
        if not cols_dict:
            skipped += 1
            continue

        ordered_cols = sorted(
            cols_dict.keys(),
            key=lambda c: ((cols_dict[c].get("ordinal_position") or 9999), c),
        )
        select_cols: list[str] = []
        redacted_cols: list[str] = []
        col_meta_out: list[dict[str, Any]] = []
        for cname in ordered_cols:
            cinfo = cols_dict[cname]
            is_sens, reason = _is_sensitive_column(obj, cname.upper(), cinfo)
            is_redacted = bool(skip_pii and is_sens)
            if is_redacted:
                redacted_cols.append(cname.lower())
            else:
                select_cols.append(cname)
            col_meta_out.append(
                {
                    "name": cname.lower(),
                    "data_type": _norm(cinfo.get("data_type")),
                    "is_masked": bool(cinfo.get("is_masked") or reason == "masked_policy"),
                    "redacted": is_redacted,
                    "redact_reason": reason if is_redacted else "",
                }
            )

        obj_warnings: list[str] = []
        rows_out: list[dict[str, Any]] = []
        if select_cols:
            col_expr = ", ".join(
                _quote_sql_ident(str(cols_dict[c].get("raw_name") or c)) for c in select_cols
            )
            fqn_sql = (
                f"{_quote_sql_ident(str(obj.get('raw_database') or obj['database']))}."
                f"{_quote_sql_ident(str(obj.get('raw_schema') or obj['schema']))}."
                f"{_quote_sql_ident(str(obj.get('raw_name') or obj['name']))}"
            )
            sql = f"SELECT {col_expr} FROM {fqn_sql} LIMIT {sample_rows}"
            try:
                cur.execute(sql)
                raw_rows = cur.fetchall() or []
            except Exception as exc:  # noqa: BLE001 - privilege/timeout degrades gracefully
                err_msg = _sanitize_error(str(exc))
                if obj.get("is_secure"):
                    warnings.append(f"Sample data skipped for secure object {obj['database']}.{obj['schema']}.{obj['name']}: {err_msg}")
                else:
                    warnings.append(f"Sample data skipped for {obj['database']}.{obj['schema']}.{obj['name']}: {err_msg}")
                skipped += 1
                continue
            for raw_row in raw_rows:
                row_obj: dict[str, Any] = {}
                for idx, cname in enumerate(select_cols):
                    val = raw_row[idx] if idx < len(raw_row) else None
                    row_obj[cname.lower()] = _sanitize_sample_value(val)
                for rcol in redacted_cols:
                    row_obj[rcol] = "[REDACTED]"
                rows_out.append(row_obj)
        else:
            # Every column is redacted; do not query data at all.
            obj_warnings.append("All columns are marked sensitive/masked; values redacted without querying raw data.")

        # Enforce 512 KB cap on serialized rows JSON.
        while rows_out and len(json.dumps(rows_out, ensure_ascii=False).encode("utf-8")) > _MAX_SAMPLE_ROWS_BYTES:
            rows_out.pop()
            if not any("512 KB" in w for w in obj_warnings):
                obj_warnings.append("Sample rows truncated to stay within the 512 KB per-asset size limit.")

        obj["sample_data_included"] = True
        obj["sample_data"] = {
            "columns": col_meta_out,
            "rows": rows_out,
            "row_limit": sample_rows,
            "row_count_sampled": len(rows_out),
            "redacted_columns": sorted(set(redacted_cols)),
            "warnings": obj_warnings,
            "sampled_at": _now_iso(),
        }
        sampled += 1

    if capped_remaining > 0:
        warnings.append(
            f"Sample data capped at {max_assets} assets (sample_max_assets); "
            f"{capped_remaining} remaining eligible asset(s) skipped. "
            f"Increase 'Max Assets' in service settings if you want to sample more."
        )
    return sampled, skipped


def _extract_sample_queries(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    objects: list[dict[str, Any]],
    warnings: list[str],
) -> tuple[int, int]:
    """Extract top popular SELECT queries per asset (SQL pushdown in Snowflake) + starter fallback.

    Returns (assets_with_history, starter_generated).
    """
    del service_name  # Kept for positional API compatibility with callers/tests.
    if not _as_bool(cfg.get("include_sample_queries"), True):
        return 0, 0
    if not objects:
        return 0, 0
    lookback = _parse_int(cfg.get("query_history_lookback_hours"), 24, 1, 720)
    per_asset = _parse_int(cfg.get("sample_queries_per_asset"), 5, 1, 20)
    sql_limit = _parse_int(cfg.get("sample_queries_sql_limit"), 1000, 50, 5000)

    dbs = sorted({o["database"] for o in objects})
    in_list = ", ".join("'" + d.replace("'", "''") + "'" for d in dbs)
    history_rows: list[dict[str, Any]] = []
    if dbs:
        # All literals inlined (no %s params mixed with LIKE '%...%').
        sql = (
            "WITH filtered AS ("
            "  SELECT"
            "    COALESCE(TO_VARCHAR(QUERY_PARAMETERIZED_HASH), MD5(TRIM(QUERY_TEXT))) AS shape_hash,"
            "    QUERY_TEXT,"
            "    TOTAL_ELAPSED_TIME,"
            "    START_TIME"
            "  FROM SNOWFLAKE.ACCOUNT_USAGE.QUERY_HISTORY"
            "  WHERE EXECUTION_STATUS = 'SUCCESS'"
            "    AND QUERY_TYPE = 'SELECT'"
            f"    AND START_TIME >= DATEADD('hour', -{lookback}, CURRENT_TIMESTAMP())"
            f"    AND UPPER(DATABASE_NAME) IN ({in_list})"
            "    AND QUERY_TEXT IS NOT NULL"
            "    AND LENGTH(QUERY_TEXT) <= 8192"
            "    AND NOT REGEXP_LIKE(UPPER(LTRIM(QUERY_TEXT)), '^(SHOW|DESCRIBE|DESC)\\\\s.*')"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%INFORMATION_SCHEMA%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%ACCOUNT_USAGE%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%TAG_REFERENCES%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%POLICY_REFERENCES%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%GET_DDL%'"
            "    AND UPPER(QUERY_TEXT) NOT LIKE '%SYSTEM$%'"
            "), "
            "agg AS ("
            "  SELECT"
            "    shape_hash,"
            "    COUNT(*) AS execution_count,"
            "    ROUND(AVG(TOTAL_ELAPSED_TIME)) AS avg_duration_ms,"
            "    MAX(START_TIME) AS last_executed_at"
            "  FROM filtered"
            "  GROUP BY shape_hash"
            "), "
            "latest AS ("
            "  SELECT shape_hash, QUERY_TEXT"
            "  FROM filtered"
            "  QUALIFY ROW_NUMBER() OVER (PARTITION BY shape_hash ORDER BY START_TIME DESC) = 1"
            ") "
            "SELECT l.QUERY_TEXT, a.execution_count, a.avg_duration_ms, a.last_executed_at "
            "FROM agg a "
            "JOIN latest l ON l.shape_hash = a.shape_hash "
            "ORDER BY a.execution_count DESC "
            f"LIMIT {sql_limit}"
        )
        try:
            cur.execute(sql)
            history_rows = _rows_as_dicts(cur)
        except Exception as exc:  # noqa: BLE001 - optional
            warnings.append(f"Sample queries from QUERY_HISTORY unavailable: {_sanitize_error(str(exc))}")

    # Index objects by (db, schema, name), (schema, name), and name for fast SQL matching.
    by_full: dict[tuple[str, str, str], dict[str, Any]] = {}
    by_sch_name: dict[tuple[str, str], list[dict[str, Any]]] = {}
    by_name: dict[str, list[dict[str, Any]]] = {}
    for o in objects:
        o.setdefault("sample_queries", [])
        by_full[(o["database"], o["schema"], o["name"])] = o
        by_sch_name.setdefault((o["schema"], o["name"]), []).append(o)
        by_name.setdefault(o["name"], []).append(o)

    queries_per_obj: dict[tuple[str, str, str], list[dict[str, Any]]] = {}
    seen_sql_per_obj: dict[tuple[str, str, str], set[str]] = {}

    for row in history_rows:
        qtext = str(row.get("query_text") or "").strip()
        if not qtext:
            continue
        if _SECRET_QUERY_RE.search(qtext):
            continue
        if len(qtext) > _MAX_SAMPLE_QUERY_CHARS:
            qtext = qtext[:_MAX_SAMPLE_QUERY_CHARS]
        # Extract referenced table names via sqlglot (fallback regex).
        matched_objs: list[dict[str, Any]] = []
        seen_keys: set[tuple[str, str, str]] = set()
        try:
            parsed = sqlglot.parse_one(qtext, read="snowflake")
            cte_names = {cte.alias_or_name.upper() for cte in parsed.find_all(exp.CTE)}
            for tbl in parsed.find_all(exp.Table):
                tname = _norm(tbl.name).upper()
                if not tname or tname in cte_names or _is_tmp_name(tname):
                    continue
                tdb = _norm(tbl.catalog).upper()
                tsch = _norm(tbl.db).upper()
                cands: list[dict[str, Any]] = []
                if tdb and tsch and (tdb, tsch, tname) in by_full:
                    cands = [by_full[(tdb, tsch, tname)]]
                elif tsch and (tsch, tname) in by_sch_name:
                    cands = by_sch_name[(tsch, tname)]
                elif not tdb and not tsch and tname in by_name and len(by_name[tname]) == 1:
                    cands = by_name[tname]
                for c in cands:
                    k = (c["database"], c["schema"], c["name"])
                    if k not in seen_keys:
                        seen_keys.add(k)
                        matched_objs.append(c)
        except Exception:  # noqa: BLE001 - string fallback
            upper_sql = qtext.upper()
            for (db, sch, name), o in by_full.items():
                if f"{sch}.{name}" in upper_sql and (db, sch, name) not in seen_keys:
                    seen_keys.add((db, sch, name))
                    matched_objs.append(o)

        exec_count = int(row.get("execution_count") or 0)
        raw_avg = row.get("avg_duration_ms")
        avg_ms = int(round(float(raw_avg))) if isinstance(raw_avg, (int, float, Decimal)) else None
        last_exec = _iso(row.get("last_executed_at")) or None
        norm_sql = " ".join(qtext.split()).lower()

        for o in matched_objs:
            k = (o["database"], o["schema"], o["name"])
            bucket = queries_per_obj.setdefault(k, [])
            if len(bucket) >= per_asset:
                continue
            seen_s = seen_sql_per_obj.setdefault(k, set())
            if norm_sql in seen_s:
                continue
            seen_s.add(norm_sql)
            bucket.append(
                {
                    "title": f"Popular SELECT #{len(bucket) + 1} on {o['name']}",
                    "description": f"Observed {exec_count} time(s) in Snowflake QUERY_HISTORY",
                    "sql_text": qtext,
                    "language": "sql",
                    "source": "query_history",
                    "execution_count": exec_count,
                    "avg_duration_ms": avg_ms,
                    "last_executed_at": last_exec,
                }
            )

    assets_with_history = 0
    starter_generated = 0
    for o in objects:
        k = (o["database"], o["schema"], o["name"])
        hist = queries_per_obj.get(k) or []
        if hist:
            o["sample_queries"] = hist
            o["sample_queries_included"] = True
            assets_with_history += 1
        else:
            # Generate 1 safe starter query using up to 10 non-sensitive columns.
            cols_dict = o.get("columns") or {}
            ordered_cols = sorted(
                cols_dict.keys(),
                key=lambda c: ((cols_dict[c].get("ordinal_position") or 9999), c),
            )
            safe_cols = [
                c.lower() for c in ordered_cols if not _is_sensitive_column(o, c.upper(), cols_dict[c])[0]
            ][:10]
            col_list = ", ".join(safe_cols) if safe_cols else "*"
            starter_sql = f"SELECT {col_list}\nFROM {o['database']}.{o['schema']}.{o['name']}\nLIMIT 100;"
            o["sample_queries"] = [
                {
                    "title": "Starter SELECT Query",
                    "description": "Auto-generated preview query selecting non-sensitive columns",
                    "sql_text": starter_sql,
                    "language": "sql",
                    "source": "auto_template",
                    "execution_count": 0,
                    "avg_duration_ms": None,
                    "last_executed_at": None,
                }
            ]
            o["sample_queries_included"] = True
            starter_generated += 1
    return assets_with_history, starter_generated


def extract_dq_current_scores(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    warnings: list[str],
) -> list[dict[str, Any]]:
    """Optional opt-in reader (include_dq_scores=False default) for an external Snowflake DQ score table."""
    if not _as_bool(cfg.get("include_dq_scores"), False):
        return []
    table_ref = _norm(cfg.get("dq_score_table"))
    if not table_ref:
        return []
    parts = _unquote_fqn_parts(table_ref)
    if len(parts) < 3:
        warnings.append(f"dq_score_table {table_ref!r} must be DB.SCHEMA.TABLE; skipped")
        return []
    quoted_table = ".".join(f'"{_quote_ident(p)}"' for p in parts[-3:])
    svc = (service_name or "snowflake").strip().lower()
    try:
        cur.execute(f"SELECT * FROM {quoted_table} LIMIT 2000")
        rows = _rows_as_dicts(cur)
    except Exception as exc:  # noqa: BLE001 - optional
        warnings.append(f"DQ score table {table_ref} unavailable: {_sanitize_error(str(exc))}")
        return []

    out: list[dict[str, Any]] = []
    for r in rows:
        raw_fqn = _norm(r.get("asset_fqn") or r.get("model_fqn") or r.get("fqn"))
        if not raw_fqn:
            continue
        fqn_parts = _unquote_fqn_parts(raw_fqn)
        if len(fqn_parts) == 3:
            asset_fqn = build_fqn(svc, fqn_parts[0], fqn_parts[1], fqn_parts[2])
        elif len(fqn_parts) == 4:
            asset_fqn = ".".join(p.lower() for p in fqn_parts)
        else:
            continue
        dim = _norm(r.get("dimension")).lower() or "overall"
        st = _norm(r.get("status")).lower()
        if st not in ("pass", "warn", "fail", "error", "not_run"):
            st = "not_run"
        raw_score = r.get("score_pct")
        score_val = round(float(raw_score), 2) if isinstance(raw_score, (int, float, Decimal)) else None
        out.append(
            {
                "asset_fqn": asset_fqn,
                "data_product_code": _norm(r.get("data_product_code")) or None,
                "dimension": dim,
                "score_pct": score_val,
                "status": st,
                "tests_total": int(r.get("tests_total") or 0),
                "tests_passed": int(r.get("tests_passed") or 0),
                "tests_failed": int(r.get("tests_failed") or 0),
                "tests_warned": int(r.get("tests_warned") or 0),
                "tests_error": int(r.get("tests_error") or 0),
                "tests_skipped": int(r.get("tests_skipped") or 0),
                "tests_not_run": int(r.get("tests_not_run") or 0),
                "run_id": _norm(r.get("run_id")) or None,
                "computed_at": _iso(r.get("computed_at")) or None,
            }
        )
    return out
