"""Chunking and event payload construction for metadata.lensadata_snowflake."""

from __future__ import annotations

import json
from datetime import datetime, timezone
from typing import Any

from .common import DEFAULT_CHUNK_ASSETS, DEFAULT_CHUNK_BYTES, PRODUCER, _norm


def _json_byte_len(obj: Any) -> int:
    return len(json.dumps(obj, ensure_ascii=False).encode("utf-8"))


def _split_oversized_security_sized(asset: dict[str, Any], budget: int) -> list[tuple[dict[str, Any], int]]:
    """Split an asset whose policies/grants exceed schema caps or byte budget,
    returning ``(entry, serialized_bytes_plus_2)`` pairs to avoid redundant JSON dumps."""
    max_pols = 500
    max_grants = 1000
    policies = list(asset.get("policies") or [])
    grants = list(asset.get("grants") or [])
    raw_size = _json_byte_len(asset) + 2
    if raw_size <= budget and len(policies) <= max_pols and len(grants) <= max_grants:
        return [(asset, raw_size)]

    base = dict(asset)
    if raw_size > budget and base.get("ddl"):
        base["ddl"] = (base["ddl"] or "")[:4000]
    base_size = _json_byte_len(base) + 2
    if base_size <= budget and len(policies) <= max_pols and len(grants) <= max_grants:
        return [(base, base_size)]

    # Separate policies/grants/sample_data/sample_queries into bounded follow-up chunks.
    sample_data = base.pop("sample_data", None)
    sample_data_inc = bool(base.pop("sample_data_included", False))
    sample_queries = list(base.pop("sample_queries", None) or [])
    sample_queries_inc = bool(base.pop("sample_queries_included", False))
    base["policies"] = []
    base["grants"] = []
    base["policies_included"] = False
    base["grants_included"] = False
    out: list[tuple[dict[str, Any], int]] = [(base, _json_byte_len(base) + 2)]

    if sample_data_inc and sample_data is not None:
        sd_entry = {
            "asset_key": asset["asset_key"],
            "database": asset["database"],
            "schema": asset["schema"],
            "name": asset["name"],
            "security_only": True,
            "sample_data_included": True,
            "sample_data": sample_data,
        }
        out.append((sd_entry, _json_byte_len(sd_entry) + 2))
    if sample_queries_inc:
        sq_entry = {
            "asset_key": asset["asset_key"],
            "database": asset["database"],
            "schema": asset["schema"],
            "name": asset["name"],
            "security_only": True,
            "sample_queries_included": True,
            "sample_queries": sample_queries[:20],
        }
        out.append((sq_entry, _json_byte_len(sq_entry) + 2))

    def _emit_security_chunks(items: list[dict[str, Any]], field: str, cap: int) -> None:
        chunk: list[dict[str, Any]] = []
        used = 256
        for item in items:
            sz = _json_byte_len(item) + 2
            if chunk and (used + sz > budget or len(chunk) >= cap):
                entry = {
                    "asset_key": asset["asset_key"],
                    "database": asset["database"],
                    "schema": asset["schema"],
                    "name": asset["name"],
                    "security_only": True,
                    "policies": chunk if field == "policies" else [],
                    "grants": chunk if field == "grants" else [],
                    "policies_included": False,
                    "grants_included": False,
                }
                out.append((entry, used))
                chunk = []
                used = 256
            chunk.append(item)
            used += sz
        if chunk:
            entry = {
                "asset_key": asset["asset_key"],
                "database": asset["database"],
                "schema": asset["schema"],
                "name": asset["name"],
                "security_only": True,
                "policies": chunk if field == "policies" else [],
                "grants": chunk if field == "grants" else [],
                "policies_included": False,
                "grants_included": False,
            }
            out.append((entry, used))

    if policies:
        _emit_security_chunks(policies, "policies", max_pols)
    if grants:
        _emit_security_chunks(grants, "grants", max_grants)
    return out


def _split_oversized_security(asset: dict[str, Any], budget: int) -> list[dict[str, Any]]:
    """Split an asset whose policies/grants exceed schema caps or byte budget."""
    return [entry for entry, _ in _split_oversized_security_sized(asset, budget)]


def _chunk_assets(
    assets: list[dict[str, Any]],
    scope: dict[str, Any],
    service_id: str,
    service_name: str,
    chunk_bytes: int,
    chunk_assets: int,
    warnings: list[str],
) -> list[dict[str, Any]]:
    """Split assets into batches each safely under the API 1 MiB body limit."""
    budget = max(2000, int(chunk_bytes))
    expanded: list[tuple[dict[str, Any], int]] = []
    for a in assets:
        expanded.extend(_split_oversized_security_sized(a, budget))
    facets: list[dict[str, Any]] = []
    current: list[dict[str, Any]] = []
    used = 0
    for a, size in expanded:
        if current and (used + size > budget or len(current) >= chunk_assets):
            facets.append({"assets": current, "_assets_bytes": used + 16})
            current = []
            used = 0
        # If a single asset still exceeds the budget, strip DDL to keep the chunk sendable.
        if size > budget and a.get("ddl"):
            a = dict(a)
            a["ddl"] = (a["ddl"] or "")[:4000]
            size = _json_byte_len(a) + 2
        current.append(a)
        used += size
    if current or not facets:
        facets.append({"assets": current, "_assets_bytes": used + 16})
    for f in facets:
        f["_scope"] = scope
        f["_service_id"] = service_id
        f["_service_name"] = service_name
        f["_warnings"] = warnings
    return facets


def _chunk_summary_edges(
    edges: list[dict[str, Any]],
    col_edges: list[dict[str, Any]],
    facet_budget: int,
    max_edges: int = 2000,
    max_col_edges: int = 5000,
) -> list[dict[str, Any]]:
    """Pack edges/column_edges into metadata-only facets whose JSON stays under
    both facet_budget (bytes) and the API schema maxItems caps."""
    groups: list[dict[str, Any]] = []
    cur_edges: list[dict[str, Any]] = []
    cur_cols: list[dict[str, Any]] = []
    used = 2
    for edge in edges:
        size = _json_byte_len(edge) + 2
        if (cur_edges or cur_cols) and (used + size > facet_budget or len(cur_edges) >= max_edges):
            groups.append({"edges": cur_edges, "column_edges": cur_cols})
            cur_edges, cur_cols, used = [], [], 2
        cur_edges.append(edge)
        used += size
    for ce in col_edges:
        size = _json_byte_len(ce) + 2
        if (cur_edges or cur_cols) and (used + size > facet_budget or len(cur_cols) >= max_col_edges):
            groups.append({"edges": cur_edges, "column_edges": cur_cols})
            cur_edges, cur_cols, used = [], [], 2
        cur_cols.append(ce)
        used += size
    if cur_edges or cur_cols:
        groups.append({"edges": cur_edges, "column_edges": cur_cols})
    return groups


def build_snowflake_events(
    assets: list[dict[str, Any]],
    *,
    run_id: str,
    service_id: str,
    service_name: str,
    scope: dict[str, Any],
    event_time: str | None = None,
    producer: str = PRODUCER,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
    warnings: list[str] | None = None,
    event_type: str = "COMPLETE",
    edges: list[dict[str, Any]] | None = None,
    column_edges: list[dict[str, Any]] | None = None,
    finalize: bool = True,
    policies_included: bool = False,
    grants_included: bool = False,
    dq_scores: list[dict[str, Any]] | None = None,
    marketplace_listings: list[dict[str, Any]] | None = None,
    marketplace_listings_included: bool = False,
    batch_offset: int = 0,
    batch_total: int | None = None,
) -> list[dict[str, Any]]:
    """Build chunked ingestion events for metadata.lensadata_snowflake."""
    event_time = event_time or datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    warns = list(warnings or [])
    facets = _chunk_assets(assets, scope, service_id, service_name, chunk_bytes, chunk_assets, warns)
    facet_budget = max(1000, int(chunk_bytes) - 1000)

    edges_by_target: dict[str, list[dict[str, Any]]] = {}
    for e in edges or []:
        edges_by_target.setdefault(_norm(e.get("target_asset_key")).lower(), []).append(e)
    col_edges_by_target: dict[str, list[dict[str, Any]]] = {}
    for ce in column_edges or []:
        col_edges_by_target.setdefault(_norm(ce.get("target_asset_key")).lower(), []).append(ce)

    raw_facets: list[dict[str, Any]] = []
    overflow_edges: list[dict[str, Any]] = []
    overflow_cols: list[dict[str, Any]] = []
    for f in facets:
        chunk_keys = {_norm(a.get("asset_key")).lower() for a in f["assets"]}
        kept_edges: list[dict[str, Any]] = []
        kept_cols: list[dict[str, Any]] = []
        for key in chunk_keys:
            kept_edges.extend(edges_by_target.pop(key, []))
            kept_cols.extend(col_edges_by_target.pop(key, []))

        base_size = int(f.get("_assets_bytes") or 16)
        kept_e2: list[dict[str, Any]] = []
        kept_c2: list[dict[str, Any]] = []
        used = base_size + 2
        for e in kept_edges:
            sz = _json_byte_len(e) + 2
            if used + sz <= facet_budget and len(kept_e2) < 2000:
                kept_e2.append(e)
                used += sz
            else:
                overflow_edges.append(e)
        for ce in kept_cols:
            sz = _json_byte_len(ce) + 2
            if used + sz <= facet_budget and len(kept_c2) < 5000:
                kept_c2.append(ce)
                used += sz
            else:
                overflow_cols.append(ce)
        raw_facets.append({
            "assets": f["assets"],
            "edges": kept_e2,
            "column_edges": kept_c2,
        })

    all_keys = {_norm(a.get("asset_key")).lower() for a in assets}
    for target_key, group in edges_by_target.items():
        if target_key not in all_keys:
            overflow_edges.extend(group)
    for target_key, group in col_edges_by_target.items():
        if target_key not in all_keys:
            overflow_cols.extend(group)

    dedup_edges: list[dict[str, Any]] = []
    seen_e: set[tuple[str, str, str]] = set()
    for e in overflow_edges:
        k = (
            _norm(e.get("source_asset_key")).lower(),
            _norm(e.get("target_asset_key")).lower(),
            _norm(e.get("edge_source")) or "snowflake_ddl",
        )
        if k in seen_e:
            continue
        seen_e.add(k)
        dedup_edges.append(e)
    dedup_cols: list[dict[str, Any]] = []
    seen_c: set[tuple[str, str, str, str, str]] = set()
    for ce in overflow_cols:
        k = (
            _norm(ce.get("source_asset_key")).lower(),
            _norm(ce.get("source_column")).lower(),
            _norm(ce.get("target_asset_key")).lower(),
            _norm(ce.get("target_column")).lower(),
            _norm(ce.get("edge_source")) or "snowflake_ddl",
        )
        if k in seen_c:
            continue
        seen_c.add(k)
        dedup_cols.append(ce)
    for group in _chunk_summary_edges(dedup_edges, dedup_cols, facet_budget):
        raw_facets.append({"assets": [], "edges": group["edges"], "column_edges": group["column_edges"]})

    mp_list = list(marketplace_listings or [])
    if mp_list:
        cur_mp: list[dict[str, Any]] = []
        used_mp = 256
        for item in mp_list:
            sz = _json_byte_len(item) + 2
            if cur_mp and (used_mp + sz > facet_budget or len(cur_mp) >= 200):
                raw_facets.append({"assets": [], "edges": [], "column_edges": [], "marketplace_listings": cur_mp})
                cur_mp = []
                used_mp = 256
            cur_mp.append(item)
            used_mp += sz
        if cur_mp:
            raw_facets.append({"assets": [], "edges": [], "column_edges": [], "marketplace_listings": cur_mp})

    local_total = len(raw_facets)
    total = max(local_total, int(batch_total or 0) + batch_offset)
    events: list[dict[str, Any]] = []
    for idx, facet in enumerate(raw_facets):
        abs_idx = batch_offset + idx
        is_last = finalize and idx == local_total - 1
        batch_mp = list(facet.get("marketplace_listings") or [])
        events.append(
            {
                "event_type": event_type,
                "event_time": event_time,
                "producer": producer,
                "run_id": run_id,
                "job": {"namespace": "snowflake", "name": service_name or "ingest"},
                "metadata": {
                    "lensadata_snowflake": {
                        "batch_index": abs_idx,
                        "batch_total": max(1, total),
                        "is_final": is_last,
                        "finalize": is_last,
                        "policies_included": bool(policies_included) if is_last else False,
                        "grants_included": bool(grants_included) if is_last else False,
                        "marketplace_listings_included": bool(marketplace_listings_included or batch_mp) if (is_last or batch_mp) else False,
                        "service_id": service_id,
                        "service_name": service_name,
                        "scope": scope,
                        "assets": facet["assets"],
                        "edges": facet["edges"],
                        "column_edges": facet["column_edges"],
                        "dq_scores": list(dq_scores or []) if is_last else [],
                        "marketplace_listings": batch_mp,
                        "warnings": warns if is_last else [],
                    }
                },
            }
        )
    return events
