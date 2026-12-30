"""Unit tests for Milestone 2 — Optional Snowflake DQ score reader & schema validation."""

from __future__ import annotations

import json
import os
from datetime import datetime, timezone
from decimal import Decimal
from pathlib import Path
from typing import Any

import jsonschema

from metadata_worker.snowflake_extractor import (
    build_snowflake_events,
    extract_dq_current_scores,
)


def _load_validator() -> jsonschema.Draft202012Validator:
    schema_path = os.environ.get("INGESTION_SCHEMA_PATH")
    if not schema_path or not os.path.exists(schema_path):
        schema_path = str(Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json")
    with open(schema_path, encoding="utf-8") as fh:
        schema = json.load(fh)
    return jsonschema.Draft202012Validator(schema)


class FakeCursor:
    def __init__(self, cols: list[str], rows: list[tuple[Any, ...]]) -> None:
        self._cols = [(c,) for c in cols]
        self._rows = rows
        self.executed: list[str] = []

    def execute(self, sql: str, params: Any = None):
        self.executed.append(sql)
        return self

    @property
    def description(self):
        return self._cols

    def fetchall(self):
        return list(self._rows)


def test_extract_dq_current_scores_disabled_by_default():
    cur = FakeCursor([], [])
    warnings: list[str] = []
    res = extract_dq_current_scores(cur, {}, "amman_snowflake", warnings)
    assert res == []
    assert cur.executed == []


def test_extract_dq_current_scores_opt_in_and_schema_valid():
    cur = FakeCursor(
        ["asset_fqn", "data_product_code", "dimension", "score_pct", "status", "tests_total", "tests_passed", "tests_failed", "computed_at"],
        [
            ("DEV_ENT_AMMAN_DATA.SCH_GOLD.TBL_HAUL", "DP01", "overall", Decimal("95.50"), "pass", 20, 19, 1, datetime(2026, 12, 30, tzinfo=timezone.utc)),
        ],
    )
    warnings: list[str] = []
    scores = extract_dq_current_scores(
        cur,
        {"include_dq_scores": True, "dq_score_table": "DEV_ENT_AMMAN_DATA.DBT_TEST__AUDIT.DQ_CURRENT_SCORE"},
        "amman_snowflake",
        warnings,
    )
    assert len(scores) == 1
    assert scores[0]["asset_fqn"] == "amman_snowflake.dev_ent_amman_data.sch_gold.tbl_haul"
    assert scores[0]["score_pct"] == 95.5

    validator = _load_validator()
    events = build_snowflake_events(
        [],
        run_id="sf-m2-dq-test",
        service_id="00000000-0000-0000-0000-000000000001",
        service_name="amman_snowflake",
        scope={"databases": ["DEV_ENT_AMMAN_DATA"], "schemas": [], "include_views": True},
        dq_scores=scores,
    )
    for ev in events:
        validator.validate(ev)
