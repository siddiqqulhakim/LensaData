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
    assert sx.build_fqn("Amman_Snowflake", "DEV_DB", "SCH_X", "TBL_Y") == "amman_snowflake.dev_db.sch_x.tbl_y"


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
    assets, warnings = sx.extract_metadata(cfg, "Amman_Snowflake")
    keys = {a["asset_key"] for a in assets}
    # VW_X excluded by wildcard; TBL_MERGE + DT_DAILY remain.
    assert keys == {
        "amman_snowflake.test_db.sch_a.tbl_merge",
        "amman_snowflake.test_db.sch_gold.dt_daily",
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

def test_internal_test_and_ingest_snowflake_endpoints(monkeypatch):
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
            if not self.path.endswith("/logs"):
                received.append(payload)
            self.send_response(202)
            self.end_headers()
            self.wfile.write(b'{"accepted":true,"assets_upserted":3}')

    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok-sf")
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

        status, body = post("/internal/ingest-snowflake", {
            "run_id": "sf-run-1", "service_id": "svc-id", "service_name": "svc", "connection_config": cfg,
        }, "tok-sf")
        assert status == 200, body
        assert body["ok"] is True and body["assets"] == 3
        assert len(received) >= 1
        facet = received[-1]["metadata"]["lensadata_snowflake"]
        assert received[-1]["run_id"] == "sf-run-1"
        assert facet["finalize"] is True
        assert facet["service_id"] == "svc-id"
    finally:
        worker.shutdown()
        api_server.shutdown()

# ---------------------------------------------------------------------------
# Fase 4B — DDL lineage (sqlglot), OBJECT_DEPENDENCIES, query history, chunking
# ---------------------------------------------------------------------------

DT_DDL = """CREATE OR REPLACE DYNAMIC TABLE DEV_ENT_AMMAN_DATA.SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK
TARGET_LAG = '1 minute'
WAREHOUSE = WH_OPS_XS
AS
SELECT
    h.TRUCK_NAME AS truck_name,
    h.TONS AS total_tonnes,
    f.FUEL_LITERS AS fuel_liters
FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL h
JOIN DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_FUEL_VOLUME f
  ON h.TRUCK_ID = f.TRUCK_ID
"""

VIEW_DDL = """CREATE OR REPLACE VIEW DEV_ENT_AMMAN_DATA.SCH_GOLD.VW_TRUCK_360 AS
SELECT t.TRUCK_NAME AS truck_name, t.TOTAL_TONNES AS total_tonnes
FROM DEV_ENT_AMMAN_DATA.SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK t
"""

MV_DDL = """CREATE OR REPLACE MATERIALIZED VIEW DEV_ENT_AMMAN_DATA.SCH_GOLD.MV_FLEET_STATUS_CURRENT
AS
SELECT s.TRUCK_NAME AS truck_name
FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_FLEET_STATUS s
"""


def _asset_for_ddl(name: str, schema: str, ddl: str, table_type: str, columns: list[str], database: str = "DEV_ENT_AMMAN_DATA"):
    key = sx.build_fqn("amman_snowflake", database, schema, name)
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
    edges, col_edges = sx.extract_ddl_lineage(asset, "amman_snowflake", warnings)
    pairs = {(e["source_asset_key"], e["target_asset_key"]) for e in edges}
    assert pairs == {
        ("amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_f_operation_haul", asset["asset_key"]),
        ("amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_f_fuel_volume", asset["asset_key"]),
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
    edges, col_edges = sx.extract_ddl_lineage(view_asset, "amman_snowflake", [])
    assert {(e["source_asset_key"], e["target_asset_key"]) for e in edges} == {
        ("amman_snowflake.dev_ent_amman_data.sch_gold.dt_fuel_efficiency_by_truck", view_asset["asset_key"]),
    }
    assert ("truck_name", "truck_name") in {(c["source_column"], c["target_column"]) for c in col_edges}

    mv_asset = _asset_for_ddl("MV_FLEET_STATUS_CURRENT", "SCH_GOLD", MV_DDL, "MATERIALIZED VIEW", ["TRUCK_NAME"])
    edges2, col_edges2 = sx.extract_ddl_lineage(mv_asset, "amman_snowflake", [])
    assert {(e["source_asset_key"], e["target_asset_key"]) for e in edges2} == {
        ("amman_snowflake.dev_ent_amman_data.sch_silver.tbl_fleet_status", mv_asset["asset_key"]),
    }
    assert ("truck_name", "truck_name") in {(c["source_column"], c["target_column"]) for c in col_edges2}


def test_extract_ddl_lineage_invalid_sql_non_fatal():
    bad = _asset_for_ddl("VW_BROKEN", "SCH_GOLD", "CREATE VIEW X AS SELECT FROM WHERE ???", "VIEW", ["A"])
    warnings: list[str] = []
    edges, col_edges = sx.extract_ddl_lineage(bad, "amman_snowflake", warnings)
    assert edges == [] and col_edges == []

    no_body = _asset_for_ddl("VW_NOBODY", "SCH_GOLD", "CREATE VIEW X AS", "VIEW", ["A"])
    edges2, col_edges2 = sx.extract_ddl_lineage(no_body, "amman_snowflake", warnings)
    assert edges2 == [] and col_edges2 == []

    table_asset = _asset_for_ddl("TBL_BASE", "SCH_SILVER", "CREATE TABLE T (A NUMBER)", "BASE TABLE", ["A"])
    assert sx.extract_ddl_lineage(table_asset, "amman_snowflake", warnings) == ([], [])


def test_extract_object_dependencies_secure_view():
    rows = [
        ("DEV_ENT_AMMAN_DATA", "SCH_GOLD", "DT_FUEL_EFFICIENCY_BY_TRUCK", "DYNAMIC TABLE",
         "DEV_ENT_AMMAN_DATA", "SCH_MART", "VW_SEC_EXECUTIVE_SUMMARY", "VIEW"),
        ("DEV_ENT_AMMAN_DATA", "SCH_GOLD", "DT_FUEL_EFFICIENCY_BY_TRUCK", "DYNAMIC TABLE",
         "DEV_ENT_AMMAN_DATA", "SCH_GOLD", "VW_TRUCK_360", "VIEW"),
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
    edges = sx.extract_object_dependencies(DepCursor(), "amman_snowflake", ["DEV_ENT_AMMAN_DATA"], warnings)
    assert warnings == []
    targets = {(e["source_asset_key"], e["target_asset_key"], e["edge_source"]) for e in edges}
    assert (
        "amman_snowflake.dev_ent_amman_data.sch_gold.dt_fuel_efficiency_by_truck",
        "amman_snowflake.dev_ent_amman_data.sch_mart.vw_sec_executive_summary",
        "snowflake_dependency",
    ) in targets

    class ErrCursor:
        description = None

        def execute(self, sql, params=None):
            raise RuntimeError("Insufficient privileges")

    warnings2: list[str] = []
    assert sx.extract_object_dependencies(ErrCursor(), "amman_snowflake", ["DEV_ENT_AMMAN_DATA"], warnings2) == []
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
    lineages = sx.extract_query_history_lineage(QhCursor(), {"databases_include": ["DEV_DB"]}, "amman_snowflake", warnings)
    assert len(lineages) == 1
    lin = lineages[0]
    assert lin.target_asset_key == "amman_snowflake.dev_db.sch.t"
    assert lin.table_edges == [{"source_asset_key": "amman_snowflake.dev_db.sch.src", "target_asset_key": "amman_snowflake.dev_db.sch.t"}]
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


DYNAMIC_CTE_DDL = """create or replace dynamic table DEV_ENT_AMMAN_DATA.SCH_GOLD.DT_FUEL_EFFICIENCY_BY_TRUCK(
\tSHIFT_DATE,
\tTRUCK_NAME,
\tTOTAL_TONNES
) target_lag = '30 minutes' refresh_mode = AUTO initialize = ON_CREATE warehouse = WH_TRANSFORM_S
 COMMENT='Dynamic Table'
 as
WITH haul AS (
    SELECT SHIFT_DATE, TRUCK_NAME, SUM(TONS) AS TOTAL_TONS
    FROM DEV_ENT_AMMAN_DATA.SCH_SILVER.TBL_DP_F_OPERATION_HAUL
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
    edges, col_edges = sx.extract_ddl_lineage(asset, "amman_snowflake", warnings)
    assert {(e["source_asset_key"], e["target_asset_key"]) for e in edges} == {
        ("amman_snowflake.dev_ent_amman_data.sch_silver.tbl_dp_f_operation_haul", asset["asset_key"]),
    }
    assert warnings == []
    pairs = {(c["source_column"], c["target_column"]) for c in col_edges}
    assert ("truck_name", "truck_name") in pairs
    assert ("tons", "total_tonnes") in pairs


def test_extract_object_dependencies_filters_scope_and_invalid_identifiers():
    rows = [
        # in-scope valid
        ("DEV_ENT_AMMAN_DATA", "SCH_GOLD", "DT_FUEL_EFFICIENCY_BY_TRUCK", "DYNAMIC TABLE",
         "DEV_ENT_AMMAN_DATA", "SCH_GOLD", "VW_SEC_EXECUTIVE_SUMMARY", "VIEW"),
        # out-of-scope database
        ("SNOWFLAKE", "ACCOUNT_USAGE", "TASK_VERSIONS", "TABLE",
         "DEV_ENT_AMMAN_DATA", "SCH_UTILITY", "OPS_SNOW_DOMAIN_TASKS", "VIEW"),
        # internal system-named object (invalid identifier)
        ("DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_DP_F_OPERATION_HAUL", "TABLE",
         "DEV_ENT_AMMAN_DATA", "SCH_SILVER", "/3734315245\\/1050\\IDX_MV_", "MATERIALIZED VIEW"),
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
    edges = sx.extract_object_dependencies(Cur(), "amman_snowflake", ["DEV_ENT_AMMAN_DATA"], warnings)
    assert [(e["source_asset_key"], e["target_asset_key"]) for e in edges] == [
        ("amman_snowflake.dev_ent_amman_data.sch_gold.dt_fuel_efficiency_by_truck",
         "amman_snowflake.dev_ent_amman_data.sch_gold.vw_sec_executive_summary"),
    ]
