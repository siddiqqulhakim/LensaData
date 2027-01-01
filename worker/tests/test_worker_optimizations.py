"""Regression tests for worker bug fixes, resource pooling, and modularization."""

from __future__ import annotations

import io
import json
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

import httpx
import pytest

from metadata_worker import dbt_parser, internal_server, main, runlog
from metadata_worker import snowflake_checkpoint as ckpt
from metadata_worker import snowflake_extractor as sx
from metadata_worker.client import IngestionClient
from metadata_worker.query_history_parser import QueryRecord, parse_query_record
from metadata_worker.sql_lineage import expand_target_columns


# ---------------------------------------------------------------------------
# 1. Bug fixes
# ---------------------------------------------------------------------------


def test_sql_lineage_expand_target_columns_no_select_no_unbound_local():
    # Previously raised UnboundLocalError on `out` when select is None.
    cols = expand_target_columns("DROP TABLE my_db.my_sch.my_tbl", dialect="snowflake")
    assert cols == []


def test_query_history_parse_once(monkeypatch):
    import sqlglot

    orig_parse_one = sqlglot.parse_one
    calls = {"n": 0}

    def counting_parse_one(*args, **kwargs):
        calls["n"] += 1
        return orig_parse_one(*args, **kwargs)

    monkeypatch.setattr(sqlglot, "parse_one", counting_parse_one)
    rec = QueryRecord(
        query_id="q-parse-once",
        query_text="CREATE TABLE DEV_DB.SCH.TGT AS SELECT ID, NAME FROM DEV_DB.SCH.SRC",
        dialect="snowflake",
        default_database="DEV_DB",
        default_schema="SCH",
    )
    lin = parse_query_record(rec, default_platform="svc")
    assert lin is not None
    assert calls["n"] == 1


def test_dbt_derive_column_edges_3part_key_and_overflow_facets(tmp_path: Path):
    m_src_a = dbt_parser.DbtModel(
        asset_key="snowflake.db_a.shared.orders",
        platform="snowflake",
        database="DB_A",
        schema="SHARED",
        name="orders",
        asset_type="source",
        dbt_unique_id="source.pkg.a.orders",
        columns=[{"name": "order_id", "ordinal_position": 1, "data_type": "INT", "description": "", "tags": [], "meta": {}}],
    )
    m_src_b = dbt_parser.DbtModel(
        asset_key="snowflake.db_b.shared.orders",
        platform="snowflake",
        database="DB_B",
        schema="SHARED",
        name="orders",
        asset_type="source",
        dbt_unique_id="source.pkg.b.orders",
        columns=[{"name": "order_id", "ordinal_position": 1, "data_type": "INT", "description": "", "tags": [], "meta": {}}],
    )
    m_tgt = dbt_parser.DbtModel(
        asset_key="snowflake.db_b.mart.fct_orders",
        platform="snowflake",
        database="DB_B",
        schema="MART",
        name="fct_orders",
        asset_type="model",
        dbt_unique_id="model.pkg.fct_orders",
        columns=[{"name": "order_id", "ordinal_position": 1, "data_type": "INT", "description": "", "tags": [], "meta": {}}],
        depends_on=["snowflake.db_b.shared.orders"],
    )
    # Explicitly reference DB_B.SHARED.orders — previously the 3-part key was broken by .split(".", 1)[-1]
    manifest_nodes = {
        "model.pkg.fct_orders": {
            "compiled_code": "SELECT order_id FROM DB_B.SHARED.orders",
        }
    }
    edges = dbt_parser._derive_column_edges(
        tmp_path, [m_src_a, m_src_b, m_tgt], manifest_nodes, {}, platform="snowflake"
    )
    assert any(
        e["source_asset_key"] == "snowflake.db_b.shared.orders"
        and e["target_asset_key"] == "snowflake.db_b.mart.fct_orders"
        and e["source_column"] == "order_id"
        for e in edges
    )

    # Overflow column edges in build_events must not mutate list while iterating.
    many_col_edges = [
        {
            "source_asset_key": "snowflake.db_b.shared.orders",
            "source_column": f"src_col_{i}",
            "target_asset_key": "snowflake.db_b.mart.fct_orders",
            "target_column": f"tgt_col_{i}",
            "transform": "Direct",
        }
        for i in range(60)
    ]
    events = dbt_parser.build_events(
        [m_src_b, m_tgt],
        run_id="dbt-overflow",
        chunk_bytes=2500,
        chunk_assets=200,
        column_edges=many_col_edges,
    )
    assert len(events) > 1
    total_ce = sum(len(ev["metadata"]["lensadata_dbt"].get("column_edges", [])) for ev in events)
    assert total_ce == len(many_col_edges)
    assert [ev["metadata"]["lensadata_dbt"]["batch_index"] for ev in events] == list(range(len(events)))


def test_dbt_topological_order_kahn_deterministic_and_cycles():
    def _m(name: str, deps: list[str]):
        return dbt_parser.DbtModel(
            asset_key=f"sf.db.sch.{name}",
            platform="snowflake",
            database="db",
            schema="sch",
            name=name,
            asset_type="model",
            depends_on=[f"sf.db.sch.{d}" for d in deps],
        )

    # Diamond + independent tie-breaking (alphabetical)
    models = [_m("d", ["b", "c"]), _m("c", ["a"]), _m("b", ["a"]), _m("a", []), _m("a0", [])]
    ordered = [m.name for m in dbt_parser.topological_order(models)]
    assert ordered == ["a", "a0", "b", "c", "d"]

    # Cycle handling preserves deterministic sorted fallback
    cyc = [_m("z", ["y"]), _m("y", ["z"]), _m("root", [])]
    ordered_cyc = [m.name for m in dbt_parser.topological_order(cyc)]
    assert ordered_cyc == ["root", "y", "z"]


def test_run_ingest_dbt_reads_artifacts_once(monkeypatch):
    fixture_dir = Path(__file__).resolve().parent / "fixtures" / "dbt_target"
    orig_load = dbt_parser._load_json
    reads: list[str] = []

    def counting_load(path: Path):
        reads.append(path.name)
        return orig_load(path)

    monkeypatch.setattr(dbt_parser, "_load_json", counting_load)
    code = main.run_ingest_dbt(str(fixture_dir), "", "", dry_run=True)
    assert code == 0
    assert reads.count("manifest.json") == 1
    assert reads.count("catalog.json") == 1
    assert reads.count("run_results.json") == 1


def test_internal_server_invalid_content_length_returns_400(monkeypatch):
    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok-test")
    handler = internal_server._Handler.__new__(internal_server._Handler)
    handler.path = "/internal/test-snowflake"
    handler.headers = {"Authorization": "Bearer tok-test", "Content-Length": "not-an-int"}
    handler.rfile = io.BytesIO(b"")
    sent: list[tuple[int, dict[str, Any]]] = []
    handler._send = lambda status, payload: sent.append((status, payload))
    handler.do_POST()
    assert sent == [(400, {"error": "invalid_content_length"})]


def test_internal_server_evicts_old_and_excess_finished_tasks():
    now = time.time()
    with internal_server._snowflake_lock:
        saved = dict(internal_server._snowflake_tasks)
        internal_server._snowflake_tasks.clear()
        try:
            # 1 active task, 1 expired (>24h) finished task, 210 recent finished tasks.
            internal_server._snowflake_tasks["active-1"] = {"active": True, "started_at": now - 100_000, "finished_at": 0.0}
            internal_server._snowflake_tasks["expired-1"] = {"active": False, "started_at": now - 100_000, "finished_at": now - 90_000}
            for i in range(210):
                internal_server._snowflake_tasks[f"fin-{i}"] = {"active": False, "started_at": now - 300 + i, "finished_at": now - 250 + i}
            internal_server._evict_finished_tasks_locked(now=now)
            assert "active-1" in internal_server._snowflake_tasks
            assert "expired-1" not in internal_server._snowflake_tasks
            finished_remaining = [k for k, v in internal_server._snowflake_tasks.items() if not v.get("active")]
            assert len(finished_remaining) == internal_server._MAX_FINISHED_TASKS
            assert "fin-0" not in internal_server._snowflake_tasks
            assert "fin-209" in internal_server._snowflake_tasks
        finally:
            internal_server._snowflake_tasks.clear()
            internal_server._snowflake_tasks.update(saved)


# ---------------------------------------------------------------------------
# 2. Resource pooling, cursor closing, and duplicate query elimination
# ---------------------------------------------------------------------------


def test_ingestion_client_reuses_single_httpx_client(monkeypatch):
    created = {"count": 0, "closed": 0, "posts": 0, "gets": 0}

    class FakeResp:
        status_code = 200

    class FakeHttpxClient:
        def __init__(self, *args, **kwargs):
            created["count"] += 1

        def get(self, url, **kwargs):
            created["gets"] += 1
            return FakeResp()

        def post(self, url, **kwargs):
            created["posts"] += 1
            return FakeResp()

        def close(self):
            created["closed"] += 1

    monkeypatch.setattr(httpx, "Client", FakeHttpxClient)
    with IngestionClient("http://api:8080", "tok") as client:
        assert client.health() is True
        client.send_raw_event({"a": 1})
        client.send_raw_event({"a": 2})
    assert created == {"count": 1, "closed": 1, "posts": 2, "gets": 1}


def test_get_lineage_pools_connections_per_thread_and_closes_cursors():
    objects = [
        {"database": "DEV_DB", "schema": "SCH", "name": f"TBL_{i}", "columns": {}}
        for i in range(10)
    ]
    stats = {"conns": 0, "conns_closed": 0, "curs": 0, "curs_closed": 0}

    class FakeCur:
        description = None

        def execute(self, sql, params=None):
            self.description = [("source_object_database",)]
            self._rows = []

        def fetchall(self):
            return []

        def close(self):
            stats["curs_closed"] += 1

    class FakeConn:
        def cursor(self):
            stats["curs"] += 1
            return FakeCur()

        def close(self):
            stats["conns_closed"] += 1

    def factory():
        stats["conns"] += 1
        return FakeConn()

    cfg = {"include_get_lineage": True, "get_lineage_workers": 2, "databases_include": ["DEV_DB"]}
    _, _, done = sx.extract_get_lineage_for_objects(cfg, objects, "svc", [], connection_factory=factory)
    assert done == 10
    assert 1 <= stats["conns"] <= 2
    assert stats["conns"] == stats["conns_closed"]
    assert stats["curs"] == stats["curs_closed"]


def test_extract_objects_runs_show_dynamic_tables_once():
    executed: list[str] = []

    class FakeCur:
        description = None
        _rows: list[tuple[Any, ...]] = []

        def execute(self, sql, params=None):
            executed.append(sql)
            up = sql.upper()
            if "INFORMATION_SCHEMA.TABLES" in up:
                self.description = [(c,) for c in ["table_schema", "table_name", "table_type", "row_count", "bytes", "created", "last_altered", "comment", "table_owner", "clustering_key", "retention_time"]]
                self._rows = [("SCH", "DT_1", "BASE TABLE", 0, 0, None, None, "", "OWN", "", 1)]
            elif "SHOW DYNAMIC TABLES" in up:
                self.description = [(c,) for c in ["schema_name", "name", "rows", "bytes"]]
                self._rows = [("SCH", "DT_1", 42, 1024)]
            elif "SHOW VIEWS" in up:
                self.description = [(c,) for c in ["schema_name", "name", "is_secure"]]
                self._rows = []

        def fetchall(self):
            return list(self._rows)

    objs = sx._extract_objects(FakeCur(), {"databases_include": ["TEST_DB"], "include_views": True}, [])
    assert len(objs) == 1
    assert objs[0]["table_type"] == "DYNAMIC TABLE"
    assert objs[0]["row_count"] == 42 and objs[0]["bytes"] == 1024
    assert sum(1 for q in executed if "SHOW DYNAMIC TABLES" in q.upper()) == 1


def test_test_connection_dedupes_probes_and_closes_cursor(monkeypatch):
    executed: list[str] = []
    closed = {"cursor": False, "conn": False}

    class FakeCur:
        description = None
        _rows: list[tuple[Any, ...]] = []

        def execute(self, sql, params=None):
            executed.append(sql)
            up = sql.upper()
            if up.startswith("SELECT CURRENT_USER"):
                self._rows = [("U", "R", "W", "9.0")]
            elif "INFORMATION_SCHEMA.TABLES" in up and "LIMIT 1" in up:
                self._rows = [("SCH", "TBL")]
            else:
                self._rows = [(1,)]

        def fetchone(self):
            return self._rows[0] if self._rows else None

        def fetchall(self):
            return list(self._rows)

        def close(self):
            closed["cursor"] = True

    class FakeConn:
        def cursor(self):
            return FakeCur()

        def close(self):
            closed["conn"] = True

    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConn())
    res = sx.test_connection({
        "account": "a", "username": "u", "auth_type": "password", "password": "pw",
        "databases_include": ["TEST_DB"],
    })
    assert res["ok"] is True
    assert closed == {"cursor": True, "conn": True}
    assert sum(1 for q in executed if "INFORMATION_SCHEMA.TABLES" in q.upper() and "LIMIT 1" in q.upper()) == 1
    assert sum(1 for q in executed if "ACCOUNT_USAGE.LISTINGS" in q.upper()) == 1
    assert any("OBJECT_DEPENDENCIES WHERE 1=0" in q.upper() for q in executed)


def test_test_connection_continues_across_databases_and_preserves_multiline_errors(monkeypatch):
    from metadata_worker import runlog
    from metadata_worker.snowflake.common import _sanitize_error

    # _sanitize_error collapses multiline Snowflake errors without losing line 2.
    msg = _sanitize_error(
        "002003 (02000): SQL compilation error:\n"
        "Database 'BAD_DB' does not exist or not authorized. (sfqid=abc-123)"
    )
    assert "002003 (02000): SQL compilation error:" in msg
    assert "Database 'BAD_DB' does not exist or not authorized." in msg
    assert "sfqid=" not in msg

    class FakeCur:
        description = None
        _rows: list[tuple[Any, ...]] = []

        def execute(self, sql, params=None):
            up = sql.upper()
            if "BAD_DB.INFORMATION_SCHEMA.SCHEMATA" in up:
                raise RuntimeError(
                    "002003 (02000): SQL compilation error:\n"
                    "Database 'BAD_DB' does not exist or not authorized."
                )
            if up.startswith("SELECT CURRENT_USER"):
                self._rows = [("U", "R", "W", "9.0")]
            elif "INFORMATION_SCHEMA.TABLES" in up and "LIMIT 1" in up:
                self._rows = [("SCH", "TBL")]
            else:
                self._rows = [(1,)]

        def fetchone(self):
            return self._rows[0] if self._rows else None

        def fetchall(self):
            return list(self._rows)

        def close(self):
            pass

    class FakeConn:
        def cursor(self):
            return FakeCur()

        def close(self):
            pass

    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConn())
    with runlog.session("test-conn-multiline") as rid:
        res = sx.test_connection({
            "account": "a", "username": "u", "auth_type": "password", "password": "pw",
            "databases_include": ["DB_ONE", "BAD_DB", "DB_THREE"],
        })
        captured = runlog.peek(rid)

    assert res["ok"] is True
    assert res["capabilities"]["databases_found"] == ["DB_ONE", "DB_THREE"]
    warnings = res["capabilities"].get("warnings") or []
    assert any("BAD_DB" in w and "does not exist or not authorized" in w for w in warnings)
    sql_err_logs = [e for e in captured if e.get("message") == "sql_error"]
    assert len(sql_err_logs) == 1
    assert "BAD_DB" in sql_err_logs[0]["extra"]["error"]
    assert "BAD_DB.INFORMATION_SCHEMA.SCHEMATA" in sql_err_logs[0]["extra"]["sql_head"]


def test_sample_data_preserves_mixed_case_and_sap_special_char_columns():
    from metadata_worker.snowflake.sampling import _extract_sample_data

    executed: list[str] = []

    class FakeCur:
        def execute(self, sql, params=None):
            executed.append(sql)

        def fetchall(self):
            return [("2026-01-01", "MAT-001", "OK")]

    objects = [
        {
            "database": "DEV_DB",
            "schema": "SCH_BRONZE",
            "name": "TBL_SAP_EKPO",
            "raw_database": "DEV_DB",
            "raw_schema": "SCH_BRONZE",
            "raw_name": "TBL_SAP_EKPO",
            "table_type": "BASE TABLE",
            "row_count": 10,
            "columns": {
                "DATE TIME": {"name": "DATE TIME", "raw_name": "Date Time", "ordinal_position": 1, "data_type": "TEXT"},
                "/BIC/MATNR": {"name": "/BIC/MATNR", "raw_name": "/BIC/MATNR", "ordinal_position": 2, "data_type": "TEXT"},
                "ORDER-NO": {"name": "ORDER-NO", "raw_name": "ORDER-NO", "ordinal_position": 3, "data_type": "TEXT"},
            },
            "policies": [],
            "tags": [],
        },
        {
            "database": "DEV_DB",
            "schema": "SCH_BRONZE",
            "name": "TBL_SECOND",
            "table_type": "BASE TABLE",
            "row_count": 5,
            "columns": {"ID": {"name": "ID", "raw_name": "ID", "ordinal_position": 1, "data_type": "NUMBER"}},
            "policies": [],
            "tags": [],
        },
    ]
    warnings: list[str] = []
    sampled, skipped = _extract_sample_data(
        FakeCur(),
        {"include_sample_data": True, "sample_rows": 5, "sample_max_assets": 1},
        objects,
        warnings,
    )
    assert sampled == 1
    assert skipped == 1
    select_sql = next(q for q in executed if q.startswith("SELECT "))
    assert '"Date Time"' in select_sql
    assert '"/BIC/MATNR"' in select_sql
    assert '"ORDER-NO"' in select_sql
    assert any("1 remaining eligible asset(s) skipped" in w for w in warnings)


def test_stateful_resume_runs_dq_scores_and_marketplace_listings(tmp_path: Path, monkeypatch):
    """Resuming when only dq_scores and marketplace_listings remain must NOT skip them."""
    monkeypatch.setenv("SNOWFLAKE_CHECKPOINT_DIR", str(tmp_path / "ckpts"))
    monkeypatch.setenv("SNOWFLAKE_STATEFUL", "1")
    run_id = "sf-resume-dq-mp"

    ckpt.save_state(run_id, {
        "status": "running",
        "phases": [
            "tables", "semantic_views", "columns", "constraints_ddl", "tags",
            "policies", "grants", "sample_data", "sample_queries", "object_dependencies",
        ],
        "progress": {"phase": "object_dependencies"},
        "warnings": [],
    })
    ckpt.save_json(run_id, "objects.json", [{
        "database": "DEV_DB", "schema": "SCH", "name": "TBL_1",
        "table_type": "BASE TABLE", "columns": {}, "pk": [], "fk": {}, "tags": [],
        "comment": "", "row_count": 10, "bytes": 100, "created_at": "", "last_altered_at": "",
        "ddl": "", "owner": "", "clustering_key": "", "retention_time": None,
    }])
    ckpt.save_json(run_id, "deps.json", [])

    executed: list[str] = []

    class FakeCur:
        description = None
        _rows: list[tuple[Any, ...]] = []

        def execute(self, sql, params=None):
            executed.append(sql)
            up = sql.upper()
            if "DQ_CURRENT_SCORE" in up:
                self.description = [(c,) for c in ["asset_fqn", "dimension", "score_pct", "status", "tests_total", "tests_passed", "tests_failed"]]
                self._rows = [("DEV_DB.SCH.TBL_1", "overall", 98.5, "pass", 10, 10, 0)]
            elif "SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE" in up:
                self.description = [(c,) for c in ["global_name", "name", "title", "state", "distribution"]]
                self._rows = [("GL_RESUMED", "GL_RESUMED", "Resumed Listing", "PUBLISHED", "ORGANIZATION")]
            else:
                self.description = []
                self._rows = []

        def fetchall(self):
            return list(self._rows)

        def fetchone(self):
            return self._rows[0] if self._rows else None

        def close(self):
            pass

    class FakeConn:
        def cursor(self):
            return FakeCur()

        def close(self):
            pass

    posted_events: list[dict[str, Any]] = []

    class FakeResp:
        status_code = 202
        text = '{"accepted":true}'

    class FakeHttpxClient:
        def __init__(self, *args, **kwargs):
            pass

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def post(self, url, json=None, headers=None):
            if url.endswith("/api/v1/ingestion/events"):
                posted_events.append(json)
            return FakeResp()

        def close(self):
            pass

    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConn())
    monkeypatch.setattr(httpx, "Client", FakeHttpxClient)

    code, summary = sx.run_ingest_snowflake({
        "run_id": run_id,
        "service_id": "svc-id",
        "service_name": "svc",
        "connection_config": {
            "databases_include": ["DEV_DB"],
            "include_dq_scores": True,
            "dq_score_table": "DEV_DB.AUDIT.DQ_CURRENT_SCORE",
            "include_marketplace_listings": True,
        },
    }, "http://api:8080", "tok")
    assert code == 0, summary
    st = ckpt.load_state(run_id)
    assert "dq_scores" in st["phases"]
    assert "marketplace_listings" in st["phases"]
    assert any("DQ_CURRENT_SCORE" in q.upper() for q in executed)
    facets = [ev["metadata"]["lensadata_snowflake"] for ev in posted_events]
    assert any(f.get("dq_scores") for f in facets)
    assert any(f.get("marketplace_listings") for f in facets)


def test_main_ingest_queries_uses_current_utc_timestamp(tmp_path: Path, monkeypatch):
    import os

    fixture = Path(__file__).resolve().parent / "fixtures" / "query_history.jsonl"
    schema = os.environ.get("INGESTION_SCHEMA_PATH") or str(Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json")
    monkeypatch.setenv("INGESTION_SCHEMA_PATH", str(schema))
    posted: list[dict[str, Any]] = []

    class FakeResp:
        status_code = 202
        text = "{}"

    class FakeHttpxClient:
        def __init__(self, *a, **kw):
            pass

        def post(self, url, json=None, headers=None):
            posted.append(json)
            return FakeResp()

        def close(self):
            pass

    monkeypatch.setattr(httpx, "Client", FakeHttpxClient)
    before_year = str(datetime.now(timezone.utc).year)
    rc = main.main(["ingest-queries", "--file", str(fixture), "--api-url", "http://api:8080", "--token", "tok"])
    assert rc == 0
    assert len(posted) >= 1
    assert posted[0]["event_time"] != "2026-01-01T00:00:00Z"
    assert posted[0]["event_time"].startswith(before_year)
