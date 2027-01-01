"""Unit tests for the Microsoft Power BI ingestion extractor, M-lineage parser, and orchestrator."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import httpx
from jsonschema import Draft202012Validator

from metadata_worker.powerbi.auth import diagnose_powerbi_error
from metadata_worker.powerbi.common import build_pbi_asset_key, matches_workspace_filters, slugify_segment
from metadata_worker.powerbi.extractor import build_powerbi_events, extract_powerbi_catalog
from metadata_worker.powerbi.m_lineage import parse_m_expression_lineage
from metadata_worker.powerbi.orchestrator import run_ingest_powerbi, test_connection as check_pbi_connection


def _load_validator() -> Draft202012Validator:
    candidates = [
        Path("/app/ingestion-schema.json"),
        Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json",
    ]
    for p in candidates:
        if p.exists():
            return Draft202012Validator(json.loads(p.read_text(encoding="utf-8")))
    raise FileNotFoundError("ingestion-schema.json not found")


def test_slugify_and_workspace_filters() -> None:
    assert slugify_segment("Finance & Ops (Prod)!") == "finance_ops_prod"
    assert build_pbi_asset_key("powerbi_prod", "Finance Ops", "report", "Monthly P&L") == (
        "powerbi_prod.finance_ops.report.monthly_p_l"
    )
    assert matches_workspace_filters("Finance Analytics", "ws-1", ["finance*"], [])
    assert not matches_workspace_filters("Sandbox Dev", "ws-2", [], ["sandbox*"])
    assert matches_workspace_filters("Mining Ops", "ws-3", ["ws-3"], [])


def test_diagnose_service_principal_admin_switch() -> None:
    msg = diagnose_powerbi_error(401, error_info="ServicePrincipalIsNotAllowedByTenantAdminSwitch")
    assert "ServicePrincipalIsNotAllowedByTenantAdminSwitch" in msg
    assert "Admin Portal" in msg
    assert "read-only admin APIs" in msg


def test_m_lineage_snowflake_navigation_and_native_query() -> None:
    m_nav = '''
    let
        Source = Snowflake.Databases("org-prod.snowflakecomputing.com", "BI_WH"),
        ANALYTICS_Database = Source{[Name="ANALYTICS",Kind="Database"]}[Data],
        MART_Schema = ANALYTICS_Database{[Name="MART",Kind="Schema"]}[Data],
        FCT_SALES_Table = MART_Schema{[Name="FCT_SALES",Kind="Table"]}[Data]
    in
        FCT_SALES_Table
    '''
    refs = parse_m_expression_lineage(m_nav)
    assert len(refs) == 1
    assert refs[0].platform == "snowflake"
    assert refs[0].to_asset_key("snowflake_prod") == "snowflake_prod.analytics.mart.fct_sales"

    m_sql = '''
    let
        Source = Snowflake.Databases("org-prod.snowflakecomputing.com", "BI_WH"),
        Query = Value.NativeQuery(Source, "SELECT a.id, b.amt FROM ANALYTICS.MART.DIM_CUSTOMER a JOIN ANALYTICS.MART.FCT_ORDERS b ON a.id = b.cust_id")
    in
        Query
    '''
    sql_refs = {r.to_asset_key("snowflake_prod") for r in parse_m_expression_lineage(m_sql)}
    assert sql_refs == {
        "snowflake_prod.analytics.mart.dim_customer",
        "snowflake_prod.analytics.mart.fct_orders",
    }


def test_m_lineage_postgres_schema_item() -> None:
    m_pg = '''
    let
        Source = PostgreSQL.Database("pg.internal:5432", "erp_db"),
        public_orders = Source{[Schema="public",Item="orders"]}[Data]
    in
        public_orders
    '''
    refs = parse_m_expression_lineage(m_pg)
    assert len(refs) == 1
    assert refs[0].to_asset_key() == "postgres.erp_db.public.orders"


def test_extract_scanner_payload_and_validate_schema() -> None:
    workspaces = [
        {
            "id": "ws-fin-001",
            "name": "Finance Analytics",
            "type": "Workspace",
            "dataflows": [
                {
                    "objectId": "df-001",
                    "name": "Clean Revenue",
                    "description": "Standardized revenue staging",
                    "configuredBy": "bi_owner@example.com",
                    "modifiedDateTime": "2026-12-30T08:00:00Z",
                }
            ],
            "datasets": [
                {
                    "id": "ds-001",
                    "name": "Executive Sales Model",
                    "description": "Core semantic model for executive sales reporting",
                    "configuredBy": "bi_owner@example.com",
                    "createdDate": "2026-12-01T00:00:00Z",
                    "targetStorageMode": "Abf",
                    "endorsementDetails": {"endorsement": "Certified"},
                    "datasourceUsages": [{"datasourceInstanceId": "dsi-sf-1"}],
                    "upstreamDataflows": [{"targetDataflowId": "df-001"}],
                    "tables": [
                        {
                            "name": "Sales",
                            "storageMode": "Import",
                            "source": [
                                {
                                    "expression": (
                                        'let Source = Snowflake.Databases("org.snowflakecomputing.com","WH"), '
                                        'DB = Source{[Name="ANALYTICS",Kind="Database"]}[Data], '
                                        'SC = DB{[Name="MART",Kind="Schema"]}[Data], '
                                        'T = SC{[Name="FCT_SALES",Kind="Table"]}[Data] in T'
                                    )
                                }
                            ],
                            "columns": [
                                {"name": "OrderDate", "dataType": "DateTime", "description": "Order date"},
                                {"name": "CustomerEmail", "dataType": "String"},
                            ],
                            "measures": [
                                {
                                    "name": "Total Revenue",
                                    "expression": "SUM(Sales[Amount])",
                                    "description": "Gross revenue measure",
                                }
                            ],
                        },
                        {"name": "LocalDateTable_1234", "columns": [{"name": "Date", "dataType": "DateTime"}]},
                    ],
                }
            ],
            "reports": [
                {
                    "id": "rpt-001",
                    "name": "Monthly Revenue Report",
                    "datasetId": "ds-001",
                    "reportType": "PowerBIReport",
                    "webUrl": "https://app.powerbi.com/groups/ws-fin-001/reports/rpt-001",
                    "pages": [{"displayName": "Overview"}, {"displayName": "By Region"}],
                    "endorsementDetails": {"endorsement": "Promoted"},
                }
            ],
            "dashboards": [
                {
                    "id": "db-001",
                    "displayName": "CEO KPI Dashboard",
                    "tiles": [{"id": "t-1", "title": "Revenue", "reportId": "rpt-001", "datasetId": "ds-001"}],
                }
            ],
        }
    ]
    datasources = [
        {
            "datasourceId": "dsi-sf-1",
            "datasourceType": "Snowflake",
            "connectionDetails": {"server": "org.snowflakecomputing.com", "database": "ANALYTICS"},
        }
    ]

    assets, edges, scope_ws, warnings = extract_powerbi_catalog(
        workspaces,
        datasources,
        service_name="powerbi_prod",
        cfg={"target_service_name": "snowflake_prod"},
    )
    assert not warnings
    assert scope_ws == ["finance_analytics"]
    by_type = {a["asset_type"]: a for a in assets}
    assert set(by_type.keys()) == {"dataflow", "dataset", "report", "dashboard"}

    ds_asset = by_type["dataset"]
    col_names = [c["name"] for c in ds_asset["columns"]]
    assert "Sales.OrderDate" in col_names
    assert "Sales.[Total Revenue]" in col_names
    assert all("LocalDateTable_" not in c for c in col_names)
    assert "SUM(Sales[Amount])" in ds_asset["ddl"]

    edge_tuples = {(e["source_asset_key"], e["target_asset_key"], e["edge_source"]) for e in edges}
    assert (
        "snowflake_prod.analytics.mart.fct_sales",
        "powerbi_prod.finance_analytics.dataset.executive_sales_model",
        "powerbi_datasource",
    ) in edge_tuples
    assert (
        "powerbi_prod.finance_analytics.dataflow.clean_revenue",
        "powerbi_prod.finance_analytics.dataset.executive_sales_model",
        "powerbi_lineage",
    ) in edge_tuples
    assert (
        "powerbi_prod.finance_analytics.dataset.executive_sales_model",
        "powerbi_prod.finance_analytics.report.monthly_revenue_report",
        "powerbi_lineage",
    ) in edge_tuples
    assert (
        "powerbi_prod.finance_analytics.report.monthly_revenue_report",
        "powerbi_prod.finance_analytics.dashboard.ceo_kpi_dashboard",
        "powerbi_lineage",
    ) in edge_tuples

    events = build_powerbi_events(
        run_id="pbi-test-001",
        event_time="2026-12-31T12:00:00Z",
        service_id="11111111-1111-1111-1111-111111111111",
        service_name="powerbi_prod",
        assets=assets,
        edges=edges,
        scope_workspaces=scope_ws,
        warnings=warnings,
    )
    assert len(events) == 1
    validator = _load_validator()
    for ev in events:
        validator.validate(ev)


def test_orchestrator_fallback_to_workspace_api(monkeypatch) -> None:
    posted_events: list[dict[str, Any]] = []

    class _FakeTokenProvider:
        def __init__(self, *args: Any, **kwargs: Any) -> None:
            self.claims = {"tid": "t-1", "appid": "c-1", "idtyp": "app"}

        def get_token(self, force_refresh: bool = False) -> str:
            return "fake.jwt.token"

        def close(self) -> None:
            pass

    class _FakePBIClient:
        def __init__(self, *args: Any, **kwargs: Any) -> None:
            pass

        def __enter__(self) -> _FakePBIClient:
            return self

        def __exit__(self, *_exc: Any) -> None:
            pass

        def list_modified_workspaces(self, **_kw: Any) -> list[dict[str, Any]]:
            from metadata_worker.powerbi.client import PowerBIAPIError

            raise PowerBIAPIError(401, "Admin switch off", error_info="ServicePrincipalIsNotAllowedByTenantAdminSwitch")

        def list_groups(self) -> list[dict[str, Any]]:
            return [{"id": "ws-1", "name": "Ops BI", "type": "Workspace"}]

        def list_group_datasets(self, _gid: str) -> list[dict[str, Any]]:
            return [{"id": "ds-1", "name": "Ops Dataset"}]

        def list_dataset_datasources(self, _gid: str, _dsid: str) -> list[dict[str, Any]]:
            return []

        def list_group_reports(self, _gid: str) -> list[dict[str, Any]]:
            return [{"id": "rpt-1", "name": "Ops Report", "datasetId": "ds-1"}]

        def list_report_pages(self, _gid: str, _rid: str) -> list[dict[str, Any]]:
            return [{"displayName": "Page 1"}]

        def list_group_dashboards(self, _gid: str) -> list[dict[str, Any]]:
            return []

        def list_group_dataflows(self, _gid: str) -> list[dict[str, Any]]:
            return []

    class _FakeIngestionClient:
        def __init__(self, *args: Any, **kwargs: Any) -> None:
            pass

        def __enter__(self) -> _FakeIngestionClient:
            return self

        def __exit__(self, *_exc: Any) -> None:
            pass

        def send_raw_event(self, payload: dict[str, Any]) -> httpx.Response:
            posted_events.append(payload)
            return httpx.Response(202, json={"accepted": True})

    import metadata_worker.powerbi.orchestrator as orch

    monkeypatch.setattr(orch, "_build_token_provider", lambda _cfg: _FakeTokenProvider())
    monkeypatch.setattr(orch, "PowerBIClient", _FakePBIClient)
    monkeypatch.setattr(orch, "IngestionClient", _FakeIngestionClient)
    monkeypatch.setattr(orch, "_report_progress", lambda *a, **kw: None)

    test_res = check_pbi_connection({"tenant_id": "t-1", "client_id": "c-1", "client_secret": "s-1", "api_mode": "auto"})
    assert test_res["ok"] is True
    assert test_res["capabilities"]["oauth_token_ok"] is True
    assert test_res["capabilities"]["scanner_api_accessible"] is False
    assert test_res["capabilities"]["workspace_api_accessible"] is True
    assert test_res["capabilities"]["workspaces_found"] == ["Ops BI"]

    code, summary = run_ingest_powerbi(
        {
            "run_id": "pbi-run-fallback-1",
            "service_id": "11111111-1111-1111-1111-111111111111",
            "service_name": "pbi_ops",
            "connection_config": {"tenant_id": "t-1", "client_id": "c-1", "client_secret": "s-1", "api_mode": "auto"},
        },
        api_url="http://api:8080",
        token="tok",
        validator=_load_validator(),
    )
    assert code == 0
    assert summary["api_mode"] == "workspace"
    assert summary["assets"] == 2
    assert summary["edges"] == 1
    assert len(summary["warnings"]) == 1
    assert len(posted_events) == 1
