"""Tests for run-scoped debug logging (runlog) and the run logs API endpoints."""

from __future__ import annotations

import json
import logging
from typing import Any

from metadata_worker import runlog
from metadata_worker import snowflake_extractor as sx

from test_snowflake_extractor import FakeConnection, FakeCursor, SAMPLE_OBJECTS, _handler_for


def _mock_connect(monkeypatch, handler):
    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConnection(FakeCursor(handler)))


def test_logging_cursor_debug_logs_sql_under_session(monkeypatch):
    monkeypatch.setenv("INGESTION_DEBUG_SQL", "1")
    handler = _handler_for(SAMPLE_OBJECTS)
    run_id = "test-run-logging-cursor"
    captured: list[dict[str, Any]] = []
    monkeypatch.setattr(runlog, "record", lambda rid, level, message, *, name="", extra=None: captured.append(
        {"run_id": rid, "level": level, "message": message, "extra": extra or {}}
    ))
    with runlog.session(run_id):
        cur = sx._LoggingCursor(FakeCursor(handler))
        cur.execute("SHOW DATABASES")
        assert cur.fetchall()
    assert any(c["message"] == "sql_query" and c["run_id"] == run_id for c in captured)


def test_logging_cursor_emits_sql_debug_entries(monkeypatch):
    monkeypatch.setenv("INGESTION_DEBUG_SQL", "1")
    captured: list[dict[str, Any]] = []
    monkeypatch.setattr(runlog, "record", lambda run_id, level, message, *, name="", extra=None: captured.append(
        {"run_id": run_id, "level": level, "message": message, "extra": extra or {}}
    ))
    handler = _handler_for(SAMPLE_OBJECTS)
    cur = sx._LoggingCursor(FakeCursor(handler))
    cur.execute("SELECT * FROM TEST_DB.INFORMATION_SCHEMA.TABLES", ["p1"])
    msgs = [(c["message"], c["level"]) for c in captured]
    assert ("sql_query", "debug") in msgs
    assert ("sql_done", "debug") in msgs
    sql_entry = next(c for c in captured if c["message"] == "sql_query")
    assert "INFORMATION_SCHEMA.TABLES" in sql_entry["extra"]["sql"]
    assert "params=" in sql_entry["extra"]["sql"]


def test_debug_sql_can_be_disabled(monkeypatch):
    monkeypatch.setenv("INGESTION_DEBUG_SQL", "0")
    captured: list[dict[str, Any]] = []
    monkeypatch.setattr(runlog, "record", lambda run_id, level, message, *, name="", extra=None: captured.append(
        {"message": message, "level": level, "extra": extra or {}}
    ))
    cur = sx._LoggingCursor(FakeCursor(_handler_for(SAMPLE_OBJECTS)))
    cur.execute("SELECT 1")
    assert all(c["message"] != "sql_query" for c in captured)


def test_extract_metadata_emits_phase_logs(monkeypatch):
    monkeypatch.setenv("INGESTION_DEBUG_SQL", "1")
    _mock_connect(monkeypatch, _handler_for(SAMPLE_OBJECTS))
    captured: list[dict[str, Any]] = []
    monkeypatch.setattr(runlog, "record", lambda run_id, level, message, *, name="", extra=None: captured.append(
        {"message": message, "level": level, "extra": extra or {}}
    ))
    cfg = {
        "account": "a", "username": "u", "auth_type": "password", "password": "pw",
        "databases_include": ["TEST_DB"], "include_views": True, "include_ddl": True,
        "include_constraints": True, "include_object_tags": True,
    }
    assets, _ = sx.extract_metadata(cfg, "svc")
    assert len(assets) == 3
    messages = [c["message"] for c in captured]
    assert "snowflake_connect_start" in messages
    assert "snowflake_connected" in messages
    assert messages.count("sql_query") >= 4  # TABLES, COLUMNS, PK/FK, GET_DDL...
    phases = [c["extra"].get("phase") for c in captured if c["message"] == "phase_done"]
    assert "tables" in phases and "columns" in phases and "tags" in phases


def test_session_ships_buffered_logs_to_api(monkeypatch):
    calls: list[tuple[str, dict]] = []

    class FakeResp:
        status_code = 202

    class FakeClient:
        def __init__(self, *a, **kw):
            pass

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

        def post(self, url, json=None, headers=None):
            calls.append((url, json))
            return FakeResp()

    import httpx

    monkeypatch.setattr(httpx, "Client", FakeClient)
    run_id = "test-ship-run"
    with runlog.session(run_id, api_url="http://api:8080", token="tok", interval=60):
        runlog.log_event("hello_ship", "info", k="v")
        runlog.log_event("second", "debug")
    assert len(calls) == 1
    url, body = calls[0]
    assert url == f"http://api:8080/api/v1/ingestion/runs/{run_id}/logs"
    msgs = [e["message"] for e in body["entries"]]
    assert msgs == ["hello_ship", "second"]
    assert body["entries"][0]["extra"] == {"k": "v"}


def test_internal_test_snowflake_returns_logs(monkeypatch):
    import threading
    import urllib.request
    from http.server import ThreadingHTTPServer
    from pathlib import Path

    from metadata_worker import internal_server
    from metadata_worker.internal_server import _Handler

    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok-sf")
    import os
    schema = os.environ.get("INGESTION_SCHEMA_PATH") or str(Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json")
    monkeypatch.setenv("INGESTION_SCHEMA_PATH", schema)
    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConnection(FakeCursor(_handler_for(SAMPLE_OBJECTS))))

    worker = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    worker.validator = internal_server.self_check()  # type: ignore[attr-defined]
    threading.Thread(target=worker.serve_forever, daemon=True).start()
    base = f"http://127.0.0.1:{worker.server_address[1]}"
    try:
        cfg = {"account": "a", "username": "u", "auth_type": "password", "password": "pw",
               "databases_include": ["TEST_DB"], "include_ddl": False, "include_object_tags": False}
        req = urllib.request.Request(
            base + "/internal/test-snowflake",
            data=json.dumps({"connection_config": cfg}).encode(),
            method="POST",
            headers={"Content-Type": "application/json", "Authorization": "Bearer tok-sf"},
        )
        with urllib.request.urlopen(req, timeout=20) as resp:
            body = json.loads(resp.read())
        assert body["ok"] is True
        logs = body["logs"]
        assert isinstance(logs, list) and len(logs) > 0
        messages = [e["message"] for e in logs]
        assert "snowflake_test_started" in messages
        assert "sql_query" in messages
        assert "snowflake_test_finished" in messages
        assert all("level" in e and "extra" in e for e in logs)
    finally:
        worker.shutdown()
