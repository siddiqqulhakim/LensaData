"""Unit tests for Milestone 0 — Semantic Views, Policies Applied, Grants, Secure Views."""

from __future__ import annotations

import json
import os
from pathlib import Path
from typing import Any

import jsonschema

from metadata_worker.snowflake_extractor import (
    _attach_ddl,
    _attach_grants,
    _attach_policies,
    _extract_semantic_views,
    build_assets_from_objects,
    build_snowflake_events,
    parse_describe_semantic_view,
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


def test_parse_describe_semantic_view_and_extract_edges():
    desc_rows = [
        {"object_kind": "TABLE", "object_name": "haul", "parent_entity": "", "property": "BASE_TABLE_NAME", "property_value": '"DEV_ENT_AMMAN_DATA"."SCH_GOLD"."TBL_HAUL"'},
        {"object_kind": "TABLE", "object_name": "haul", "parent_entity": "", "property": "PRIMARY_KEY", "property_value": '["HAUL_ID"]'},
        {"object_kind": "DIMENSION", "object_name": "site_name", "parent_entity": "haul", "property": "EXPRESSION", "property_value": "haul.SITE"},
        {"object_kind": "DIMENSION", "object_name": "site_name", "parent_entity": "haul", "property": "DATA_TYPE", "property_value": "VARCHAR"},
        {"object_kind": "FACT", "object_name": "payload_tonnes", "parent_entity": "haul", "property": "EXPRESSION", "property_value": "haul.TONNES"},
        {"object_kind": "METRIC", "object_name": "total_tonnes", "parent_entity": "haul", "property": "EXPRESSION", "property_value": "SUM(haul.payload_tonnes)"},
        {"object_kind": "RELATIONSHIP", "object_name": "haul_to_site", "parent_entity": "haul", "property": "REF_TABLE_NAME", "property_value": "dim_site"},
    ]
    parsed = parse_describe_semantic_view(
        desc_rows, service_name="amman_snowflake", default_db="DEV_ENT_AMMAN_DATA", default_schema="SCH_GOLD"
    )
    assert len(parsed["logical_tables"]) == 1
    assert parsed["logical_tables"][0]["base_table"] == "dev_ent_amman_data.sch_gold.tbl_haul"
    assert parsed["source_tables"] == ["amman_snowflake.dev_ent_amman_data.sch_gold.tbl_haul"]
    assert len(parsed["dimensions"]) == 1
    assert len(parsed["facts"]) == 1
    assert len(parsed["metrics"]) == 1
    assert len(parsed["relationships"]) == 1

    cur = FakeCursor([
        ("SHOW SEMANTIC VIEWS", (["schema_name", "name", "owner", "comment", "created_on"], [
            ("SCH_GOLD", "SV_HAUL_KPI", "RL_OWNER", "Haulage semantic view", "2026-01-01T00:00:00Z"),
            ("SCH_GOLD", "SV_TEMP__DBT_TMP", "RL_OWNER", "temp", "2026-01-01T00:00:00Z"),
        ])),
        ("DESCRIBE SEMANTIC VIEW", (
            ["object_kind", "object_name", "parent_entity", "property", "property_value"],
            [(r["object_kind"], r["object_name"], r["parent_entity"], r["property"], r["property_value"]) for r in desc_rows],
        )),
        ("GET_DDL", (["ddl"], [("CREATE SEMANTIC VIEW SV_HAUL_KPI ...",)])),
    ])
    warnings: list[str] = []
    objs, edges = _extract_semantic_views(
        cur,
        {"databases_include": ["DEV_ENT_AMMAN_DATA"], "include_semantic_views": True, "include_ddl": True},
        "amman_snowflake",
        warnings,
    )
    assert len(objs) == 1
    assert objs[0]["asset_type"] == "semantic_view"
    assert objs[0]["table_type"] == "SEMANTIC VIEW"
    assert "SITE_NAME" in objs[0]["columns"]
    assert objs[0]["columns"]["TOTAL_TONNES"]["meta"]["semantic_role"] == "metric"
    assert edges == [{
        "source_asset_key": "amman_snowflake.dev_ent_amman_data.sch_gold.tbl_haul",
        "target_asset_key": "amman_snowflake.dev_ent_amman_data.sch_gold.sv_haul_kpi",
        "edge_source": "snowflake_semantic_view",
    }]


def test_semantic_views_graceful_warning_on_error():
    cur = FakeCursor([("SHOW SEMANTIC VIEWS", RuntimeError("Syntax error: SEMANTIC VIEWS unsupported"))])
    warnings: list[str] = []
    objs, edges = _extract_semantic_views(
        cur,
        {"databases_include": ["DEV_ENT_AMMAN_DATA"], "include_semantic_views": True},
        "amman_snowflake",
        warnings,
    )
    assert objs == []
    assert edges == []
    assert len(warnings) == 1
    assert "SEMANTIC VIEWS unavailable" in warnings[0]


def test_attach_policies_account_usage_and_fallback():
    obj = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_EMP",
        "table_type": "BASE TABLE",
        "columns": {"AH_NAME": {"name": "AH_NAME", "ordinal_position": 1, "data_type": "VARCHAR", "is_nullable": True, "default_value": "", "comment": ""}},
        "pk": [], "fk": {}, "tags": [], "policies": [], "grants": [],
    }
    cur = FakeCursor([
        ("ACCOUNT_USAGE.POLICY_REFERENCES", (
            [
                "policy_db", "policy_schema", "policy_name", "policy_kind", "policy_status",
                "ref_database_name", "ref_schema_name", "ref_entity_name", "ref_entity_domain",
                "ref_column_name", "ref_arg_column_names", "tag_database", "tag_schema", "tag_name",
            ],
            [
                ("DEV_ENT_AMMAN_DATA", "SCH_GOVERNANCE", "MP_MASK_PII_NAME", "MASKING_POLICY", "ACTIVE",
                 "DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_EMP", "TABLE", "AH_NAME", '["AH_NAME"]',
                 "DEV_ENT_AMMAN_DATA", "SCH_GOVERNANCE", "TAG_PII"),
                ("DEV_ENT_AMMAN_DATA", "SCH_GOVERNANCE", "RAP_BY_SITE", "ROW_ACCESS_POLICY", "ACTIVE",
                 "DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_EMP", "TABLE", None, '["SITE"]',
                 None, None, None),
            ],
        )),
    ])
    warnings: list[str] = []
    ok = _attach_policies(cur, {"include_policies": True}, [obj], warnings)
    assert ok is True
    assert len(obj["policies"]) == 2
    assert obj["columns"]["AH_NAME"]["is_masked"] is True
    # Ensure no %s parameters were passed alongside SQL.
    assert all(p is None for _, p in cur.executed)

    # Fallback when ACCOUNT_USAGE fails
    obj2 = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_EMP",
        "table_type": "BASE TABLE",
        "columns": {"AH_NAME": {"name": "AH_NAME", "ordinal_position": 1, "data_type": "VARCHAR", "is_nullable": True, "default_value": "", "comment": ""}},
        "pk": [], "fk": {}, "tags": [], "policies": [], "grants": [],
    }
    cur_fb = FakeCursor([
        ("ACCOUNT_USAGE.POLICY_REFERENCES", RuntimeError("Insufficient privileges")),
        ("INFORMATION_SCHEMA.POLICY_REFERENCES", (
            ["policy_db", "policy_schema", "policy_name", "policy_kind", "policy_status",
             "ref_column_name", "ref_arg_column_names", "tag_database", "tag_schema", "tag_name"],
            [("DEV_ENT_AMMAN_DATA", "SCH_GOVERNANCE", "MP_MASK_PII_NAME", "MASKING_POLICY", "ACTIVE",
              "AH_NAME", '["AH_NAME"]', None, None, None)],
        )),
    ])
    warnings_fb: list[str] = []
    ok_fb = _attach_policies(cur_fb, {"include_policies": True}, [obj2], warnings_fb)
    assert ok_fb is True
    assert len(obj2["policies"]) == 1
    assert obj2["columns"]["AH_NAME"]["is_masked"] is True
    assert any("fallback" in w.lower() for w in warnings_fb)


def test_attach_grants_dedupe_and_graceful_warning():
    obj = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_EMP",
        "table_type": "BASE TABLE",
        "columns": {}, "pk": [], "fk": {}, "tags": [], "policies": [], "grants": [],
    }
    cur = FakeCursor([
        ("GRANTS_TO_ROLES", (
            ["table_catalog", "table_schema", "name", "granted_on", "privilege", "grantee_name", "granted_to", "grant_option", "granted_by"],
            [
                ("DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_EMP", "TABLE", "SELECT", "RL_READER", "ROLE", False, "SECURITYADMIN"),
                ("DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_EMP", "TABLE", "SELECT", "RL_READER", "ROLE", False, "SECURITYADMIN"),
                ("DEV_ENT_AMMAN_DATA", "SCH_SILVER", "TBL_EMP", "TABLE", "OWNERSHIP", "RL_OWNER", "ROLE", True, "SYSADMIN"),
            ],
        )),
    ])
    warnings: list[str] = []
    ok = _attach_grants(cur, {"include_grants": True}, [obj], warnings)
    assert ok is True
    assert len(obj["grants"]) == 2
    assert all(p is None for _, p in cur.executed)


def test_secure_view_ddl_restricted_warning():
    obj = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_GOLD",
        "name": "VW_SEC_EXECUTIVE_SUMMARY",
        "table_type": "VIEW",
        "is_secure": True,
        "columns": {}, "pk": [], "fk": {}, "tags": [], "policies": [], "grants": [],
    }
    cur = FakeCursor([("GET_DDL", RuntimeError("View definition unavailable for secure view"))])
    warnings: list[str] = []
    _attach_ddl(cur, {"include_ddl": True}, [obj], warnings)
    assert obj["ddl"] == ""
    assert obj["is_secure"] is True
    assert len(warnings) == 1
    assert "secure view" in warnings[0].lower()
    assert "OBJECT_DEPENDENCIES" in warnings[0]


def test_chunking_large_grants_and_policies_validates_schema():
    validator = _load_validator()
    obj = {
        "database": "DEV_ENT_AMMAN_DATA",
        "schema": "SCH_SILVER",
        "name": "TBL_HEAVY_SEC",
        "table_type": "BASE TABLE",
        "is_secure": False,
        "row_count": 100,
        "bytes": 2048,
        "created_at": "2026-01-01T00:00:00Z",
        "last_altered_at": "2026-01-02T00:00:00Z",
        "comment": "table with many grants",
        "owner": "RL_OWNER",
        "clustering_key": "",
        "retention_time": 1,
        "ddl": "CREATE TABLE TBL_HEAVY_SEC (id INT);",
        "columns": {
            "ID": {"name": "ID", "ordinal_position": 1, "data_type": "NUMBER", "is_nullable": False, "default_value": "", "comment": "", "is_masked": True},
        },
        "pk": ["ID"], "fk": {}, "tags": [],
        "policies": [
            {
                "policy_name": f"MP_POL_{i}",
                "policy_db": "DEV_ENT_AMMAN_DATA",
                "policy_schema": "SCH_GOVERNANCE",
                "policy_fqn": f"dev_ent_amman_data.sch_governance.mp_pol_{i}",
                "policy_kind": "MASKING_POLICY",
                "ref_column_name": "id",
                "ref_arg_column_names": ["id"],
                "tag_db": None, "tag_schema": None, "tag_name": None, "tag_value": None,
                "policy_status": "ACTIVE",
            }
            for i in range(40)
        ],
        "grants": [
            {
                "grantee_name": f"RL_USER_{i}",
                "grantee_type": "ROLE",
                "privilege": "SELECT",
                "grant_option": False,
                "granted_by": "SYSADMIN",
            }
            for i in range(120)
        ],
        "semantic_view": None,
    }
    assets = build_assets_from_objects([obj], "amman_snowflake", policies_included=True, grants_included=True)
    events = build_snowflake_events(
        assets,
        run_id="sf-m0-chunk-test",
        service_id="00000000-0000-0000-0000-000000000001",
        service_name="amman_snowflake",
        scope={"databases": ["DEV_ENT_AMMAN_DATA"], "schemas": [], "include_views": True},
        chunk_bytes=8000,
        policies_included=True,
        grants_included=True,
        edges=[{
            "source_asset_key": "amman_snowflake.dev_ent_amman_data.sch_silver.tbl_heavy_sec",
            "target_asset_key": "amman_snowflake.dev_ent_amman_data.sch_gold.sv_kpi",
            "edge_source": "snowflake_semantic_view",
        }],
    )
    assert len(events) > 1
    for ev in events:
        validator.validate(ev)
        raw = json.dumps(ev, ensure_ascii=False).encode("utf-8")
        assert len(raw) < 750_000
    assert events[-1]["metadata"]["lensadata_snowflake"]["finalize"] is True
    assert events[-1]["metadata"]["lensadata_snowflake"]["policies_included"] is True
    assert events[-1]["metadata"]["lensadata_snowflake"]["grants_included"] is True
