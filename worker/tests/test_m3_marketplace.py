"""Milestone 3 tests: Snowflake Internal Marketplace / Organizational Listings extraction & schema validation."""

from __future__ import annotations

import json
import os
from typing import Any

import jsonschema

from metadata_worker.snowflake_extractor import (
    _extract_marketplace_listings,
    build_snowflake_events,
    parse_listing_manifest,
)


def _load_validator():
    schema_path = os.environ.get("INGESTION_SCHEMA_PATH", "/app/ingestion-schema.json")
    if not os.path.exists(schema_path):
        schema_path = os.path.join(os.path.dirname(__file__), "..", "..", "api", "ingestion-schema.json")
    with open(schema_path, encoding="utf-8") as fh:
        schema = json.load(fh)
    return jsonschema.Draft202012Validator(schema)


class FakeCursor:
    def __init__(self, responses: dict[str, tuple[list[str], list[tuple[Any, ...]]] | Exception]):
        self.responses = responses
        self.description: list[tuple[str]] = []
        self._rows: list[tuple[Any, ...]] = []
        self.executed: list[str] = []

    def execute(self, sql: str) -> None:
        self.executed.append(sql)
        upper = sql.upper().strip()
        for prefix, resp in self.responses.items():
            if upper.startswith(prefix.upper()):
                if isinstance(resp, Exception):
                    raise resp
                cols, rows = resp
                self.description = [(c,) for c in cols]
                self._rows = list(rows)
                return
        self.description = []
        self._rows = []

    def fetchall(self):
        return list(self._rows)

    def fetchone(self):
        return self._rows[0] if self._rows else None


def test_parse_listing_manifest_yaml_subset():
    raw_yaml = """
title: Mining Operations KPIs
subtitle: Daily ore production and equipment utilization
description: |
  Trusted metrics for executive reporting.
  Updated daily at 06:00 WITA.
support_contact: data-platform@amman.example
approver_contact: mining-owner@amman.example
categories:
  - Mining
  - Operations
business_needs:
  - Daily shift summary
  - Tonnage reconciliation
data_attributes:
  refresh_rate: Daily
  sla_hours: 4
usage_examples:
  - title: Top 10 Production Shifts
    description: Highest ore tonnage shifts in the last 7 days
    query: |
      SELECT shift_date, SUM(tonnage) AS total_tonnage
      FROM DEV_ENT_AMMAN_DATA.MART.FACT_PRODUCTION
      GROUP BY 1
      ORDER BY 2 DESC
      LIMIT 10;
"""
    parsed = parse_listing_manifest(raw_yaml)
    assert parsed["title"] == "Mining Operations KPIs"
    assert parsed["subtitle"] == "Daily ore production and equipment utilization"
    assert "Trusted metrics" in parsed["description"]
    assert parsed["categories"] == ["Mining", "Operations"]
    assert parsed["business_needs"] == ["Daily shift summary", "Tonnage reconciliation"]
    assert parsed["data_attributes"]["refresh_rate"] == "Daily"
    assert len(parsed["usage_examples"]) == 1
    assert parsed["usage_examples"][0]["title"] == "Top 10 Production Shifts"
    assert "FACT_PRODUCTION" in parsed["usage_examples"][0]["query"]


def test_extract_marketplace_listings_provider_and_consumer_with_schema():
    manifest_yaml = """
title: Ore Production Data Product
subtitle: Certified production tables
description: Curated daily mining metrics.
support_contact: support@amman.example
categories:
  - Mining
usage_examples:
  - title: Daily Summary
    description: Aggregate daily tonnage
    query: |
      SELECT * FROM PROD_DB.MART.FACT_ORE LIMIT 10;
"""
    cur = FakeCursor(
        {
            "SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE": (
                ["global_name", "name", "title", "subtitle", "state", "provider_name", "share", "database_name"],
                [("ORG_CONS_LISTING", "CONSUMER_ORE_DATA", "Consumer Ore Data", "Inbound share", "PUBLISHED", "AMMAN_HQ", "SH_INBOUND", "IMPORTED_ORE_DB")],
            ),
            'DESCRIBE AVAILABLE LISTING ORG_CONS_LISTING': (
                ["global_name", "name", "title", "manifest_yaml", "share", "database_name"],
                [("ORG_CONS_LISTING", "CONSUMER_ORE_DATA", "Consumer Ore Data", manifest_yaml, "SH_INBOUND", "IMPORTED_ORE_DB")],
            ),
            "SHOW LISTINGS": (
                ["global_name", "name", "title", "subtitle", "state", "distribution", "owner", "share"],
                [("ORG_PROV_LISTING", "PROV_ORE_DATA", "Provider Ore Data", "Outbound share", "PUBLISHED", "ORGANIZATION", "DATA_OWNER_ROLE", "SH_OUTBOUND")],
            ),
            "DESCRIBE LISTING PROV_ORE_DATA": (
                ["global_name", "name", "title", "manifest_yaml", "share", "distribution", "state"],
                [("ORG_PROV_LISTING", "PROV_ORE_DATA", "Provider Ore Data", manifest_yaml, "SH_OUTBOUND", "ORGANIZATION", "PUBLISHED")],
            ),
            "SHOW GRANTS TO SHARE SH_OUTBOUND": (
                ["granted_on", "name"],
                [
                    ("DATABASE", "PROD_DB"),
                    ("TABLE", "PROD_DB.MART.FACT_ORE"),
                    ("VIEW", "PROD_DB.MART.VW_ORE_SUMMARY"),
                    ("TABLE", "PROD_DB.MART.FACT_ORE__DBT_TMP"),
                ],
            ),
            "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, CREATED_ON, PUBLISHED_ON FROM INFORMATION_SCHEMA.LISTINGS": (
                ["global_name", "name", "title", "state", "distribution", "created_on", "published_on"],
                [],
            ),
            "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, PUBLISHED_ON FROM SNOWFLAKE.ORGANIZATION_USAGE.LISTINGS": PermissionError("No GLOBALORGADMIN"),
        }
    )
    objects = [
        {"database": "IMPORTED_ORE_DB", "schema": "PUBLIC", "name": "V_SHARED_METRICS", "tags": []},
    ]
    warnings: list[str] = []
    listings = _extract_marketplace_listings(
        cur,
        {"include_marketplace_listings": True, "include_org_usage_listings": True, "fallback_tag_data_product": False},
        "amman_snowflake",
        objects,
        warnings,
    )
    assert len(listings) == 2
    by_g = {x["global_name"]: x for x in listings}
    assert by_g["ORG_PROV_LISTING"]["member_asset_keys"] == [
        "amman_snowflake.prod_db.mart.fact_ore",
        "amman_snowflake.prod_db.mart.vw_ore_summary",
    ]
    assert by_g["ORG_CONS_LISTING"]["member_asset_keys"] == [
        "amman_snowflake.imported_ore_db.public.v_shared_metrics",
    ]
    assert len(by_g["ORG_PROV_LISTING"]["usage_examples"]) == 1
    assert any("ORGANIZATION_USAGE.LISTINGS" in w for w in warnings)

    # Validate emitted events against api/ingestion-schema.json
    events = build_snowflake_events(
        [],
        run_id="sf-m3-test",
        service_id="00000000-0000-0000-0000-000000000001",
        service_name="amman_snowflake",
        scope={"databases": ["PROD_DB"], "schemas": [], "include_views": True},
        marketplace_listings=listings,
        marketplace_listings_included=True,
        warnings=warnings,
    )
    validator = _load_validator()
    for ev in events:
        validator.validate(ev)
    assert any(ev["metadata"]["lensadata_snowflake"]["marketplace_listings"] for ev in events)
    assert events[-1]["metadata"]["lensadata_snowflake"]["finalize"] is True
    assert events[-1]["metadata"]["lensadata_snowflake"]["marketplace_listings_included"] is True


def test_tag_fallback_disabled_by_default_and_works_when_explicitly_enabled():
    cur = FakeCursor(
        {
            "SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE": PermissionError("Org listings not enabled"),
            "SHOW LISTINGS": PermissionError("No listings privilege"),
            "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, CREATED_ON, PUBLISHED_ON FROM INFORMATION_SCHEMA.LISTINGS": PermissionError("Denied"),
            "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, PUBLISHED_ON FROM SNOWFLAKE.ORGANIZATION_USAGE.LISTINGS": PermissionError("Denied"),
        }
    )
    objects = [
        {
            "database": "DEV_DB",
            "schema": "MART",
            "name": "FACT_ORE",
            "tags": [{"tag_name": "TAG_DATA_PRODUCT", "tag_value": "MINING_ORE"}],
        }
    ]
    # Default OFF -> 0 listings, graceful warnings only
    w_off: list[str] = []
    res_off = _extract_marketplace_listings(
        cur,
        {"include_marketplace_listings": True, "fallback_tag_data_product": False},
        "sf_dev",
        objects,
        w_off,
    )
    assert res_off == []
    assert len(w_off) >= 1

    # Explicitly ON -> creates snowflake_tag_fallback listing ONLY from Snowflake TAG_DATA_PRODUCT
    w_on: list[str] = []
    res_on = _extract_marketplace_listings(
        cur,
        {"include_marketplace_listings": True, "fallback_tag_data_product": True},
        "sf_dev",
        objects,
        w_on,
    )
    assert len(res_on) == 1
    assert res_on[0]["source_system"] == "snowflake_tag_fallback"
    assert res_on[0]["global_name"] == "tag:sf_dev:mining_ore"
    assert res_on[0]["member_asset_keys"] == ["sf_dev.dev_db.mart.fact_ore"]
    assert any("TAG_DATA_PRODUCT" in w for w in w_on)
