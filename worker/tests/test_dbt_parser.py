"""Tests for the dbt parser, chunking, and missing-artifact handling."""

from __future__ import annotations

import json
import shutil
from pathlib import Path

import pytest
from jsonschema import Draft202012Validator

from metadata_worker.dbt_parser import (
    build_events,
    canonical_asset_key,
    parse_dbt_target,
    resolve_domain,
)

FIXTURE_DIR = Path(__file__).resolve().parent / "fixtures" / "dbt_target"
REPO_ROOT = Path(__file__).resolve().parents[2]


def _schema_path() -> Path:
    import os

    env_path = os.environ.get("INGESTION_SCHEMA_PATH")
    if env_path and Path(env_path).is_file():
        return Path(env_path)
    for candidate in (REPO_ROOT / "api" / "ingestion-schema.json", Path("/app/ingestion-schema.json")):
        if candidate.is_file():
            return candidate
    raise FileNotFoundError("ingestion-schema.json not found")


@pytest.fixture(scope="module")
def validator() -> Draft202012Validator:
    schema = json.loads(_schema_path().read_text(encoding="utf-8"))
    Draft202012Validator.check_schema(schema)
    return Draft202012Validator(schema)


def test_canonical_asset_key_lowercase() -> None:
    assert canonical_asset_key("SnowFlake", "DB", "Sch", "Tbl") == "snowflake.db.sch.tbl"


def test_parse_fixture_assets_and_edges() -> None:
    models, run_id, column_edges = parse_dbt_target(FIXTURE_DIR)
    assert run_id == "dbt-fixture-invocation-1a"
    keys = {m.asset_key: m for m in models}
    assert len(keys) == 4
    assert keys["snowflake.lensa_warehouse.raw.raw_orders"].asset_type == "source"
    assert keys["snowflake.lensa_warehouse.raw.country_codes"].asset_type == "seed"
    assert keys["snowflake.lensa_warehouse.staging.stg_orders"].asset_type == "model"
    assert keys["snowflake.lensa_warehouse.mart.fct_orders"].asset_type == "model"

    # lineage: stg_orders depends on source + seed; fct_orders depends on stg + seed
    assert set(keys["snowflake.lensa_warehouse.staging.stg_orders"].depends_on) == {
        "snowflake.lensa_warehouse.raw.raw_orders",
        "snowflake.lensa_warehouse.raw.country_codes",
    }
    assert set(keys["snowflake.lensa_warehouse.mart.fct_orders"].depends_on) == {
        "snowflake.lensa_warehouse.staging.stg_orders",
        "snowflake.lensa_warehouse.raw.country_codes",
    }

    # columns: physical type from catalog.json, description from manifest.json
    stg = keys["snowflake.lensa_warehouse.staging.stg_orders"]
    cols = {c["name"]: c for c in stg.columns}
    assert cols["order_id"]["data_type"] == "NUMBER"
    assert cols["order_id"]["description"] == "Primary key of the order."
    # order_date description is null in manifest -> falls back to catalog comment
    assert cols["order_date"]["description"] == "Order timestamp."

    # run status from run_results.json
    assert stg.run_status is not None and stg.run_status["status"] == "error"
    assert "does not exist" in stg.run_status["message"]
    fct = keys["snowflake.lensa_warehouse.mart.fct_orders"]
    assert fct.run_status is not None and fct.run_status["status"] == "success"
    assert fct.run_status["duration_ms"] == 1250.0


def test_domain_resolution() -> None:
    assert resolve_domain({"lensadata_domain": "mining"}, []) == "mining"
    assert resolve_domain({}, ["MINING"]) == "mining"
    # No hardcoded allow-list: new dynamic domains pass through, backend resolves them.
    assert resolve_domain({"lensadata_domain": "Finance_New"}, []) == "finance_new"
    assert resolve_domain({}, ["not-a-domain"]) == "not-a-domain"
    assert resolve_domain({}, []) == "default"


def test_events_validate_against_schema(validator: Draft202012Validator) -> None:
    models, run_id, column_edges = parse_dbt_target(FIXTURE_DIR)
    events = build_events(models, run_id, event_time="2026-12-28T00:00:00Z")
    assert len(events) >= 1
    for ev in events:
        validator.validate(ev)
        facet = ev["metadata"]["lensadata_dbt"]
        assert facet["batch_total"] == len(events)
    assert events[-1]["metadata"]["lensadata_dbt"]["is_final"] is True
    assert events[0]["metadata"]["lensadata_dbt"]["is_final"] is (len(events) == 1)


def test_parse_without_catalog_and_run_results(tmp_path: Path) -> None:
    shutil.copy(FIXTURE_DIR / "manifest.json", tmp_path / "manifest.json")
    models, run_id, _ = parse_dbt_target(tmp_path)
    assert run_id == "dbt-fixture-invocation-1a"
    assert len(models) == 4
    fct = next(m for m in models if m.asset_key.endswith("fct_orders"))
    assert fct.run_status is None
    # description still comes from manifest; data_type empty without catalog
    assert fct.columns[0]["data_type"] == ""
    events = build_events(models, run_id, event_time="2026-12-28T00:00:00Z")
    validator = Draft202012Validator(json.loads(_schema_path().read_text(encoding="utf-8")))
    for ev in events:
        validator.validate(ev)


def test_missing_manifest_raises(tmp_path: Path) -> None:
    with pytest.raises(FileNotFoundError):
        parse_dbt_target(tmp_path)


def test_chunking_respects_count_and_byte_limits() -> None:
    models, run_id, column_edges = parse_dbt_target(FIXTURE_DIR)
    # Force 2-asset chunks -> 2 events for 4 assets, each below the API's 1 MiB limit.
    events = build_events(models, run_id, event_time="2026-12-28T00:00:00Z", chunk_bytes=10_000_000, chunk_assets=2)
    assert len(events) == 2
    assert [len(ev["metadata"]["lensadata_dbt"]["assets"]) for ev in events] == [2, 2]
    for ev in events:
        assert len(json.dumps(ev).encode("utf-8")) < 1_000_000
        assert ev["metadata"]["lensadata_dbt"]["batch_total"] == 2
    assert [ev["metadata"]["lensadata_dbt"]["batch_index"] for ev in events] == [0, 1]
    assert [ev["metadata"]["lensadata_dbt"]["is_final"] for ev in events] == [False, True]

    # Force tiny byte limit -> each asset placed in its own event batch.
    tiny_events = build_events(models, run_id, event_time="2026-12-28T00:00:00Z", chunk_bytes=10, chunk_assets=200)
    assert len(tiny_events) == len(models)
    assert all(len(ev["metadata"]["lensadata_dbt"]["assets"]) == 1 for ev in tiny_events)


def test_quality_assertions_chunked_under_body_limit() -> None:
    models, run_id, column_edges = parse_dbt_target(FIXTURE_DIR)
    # Simulate a large dbt test suite (e.g. >1000 tests) that would exceed 1 MiB in one event.
    synthetic_assertions = [
        {
            "asset_key": "snowflake.lensa_warehouse.mart.fct_orders",
            "column_name": f"col_{i}",
            "assertion_type": "custom",
            "name": f"assertion_{i}_" + "x" * 40,
            "config": {"dbt_unique_id": f"test.pkg.assertion_{i}"},
            "status": "pass",
            "last_result": {"message": ""},
            "last_run_at": "2026-12-28T00:00:00Z",
        }
        for i in range(1500)
    ]
    events = build_events(
        models,
        run_id,
        event_time="2026-12-28T00:00:00Z",
        column_edges=column_edges,
        quality_assertions=synthetic_assertions,
    )
    assert len(events) > 1
    for ev in events:
        assert len(json.dumps(ev).encode("utf-8")) < 1_000_000
        facet = ev["metadata"]["lensadata_dbt"]
        assert facet["batch_total"] == len(events)
    assert [ev["metadata"]["lensadata_dbt"]["batch_index"] for ev in events] == list(range(len(events)))
    assert [ev["metadata"]["lensadata_dbt"]["is_final"] for ev in events] == [False] * (len(events) - 1) + [True]
    assert sum(len(ev["metadata"]["lensadata_dbt"].get("quality_assertions", [])) for ev in events) == len(synthetic_assertions)
    assert sum(len(ev["metadata"]["lensadata_dbt"].get("column_edges", [])) for ev in events) == len(column_edges)
    validator = Draft202012Validator(json.loads(_schema_path().read_text(encoding="utf-8")))
    for ev in events:
        validator.validate(ev)


def test_column_edges_from_compiled_sql() -> None:
    models, run_id, col_edges = parse_dbt_target(FIXTURE_DIR)
    targets = {(e["target_asset_key"].split(".")[-1], e["target_column"]): e for e in col_edges}
    # stg_orders.order_id comes from raw_orders.order_id via CTE
    e = targets[("stg_orders", "order_id")]
    assert e["source_asset_key"].endswith(".raw_orders") and e["source_column"] == "order_id"
    assert e["transform"] == "Direct"
    # stg_orders.order_date from raw_orders.order_date
    assert targets[("stg_orders", "order_date")]["source_asset_key"].endswith(".raw_orders")
    # fct_orders.country_name from country_codes.country_name (join alias c)
    assert targets[("fct_orders", "country_name")]["source_asset_key"].endswith(".country_codes")
    # fct_orders.order_amount expression reads stg_orders.order_id
    assert targets[("fct_orders", "order_amount")]["source_asset_key"].endswith(".stg_orders")
    assert targets[("fct_orders", "order_amount")]["source_column"] == "order_id"


def test_column_edges_absent_without_compiled_sql(tmp_path: Path) -> None:
    shutil.copy(FIXTURE_DIR / "manifest.json", tmp_path / "manifest.json")
    # Remove compiled_code from the copy.
    manifest = json.loads((tmp_path / "manifest.json").read_text(encoding="utf-8"))
    for node in manifest["nodes"].values():
        node.pop("compiled_code", None)
    (tmp_path / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    _, _, col_edges = parse_dbt_target(tmp_path)
    assert col_edges == []


def test_column_edges_compiled_file_fallback(tmp_path: Path) -> None:
    # manifest without compiled_code but target/compiled/<package>/<original_file_path> present.
    manifest = json.loads((FIXTURE_DIR / "manifest.json").read_text(encoding="utf-8"))
    for node in manifest["nodes"].values():
        node.pop("compiled_code", None)
    (tmp_path / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    compiled_dir = tmp_path / "compiled" / "lensa_fixture" / "models" / "staging"
    compiled_dir.mkdir(parents=True)
    (compiled_dir / "stg_orders.sql").write_text(
        "select order_id, order_date, country_code from LENSA_WAREHOUSE.RAW.raw_orders",
        encoding="utf-8",
    )
    for node in manifest["nodes"].values():
        if node["unique_id"] == "model.lensa_fixture.stg_orders":
            node["original_file_path"] = "models/staging/stg_orders.sql"
    (tmp_path / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    _, _, col_edges = parse_dbt_target(tmp_path)
    assert any(e["target_column"] == "order_id" and e["source_column"] == "order_id" for e in col_edges)


def test_build_events_includes_column_edges() -> None:
    models, run_id, col_edges = parse_dbt_target(FIXTURE_DIR)
    events = build_events(models, run_id, event_time="2026-12-28T00:00:00Z", column_edges=col_edges)
    total = sum(len(ev["metadata"]["lensadata_dbt"].get("column_edges", [])) for ev in events)
    assert total == len(col_edges)
    validator = Draft202012Validator(json.loads(_schema_path().read_text(encoding="utf-8")))
    for ev in events:
        validator.validate(ev)


def test_sqlglot_cte_alias_join_union_subquery() -> None:
    from metadata_worker.sql_lineage import extract_column_edges, extract_table_edges

    upstream = {
        "orders": {"unique_id": "m.orders", "asset_key": "db.sch.orders", "name": "orders", "columns": [{"name": "order_id"}, {"name": "customer_id"}]},
        "customers": {"unique_id": "m.customers", "asset_key": "db.sch.customers", "name": "customers", "columns": [{"name": "customer_id"}, {"name": "customer_name"}]},
        "legacy": {"unique_id": "m.legacy", "asset_key": "db.sch.legacy", "name": "legacy", "columns": [{"name": "order_id"}, {"name": "customer_id"}]},
    }
    def resolve(name):
        return upstream.get(str(name).lower())

    # CTE + alias + join
    sql = """
    with o as (select order_id, customer_id from db.sch.orders)
    select o.order_id, c.customer_name
    from o
    join db.sch.customers c on o.customer_id = c.customer_id
    """
    self_asset = {"unique_id": "m.out", "asset_key": "db.sch.out", "name": "out", "columns": [{"name": "order_id"}, {"name": "customer_name"}]}
    cols = {(e["fromColumn"].lower(), e["toColumn"], e["fromAsset"]["asset_key"]) for e in extract_column_edges(sql, self_asset, resolve, dialect="snowflake")}
    assert ("order_id", "order_id", "db.sch.orders") in cols
    assert ("customer_name", "customer_name", "db.sch.customers") in cols

    # UNION + subquery in FROM
    sql2 = """
    select x.order_id from (
      select order_id from db.sch.orders
      union all
      select order_id from db.sch.legacy
    ) x
    """
    self2 = {"unique_id": "m.u", "asset_key": "db.sch.u", "name": "u", "columns": [{"name": "order_id"}]}
    edges2 = extract_column_edges(sql2, self2, resolve, dialect="snowflake")
    assert {e["fromAsset"]["asset_key"] for e in edges2} == {"db.sch.orders", "db.sch.legacy"}


def test_topological_order_upstream_first() -> None:
    from metadata_worker.dbt_parser import topological_order

    models, _, _ = parse_dbt_target(FIXTURE_DIR)
    ordered = [m.asset_key.split(".")[-1] for m in topological_order(models)]
    assert ordered.index("raw_orders") < ordered.index("stg_orders") < ordered.index("fct_orders")


def test_query_history_parser() -> None:
    import json as _json
    from pathlib import Path

    from metadata_worker.query_history_parser import build_query_events, parse_query_history

    fixture = Path(__file__).resolve().parent / "fixtures" / "query_history.jsonl"
    lineages = parse_query_history(fixture)
    assert len(lineages) == 3
    ctas = next(x for x in lineages if x.query_id == "q-ctas-1")
    assert ctas.target_asset_key == "snowflake.analytics.mart.fct_orders"
    assert {e["source_asset_key"].split(".")[-1] for e in ctas.table_edges} == {"raw_orders", "country_codes"}
    assert any(e["source_column"] == "country_name" and e["target_column"] == "country_name" for e in ctas.column_edges)
    merge = next(x for x in lineages if x.query_id == "q-merge-1")
    assert merge.target_asset_key == "snowflake.analytics.mart.dim_equipment"
    assert any(e["source_asset_key"].split(".")[-1] == "equipment" for e in merge.table_edges)

    events = build_query_events(lineages)
    schema = _json.loads(_schema_path().read_text(encoding="utf-8"))
    validator = Draft202012Validator(schema)
    for ev in events:
        validator.validate(ev)


def test_enriched_quality_assertions_from_manifest_and_run_results() -> None:
    from metadata_worker.dbt_parser import extract_quality_assertions_for_target

    models, _, _ = parse_dbt_target(FIXTURE_DIR)
    assertions = extract_quality_assertions_for_target(FIXTURE_DIR, models)
    by_name = {a["name"]: a for a in assertions}
    uniq = by_name["unique_fct_orders_order_id"]
    assert uniq["dimension"] == "uniqueness"
    assert uniq["blocking"] is True
    assert uniq["severity"] == "error"
    assert uniq["threshold_pct"] == 100
    assert uniq["level"] == "column"
    assert uniq["status"] == "pass"
    assert uniq["dbt_unique_id"] == "test.lensa_fixture.unique_fct_orders_order_id"
    assert uniq["attached_node"] == "model.lensa_fixture.fct_orders"
    assert uniq["original_file_path"] == "models/mart/fct_orders.yml"
    assert uniq["kwargs"]["column_name"] == "order_id"
    assert uniq["meta"]["description"]
    assert uniq["raw_code"]
    nn = by_name["not_null_stg_orders_order_id"]
    assert nn["status"] == "fail"
    assert nn["failures"] == 2
    assert nn["blocking"] is False
    assert nn["threshold_pct"] == 99
    assert nn["execution_time"] == 0.5
    assert len(nn["timing"]) == 1


def test_manifest_only_quality_assertions_are_not_run(tmp_path: Path) -> None:
    import shutil
    from metadata_worker.dbt_parser import extract_quality_assertions_for_target

    shutil.copy(FIXTURE_DIR / "manifest.json", tmp_path / "manifest.json")
    models, _, _ = parse_dbt_target(tmp_path)
    assertions = extract_quality_assertions_for_target(tmp_path, models)
    assert len(assertions) == 2
    assert all(a["status"] == "not_run" for a in assertions)
    assert all("failures" not in a for a in assertions)


def test_manifest_enrichment_project_config_meta_catalog() -> None:
    models, _, _ = parse_dbt_target(FIXTURE_DIR)
    fct = next(m for m in models if m.asset_key.endswith("fct_orders"))
    dbt = fct.meta["dbt"]
    assert dbt["project"]["project_name"] == "lensa_fixture"
    assert dbt["project"]["dbt_version"] == "1.9.11"
    assert dbt["project"]["adapter_type"] == "snowflake"
    assert dbt["project"]["invocation_id"] == "fixture-invocation-1a"
    assert dbt["config"]["materialized"] == "table"
    assert dbt["config"]["unique_key"] == "order_id"
    assert dbt["config"]["post-hook"][0]["sql"] == "{{ add_primary_key() }}"
    assert fct.meta["data_product"] == "DP-TEST"
    assert fct.meta["data_owner"] == "data_platform"
    assert fct.meta["dq_filter"] == "is_current"
    assert dbt["relation_name"] == "LENSA_WAREHOUSE.MART.fct_orders"
    assert dbt["original_file_path"] == "models/mart/fct_orders.sql"
    assert dbt["checksum"]["checksum"] == "abc123"
    # catalog.json stats + column constraints
    assert fct.catalog_stats.get("row_count") or fct.catalog_stats
    col = next(c for c in fct.columns if c["name"] == "order_id")
    assert col["constraints"] == [{"type": "not_null"}]
    assert col["quote"] is False


def test_service_name_overrides_fqn_prefix() -> None:
    models, _, _ = parse_dbt_target(FIXTURE_DIR, service_name="snowflake_prod")
    assert all(m.asset_key.startswith("snowflake_prod.") for m in models)
    assert all(m.platform == "snowflake" for m in models)
