"""Unit tests for the Snowflake metadata extractor (mocked connection/cursor)."""

from __future__ import annotations

import json
from typing import Any

import pytest

from metadata_worker import snowflake_extractor as sx


# ---------------------------------------------------------------------------
# Fake cursor/connection helpers
# ---------------------------------------------------------------------------

class FakeCursor:
    def __init__(self, handler):
        self._handler = handler
        self.description = None
        self._rows: list[tuple[Any, ...]] = []

    def execute(self, sql: str, params=None):  # noqa: D401
        rows, cols = self._handler(sql)
        self.description = [(c,) for c in cols] if cols else None
        self._rows = rows

    def fetchall(self):
        return list(self._rows)

    def fetchone(self):
        return self._rows[0] if self._rows else None


class FakeConnection:
    def __init__(self, cursor: FakeCursor):
        self._cursor = cursor
        self.closed = False

    def cursor(self):
        return self._cursor

    def close(self):
        self.closed = True


def _handler_for(objects: dict[str, dict[str, Any]], *, tag_error: bool = False, ddl_error: bool = False):
    """Return a handler simulating INFORMATION_SCHEMA / SHOW / GET_DDL responses."""

    def handler(sql: str):
        s = sql.strip()
        up = s.upper()
        if up.startswith("SELECT CURRENT_USER()"):
            return [("SVC_X", "ROLE_X", "WH_X", "9.0.0")], ["CURRENT_USER", "CURRENT_ROLE", "CURRENT_WAREHOUSE", "CURRENT_VERSION"]
        if up.startswith("SHOW DATABASES"):
            return [("0", "TEST_DB"), ("0", "SNOWFLAKE"), ("0", "SNOWFLAKE_SAMPLE_DATA")], ["created_on", "name"]
        if up.startswith("SHOW DYNAMIC TABLES"):
            cols = ["created_on", "name", "database_name", "schema_name", "cluster_by", "rows", "bytes"]
            rows = []
            for o in objects.values():
                if o.get("dynamic"):
                    rows.append(("t", o["name"], o["database"], o["schema"], "", o.get("row_count"), o.get("bytes")))
            return rows, cols
        if ".INFORMATION_SCHEMA.TABLES" in up and up.startswith("SELECT TABLE_SCHEMA"):
            cols = ["table_schema", "table_name", "table_type", "row_count", "bytes", "created", "last_altered", "comment", "table_owner", "clustering_key", "retention_time"]
            rows = []
            for o in objects.values():
                if o["database"].upper() != s.split("FROM")[1].strip().split(".")[0].strip().upper():
                    continue
                rows.append((o["schema"], o["name"], o["table_type"], o.get("row_count"), o.get("bytes"), None, None, o.get("comment", ""), "OWNER", None, 7))
            return rows, cols
        if ".INFORMATION_SCHEMA.COLUMNS" in up:
            cols = ["table_schema", "table_name", "column_name", "ordinal_position", "data_type", "is_nullable", "column_default", "comment"]
            rows = []
            for o in objects.values():
                for idx, c in enumerate(o.get("columns", []), start=1):
                    rows.append((o["schema"], o["name"], c["name"], idx, c["type"], "YES", None, c.get("comment", "")))
            return rows, cols
        if up.startswith("SHOW PRIMARY KEYS"):
            cols = ["database_name", "schema_name", "table_name", "column_name"]
            rows = []
            for o in objects.values():
                for c in o.get("pk", []):
                    rows.append((o["database"], o["schema"], o["name"], c))
            return rows, cols
        if up.startswith("SHOW IMPORTED KEYS"):
            cols = ["pk_database_name", "pk_schema_name", "pk_table_name", "pk_column_name",
                    "fk_database_name", "fk_schema_name", "fk_table_name", "fk_column_name"]
            rows = []
            for o in objects.values():
                for cname, ref in (o.get("fk") or {}).items():
                    rows.append((ref["database"], ref["schema"], ref["table"], ref["column"],
                                 o["database"], o["schema"], o["name"], cname))
            return rows, cols
        if up.startswith("SELECT GET_DDL"):
            if ddl_error:
                raise RuntimeError("GET_DDL denied")
            return ["create table ..."], ["GET_DDL"]
        if "TAG_REFERENCES(" in up or "INFORMATION_SCHEMA.TAG_REFERENCES(" in up:
            if tag_error:
                raise RuntimeError("No privileges on TAG_REFERENCES")
            cols = ["tag_name", "tag_value", "level", "column_name"]
            rows = []
            for o in objects.values():
                if o["name"] in s:
                    for t in o.get("tags", []):
                        rows.append((t["tag_name"], t["tag_value"], t.get("level", "TABLE"), t.get("column_name")))
            return rows, cols
        if up.startswith("SELECT COUNT(*) FROM SNOWFLAKE.ACCOUNT_USAGE.TAG_REFERENCES"):
            if tag_error:
                raise RuntimeError("No privileges")
            return [(0,)], ["COUNT(*)"]
        if "ACCOUNT_USAGE.TAG_REFERENCES" in up and "OBJECT_DELETED" in up:
            if tag_error:
                raise RuntimeError("No privileges")
            return [], ["tag_name"]
        if up.startswith("SELECT COUNT(*) FROM "):
            return [(1,)], ["COUNT(*)"]
        if "LIMIT 1" in up:
            first = next(iter(objects.values()), None)
            if first:
                return [(first["schema"], first["name"])], ["TABLE_SCHEMA", "TABLE_NAME"]
            return [], ["TABLE_SCHEMA", "TABLE_NAME"]
        return [], []

    return handler


SAMPLE_OBJECTS = {
    "TBL_MERGE": {
        "database": "TEST_DB", "schema": "SCH_A", "name": "TBL_MERGE",
        "table_type": "BASE TABLE", "row_count": 10, "bytes": 1024, "comment": "Table comment",
        "columns": [{"name": "ID", "type": "NUMBER(38,0)", "comment": "id col"}, {"name": "NAME", "type": "VARCHAR"}],
        "pk": ["ID"],
        "fk": {"NAME": {"database": "TEST_DB", "schema": "SCH_A", "table": "TBL_OTHER", "column": "ID"}},
        "tags": [{"tag_name": "TAG_ENV", "tag_value": "DEV", "level": "TABLE"}],
    },
    "DT_DAILY": {
        "database": "TEST_DB", "schema": "SCH_GOLD", "name": "DT_DAILY", "dynamic": True,
        "table_type": "BASE TABLE", "row_count": 0, "bytes": 0, "comment": "Dynamic",
        "columns": [{"name": "DAY", "type": "DATE"}],
    },
    "VW_X": {
        "database": "TEST_DB", "schema": "SCH_GOLD", "name": "VW_X",
        "table_type": "VIEW", "comment": "View", "columns": [{"name": "X", "type": "NUMBER"}],
    },
}


# ---------------------------------------------------------------------------
# Auth helpers
# ---------------------------------------------------------------------------

def test_password_auth_uses_typed_credential():
    params = sx.build_connection_params(
        {"account": "acct", "username": "svc", "auth_type": "password", "password": "s3cret", "role": "R"}
    )
    assert params["password"] == "s3cret"
    assert params["account"] == "acct"
    assert params["user"] == "svc"


def test_password_auth_missing_credential_error():
    with pytest.raises(sx.SnowflakeConfigError) as exc:
        sx.build_connection_params({"account": "acct", "username": "svc", "auth_type": "password"})
    assert "password" in str(exc.value)


def test_password_auth_blank_credential_error():
    with pytest.raises(sx.SnowflakeConfigError):
        sx.build_connection_params(
            {"account": "acct", "username": "svc", "auth_type": "password", "password": "   "}
        )


def test_key_pair_auth_inline_pem():
    from cryptography.hazmat.primitives import serialization
    from cryptography.hazmat.primitives.asymmetric import rsa

    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    pem = key.private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.PKCS8,
        serialization.NoEncryption(),
    ).decode()
    params = sx.build_connection_params(
        {"account": "acct", "username": "svc", "auth_type": "key_pair", "private_key": pem}
    )
    assert isinstance(params["private_key"], bytes) and len(params["private_key"]) > 100


def test_key_pair_auth_base64_pem_with_passphrase():
    import base64

    from cryptography.hazmat.primitives import serialization
    from cryptography.hazmat.primitives.asymmetric import rsa

    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    pem = key.private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.PKCS8,
        serialization.BestAvailableEncryption(b"pass123"),
    )
    params = sx.build_connection_params({
        "account": "acct", "username": "svc", "auth_type": "key_pair",
        "private_key": base64.b64encode(pem).decode(), "private_key_passphrase": "pass123",
    })
    assert isinstance(params["private_key"], bytes)


def test_key_pair_auth_missing_key_error():
    with pytest.raises(sx.SnowflakeConfigError):
        sx.build_connection_params({"account": "a", "username": "u", "auth_type": "key_pair"})


def test_build_fqn_is_full_lowercase():
    assert sx.build_fqn("Snowflake_Prod", "DEV_DB", "SCH_X", "TBL_Y") == "snowflake_prod.dev_db.sch_x.tbl_y"


# ---------------------------------------------------------------------------
# Extraction
# ---------------------------------------------------------------------------

def _mock_connect(monkeypatch, handler, captured=None):
    def fake_connect(cfg):
        if captured is not None:
            captured.update(cfg)
        return FakeConnection(FakeCursor(handler))

    monkeypatch.setattr(sx, "build_connection", fake_connect)


def test_extract_metadata_lowercases_assets_and_applies_filters(monkeypatch):
    handler = _handler_for(SAMPLE_OBJECTS)
    _mock_connect(monkeypatch, handler)
    cfg = {
        "account": "a", "username": "u", "auth_type": "password", "password": "pw",
        "databases_include": ["TEST_DB"], "schemas_exclude": ["INFORMATION_SCHEMA"],
        "tables_exclude": ["VW_*"], "include_views": True, "include_ddl": True,
        "include_constraints": True, "include_object_tags": True,
    }
    assets, warnings = sx.extract_metadata(cfg, "Snowflake_Prod")
    keys = {a["asset_key"] for a in assets}
    # VW_X excluded by wildcard; TBL_MERGE + DT_DAILY remain.
    assert keys == {
        "snowflake_prod.test_db.sch_a.tbl_merge",
        "snowflake_prod.test_db.sch_gold.dt_daily",
    }
    merge = next(a for a in assets if a["asset_key"].endswith("tbl_merge"))
    assert merge["table_type"] == "BASE TABLE"
    assert merge["columns"][0]["name"] == "id"
    assert merge["columns"][0]["is_primary_key"] is True
    assert merge["columns"][1]["is_foreign_key"] is True
    assert merge["columns"][1]["foreign_key_ref"]["table"] == "TBL_OTHER"
    assert merge["object_tags"][0]["tag_name"] == "TAG_ENV"
    assert merge["description"] == "Table comment"
    assert merge["row_count"] == 10
    daily = next(a for a in assets if a["asset_key"].endswith("dt_daily"))
    assert daily["table_type"] == "DYNAMIC TABLE"
    assert warnings == []


def test_extract_metadata_skips_views_when_disabled(monkeypatch):
    handler = _handler_for(SAMPLE_OBJECTS)
    _mock_connect(monkeypatch, handler)
    cfg = {"account": "a", "username": "u", "auth_type": "password", "password": "pw",
           "databases_include": ["TEST_DB"], "include_views": False,
           "include_ddl": False, "include_constraints": False, "include_object_tags": False}
    assets, _ = sx.extract_metadata(cfg, "svc")
    assert all(a["table_type"] != "VIEW" for a in assets)


def test_extract_metadata_graceful_skip_on_tag_and_ddl_errors(monkeypatch):
    handler = _handler_for(SAMPLE_OBJECTS, tag_error=True, ddl_error=True)
    _mock_connect(monkeypatch, handler)
    cfg = {"account": "a", "username": "u", "auth_type": "password", "password": "pw",
           "databases_include": ["TEST_DB"], "include_ddl": True, "include_object_tags": True,
           "include_constraints": True}
    assets, warnings = sx.extract_metadata(cfg, "svc")
    assert len(assets) == 3
    assert any("GET_DDL skipped" in w for w in warnings)
    assert any("Object tags unavailable" in w for w in warnings)


def test_chunking_keeps_events_under_budget():
    # Build many assets with enough payload to force several chunks.
    assets = [
        {
            "asset_key": f"svc.db.sch.tbl_{i}", "database": "DB", "schema": "SCH", "name": f"TBL_{i}",
            "table_type": "BASE TABLE", "asset_type": "table", "description": "x" * 400,
            "ddl": "create table " + "y" * 400, "columns": [{"name": "c", "data_type": "NUMBER"}],
            "object_tags": [],
        }
        for i in range(60)
    ]
    events = sx.build_snowflake_events(
        assets, run_id="run-1", service_id="svc-id", service_name="svc",
        scope={"databases": ["DB"], "schemas": [], "include_views": True},
        chunk_bytes=6000, chunk_assets=10, warnings=[],
    )
    assert len(events) > 1
    assert events[-1]["metadata"]["lensadata_snowflake"]["is_final"] is True
    assert events[-1]["metadata"]["lensadata_snowflake"]["finalize"] is True
    for ev in events[:-1]:
        assert ev["metadata"]["lensadata_snowflake"]["is_final"] is False
        assert ev["metadata"]["lensadata_snowflake"]["finalize"] is False
    for ev in events:
        raw = json.dumps(ev).encode()
        assert len(raw) < 60_000
    # All assets included exactly once.
    seen = [a["asset_key"] for ev in events for a in ev["metadata"]["lensadata_snowflake"]["assets"]]
    assert len(seen) == 60 and len(set(seen)) == 60


def test_events_validate_against_schema():
    schema_path = __import__("pathlib").Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json"
    import os
    path = os.environ.get("INGESTION_SCHEMA_PATH") or str(schema_path)
    from jsonschema import Draft202012Validator

    schema = json.loads(open(path, encoding="utf-8").read())
    validator = Draft202012Validator(schema)
    asset = {
        "asset_key": "svc.db.sch.tbl", "database": "DB", "schema": "SCH", "name": "TBL",
        "table_type": "BASE TABLE", "asset_type": "table", "description": "",
        "row_count": 1, "bytes": 2, "created_at": "", "last_altered_at": "", "ddl": "",
        "columns": [{"name": "id", "ordinal_position": 1, "data_type": "NUMBER", "is_nullable": True,
                     "default_value": None, "comment": None, "is_primary_key": True, "is_foreign_key": False,
                     "foreign_key_ref": None}],
        "object_tags": [{"tag_name": "T", "tag_value": "V", "level": "TABLE", "column_name": None}],
        "owner": "O", "clustering_key": "", "retention_time": None,
    }
    events = sx.build_snowflake_events(
        [asset], run_id="r1", service_id="00000000-0000-0000-0000-000000000001", service_name="svc",
        scope={"databases": ["DB"], "schemas": [], "include_views": True}, warnings=["w"],
    )
    for ev in events:
        validator.validate(ev)


def test_test_connection_reports_capabilities(monkeypatch):
    handler = _handler_for(SAMPLE_OBJECTS)
    _mock_connect(monkeypatch, handler)
    res = sx.test_connection({
        "account": "a", "username": "u", "auth_type": "password", "password": "pw",
        "databases_include": ["TEST_DB"],
    })
    assert res["ok"] is True
    caps = res["capabilities"]
    assert caps["role"] == "ROLE_X"
    assert caps["databases_found"] == ["TEST_DB"]
    assert caps["tag_references_accessible"] is True
    assert caps["get_ddl_accessible"] is True


def test_test_connection_missing_credential_error():
    res = sx.test_connection({"account": "a", "username": "u", "auth_type": "password"})
    assert res["ok"] is False
    assert "password" in res["message"]


# ---------------------------------------------------------------------------
# Internal server endpoints
# ---------------------------------------------------------------------------

def test_internal_test_and_ingest_snowflake_endpoints(monkeypatch, tmp_path):
    import threading
    import urllib.error
    import urllib.request
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
    from pathlib import Path

    from metadata_worker import internal_server
    from metadata_worker.internal_server import _Handler

    received: list[dict] = []

    class StubAPI(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_GET(self):  # noqa: N802
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"status":"ok"}')

        def do_POST(self):  # noqa: N802
            length = int(self.headers.get("Content-Length") or 0)
            payload = json.loads(self.rfile.read(length))
            if not self.path.endswith("/logs") and not self.path.endswith("/progress"):
                received.append(payload)
            self.send_response(202)
            self.end_headers()
            self.wfile.write(b'{"accepted":true,"assets_upserted":3}')

    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok-sf")
    monkeypatch.setenv("SNOWFLAKE_CHECKPOINT_DIR", str(tmp_path / "ckpts"))
    import os
    schema = os.environ.get("INGESTION_SCHEMA_PATH") or str(Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json")
    monkeypatch.setenv("INGESTION_SCHEMA_PATH", schema)
    api_server = ThreadingHTTPServer(("127.0.0.1", 0), StubAPI)
    threading.Thread(target=api_server.serve_forever, daemon=True).start()
    monkeypatch.setenv("INGESTION_API_URL", f"http://127.0.0.1:{api_server.server_address[1]}")
    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConnection(FakeCursor(_handler_for(SAMPLE_OBJECTS))))

    worker = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    worker.validator = internal_server.self_check()  # type: ignore[attr-defined]
    threading.Thread(target=worker.serve_forever, daemon=True).start()
    base = f"http://127.0.0.1:{worker.server_address[1]}"

    def post(path: str, body: dict, token: str | None):
        req = urllib.request.Request(base + path, data=json.dumps(body).encode(), method="POST")
        req.add_header("Content-Type", "application/json")
        if token is not None:
            req.add_header("Authorization", f"Bearer {token}")
        try:
            with urllib.request.urlopen(req, timeout=20) as resp:
                return resp.status, json.loads(resp.read() or b"{}")
        except urllib.error.HTTPError as err:
            return err.code, json.loads(err.read() or b"{}")

    try:
        # Auth required.
        status, _ = post("/internal/test-snowflake", {"connection_config": {}}, "wrong")
        assert status == 401
        status, _ = post("/internal/ingest-snowflake", {"run_id": "r"}, None)
        assert status == 401

        cfg = {"account": "a", "username": "u", "auth_type": "password", "password": "pw",
               "databases_include": ["TEST_DB"], "include_ddl": False, "include_object_tags": False}
        status, body = post("/internal/test-snowflake", {"connection_config": cfg}, "tok-sf")
        assert status == 200 and body["ok"] is True, body

        # Async contract: POST returns 202 immediately and the run is polled via
        # GET /internal/ingest-status/{run_id}.
        status, body = post("/internal/ingest-snowflake", {
            "run_id": "sf-run-1", "service_id": "svc-id", "service_name": "svc", "connection_config": cfg,
        }, "tok-sf")
        assert status == 202, body
        assert body["ok"] is True and body["status"] == "accepted"

        import time as _time
        snap: dict = {}
        for _ in range(100):
            req = urllib.request.Request(base + "/internal/ingest-status/sf-run-1", method="GET")
            req.add_header("Authorization", "Bearer tok-sf")
            with urllib.request.urlopen(req, timeout=20) as resp:
                snap = json.loads(resp.read() or b"{}")
            if not snap.get("active"):
                break
            _time.sleep(0.05)
        assert snap.get("active") is False, snap
        assert snap.get("status") == "completed", snap
        assert snap.get("assets") == 3, snap
        assert len(received) >= 1
        facet = received[-1]["metadata"]["lensadata_snowflake"]
        assert received[-1]["run_id"] == "sf-run-1"
        assert facet["finalize"] is True
        assert facet["service_id"] == "svc-id"

        # Unknown run -> 404; status endpoint requires auth.
        req = urllib.request.Request(base + "/internal/ingest-status/no-such-run", method="GET")
        req.add_header("Authorization", "Bearer tok-sf")
        try:
            urllib.request.urlopen(req, timeout=20)
            raise AssertionError("expected 404")
        except urllib.error.HTTPError as err:
            assert err.code == 404
        req = urllib.request.Request(base + "/internal/ingest-status/sf-run-1", method="GET")
        try:
            urllib.request.urlopen(req, timeout=20)
            raise AssertionError("expected 401")
        except urllib.error.HTTPError as err:
            assert err.code == 401
    finally:
        worker.shutdown()
        api_server.shutdown()

# ---------------------------------------------------------------------------
# Fase 4B — DDL lineage (sqlglot), OBJECT_DEPENDENCIES, query history, chunking
# ---------------------------------------------------------------------------

DT_DDL = """CREATE OR REPLACE DYNAMIC TABLE ANALYTICS_DB.SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK
TARGET_LAG = '1 minute'
WAREHOUSE = WH_OPS_XS
AS
SELECT
    h.TRUCK_NAME AS truck_name,
    h.TONS AS total_tonnes,
    f.FUEL_LITERS AS fuel_liters
FROM ANALYTICS_DB.SCH_SILVER.TBL_DP_F_OPERATION_HAUL h
JOIN ANALYTICS_DB.SCH_SILVER.TBL_DP_F_FUEL_VOLUME f
  ON h.TRUCK_ID = f.TRUCK_ID
"""

VIEW_DDL = """CREATE OR REPLACE VIEW ANALYTICS_DB.SCH_GOLD.VW_TRUCK_360 AS
SELECT t.TRUCK_NAME AS truck_name, t.TOTAL_TONNES AS total_tonnes
FROM ANALYTICS_DB.SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK t
"""

MV_DDL = """CREATE OR REPLACE MATERIALIZED VIEW ANALYTICS_DB.SCH_GOLD.MV_FLEET_STATUS_CURRENT
AS
SELECT s.TRUCK_NAME AS truck_name
FROM ANALYTICS_DB.SCH_SILVER.TBL_FLEET_STATUS s
"""


def _asset_for_ddl(name: str, schema: str, ddl: str, table_type: str, columns: list[str], database: str = "ANALYTICS_DB"):
    key = sx.build_fqn("snowflake_prod", database, schema, name)
    return {
        "asset_key": key,
        "database": database,
        "schema": schema,
        "name": name,
        "table_type": table_type,
        "ddl": ddl,
        "columns": [{"name": c} for c in columns],
    }


def test_extract_ddl_lineage_dynamic_table():
    asset = _asset_for_ddl(
        "DT_FUEL_EFFICIENCY_BY_TRUCK", "SCH_GOLD", DT_DDL, "DYNAMIC TABLE",
        ["TRUCK_NAME", "TOTAL_TONNES", "FUEL_LITERS"],
    )
    warnings: list[str] = []
    edges, col_edges = sx.extract_ddl_lineage(asset, "snowflake_prod", warnings)
    pairs = {(e["source_asset_key"], e["target_asset_key"]) for e in edges}
    assert pairs == {
        ("snowflake_prod.analytics_db.sch_silver.tbl_dp_f_operation_haul", asset["asset_key"]),
        ("snowflake_prod.analytics_db.sch_silver.tbl_dp_f_fuel_volume", asset["asset_key"]),
    }
    assert all(e["edge_source"] == "snowflake_ddl" for e in edges)
    assert warnings == []
    col_pairs = {(c["source_column"], c["target_column"]) for c in col_edges}
    assert ("truck_name", "truck_name") in col_pairs
    assert ("tons", "total_tonnes") in col_pairs
    assert all(c["source_column"] == c["source_column"].lower() for c in col_edges)
    assert all(c["target_column"] == c["target_column"].lower() for c in col_edges)
    assert all(c["edge_source"] == "snowflake_ddl" for c in col_edges)


def test_extract_ddl_lineage_view_and_materialized_view():
    view_asset = _asset_for_ddl("VW_TRUCK_360", "SCH_GOLD", VIEW_DDL, "VIEW", ["TRUCK_NAME", "TOTAL_TONNES"])
    edges, col_edges = sx.extract_ddl_lineage(view_asset, "snowflake_prod", [])
    assert {(e["source_asset_key"], e["target_asset_key"]) for e in edges} == {
        ("snowflake_prod.analytics_db.sch_gold.dt_fuel_efficiency_by_truck", view_asset["asset_key"]),
    }
    assert ("truck_name", "truck_name") in {(c["source_column"], c["target_column"]) for c in col_edges}

    mv_asset = _asset_for_ddl("MV_FLEET_STATUS_CURRENT", "SCH_GOLD", MV_DDL, "MATERIALIZED VIEW", ["TRUCK_NAME"])
    edges2, col_edges2 = sx.extract_ddl_lineage(mv_asset, "snowflake_prod", [])
    assert {(e["source_asset_key"], e["target_asset_key"]) for e in edges2} == {
        ("snowflake_prod.analytics_db.sch_silver.tbl_fleet_status", mv_asset["asset_key"]),
    }
    assert ("truck_name", "truck_name") in {(c["source_column"], c["target_column"]) for c in col_edges2}


def test_extract_ddl_lineage_invalid_sql_non_fatal():
    bad = _asset_for_ddl("VW_BROKEN", "SCH_GOLD", "CREATE VIEW X AS SELECT FROM WHERE ???", "VIEW", ["A"])
    warnings: list[str] = []
    edges, col_edges = sx.extract_ddl_lineage(bad, "snowflake_prod", warnings)
    assert edges == [] and col_edges == []

    no_body = _asset_for_ddl("VW_NOBODY", "SCH_GOLD", "CREATE VIEW X AS", "VIEW", ["A"])
    edges2, col_edges2 = sx.extract_ddl_lineage(no_body, "snowflake_prod", warnings)
    assert edges2 == [] and col_edges2 == []

    table_asset = _asset_for_ddl("TBL_BASE", "SCH_SILVER", "CREATE TABLE T (A NUMBER)", "BASE TABLE", ["A"])
    assert sx.extract_ddl_lineage(table_asset, "snowflake_prod", warnings) == ([], [])


def test_extract_object_dependencies_secure_view():
    rows = [
        ("ANALYTICS_DB", "SCH_GOLD", "DT_FUEL_EFFICIENCY_BY_TRUCK", "DYNAMIC TABLE",
         "ANALYTICS_DB", "SCH_MART", "VW_SEC_EXECUTIVE_SUMMARY", "VIEW"),
        ("ANALYTICS_DB", "SCH_GOLD", "DT_FUEL_EFFICIENCY_BY_TRUCK", "DYNAMIC TABLE",
         "ANALYTICS_DB", "SCH_GOLD", "VW_TRUCK_360", "VIEW"),
    ]
    cols = [
        "referenced_database", "referenced_schema", "referenced_object_name", "referenced_object_domain",
        "referencing_database", "referencing_schema", "referencing_object_name", "referencing_object_domain",
    ]

    class DepCursor:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            assert "OBJECT_DEPENDENCIES" in sql.upper()
            self.description = [(c,) for c in cols]
            self._rows = rows

        def fetchall(self):
            return list(self._rows)

    warnings: list[str] = []
    edges = sx.extract_object_dependencies(DepCursor(), "snowflake_prod", ["ANALYTICS_DB"], warnings)
    assert warnings == []
    targets = {(e["source_asset_key"], e["target_asset_key"], e["edge_source"]) for e in edges}
    assert (
        "snowflake_prod.analytics_db.sch_gold.dt_fuel_efficiency_by_truck",
        "snowflake_prod.analytics_db.sch_mart.vw_sec_executive_summary",
        "snowflake_dependency",
    ) in targets

    class ErrCursor:
        description = None

        def execute(self, sql, params=None):
            raise RuntimeError("Insufficient privileges")

    warnings2: list[str] = []
    assert sx.extract_object_dependencies(ErrCursor(), "snowflake_prod", ["ANALYTICS_DB"], warnings2) == []
    assert any("OBJECT_DEPENDENCIES unavailable" in w for w in warnings2)


def test_build_snowflake_events_chunks_large_edges():
    assets = [
        {"asset_key": f"svc.db.sch.tbl_{i}", "database": "DB", "schema": "SCH", "name": f"TBL_{i}",
         "table_type": "BASE TABLE", "asset_type": "table", "ddl": "", "columns": []}
        for i in range(5)
    ]
    edges = [
        {"source_asset_key": f"svc.db.sch.src_{i}", "target_asset_key": f"svc.db.sch.tbl_{i % 5}", "edge_source": "snowflake_ddl"}
        for i in range(400)
    ]
    col_edges = [
        {"source_asset_key": "svc.db.sch.src_x", "source_column": f"col_{i}", "target_asset_key": "svc.db.sch.tbl_0",
         "target_column": f"tcol_{i}", "transform": "Direct", "edge_source": "snowflake_ddl"}
        for i in range(400)
    ]
    events = sx.build_snowflake_events(
        assets, run_id="run-e", service_id="svc-id", service_name="svc",
        scope={"databases": ["DB"], "schemas": [], "include_views": True},
        chunk_bytes=12000, chunk_assets=10, warnings=[], edges=edges, column_edges=col_edges,
    )
    assert len(events) > 1
    assert events[-1]["metadata"]["lensadata_snowflake"]["is_final"] is True
    for ev in events[:-1]:
        assert ev["metadata"]["lensadata_snowflake"]["is_final"] is False
    for ev in events:
        facet = ev["metadata"]["lensadata_snowflake"]
        assert isinstance(facet["edges"], list)
        assert isinstance(facet["column_edges"], list)
        raw = json.dumps(ev).encode("utf-8")
        assert len(raw) < 100_000
    seen_edges = {(e["source_asset_key"], e["target_asset_key"]) for ev in events for e in ev["metadata"]["lensadata_snowflake"]["edges"]}
    assert len(seen_edges) == 400
    seen_cols = {(c["source_column"], c["target_column"]) for ev in events for c in ev["metadata"]["lensadata_snowflake"]["column_edges"]}
    assert len(seen_cols) == 400


def test_extract_query_history_lineage_optional(monkeypatch):
    class QhCursor:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            assert "QUERY_HISTORY" in sql.upper()
            self.description = [(c,) for c in ["query_id", "query_text", "query_type", "start_time", "database_name", "schema_name"]]
            self._rows = [
                ("q1", "CREATE TABLE DEV_DB.SCH.T AS SELECT ID FROM DEV_DB.SCH.SRC", "CREATE_TABLE_AS_SELECT", None, "DEV_DB", "SCH"),
            ]

        def fetchall(self):
            return list(self._rows)

    warnings: list[str] = []
    lineages = sx.extract_query_history_lineage(QhCursor(), {"databases_include": ["DEV_DB"]}, "snowflake_prod", warnings)
    assert len(lineages) == 1
    lin = lineages[0]
    assert lin.target_asset_key == "snowflake_prod.dev_db.sch.t"
    assert lin.table_edges == [{"source_asset_key": "snowflake_prod.dev_db.sch.src", "target_asset_key": "snowflake_prod.dev_db.sch.t"}]
    assert warnings == []


def test_query_history_sql_is_executed_without_percent_params():
    """The SQL contains literal '%' (ILIKE 'SHOW %'); passing %s params would make
    the connector raise 'not enough arguments for format string'."""
    class StrictCursor:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            assert params is None, "query history SQL must be inline (no %s params)"
            assert "%s" not in sql
            assert "ILIKE 'SHOW %'" in sql
            assert "'DEV_DB'" in sql
            self.description = [(c,) for c in ["query_id", "query_text", "query_type", "start_time", "database_name", "schema_name"]]
            self._rows = [("q1", "CREATE TABLE DEV_DB.SCH.T AS SELECT ID FROM DEV_DB.SCH.SRC", "CREATE_TABLE_AS_SELECT", None, "DEV_DB", "SCH")]

        def fetchall(self):
            return list(self._rows)

    warnings: list[str] = []
    lineages = sx.extract_query_history_lineage(StrictCursor(), {"databases_include": ["DEV_DB"]}, "svc", warnings)
    assert len(lineages) == 1
    assert warnings == []


DYNAMIC_CTE_DDL = """create or replace dynamic table ANALYTICS_DB.SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK(
\tSHIFT_DATE,
\tTRUCK_NAME,
\tTOTAL_TONNES
) target_lag = '30 minutes' refresh_mode = AUTO initialize = ON_CREATE warehouse = WH_TRANSFORM_S
 COMMENT='Dynamic Table'
 as
WITH haul AS (
    SELECT SHIFT_DATE, TRUCK_NAME, SUM(TONS) AS TOTAL_TONS
    FROM ANALYTICS_DB.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
    GROUP BY SHIFT_DATE, TRUCK_NAME
)
SELECT
    h.SHIFT_DATE,
    h.TRUCK_NAME,
    ROUND(h.TOTAL_TONS, 2) AS TOTAL_TONNES
FROM haul h
"""


def test_strip_ddl_to_select_handles_column_list_and_cte_as():
    body = sx.strip_ddl_to_select(DYNAMIC_CTE_DDL)
    assert body.startswith("WITH haul AS (")
    assert "SELECT" in body
    # CTE `AS (` must not be treated as the top-level AS.
    assert "target_lag" not in body


def test_extract_ddl_lineage_dynamic_table_with_cte_and_column_list():
    asset = _asset_for_ddl(
        "DT_FUEL_EFFICIENCY_BY_TRUCK", "SCH_GOLD", DYNAMIC_CTE_DDL, "DYNAMIC TABLE",
        ["SHIFT_DATE", "TRUCK_NAME", "TOTAL_TONNES"],
    )
    warnings: list[str] = []
    edges, col_edges = sx.extract_ddl_lineage(asset, "snowflake_prod", warnings)
    assert {(e["source_asset_key"], e["target_asset_key"]) for e in edges} == {
        ("snowflake_prod.analytics_db.sch_silver.tbl_dp_f_operation_haul", asset["asset_key"]),
    }
    assert warnings == []
    pairs = {(c["source_column"], c["target_column"]) for c in col_edges}
    assert ("truck_name", "truck_name") in pairs
    assert ("tons", "total_tonnes") in pairs


def test_extract_object_dependencies_filters_scope_and_invalid_identifiers():
    rows = [
        # in-scope valid
        ("ANALYTICS_DB", "SCH_GOLD", "DT_FUEL_EFFICIENCY_BY_TRUCK", "DYNAMIC TABLE",
         "ANALYTICS_DB", "SCH_GOLD", "VW_SEC_EXECUTIVE_SUMMARY", "VIEW"),
        # out-of-scope database
        ("SNOWFLAKE", "ACCOUNT_USAGE", "TASK_VERSIONS", "TABLE",
         "ANALYTICS_DB", "SCH_UTILITY", "OPS_SNOW_DOMAIN_TASKS", "VIEW"),
        # internal system-named object (invalid identifier)
        ("ANALYTICS_DB", "SCH_SILVER", "TBL_DP_F_OPERATION_HAUL", "TABLE",
         "ANALYTICS_DB", "SCH_SILVER", "/3734315245\\/1050\\IDX_MV_", "MATERIALIZED VIEW"),
    ]
    cols = [
        "referenced_database", "referenced_schema", "referenced_object_name", "referenced_object_domain",
        "referencing_database", "referencing_schema", "referencing_object_name", "referencing_object_domain",
    ]

    class Cur:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            self.description = [(c,) for c in cols]
            self._rows = rows

        def fetchall(self):
            return list(self._rows)

    warnings: list[str] = []
    edges = sx.extract_object_dependencies(Cur(), "snowflake_prod", ["ANALYTICS_DB"], warnings)
    assert [(e["source_asset_key"], e["target_asset_key"]) for e in edges] == [
        ("snowflake_prod.analytics_db.sch_gold.dt_fuel_efficiency_by_truck",
         "snowflake_prod.analytics_db.sch_gold.vw_sec_executive_summary"),
    ]


# ---------------------------------------------------------------------------
# Fase 4D — Stateful async Snowflake ingest
# ---------------------------------------------------------------------------

def test_qh_settings_defaults_and_clamps():
    s = sx._qh_settings({})
    assert s["lookback_hours"] == 24
    assert s["limit"] == 1000
    assert s["window_hours"] == 6
    assert s["batch_size"] == 50
    assert s["workers"] == 4
    s2 = sx._qh_settings({"query_history_lookback_hours": 9999, "query_history_limit": 999999,
                          "query_history_batch_size": 0, "query_history_parse_workers": 99})
    assert s2["lookback_hours"] == 720
    assert s2["limit"] == sx.MAX_QUERY_HISTORY_LIMIT
    assert s2["batch_size"] == 1
    assert s2["workers"] == 16


def test_query_history_windows_and_cursor_sql():
    from datetime import datetime, timezone

    now = datetime(2026, 12, 30, 12, 0, tzinfo=timezone.utc)
    wins = sx.query_history_windows(24, 6, now)
    assert len(wins) == 4
    assert wins[0][1] == wins[1][0]
    assert wins[-1][1] == now
    assert wins[0][0] == datetime(2026, 12, 29, 12, 0, tzinfo=timezone.utc)

    class Cap:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            self.sql = sql
            assert params is None and "%s" not in sql
            self.description = [(c,) for c in ["query_id", "query_text", "query_type", "start_time", "database_name", "schema_name"]]
            self._rows = []

        def fetchall(self):
            return list(self._rows)

    cur = Cap()
    sx.fetch_query_history_rows(
        cur, ["DEV_DB"], window_start=wins[0][0], window_end=wins[0][1], limit=500,
        cursor=("2026-12-29T14:00:00Z", "q-42"),
    )
    sql = cur.sql.upper()
    assert "ORDER BY START_TIME ASC, QUERY_ID ASC LIMIT 500" in sql
    assert "START_TIME > '2026-12-29T12:00:00Z'" in sql
    assert "START_TIME <= '2026-12-29T18:00:00Z'" in sql
    assert "START_TIME > '2026-12-29T14:00:00Z'" in sql
    assert "QUERY_ID > 'Q-42'" in sql
    assert "UPPER(DATABASE_NAME) IN ('DEV_DB')" in sql


def test_parse_query_history_rows_dedupes_and_keeps_edge():
    rows = [
        {"query_id": "q1", "query_text": "CREATE TABLE DEV_DB.SCH.T AS SELECT ID FROM DEV_DB.SCH.SRC",
         "start_time": None, "database_name": "DEV_DB", "schema_name": "SCH"},
        {"query_id": "q1", "query_text": "CREATE TABLE DEV_DB.SCH.T AS SELECT ID FROM DEV_DB.SCH.SRC",
         "start_time": None, "database_name": "DEV_DB", "schema_name": "SCH"},
    ]
    lins = sx.parse_query_history_rows(rows, "snowflake_prod", workers=1)
    assert len(lins) == 1
    assert lins[0].target_asset_key == "snowflake_prod.dev_db.sch.t"
    assert lins[0].table_edges == [{"source_asset_key": "snowflake_prod.dev_db.sch.src",
                                    "target_asset_key": "snowflake_prod.dev_db.sch.t"}]


def test_build_query_events_batches_queries():
    from metadata_worker.query_history_parser import QueryLineage, build_query_events

    lins = [
        QueryLineage(query_id=f"q{i}", dialect="snowflake", executed_at="2026-01-01T00:00:00Z",
                     target_asset_key=f"svc.db.sch.t{i}", target_table={"catalog": "db", "db": "sch", "name": f"t{i}"})
        for i in range(5)
    ]
    events = build_query_events(lins, batch_size=2)
    assert len(events) == 3
    assert [len(e["metadata"]["lensadata_queries"]["queries"]) for e in events] == [2, 2, 1]
    assert [e["metadata"]["lensadata_queries"]["batch_index"] for e in events] == [0, 1, 2]
    assert [e["metadata"]["lensadata_queries"]["is_final"] for e in events] == [False, False, True]
    assert len({e["run_id"] for e in events}) == 3

    import json as _json
    from pathlib import Path
    from jsonschema import Draft202012Validator

    import os as _os

    schema_path = Path(_os.environ.get("INGESTION_SCHEMA_PATH") or
                       Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json")
    validator = Draft202012Validator(_json.loads(schema_path.read_text(encoding="utf-8")))
    for ev in events:
        validator.validate(ev)


def test_resume_skips_finished_phases_and_uses_checkpoint(tmp_path, monkeypatch):
    """A second call with the same run_id must not re-run Snowflake phases."""
    import threading
    import urllib.request
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

    from metadata_worker import snowflake_checkpoint as ckpt
    from metadata_worker.snowflake_extractor import run_ingest_snowflake

    monkeypatch.setenv("SNOWFLAKE_CHECKPOINT_DIR", str(tmp_path / "ckpts"))
    monkeypatch.setenv("INGESTION_API_URL", "http://127.0.0.1:1")
    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok")

    state = ckpt.load_state("sf-resume-1")
    assert state == {}
    ckpt.save_state("sf-resume-1", {
        "status": "running",
        "phases": ["tables", "columns", "constraints_ddl", "tags", "object_dependencies", "extract"],
        "progress": {"phase": "extract"},
        "warnings": [],
        "query_history": {"done": True, "fetched": 0, "limit": 1000},
    })
    ckpt.save_json("sf-resume-1", "extract.json", {
        "assets": [{"asset_key": "svc.db.sch.t", "database": "DB", "schema": "SCH", "name": "T",
                    "table_type": "BASE TABLE", "asset_type": "table", "ddl": "", "columns": []}],
        "edges": [], "column_edges": [],
    })

    class H(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_POST(self):
            length = int(self.headers.get("Content-Length") or 0)
            _ = self.rfile.read(length)
            self.send_response(202)
            self.end_headers()
            self.wfile.write(b'{"accepted":true}')

        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"status":"ok"}')

    api = ThreadingHTTPServer(("127.0.0.1", 0), H)
    threading.Thread(target=api.serve_forever, daemon=True).start()
    try:
        monkeypatch.setenv("INGESTION_API_URL", f"http://127.0.0.1:{api.server_address[1]}")
        built = {"n": 0}

        def _no_connect(cfg):
            built["n"] += 1
            raise AssertionError("Snowflake connection must not be opened on a fully extracted checkpoint")

        monkeypatch.setattr(sx, "build_connection", _no_connect)
        code, summary = run_ingest_snowflake({
            "run_id": "sf-resume-1", "service_id": "svc-id", "service_name": "svc",
            "connection_config": {"databases_include": ["DB"]},
        }, f"http://127.0.0.1:{api.server_address[1]}", "tok")
        assert code == 0, summary
        assert built["n"] == 0
        assert summary["assets"] == 1
        assert ckpt.load_state("sf-resume-1").get("status") == "completed"
    finally:
        api.shutdown()


def test_stateful_send_failure_keeps_checkpoint_for_resume(tmp_path, monkeypatch):
    """When a chunk POST fails, the run reports failure and keeps resumable state."""
    import threading
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

    from metadata_worker import snowflake_checkpoint as ckpt
    from metadata_worker.snowflake_extractor import run_ingest_snowflake

    monkeypatch.setenv("SNOWFLAKE_CHECKPOINT_DIR", str(tmp_path / "ckpts"))
    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok")

    ckpt.save_state("sf-fail-1", {
        "status": "running",
        "phases": ["tables", "columns", "constraints_ddl", "tags", "object_dependencies", "extract"],
        "progress": {"phase": "extract"},
        "warnings": [],
        "query_history": {"done": True, "fetched": 0, "limit": 1000},
    })
    ckpt.save_json("sf-fail-1", "extract.json", {
        "assets": [{"asset_key": "svc.db.sch.t", "database": "DB", "schema": "SCH", "name": "T",
                    "table_type": "BASE TABLE", "asset_type": "table", "ddl": "", "columns": []}],
        "edges": [], "column_edges": [],
    })

    class H(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_POST(self):
            length = int(self.headers.get("Content-Length") or 0)
            _ = self.rfile.read(length)
            if self.path.endswith("/progress"):
                self.send_response(202)
                self.end_headers()
                self.wfile.write(b'{"accepted":true}')
                return
            self.send_response(500)
            self.end_headers()
            self.wfile.write(b'{"error":{"message":"boom"}}')

        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"status":"ok"}')

    api = ThreadingHTTPServer(("127.0.0.1", 0), H)
    threading.Thread(target=api.serve_forever, daemon=True).start()
    try:
        url = f"http://127.0.0.1:{api.server_address[1]}"
        monkeypatch.setenv("INGESTION_API_URL", url)
        code, summary = run_ingest_snowflake({
            "run_id": "sf-fail-1", "service_id": "svc-id", "service_name": "svc",
            "connection_config": {"databases_include": ["DB"]},
        }, url, "tok")
        assert code == 1
        assert summary["error"] == "one or more chunks failed"
        st = ckpt.load_state("sf-fail-1")
        assert st["status"] == "running"
        assert st["progress"].get("send_failures") == 1
        assert "send" not in st["phases"]
    finally:
        api.shutdown()


# ---------------------------------------------------------------------------
# Fase 4E — GET_LINEAGE (opt-in) + tmp/query-history filtering
# ---------------------------------------------------------------------------

def test_is_tmp_name_filter():
    from metadata_worker.query_history_parser import _is_tmp_name

    assert _is_tmp_name("TBL_DP_F_GPS_SEC__dbt_tmp")
    assert _is_tmp_name("tbl_x_dbt_tmp")
    assert _is_tmp_name("tbl_x_tmp")
    assert _is_tmp_name("tbl_x_temp")
    assert _is_tmp_name("tbl_x_bak_20261211")
    assert not _is_tmp_name("TBL_DP_F_GPS_SEC")
    assert not _is_tmp_name("ROAD_FEATURE_FIXES_WORK")


def test_get_lineage_row_filtering():
    base = {
        "source_object_database": "ANALYTICS_DB", "source_object_schema": "SCH_BRONZE",
        "source_object_name": "STG_SHIFT_GPS", "source_object_domain": "TABLE",
        "target_object_database": "ANALYTICS_DB", "target_object_schema": "SCH_SILVER",
        "target_object_name": "TBL_DP_F_GPS_SEC", "target_object_domain": "TABLE",
        "distance": 1,
    }
    te, ce = sx._get_lineage_row_to_edge(base, service_name="snowflake_prod", db_scope={"ANALYTICS_DB"})
    assert te == {
        "source_asset_key": "snowflake_prod.analytics_db.sch_bronze.stg_shift_gps",
        "target_asset_key": "snowflake_prod.analytics_db.sch_silver.tbl_dp_f_gps_sec",
        "edge_source": "snowflake_get_lineage",
    }
    assert ce is None

    # Column-level row (both column names present).
    col = dict(base, source_column_name="LAT", target_column_name="LATITUDES")
    _, ce = sx._get_lineage_row_to_edge(col, service_name="snowflake_prod", db_scope={"ANALYTICS_DB"})
    assert ce["source_column"] == "lat" and ce["target_column"] == "latitudes"
    assert ce["edge_source"] == "snowflake_get_lineage"

    # Transitive rows (DISTANCE > 1) are not direct edges.
    assert sx._get_lineage_row_to_edge(dict(base, distance=2), service_name="snowflake_prod", db_scope={"ANALYTICS_DB"}) == (None, None)

    # Out-of-scope database dropped.
    assert sx._get_lineage_row_to_edge(dict(base, source_object_database="ENT_DEMO_DATA"), service_name="snowflake_prod", db_scope={"ANALYTICS_DB"}) == (None, None)

    # MASKED (***) target dropped.
    assert sx._get_lineage_row_to_edge(dict(base, target_object_database="***", target_object_schema="***", target_object_name="***"), service_name="snowflake_prod", db_scope={"ANALYTICS_DB"}) == (None, None)

    # Temporary target dropped.
    assert sx._get_lineage_row_to_edge(dict(base, target_object_name="TBL_DP_F_GPS_SEC__dbt_tmp"), service_name="snowflake_prod", db_scope={"ANALYTICS_DB"}) == (None, None)

    # Self edge dropped.
    same = dict(base, source_object_database=base["target_object_database"], source_object_schema=base["target_object_schema"],
                source_object_name=base["target_object_name"])
    assert sx._get_lineage_row_to_edge(same, service_name="snowflake_prod", db_scope={"ANALYTICS_DB"}) == (None, None)


def test_fetch_get_lineage_sql_shape():
    class Cap:
        description = None

        def execute(self, sql, params=None):
            self.sql = sql
            assert params is None
            self.description = [("source_object_name",)]
            self._rows = [("STG_SHIFT_GPS",)]

        def fetchall(self):
            return list(self._rows)

    cur = Cap()
    rows = sx._fetch_get_lineage(cur, "ANALYTICS_DB.SCH_BRONZE.STG_SHIFT_GPS", "TABLE", direction="UPSTREAM", max_distance=10)
    assert rows == [{"source_object_name": "STG_SHIFT_GPS"}]
    up = cur.sql.upper()
    assert "SNOWFLAKE.CORE.GET_LINEAGE(" in up
    assert "OBJECT_NAME => 'ANALYTICS_DB.SCH_BRONZE.STG_SHIFT_GPS'" in up
    assert "OBJECT_DOMAIN => 'TABLE'" in up
    assert "DIRECTION => 'UPSTREAM'" in up
    assert "MAX_DISTANCE => 10" in up


def test_extract_get_lineage_for_objects_table_and_column(monkeypatch):
    """GET_LINEAGE table + column calls, parallelism and tmp/scope filtering."""
    objects = [
        {"database": "ANALYTICS_DB", "schema": "SCH_BRONZE", "name": "STG_SHIFT_GPS", "columns": {}},
        {"database": "ANALYTICS_DB", "schema": "SCH_SILVER", "name": "TBL_DP_F_GPS_SEC", "columns": {"LAT": {}, "LON": {}}},
    ]
    row_up = {
        "source_object_database": "ANALYTICS_DB", "source_object_schema": "SCH_BRONZE", "source_object_name": "STG_SHIFT_GPS",
        "target_object_database": "ANALYTICS_DB", "target_object_schema": "SCH_SILVER", "target_object_name": "TBL_DP_F_GPS_SEC",
        "distance": 1,
    }
    row_col = dict(row_up, source_column_name="LAT", target_column_name="LATITUDES")
    calls: list[tuple[str, str, str]] = []

    class FakeCur:
        description = None
        rows: list[tuple] = []

        def execute(self, sql, params=None):
            calls.append(sql)
            if "OBJECT_DOMAIN => 'COLUMN'" in sql:
                self.description = [(c,) for c in list(row_col.keys())]
                self._rows = [tuple(row_col.values())]
            else:
                self.description = [(c,) for c in list(row_up.keys())]
                self._rows = [tuple(row_up.values())]

        def fetchall(self):
            return list(self._rows)

    class FakeConn:
        closed = False

        def cursor(self):
            return FakeCur()

        def close(self):
            self.closed = True

    cfg = {"include_get_lineage": True, "include_get_lineage_column": True, "databases_include": ["ANALYTICS_DB"]}
    t_edges, c_edges, done = sx.extract_get_lineage_for_objects(
        cfg, objects, "snowflake_prod", [], connection_factory=lambda: FakeConn(),
    )
    assert done == 2
    # Table calls: 1 per object × 2 directions = 4; column calls: 2 columns × 2 directions = 4.
    table_calls = [c for c in calls if "OBJECT_DOMAIN => 'TABLE'" in c]
    col_calls = [c for c in calls if "OBJECT_DOMAIN => 'COLUMN'" in c]
    assert len(table_calls) == 4
    assert len(col_calls) == 4
    # Table edges deduped to one distinct edge even though each object reports both directions.
    assert {(e["source_asset_key"], e["target_asset_key"]) for e in t_edges} == {
        ("snowflake_prod.analytics_db.sch_bronze.stg_shift_gps",
         "snowflake_prod.analytics_db.sch_silver.tbl_dp_f_gps_sec")
    }
    assert any(c["source_column"] == "lat" and c["target_column"] == "latitudes" for c in c_edges)

    # Column calls are skipped unless explicitly enabled; max_columns caps them.
    calls.clear()
    cfg2 = {"include_get_lineage": True, "databases_include": ["ANALYTICS_DB"]}
    t2, c2, _ = sx.extract_get_lineage_for_objects(cfg2, objects, "snowflake_prod", [], connection_factory=lambda: FakeConn())
    assert all("OBJECT_DOMAIN => 'COLUMN'" not in c for c in calls)
    assert c2 == []

    calls.clear()
    cfg3 = {"include_get_lineage": True, "include_get_lineage_column": True, "get_lineage_max_columns": 1,
            "databases_include": ["ANALYTICS_DB"]}
    warnings3: list[str] = []
    sx.extract_get_lineage_for_objects(cfg3, objects, "snowflake_prod", warnings3, connection_factory=lambda: FakeConn())
    assert len([c for c in calls if "OBJECT_DOMAIN => 'COLUMN'" in c]) == 2  # one column × two directions
    assert any("capped" in w for w in warnings3)


def test_query_history_parser_skips_tmp_target():
    from metadata_worker.query_history_parser import QueryRecord, parse_query_record

    rec = QueryRecord(
        query_id="q-tmp",
        query_text="CREATE TABLE DEV_DB.SCH.TBL_X__DBT_TMP AS SELECT ID FROM DEV_DB.SCH.SRC",
        dialect="snowflake", default_database="DEV_DB", default_schema="SCH",
    )
    assert parse_query_record(rec, default_platform="snowflake_prod") is None
    # Upstream temp table is ignored but the real query still yields lineage.
    rec2 = QueryRecord(
        query_id="q-ok",
        query_text="INSERT INTO DEV_DB.SCH.TBL_T SELECT ID FROM DEV_DB.SCH.TBL_X__DBT_TMP",
        dialect="snowflake", default_database="DEV_DB", default_schema="SCH",
    )
    lin = parse_query_record(rec2, default_platform="snowflake_prod")
    assert lin is not None
    assert lin.table_edges == []


def test_build_query_events_uses_parent_run_id():
    from metadata_worker.query_history_parser import QueryLineage, build_query_events

    lins = [QueryLineage(query_id=f"q{i}", dialect="snowflake", executed_at="2026-01-01T00:00:00Z",
                         target_asset_key=f"svc.db.sch.t{i}", target_table={"catalog": "db", "db": "sch", "name": f"t{i}"})
            for i in range(3)]
    events = build_query_events(lins, batch_size=2, run_id="sf-parent")
    assert [e["run_id"] for e in events] == ["sf-parent", "sf-parent"]


def test_get_lineage_phase_checkpointed_in_stateful_run(tmp_path, monkeypatch):
    """GET_LINEAGE runs as a checkpointed phase and resumes from the last chunk."""
    import threading
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

    from metadata_worker import snowflake_checkpoint as ckpt
    from metadata_worker.snowflake_extractor import run_ingest_snowflake

    monkeypatch.setenv("SNOWFLAKE_CHECKPOINT_DIR", str(tmp_path / "ckpts"))
    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok")
    monkeypatch.setenv("SNOWFLAKE_STATEFUL", "1")

    # Checkpoint already finished metadata; get_lineage cursor is at object index 1 of 2.
    def _obj(schema: str, name: str) -> dict:
        return {
            "database": "ANALYTICS_DB", "schema": schema, "name": name,
            "table_type": "BASE TABLE", "columns": {}, "pk": [], "fk": {}, "tags": [],
            "comment": "", "row_count": None, "bytes": None, "created_at": "", "last_altered_at": "",
            "ddl": "", "owner": "", "clustering_key": "", "retention_time": None,
        }

    objects = [
        _obj("SCH_BRONZE", "STG_SHIFT_GPS"),
        _obj("SCH_SILVER", "TBL_DP_F_GPS_SEC"),
    ]
    ckpt.save_state("sf-gl-1", {
        "status": "running",
        "phases": ["tables", "columns", "constraints_ddl", "tags", "object_dependencies"],
        "progress": {"phase": "object_dependencies"},
        "warnings": [],
        "get_lineage": {"next_index": 1},
    })
    ckpt.save_json("sf-gl-1", "objects.json", objects)
    ckpt.save_json("sf-gl-1", "deps.json", [])
    ckpt.save_json("sf-gl-1", "get_lineage.json", {
        "next_index": 1,
        "table_edges": [{
            "source_asset_key": "snowflake_prod.analytics_db.sch_bronze.stg_shift_gps",
            "target_asset_key": "snowflake_prod.analytics_db.sch_silver.tbl_dp_f_gps_sec",
            "edge_source": "snowflake_get_lineage",
        }],
        "column_edges": [],
    })

    queried: list[str] = []

    class FakeCur:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            queried.append(sql)
            if "OBJECT_SILVER" in sql or "TBL_DP_F_GPS_SEC" in sql or "ANALYTICS_DB.SCH_SILVER.TBL_DP_F_GPS_SEC" in sql:
                cols = ["source_object_database", "source_object_schema", "source_object_name",
                        "target_object_database", "target_object_schema", "target_object_name", "distance"]
                self.description = [(c,) for c in cols]
                self._rows = [("ANALYTICS_DB", "SCH_SILVER", "TBL_DP_F_GPS_SEC",
                               "ANALYTICS_DB", "SCH_GOLD", "V_GOLD_DAILY", 1)]
            else:
                self.description = None
                self._rows = []

        def fetchall(self):
            return list(self._rows)

    class FakeConn:
        def cursor(self):
            return FakeCur()

        def close(self):
            pass

    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConn())

    class H(BaseHTTPRequestHandler):
        received: list[dict] = []

        def log_message(self, *a):
            pass

        def do_POST(self):
            import json as _j
            length = int(self.headers.get("Content-Length") or 0)
            body = _j.loads(self.rfile.read(length) or b"{}")
            if not self.path.endswith("/progress"):
                H.received.append(body)
            self.send_response(202)
            self.end_headers()
            self.wfile.write(b'{"accepted":true}')

        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"status":"ok"}')

    api = ThreadingHTTPServer(("127.0.0.1", 0), H)
    threading.Thread(target=api.serve_forever, daemon=True).start()
    try:
        url = f"http://127.0.0.1:{api.server_address[1]}"
        monkeypatch.setenv("INGESTION_API_URL", url)
        code, summary = run_ingest_snowflake({
            "run_id": "sf-gl-1", "service_id": "svc-id", "service_name": "snowflake_prod",
            "connection_config": {
                "databases_include": ["ANALYTICS_DB"],
                "include_get_lineage": True,
                "include_query_history": True,
                "include_ddl": False, "include_object_tags": False,
            },
        }, url, "tok")
        assert code == 0, summary
        # Only the second object (index 1) was queried: the first was already checkpointed.
        assert queried and all("STG_SHIFT_GPS" not in q for q in queried)
        assert any("TBL_DP_F_GPS_SEC" in q for q in queried)
        # Query history runs alongside GET_LINEAGE (complementary sources).
        assert any("QUERY_HISTORY" in q for q in queried)
        st = ckpt.load_state("sf-gl-1")
        assert "get_lineage" in st["phases"]
        assert st["status"] == "completed"
        # The GET_LINEAGE edge was shipped in the snowflake facet.
        facets = [ev["metadata"]["lensadata_snowflake"] for ev in H.received if "lensadata_snowflake" in ev.get("metadata", {})]
        edges = [e for f in facets for e in f.get("edges", [])]
        assert any(e["edge_source"] == "snowflake_get_lineage" for e in edges)
        assert any(e["target_asset_key"].endswith(".sch_gold.v_gold_daily") for e in edges)
    finally:
        api.shutdown()


# ---------------------------------------------------------------------------
# Fase 4F — schema-aware query history, hash dedupe, watermark, ACCESS_HISTORY
# ---------------------------------------------------------------------------


def test_schema_aware_star_expansion_and_column_lineage():
    from metadata_worker.query_history_parser import QueryRecord, parse_query_record

    schema = {
        "DEV_DB": {
            "SCH": {
                "SRC": {"ID": "NUMBER", "NAME": "VARCHAR", "AMOUNT": "NUMBER"},
                "T": {"ID": "NUMBER", "NAME": "VARCHAR", "AMOUNT": "NUMBER"},
            }
        }
    }
    rec = QueryRecord(
        query_id="q-star",
        query_text="CREATE TABLE DEV_DB.SCH.T AS SELECT * FROM DEV_DB.SCH.SRC",
        dialect="snowflake",
        default_database="DEV_DB",
        default_schema="SCH",
    )
    lin = parse_query_record(rec, default_platform="svc", schema=schema)
    assert lin is not None
    assert lin.target_asset_key == "svc.dev_db.sch.t"
    assert {(e["source_column"], e["target_column"]) for e in lin.column_edges} == {
        ("id", "id"), ("name", "name"), ("amount", "amount")
    }
    assert lin.target_columns == ["id", "name", "amount"] or [c.lower() for c in lin.target_columns] == ["id", "name", "amount"]


def test_schema_aware_unqualified_columns_with_join_alias():
    from metadata_worker.query_history_parser import QueryRecord, parse_query_record

    schema = {
        "DB": {
            "SCH": {
                "ORDERS": {"ORDER_ID": "NUMBER", "CUSTOMER_ID": "NUMBER", "AMOUNT": "NUMBER"},
                "CUSTOMERS": {"CUSTOMER_ID": "NUMBER", "CUSTOMER_NAME": "VARCHAR"},
                "OUT": {"ORDER_ID": "NUMBER", "CUSTOMER_NAME": "VARCHAR"},
            }
        }
    }
    rec = QueryRecord(
        query_id="q-join",
        query_text=(
            "CREATE TABLE DB.SCH.OUT AS SELECT o.ORDER_ID, c.CUSTOMER_NAME "
            "FROM DB.SCH.ORDERS o JOIN DB.SCH.CUSTOMERS c ON o.CUSTOMER_ID = c.CUSTOMER_ID"
        ),
        dialect="snowflake", default_database="DB", default_schema="SCH",
    )
    lin = parse_query_record(rec, default_platform="svc", schema=schema)
    assert lin is not None
    pairs = {(e["source_column"], e["target_column"]) for e in lin.column_edges}
    assert ("order_id", "order_id") in pairs
    assert ("customer_name", "customer_name") in pairs


def test_query_history_hash_dedupe_parses_shape_once():
    rows = []
    for i in range(5):
        rows.append({
            "query_id": f"q{i}",
            "query_text": f"INSERT INTO DEV_DB.SCH.T SELECT ID FROM DEV_DB.SCH.SRC WHERE ID = {i}",
            "query_parameterized_hash": "hash-shape-1",
            "start_time": f"2026-12-30T0{i}:00:00Z",
            "database_name": "DEV_DB", "schema_name": "SCH",
        })
    rows.append({
        "query_id": "q-other",
        "query_text": "INSERT INTO DEV_DB.SCH.T2 SELECT ID FROM DEV_DB.SCH.SRC",
        "query_parameterized_hash": "hash-shape-2",
        "start_time": "2026-12-30T06:00:00Z",
        "database_name": "DEV_DB", "schema_name": "SCH",
    })
    lins = sx.parse_query_history_rows(rows, "svc", workers=1)
    # Only one lineage per parameterized hash shape.
    assert len(lins) == 2
    assert {l.query_id for l in lins} == {"q4", "q-other"}


def test_query_history_includes_update_and_create_view_types():
    from metadata_worker.query_history_parser import QueryRecord, parse_query_record

    rec = QueryRecord(
        query_id="q-upd",
        query_text="UPDATE DEV_DB.SCH.T SET NAME = SRC.NAME FROM DEV_DB.SCH.SRC WHERE T.ID = SRC.ID",
        dialect="snowflake", default_database="DEV_DB", default_schema="SCH",
    )
    lin = parse_query_record(rec, default_platform="svc")
    assert lin is not None
    assert lin.target_asset_key == "svc.dev_db.sch.t"
    assert any(e["source_column"] == "name" and e["target_column"] == "NAME" for e in lin.column_edges) or \
        any(e["source_column"] == "name" and e["target_column"].lower() == "name" for e in lin.column_edges)


def test_incremental_watermark_advances_and_limits_lookback():
    from datetime import datetime, timedelta, timezone

    now = datetime(2026, 12, 30, 12, 0, tzinfo=timezone.utc)
    wm = (now - timedelta(hours=2)).strftime("%Y-%m-%dT%H:%M:%SZ")
    start = sx.effective_history_start(now, 24, True, wm)
    assert start == now - timedelta(hours=2)
    # Without watermark -> full lookback.
    assert sx.effective_history_start(now, 24, True, None) == now - timedelta(hours=24)
    # Incremental off: a watermark newer than the lookback start resumes from it
    # (so a truncated run continues on the next Run instead of re-reading the
    # oldest rows); a watermark older than the lookback is ignored.
    assert sx.effective_history_start(now, 24, False, wm) == now - timedelta(hours=2)
    old_wm = (now - timedelta(hours=48)).strftime("%Y-%m-%dT%H:%M:%SZ")
    assert sx.effective_history_start(now, 24, False, old_wm) == now - timedelta(hours=24)
    # Incremental on honors an older-than-lookback watermark (backlog resume).
    assert sx.effective_history_start(now, 24, True, old_wm) == now - timedelta(hours=48)
    wins = sx.windows_between(start, now, 6)
    assert wins[0][0] == start and wins[-1][1] == now


def test_fetch_access_history_sql_and_parse_native_edges():
    class Cap:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            self.sql = sql
            assert params is None and "%s" not in sql
            self.description = [(c,) for c in ["query_id", "query_start_time", "direct_objects_accessed", "base_objects_accessed", "objects_modified"]]
            self._rows = []

        def fetchall(self):
            return list(self._rows)

    cur = Cap()
    from datetime import datetime, timezone
    now = datetime(2026, 12, 30, 12, 0, tzinfo=timezone.utc)
    sx.fetch_access_history_rows(cur, ["DEV_DB"], window_start=now, window_end=now, limit=10)
    up = cur.sql.upper()
    assert "SNOWFLAKE.ACCOUNT_USAGE.ACCESS_HISTORY" in up
    assert "ARRAY_SIZE(OBJECTS_MODIFIED) > 0" in up
    assert "ORDER BY QUERY_START_TIME ASC, QUERY_ID ASC LIMIT 10" in up

    rows = [{
        "query_id": "q1",
        "query_start_time": "2026-12-30T10:00:00Z",
        "direct_objects_accessed": [
            {"objectName": "DEV_DB.SCH_BRONZE.STG_X", "columns": [{"columnName": "LAT"}, {"columnName": "LON"}]},
        ],
        "base_objects_accessed": [],
        "objects_modified": [
            {"objectName": "DEV_DB.SCH_SILVER.TBL_X", "columns": [{"columnName": "LAT"}]},
        ],
    }]
    table_edges, col_edges = sx.parse_access_history_rows(rows, "snowflake_prod", db_scope={"DEV_DB"})
    assert table_edges == [{
        "source_asset_key": "snowflake_prod.dev_db.sch_bronze.stg_x",
        "target_asset_key": "snowflake_prod.dev_db.sch_silver.tbl_x",
        "edge_source": "snowflake_access_history",
    }]
    assert col_edges == [{
        "source_asset_key": "snowflake_prod.dev_db.sch_bronze.stg_x",
        "source_column": "lat",
        "target_asset_key": "snowflake_prod.dev_db.sch_silver.tbl_x",
        "target_column": "lat",
        "transform": "Native",
        "edge_source": "snowflake_access_history",
    }]
    # Out-of-scope / tmp targets are dropped.
    bad = [{
        "direct_objects_accessed": [{"objectName": "OTHER_DB.S.SRC", "columns": [{"columnName": "X"}]}],
        "objects_modified": [{"objectName": "OTHER_DB.S.T__dbt_tmp", "columns": [{"columnName": "X"}]}],
    }]
    assert sx.parse_access_history_rows(bad, "svc", db_scope={"DEV_DB"}) == ([], [])


def test_query_history_sql_prefilter_and_shape_dedupe():
    """Prefilter drops INSERT/UPDATE without SELECT; SQL QUALIFY dedupes shapes."""
    class Cap:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            self.sql = sql
            assert params is None and "%s" not in sql
            self.description = [(c,) for c in ["query_id", "query_text", "query_type", "start_time", "database_name", "schema_name", "query_parameterized_hash"]]
            self._rows = []

        def fetchall(self):
            return list(self._rows)

    from datetime import datetime, timezone
    now = datetime(2026, 12, 30, 12, 0, tzinfo=timezone.utc)
    cur = Cap()
    sx.fetch_query_history_rows(cur, ["DEV_DB"], window_start=now, window_end=now, limit=10)
    sql = cur.sql.upper()
    # COPY/UNLOAD excluded by default; prefilter keeps SELECT-bearing queries + MERGE + views.
    assert "COPY" not in sql and "UNLOAD" not in sql
    assert "QUERY_TEXT ILIKE '%SELECT%'" in sql
    assert "QUERY_TYPE = 'MERGE'" in sql
    # Shape dedupe in Snowflake.
    assert "QUALIFY ROW_NUMBER() OVER (PARTITION BY COALESCE(QUERY_PARAMETERIZED_HASH, QUERY_ID)" in sql
    assert "ORDER BY START_TIME DESC, QUERY_ID DESC) = 1" in sql

    # Opt-in COPY/UNLOAD and disable prefilter/dedupe.
    cur2 = Cap()
    sx.fetch_query_history_rows(
        cur2, ["DEV_DB"], window_start=now, window_end=now, limit=10,
        include_copy_unload=True, prefilter=False, dedupe_sql=False,
    )
    sql2 = cur2.sql.upper()
    assert "'COPY'" in sql2 and "'UNLOAD'" in sql2
    assert "ILIKE '%SELECT%'" not in sql2
    assert "QUALIFY" not in sql2


def test_qh_settings_prefilter_and_copy_toggles():
    s = sx._qh_settings({})
    assert s["include_copy_unload"] is False
    assert s["dedupe_sql"] is True
    assert s["prefilter_sql"] is True
    s2 = sx._qh_settings({"query_history_include_copy_unload": True, "query_history_dedupe_sql": False})
    assert s2["include_copy_unload"] is True
    assert s2["dedupe_sql"] is False


def test_fetch_access_history_edges_pushdown_sql_and_filtering():
    """SQL pushdown joins INFORMATION_SCHEMA.TABLES and flattens directSources + baseSources."""
    from datetime import datetime, timezone

    class Cap:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            self.sql = sql
            assert params is None and "%s" not in sql
            self.description = [(c,) for c in ["src_obj", "src_col", "tgt_obj", "tgt_col"]]
            self._rows = [
                ("ANALYTICS_DB.SCH_BRONZE.STG_A", "ID", "ANALYTICS_DB.SCH_SILVER.TBL_A", "ID"),
                ("ANALYTICS_DB.SCH_BRONZE.STG_A", "AMT", "ANALYTICS_DB.SCH_SILVER.TBL_A", "TOTAL_AMT"),
                # Duplicate should dedupe cleanly
                ("ANALYTICS_DB.SCH_BRONZE.STG_A", "ID", "ANALYTICS_DB.SCH_SILVER.TBL_A", "ID"),
                # Tmp / masked / self-loop rows must be filtered out
                ("ANALYTICS_DB.SCH_BRONZE.STG_A__DBT_TMP", "ID", "ANALYTICS_DB.SCH_SILVER.TBL_A", "ID"),
                ("ANALYTICS_DB.SCH_BRONZE.STG_A", "***", "ANALYTICS_DB.SCH_SILVER.TBL_A", "ID"),
                ("ANALYTICS_DB.SCH_SILVER.TBL_A", "ID", "ANALYTICS_DB.SCH_SILVER.TBL_A", "ID"),
            ]

        def fetchall(self):
            return list(self._rows)

    cur = Cap()
    ws = datetime(2026, 11, 30, 0, 0, tzinfo=timezone.utc)
    we = datetime(2026, 12, 30, 0, 0, tzinfo=timezone.utc)
    t_edges, c_edges = sx.fetch_access_history_edges_pushdown(
        cur, ["ANALYTICS_DB"], window_start=ws, window_end=we, service_name="snowflake_prod"
    )
    up = cur.sql.upper()
    assert "LATERAL FLATTEN" in up
    assert "DIRECTSOURCES" in up and "BASESOURCES" in up
    assert "SNOWFLAKE.ACCOUNT_USAGE.TABLES" in up
    assert "'ANALYTICS_DB'" in up
    assert "SELECT DISTINCT" in up
    assert t_edges == [{
        "source_asset_key": "snowflake_prod.analytics_db.sch_bronze.stg_a",
        "target_asset_key": "snowflake_prod.analytics_db.sch_silver.tbl_a",
        "edge_source": "snowflake_access_history",
    }]
    assert len(c_edges) == 2
    assert {(e["source_column"], e["target_column"], e["transform"], e["edge_source"]) for e in c_edges} == {
        ("id", "id", "Native", "snowflake_access_history"),
        ("amt", "total_amt", "Native", "snowflake_access_history"),
    }


def test_stateful_run_merges_and_ships_access_history_pushdown_edges(tmp_path, monkeypatch):
    """Regression: ACCESS_HISTORY pushdown edges must be checkpointed AND shipped in events."""
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
    import threading
    from metadata_worker import snowflake_checkpoint as ckpt

    monkeypatch.setenv("SNOWFLAKE_CHECKPOINT_DIR", str(tmp_path / "ckpts"))
    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok")
    monkeypatch.setenv("SNOWFLAKE_STATEFUL", "1")

    objects = [
        {
            "database": "ANALYTICS_DB", "schema": "SCH_BRONZE", "name": "STG_SRC",
            "table_type": "BASE TABLE", "columns": {"id": {"name": "id", "data_type": "NUMBER", "ordinal_position": 1, "is_nullable": False, "default_value": None, "comment": ""}}, "pk": [], "fk": {}, "tags": [],
            "comment": "", "row_count": None, "bytes": None, "created_at": "", "last_altered_at": "",
            "ddl": "", "owner": "", "clustering_key": "", "retention_time": None,
        },
        {
            "database": "ANALYTICS_DB", "schema": "SCH_SILVER", "name": "TBL_TGT",
            "table_type": "BASE TABLE", "columns": {"id": {"name": "id", "data_type": "NUMBER", "ordinal_position": 1, "is_nullable": False, "default_value": None, "comment": ""}}, "pk": [], "fk": {}, "tags": [],
            "comment": "", "row_count": None, "bytes": None, "created_at": "", "last_altered_at": "",
            "ddl": "", "owner": "", "clustering_key": "", "retention_time": None,
        },
    ]
    ckpt.save_state("sf-ah-1", {
        "status": "running",
        "phases": ["tables", "columns", "constraints_ddl", "tags", "object_dependencies"],
        "progress": {"phase": "object_dependencies"},
        "warnings": [],
    })
    ckpt.save_json("sf-ah-1", "objects.json", objects)
    ckpt.save_json("sf-ah-1", "deps.json", [])

    class FakeCur:
        description = None
        _rows: list[tuple] = []

        def execute(self, sql, params=None):
            if "ACCESS_HISTORY" in sql.upper():
                self.description = [(c,) for c in ["src_obj", "src_col", "tgt_obj", "tgt_col"]]
                self._rows = [
                    ("ANALYTICS_DB.SCH_BRONZE.STG_SRC", "ID", "ANALYTICS_DB.SCH_SILVER.TBL_TGT", "ID"),
                ]
            else:
                self.description = None
                self._rows = []

        def fetchall(self):
            return list(self._rows)

    class FakeConn:
        def cursor(self):
            return FakeCur()

        def close(self):
            pass

    monkeypatch.setattr(sx, "build_connection", lambda cfg: FakeConn())

    received: list[dict] = []

    class H(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def do_POST(self):
            import json as _j
            length = int(self.headers.get("Content-Length") or 0)
            body = _j.loads(self.rfile.read(length) or b"{}")
            if not self.path.endswith("/progress") and not self.path.endswith("/logs"):
                received.append(body)
            self.send_response(202)
            self.end_headers()
            self.wfile.write(b'{"accepted":true}')

        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"status":"ok"}')

    api = ThreadingHTTPServer(("127.0.0.1", 0), H)
    threading.Thread(target=api.serve_forever, daemon=True).start()
    try:
        url = f"http://127.0.0.1:{api.server_address[1]}"
        code, summary = sx.run_ingest_snowflake({
            "run_id": "sf-ah-1", "service_id": "svc-id", "service_name": "snowflake_prod",
            "connection_config": {
                "databases_include": ["ANALYTICS_DB"],
                "include_access_history": True,
                "include_query_history": False,
                "include_ddl": False, "include_object_tags": False,
            },
        }, url, "tok")
        assert code == 0, summary
        assert summary["edges"] >= 1 and summary["column_edges"] >= 1
        ah_ckpt = ckpt.load_json("sf-ah-1", "access_history.json", {})
        assert len(ah_ckpt.get("table_edges") or []) == 1
        assert len(ah_ckpt.get("column_edges") or []) == 1
        facets = [ev["metadata"]["lensadata_snowflake"] for ev in received if "lensadata_snowflake" in ev.get("metadata", {})]
        all_edges = [e for f in facets for e in f.get("edges", [])]
        all_col_edges = [c for f in facets for c in f.get("column_edges", [])]
        assert any(e["edge_source"] == "snowflake_access_history" for e in all_edges)
        assert any(c["edge_source"] == "snowflake_access_history" and c["source_column"] == "id" for c in all_col_edges)
    finally:
        api.shutdown()


def test_sql_lineage_subset_schema_and_huge_sql_guard():
    from metadata_worker.sql_lineage import (
        MAX_SQL_CHARS_FOR_COLUMN_LINEAGE,
        _parse,
        _subset_schema,
        extract_column_edges,
    )

    big_schema = {
        "DB": {
            "SCH": {f"TBL_{i}": {"COL_A": "VARCHAR", "COL_B": "NUMBER"} for i in range(500)}
        }
    }
    parsed = _parse("SELECT a.COL_A, b.COL_B FROM DB.SCH.TBL_1 a JOIN DB.SCH.TBL_2 b ON a.COL_A = b.COL_A", "snowflake")
    assert parsed is not None
    mini = _subset_schema(parsed, big_schema)
    assert set(mini["DB"]["SCH"].keys()) == {"TBL_1", "TBL_2"}

    # Oversized SQL safely returns [] instead of hanging sqlglot.
    huge_sql = "SELECT " + ", ".join(f"c{i}" for i in range(20_000)) + " FROM DB.SCH.TBL_1"
    assert len(huge_sql) > MAX_SQL_CHARS_FOR_COLUMN_LINEAGE
    assert extract_column_edges(huge_sql, {"unique_id": "t", "columns": [{"name": "c0"}]}, lambda _: None, dialect="snowflake", schema=big_schema) == []


def test_parse_query_history_rows_parallel_pool_with_initializer():
    """Parallel ProcessPoolExecutor uses initializer (no per-task schema pickling)."""
    schema = {
        "DEV_DB": {
            "SCH": {
                "SRC": {"ID": "NUMBER", "VAL": "VARCHAR"},
                "TGT": {"ID": "NUMBER", "VAL": "VARCHAR"},
            }
        }
    }
    rows = [
        {
            "query_id": f"qp-{i}",
            "query_text": f"CREATE TABLE DEV_DB.SCH.TGT_{i} AS SELECT * FROM DEV_DB.SCH.SRC",
            "query_parameterized_hash": f"h-{i}",
            "start_time": f"2026-12-30T00:{i:02d}:00Z",
            "database_name": "DEV_DB", "schema_name": "SCH",
        }
        for i in range(12)
    ]
    lins = sx.parse_query_history_rows(rows, "svc", workers=2, schema=schema)
    assert len(lins) == 12
    assert all(len(l.column_edges) == 2 for l in lins)


def test_chunk_summary_edges_respects_max_items_caps():
    col_edges = [
        {
            "source_asset_key": "s.d.sc.a", "source_column": f"c{i}",
            "target_asset_key": "s.d.sc.b", "target_column": f"c{i}",
            "transform": "Native", "edge_source": "snowflake_access_history",
        }
        for i in range(6000)
    ]
    groups = sx._chunk_summary_edges([], col_edges, facet_budget=50_000_000, max_col_edges=5000)
    assert len(groups) == 2
    assert len(groups[0]["column_edges"]) == 5000
    assert len(groups[1]["column_edges"]) == 1000


def test_build_snowflake_lineage_drops_inaccessible_object_dependency_stubs():
    """OBJECT_DEPENDENCIES edges pointing to dropped/inaccessible objects in a
    scanned DB must be dropped so ghost stub assets (0 columns) are not created."""
    assets = [
        {
            "asset_key": "snowflake_prod.analytics_db.sch_silver.tbl_a",
            "database": "ANALYTICS_DB", "schema": "SCH_SILVER", "name": "TBL_A",
            "table_type": "BASE TABLE", "ddl": "", "columns": [],
        },
        {
            "asset_key": "snowflake_prod.analytics_db.sch_gold.vw_b",
            "database": "ANALYTICS_DB", "schema": "SCH_GOLD", "name": "VW_B",
            "table_type": "VIEW", "ddl": "", "columns": [],
        },
    ]
    dep_edges = [
        # Valid edge between two accessible objects in scanned DB -> kept
        {
            "source_asset_key": "snowflake_prod.analytics_db.sch_silver.tbl_a",
            "target_asset_key": "snowflake_prod.analytics_db.sch_gold.vw_b",
            "edge_source": "snowflake_dependency",
        },
        # Ghost target in same scanned DB not present in INFORMATION_SCHEMA.TABLES -> dropped
        {
            "source_asset_key": "snowflake_prod.analytics_db.sch_silver.tbl_a",
            "target_asset_key": "snowflake_prod.analytics_db.sch_data_marketplace_poc.v_quality",
            "edge_source": "snowflake_dependency",
        },
    ]
    edges, _ = sx.build_snowflake_lineage(assets, "snowflake_prod", dep_edges, [])
    assert len(edges) == 1
    assert edges[0]["target_asset_key"].endswith(".sch_gold.vw_b")


def test_attach_tags_includes_column_tags_and_account_usage_multi_tags():
    from metadata_worker.snowflake.catalog import _attach_tags

    # 1) INFORMATION_SCHEMA UNION ALL returns both table-level and direct/classified column-level tags
    objs = [{
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_DP_F_GPS_SEC",
        "account_usage_only": False,
        "tags": [],
    }]
    executed: list[str] = []

    def union_handler(sql: str):
        executed.append(sql)
        if "TAG_REFERENCES_ALL_COLUMNS" in sql:
            return [
                ("CERTIFICATION_STATUS", "TO BE REVIEWED", "SCHEMA", None),
                ("DATA_DOMAIN", "Equipment & Haulage Operations", "TABLE", None),
                ("PRIVACY_CATEGORY", "QUASI_IDENTIFIER", "COLUMN", "LATITUDES"),
                ("SEMANTIC_CATEGORY", "LATITUDE", "COLUMN", "LATITUDES"),
            ], ["tag_name", "tag_value", "level", "column_name"]
        return [], []

    warnings: list[str] = []
    _attach_tags(FakeCursor(union_handler), {"include_object_tags": True}, objs, warnings)
    assert not warnings
    assert any("TAG_REFERENCES_ALL_COLUMNS" in q for q in executed)
    assert len(objs[0]["tags"]) == 4
    by_name = {(t["tag_name"], t["column_name"]): t for t in objs[0]["tags"]}
    assert by_name[("DATA_DOMAIN", "")]["tag_value"] == "Equipment & Haulage Operations"
    assert by_name[("PRIVACY_CATEGORY", "LATITUDES")]["level"] == "COLUMN"
    assert by_name[("SEMANTIC_CATEGORY", "LATITUDES")]["tag_value"] == "LATITUDE"

    # 2) ACCOUNT_USAGE fallback preserves ALL multiple tags per table + expands SCHEMA-level inherited tags
    objs_fb = [{
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_DP_F_GPS_SEC",
        "account_usage_only": False,
        "tags": [],
    }]

    def fallback_handler(sql: str):
        up = sql.upper()
        if "INFORMATION_SCHEMA.TAG_REFERENCES" in up:
            raise RuntimeError("No direct INFORMATION_SCHEMA access")
        if "ACCOUNT_USAGE.TAG_REFERENCES" in up:
            return [
                ("DATA_CRITICALITY", "MEDIUM", "DEV_ENT_AMMAN_DATA", None, "SCH_SILVER", "SCHEMA", None, "MANUAL"),
                ("DATA_DOMAIN", "Equipment & Haulage Operations", "DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_DP_F_GPS_SEC", "TABLE", None, "MANUAL"),
                ("DATA_LAYER", "SILVER", "DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_DP_F_GPS_SEC", "TABLE", None, "MANUAL"),
                ("PRIVACY_CATEGORY", "QUASI_IDENTIFIER", "DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_DP_F_GPS_SEC", "COLUMN", "LATITUDES", "CLASSIFIED"),
            ], ["tag_name", "tag_value", "object_database", "object_schema", "object_name", "domain", "column_name", "apply_method"]
        return [], []

    warnings_fb: list[str] = []
    _attach_tags(FakeCursor(fallback_handler), {"include_object_tags": True}, objs_fb, warnings_fb)
    assert not warnings_fb
    assert len(objs_fb[0]["tags"]) == 4
    fb_names = {(t["tag_name"], t["column_name"]) for t in objs_fb[0]["tags"]}
    assert fb_names == {
        ("DATA_CRITICALITY", ""),
        ("DATA_DOMAIN", ""),
        ("DATA_LAYER", ""),
        ("PRIVACY_CATEGORY", "LATITUDES"),
    }
