"""Unit tests for Milestone 1 — Safe Sample Data & Sample Queries extraction."""

from __future__ import annotations

import json
import os
from datetime import date, datetime, timezone
from decimal import Decimal
from pathlib import Path
from typing import Any

import jsonschema

from metadata_worker import runlog
from metadata_worker.snowflake_extractor import (
    _extract_sample_data,
    _extract_sample_queries,
    _sanitize_sample_value,
    build_assets_from_objects,
    build_snowflake_events,
)


def _load_validator() -> jsonschema.Draft202012Validator:
    schema_path = os.environ.get("INGESTION_SCHEMA_PATH")
    if not schema_path or not os.path.exists(schema_path):
        schema_path = str(Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json")
    with open(schema_path, encoding="utf-8") as fh:
        schema = json.load(fh)
    return jsonschema.Draft202012Validator(schema)


class FakeCursor:
    def __init__(self, routes: list[tuple[str, Any]]) -> None:
        self.routes = routes
        self.executed: list[tuple[str, Any]] = []
        self._cols: list[tuple[str]] = []
        self._rows: list[tuple[Any, ...]] = []

    def execute(self, sql: str, params: Any = None):
        self.executed.append((sql, params))
        for needle, handler in self.routes:
            if needle.upper() in sql.upper():
                if isinstance(handler, Exception):
                    raise handler
                cols, rows = handler(sql) if callable(handler) else handler
                self._cols = [(c,) for c in cols]
                self._rows = list(rows)
                return self
        self._cols = []
        self._rows = []
        return self

    @property
    def description(self):
        return self._cols

    def fetchall(self):
        return list(self._rows)

    def fetchone(self):
        return self._rows[0] if self._rows else None


def test_sample_data_redacts_masked_and_pii_and_never_logs_values():
    obj = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_EMP",
        "table_type": "BASE TABLE",
        "is_secure": False,
        "row_count": 50,
        "bytes": 1024,
        "created_at": "", "last_altered_at": "", "comment": "", "owner": "RL_OWNER",
        "clustering_key": "", "retention_time": 1, "ddl": "",
        "columns": {
            "EMP_ID": {"name": "EMP_ID", "ordinal_position": 1, "data_type": "VARCHAR", "is_nullable": False, "default_value": "", "comment": ""},
            "AH_NAME": {"name": "AH_NAME", "ordinal_position": 2, "data_type": "VARCHAR", "is_nullable": True, "default_value": "", "comment": "", "is_masked": True},
            "EMAIL": {"name": "EMAIL", "ordinal_position": 3, "data_type": "VARCHAR", "is_nullable": True, "default_value": "", "comment": ""},
            "SALARY": {"name": "SALARY", "ordinal_position": 4, "data_type": "NUMBER", "is_nullable": True, "default_value": "", "comment": ""},
            "RAW_BIN": {"name": "RAW_BIN", "ordinal_position": 5, "data_type": "BINARY", "is_nullable": True, "default_value": "", "comment": ""},
        },
        "pk": [], "fk": {},
        "tags": [{"tag_name": "PII", "tag_value": "SENSITIVE", "level": "COLUMN", "column_name": "EMAIL"}],
        "policies": [], "grants": [], "semantic_view": None,
    }
    captured_sql: list[str] = []

    def _handle_select(sql: str):
        captured_sql.append(sql)
        return (
            ["EMP_ID", "SALARY", "RAW_BIN"],
            [("SENSITIVE_ROW_TOKEN_123", Decimal("1234.50"), b"\x00\x01\x02")],
        )

    cur = FakeCursor([
        ("ALTER SESSION", ([], [])),
        ('SELECT "EMP_ID"', _handle_select),
    ])
    warnings: list[str] = []
    with runlog.session("sf-m1-log-check", api_url="", token="") as rid:
        sampled, skipped = _extract_sample_data(
            cur,
            {"include_sample_data": True, "sample_rows": 5, "sample_skip_pii_columns": True},
            [obj],
            warnings,
        )
        entries = list(runlog._buffers.get(rid, []))
    assert sampled == 1 and skipped == 0
    # Sensitive columns AH_NAME and EMAIL must NOT be in the SELECT query.
    assert len(captured_sql) == 1
    assert "AH_NAME" not in captured_sql[0]
    assert "EMAIL" not in captured_sql[0]
    sd = obj["sample_data"]
    assert set(sd["redacted_columns"]) == {"ah_name", "email"}
    assert sd["rows"][0]["ah_name"] == "[REDACTED]"
    assert sd["rows"][0]["email"] == "[REDACTED]"
    assert sd["rows"][0]["salary"] == 1234.5
    assert sd["rows"][0]["raw_bin"] == "<binary 3 bytes>"
    # Ensure no row values leaked into runlog buffer!
    assert all("SENSITIVE_ROW_TOKEN_123" not in json.dumps(e) for e in entries)


def test_sanitize_sample_value_types_and_truncation():
    assert _sanitize_sample_value(date(2026, 1, 2)) == "2026-01-02"
    assert _sanitize_sample_value(datetime(2026, 1, 2, 3, 4, 5, tzinfo=timezone.utc)) == "2026-01-02T03:04:05Z"
    assert _sanitize_sample_value("x" * 600).endswith("…[truncated]")
    big_var = {"k": "v" * 3000}
    sanitized_var = _sanitize_sample_value(big_var)
    assert isinstance(sanitized_var, str) and sanitized_var.endswith("…[truncated]")


def test_sample_queries_sql_pushdown_filter_and_starter_fallback():
    obj1 = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_HAUL",
        "table_type": "BASE TABLE",
        "columns": {"HAUL_ID": {"name": "HAUL_ID", "ordinal_position": 1, "data_type": "NUMBER", "is_nullable": False, "default_value": "", "comment": ""}},
        "pk": [], "fk": {}, "tags": [], "policies": [], "grants": [], "semantic_view": None,
    }
    obj2 = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_EMPTY_HIST",
        "table_type": "BASE TABLE",
        "columns": {
            "ID": {"name": "ID", "ordinal_position": 1, "data_type": "NUMBER", "is_nullable": False, "default_value": "", "comment": ""},
            "SECRET_COL": {"name": "SECRET_COL", "ordinal_position": 2, "data_type": "VARCHAR", "is_nullable": True, "default_value": "", "comment": "", "is_masked": True},
        },
        "pk": [], "fk": {}, "tags": [], "policies": [], "grants": [], "semantic_view": None,
    }
    cur = FakeCursor([
        ("ACCOUNT_USAGE.QUERY_HISTORY", (
            ["query_text", "execution_count", "avg_duration_ms", "last_executed_at"],
            [
                ("SELECT haul_id FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_HAUL LIMIT 50", 25, 140, datetime(2026, 12, 30, tzinfo=timezone.utc)),
                ("SELECT 'password=abc' FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_HAUL", 99, 10, datetime(2026, 12, 30, tzinfo=timezone.utc)),
            ],
        )),
    ])
    warnings: list[str] = []
    hist_n, starter_n = _extract_sample_queries(
        cur,
        {"include_sample_queries": True, "sample_queries_per_asset": 5, "query_history_lookback_hours": 24},
        "amman_snowflake",
        [obj1, obj2],
        warnings,
    )
    assert hist_n == 1
    assert starter_n == 1
    # Ensure SQL executed without %s params and includes GROUP BY + QUALIFY + LIMIT.
    assert len(cur.executed) == 1
    sql_sent, params = cur.executed[0]
    assert params is None
    assert "GROUP BY shape_hash" in sql_sent and "QUALIFY ROW_NUMBER()" in sql_sent
    # Secret query filtered out, valid query kept.
    assert len(obj1["sample_queries"]) == 1
    assert obj1["sample_queries"][0]["source"] == "query_history"
    assert obj1["sample_queries"][0]["execution_count"] == 25
    # Starter query generated for obj2 excluding masked column SECRET_COL.
    assert len(obj2["sample_queries"]) == 1
    assert obj2["sample_queries"][0]["source"] == "auto_template"
    assert "secret_col" not in obj2["sample_queries"][0]["sql_text"].lower()

    # Validate event payload against ingestion-schema.json.
    validator = _load_validator()
    for o in (obj1, obj2):
        o.update({"row_count": 10, "bytes": 100, "created_at": "", "last_altered_at": "", "comment": "", "owner": "", "clustering_key": "", "retention_time": None})
    assets = build_assets_from_objects([obj1, obj2], "amman_snowflake")
    events = build_snowflake_events(
        assets,
        run_id="sf-m1-schema-test",
        service_id="00000000-0000-0000-0000-000000000001",
        service_name="amman_snowflake",
        scope={"databases": ["DEV_ENT_AMMAN_DATA"], "schemas": [], "include_views": True},
    )
    for ev in events:
        validator.validate(ev)
