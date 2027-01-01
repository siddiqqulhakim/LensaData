"""Tests verifying Snowflake ACCOUNT_USAGE fallback for ungranted tables/columns and lineage."""

from __future__ import annotations

from datetime import datetime, timezone

from metadata_worker.snowflake import catalog as sf_catalog
from metadata_worker.snowflake import lineage_history as sf_lineage


class _StubCursor:
    def __init__(self, handler):
        self._handler = handler
        self._rows: list[tuple] = []
        self.description: list[tuple[str]] | None = None
        self.executed_sql: list[str] = []

    def execute(self, sql: str, params=None):
        self.executed_sql.append(sql)
        res = self._handler(sql, params)
        if isinstance(res, tuple) and len(res) == 2:
            cols, rows = res
            self.description = [(c,) for c in cols]
            self._rows = list(rows)
        else:
            self.description = None
            self._rows = list(res or [])

    def fetchall(self):
        return list(self._rows)

    def fetchone(self):
        return self._rows[0] if self._rows else None

    def close(self):
        pass


def test_extract_objects_and_columns_supplement_from_account_usage():
    """Tables missing from INFORMATION_SCHEMA (no object grant) are supplemented from ACCOUNT_USAGE."""

    def handler(sql: str, params=None):
        up = sql.upper()
        if "DEV_ANALYTICS_DB.INFORMATION_SCHEMA.TABLES" in up:
            return (
                [
                    "table_schema", "table_name", "table_type", "row_count", "bytes",
                    "created", "last_altered", "comment", "table_owner", "clustering_key", "retention_time",
                ],
                [
                    ("SCH_BRONZE", "GRANTED_TBL", "BASE TABLE", 10, 100, None, None, "granted", "ROLE_A", "", 1),
                ],
            )
        if "ANALYTICS_DB.INFORMATION_SCHEMA.TABLES" in up:
            raise RuntimeError("Database 'ANALYTICS_DB' does not exist or not authorized.")
        if "SNOWFLAKE.ACCOUNT_USAGE.TABLES" in up:
            return (
                [
                    "table_catalog", "table_schema", "table_name", "table_type", "row_count", "bytes",
                    "created", "last_altered", "comment", "table_owner", "clustering_key", "retention_time",
                ],
                [
                    ("DEV_ANALYTICS_DB", "SCH_BRONZE", "GRANTED_TBL", "BASE TABLE", 10, 100, None, None, "granted", "ROLE_A", "", 1),
                    ("DEV_ANALYTICS_DB", "SCH_BRONZE", "EQT", "BASE TABLE", 420, 8192, None, None, "equipment table", "ROLE_OWNER", "", 1),
                    ("DEV_ANALYTICS_DB", "SCH_SILVER", "TBL_DP_SENSOR_ALARM", "BASE TABLE", 99, 2048, None, None, "sensor alarms", "ROLE_OWNER", "", 1),
                    ("ANALYTICS_DB", "SCH_GOLD", "DIM_MINE", "BASE TABLE", 50, 1024, None, None, "prod dim", "ROLE_PROD", "", 1),
                ],
            )
        if "DEV_ANALYTICS_DB.INFORMATION_SCHEMA.COLUMNS" in up:
            return (
                [
                    "table_schema", "table_name", "column_name", "ordinal_position",
                    "data_type", "is_nullable", "column_default", "comment",
                ],
                [
                    ("SCH_BRONZE", "GRANTED_TBL", "ID", 1, "NUMBER", "NO", None, "pk"),
                ],
            )
        if "SNOWFLAKE.ACCOUNT_USAGE.COLUMNS" in up:
            return (
                [
                    "table_catalog", "table_schema", "table_name", "column_name", "ordinal_position",
                    "data_type", "is_nullable", "column_default", "comment",
                ],
                [
                    ("DEV_ANALYTICS_DB", "SCH_BRONZE", "EQT", "EQT_ID", 1, "VARCHAR", "NO", None, "equip id"),
                    ("DEV_ANALYTICS_DB", "SCH_SILVER", "TBL_DP_SENSOR_ALARM", "ALARM_ID", 1, "NUMBER", "NO", None, "alarm id"),
                    ("ANALYTICS_DB", "SCH_GOLD", "DIM_MINE", "MINE_ID", 1, "NUMBER", "NO", None, "mine id"),
                ],
            )
        if "GET_DDL" in up:
            return (["ddl"], [("CREATE TABLE GRANTED_TBL (ID NUMBER);",)])
        return ([], [])

    cur = _StubCursor(handler)
    warnings: list[str] = []
    cfg = {"include_views": True, "include_ddl": True, "databases_include": ["DEV_ANALYTICS_DB", "ANALYTICS_DB"]}
    objects = sf_catalog._extract_objects(cur, cfg, warnings)

    by_key = {(o["database"], o["schema"], o["name"]): o for o in objects}
    assert ("DEV_ANALYTICS_DB", "SCH_BRONZE", "GRANTED_TBL") in by_key
    assert ("DEV_ANALYTICS_DB", "SCH_BRONZE", "EQT") in by_key
    assert ("DEV_ANALYTICS_DB", "SCH_SILVER", "TBL_DP_SENSOR_ALARM") in by_key
    assert ("ANALYTICS_DB", "SCH_GOLD", "DIM_MINE") in by_key

    assert by_key[("DEV_ANALYTICS_DB", "SCH_BRONZE", "GRANTED_TBL")]["account_usage_only"] is False
    assert by_key[("DEV_ANALYTICS_DB", "SCH_BRONZE", "EQT")]["account_usage_only"] is True
    assert by_key[("DEV_ANALYTICS_DB", "SCH_SILVER", "TBL_DP_SENSOR_ALARM")]["account_usage_only"] is True
    assert by_key[("ANALYTICS_DB", "SCH_GOLD", "DIM_MINE")]["account_usage_only"] is True

    sf_catalog._attach_columns(cur, cfg, objects, warnings)
    assert list(by_key[("DEV_ANALYTICS_DB", "SCH_BRONZE", "GRANTED_TBL")]["columns"].keys()) == ["ID"]
    assert list(by_key[("DEV_ANALYTICS_DB", "SCH_BRONZE", "EQT")]["columns"].keys()) == ["EQT_ID"]
    assert list(by_key[("DEV_ANALYTICS_DB", "SCH_SILVER", "TBL_DP_SENSOR_ALARM")]["columns"].keys()) == ["ALARM_ID"]
    assert list(by_key[("ANALYTICS_DB", "SCH_GOLD", "DIM_MINE")]["columns"].keys()) == ["MINE_ID"]

    # DDL must skip account_usage_only objects so it doesn't spam authorization failures
    sf_catalog._attach_ddl(cur, cfg, objects, warnings)
    ddl_calls = [s for s in cur.executed_sql if "GET_DDL" in s.upper()]
    assert len(ddl_calls) == 1
    assert by_key[("DEV_ANALYTICS_DB", "SCH_BRONZE", "GRANTED_TBL")]["ddl"].startswith("CREATE TABLE")
    assert by_key[("DEV_ANALYTICS_DB", "SCH_BRONZE", "EQT")]["ddl"] == ""


def test_access_history_pushdown_uses_account_usage_tables():
    """Access history pushdown must use SNOWFLAKE.ACCOUNT_USAGE.TABLES instead of per-DB INFORMATION_SCHEMA."""
    captured_sql: list[str] = []

    def handler(sql: str, params=None):
        captured_sql.append(sql)
        return (
            ["src_obj", "src_col", "tgt_obj", "tgt_col"],
            [
                ("DEV_ANALYTICS_DB.SCH_BRONZE.EQT", "EQT_ID", "DEV_ANALYTICS_DB.SCH_SILVER.TBL_DP_SENSOR_ALARM", "EQT_ID"),
            ],
        )

    cur = _StubCursor(handler)
    ws = datetime(2026, 12, 1, 0, 0, tzinfo=timezone.utc)
    we = datetime(2026, 12, 31, 0, 0, tzinfo=timezone.utc)
    t_edges, c_edges = sf_lineage.fetch_access_history_edges_pushdown(
        cur,
        ["DEV_ANALYTICS_DB", "ANALYTICS_DB"],
        window_start=ws,
        window_end=we,
        service_name="snowflake_wh",
    )
    assert len(t_edges) == 1
    assert t_edges[0]["source_asset_key"] == "snowflake_wh.dev_analytics_db.sch_bronze.eqt"
    assert t_edges[0]["target_asset_key"] == "snowflake_wh.dev_analytics_db.sch_silver.tbl_dp_sensor_alarm"
    assert len(c_edges) == 1
    assert len(captured_sql) == 1
    assert "SNOWFLAKE.ACCOUNT_USAGE.TABLES" in captured_sql[0].upper()
    assert "INFORMATION_SCHEMA.TABLES" not in captured_sql[0].upper()
