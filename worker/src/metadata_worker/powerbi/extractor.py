"""Transform Power BI Scanner API or Workspace API payloads into LensaData events."""

from __future__ import annotations

import json
from typing import Any

from .common import (
    build_pbi_asset_key,
    disambiguate_slug,
    matches_workspace_filters,
    parse_bool,
    parse_list,
    slugify_segment,
)
from .m_lineage import infer_platform_from_datasource, parse_m_expression_lineage

DEFAULT_CHUNK_ASSETS = 200
DEFAULT_CHUNK_BYTES = 750_000


def _endorsement_of(obj: dict[str, Any]) -> str:
    details = obj.get("endorsementDetails")
    if isinstance(details, dict):
        val = str(details.get("endorsement") or "").strip()
        if val:
            return val.lower()
    return ""


def _sensitivity_label_of(obj: dict[str, Any]) -> str:
    lbl = obj.get("sensitivityLabel")
    if isinstance(lbl, dict):
        return str(lbl.get("labelId") or "").strip()
    return ""


def _build_dataset_columns_and_ddl(
    ds: dict[str, Any],
    *,
    include_expressions: bool = True,
) -> tuple[list[dict[str, Any]], str, list[str]]:
    """Extract semantic model columns, DAX measures, and combined M/DAX DDL text."""
    columns: list[dict[str, Any]] = []
    ddl_parts: list[str] = []
    m_expressions: list[str] = []
    ordinal = 0

    for tbl in ds.get("tables") or []:
        if not isinstance(tbl, dict):
            continue
        tbl_name = str(tbl.get("name") or "").strip()
        if not tbl_name or tbl_name.startswith("LocalDateTable_") or tbl_name.startswith("DateTableTemplate_"):
            continue

        # Power Query M expressions (table source)
        for src in tbl.get("source") or []:
            if isinstance(src, dict) and src.get("expression"):
                expr = str(src["expression"])
                m_expressions.append(expr)
                if include_expressions:
                    ddl_parts.append(f"-- Table: {tbl_name} (Power Query M)\n{expr.strip()}")

        # Columns
        for col in tbl.get("columns") or []:
            if not isinstance(col, dict):
                continue
            cname = str(col.get("name") or "").strip()
            if not cname:
                continue
            ordinal += 1
            col_meta: dict[str, Any] = {
                "kind": "column",
                "table": tbl_name,
                "is_hidden": bool(col.get("isHidden", False)),
            }
            if col.get("columnType"):
                col_meta["column_type"] = str(col["columnType"])
            if include_expressions and col.get("expression"):
                col_meta["expression"] = str(col["expression"])
            columns.append(
                {
                    "name": f"{tbl_name}.{cname}",
                    "ordinal_position": ordinal,
                    "data_type": str(col.get("dataType") or "Unknown"),
                    "description": str(col.get("description") or "").strip(),
                    "meta": col_meta,
                }
            )

        # DAX Measures
        for meas in tbl.get("measures") or []:
            if not isinstance(meas, dict):
                continue
            mname = str(meas.get("name") or "").strip()
            if not mname:
                continue
            ordinal += 1
            m_expr = str(meas.get("expression") or "").strip()
            meas_meta: dict[str, Any] = {
                "kind": "measure",
                "table": tbl_name,
                "is_hidden": bool(meas.get("isHidden", False)),
            }
            if include_expressions and m_expr:
                meas_meta["expression"] = m_expr
                ddl_parts.append(f"-- Measure: {tbl_name}[{mname}] (DAX)\n{m_expr}")
            columns.append(
                {
                    "name": f"{tbl_name}.[{mname}]",
                    "ordinal_position": ordinal,
                    "data_type": "DAX Measure",
                    "description": str(meas.get("description") or "").strip(),
                    "meta": meas_meta,
                }
            )

    # Also check dataset-level M expressions (parameters / shared queries)
    for exp_obj in ds.get("expressions") or []:
        if isinstance(exp_obj, dict) and exp_obj.get("expression"):
            expr = str(exp_obj["expression"])
            m_expressions.append(expr)
            if include_expressions:
                ename = str(exp_obj.get("name") or "expression")
                ddl_parts.append(f"-- Expression: {ename}\n{expr.strip()}")

    ddl_text = "\n\n".join(ddl_parts)
    if len(ddl_text) > 100_000:
        ddl_text = ddl_text[:100_000] + "\n-- [truncated]"
    return columns, ddl_text, m_expressions


def extract_powerbi_catalog(
    workspaces: list[dict[str, Any]],
    datasource_instances: list[dict[str, Any]],
    *,
    service_name: str,
    cfg: dict[str, Any],
) -> tuple[list[dict[str, Any]], list[dict[str, Any]], list[str], list[str]]:
    """Convert raw Power BI workspace payloads into (assets, edges, workspace_slugs, warnings)."""
    include_ws = parse_list(cfg.get("workspaces_include"))
    exclude_ws = parse_list(cfg.get("workspaces_exclude"))
    exclude_personal = parse_bool(cfg.get("exclude_personal_workspaces"), default=True)
    include_datasets = parse_bool(cfg.get("include_datasets"), default=True)
    include_reports = parse_bool(cfg.get("include_reports"), default=True)
    include_dashboards = parse_bool(cfg.get("include_dashboards"), default=True)
    include_dataflows = parse_bool(cfg.get("include_dataflows"), default=True)
    include_lineage = parse_bool(cfg.get("include_lineage"), default=True)
    include_expressions = parse_bool(cfg.get("include_expressions"), default=True)
    target_service_name = str(cfg.get("target_service_name") or "").strip().lower()

    ds_instance_map: dict[str, dict[str, Any]] = {}
    for dsi in datasource_instances or []:
        if isinstance(dsi, dict) and dsi.get("datasourceId"):
            ds_instance_map[str(dsi["datasourceId"])] = dsi

    assets: list[dict[str, Any]] = []
    edges: list[dict[str, Any]] = []
    edge_seen: set[tuple[str, str, str]] = set()
    warnings: list[str] = []
    scope_ws_slugs: list[str] = []

    # Global lookup maps for cross-workspace lineage resolution
    dataset_key_by_id: dict[str, str] = {}
    report_key_by_id: dict[str, str] = {}
    dataflow_key_by_id: dict[str, str] = {}
    pending_links: list[tuple[str, str, str, str]] = []  # (kind_src, id_src, target_key, edge_source)

    used_ws_slugs: set[str] = set()

    def add_edge(src_key: str, tgt_key: str, edge_source: str, source_platform: str = "") -> None:
        if not src_key or not tgt_key or src_key == tgt_key:
            return
        dedupe = (src_key, tgt_key, edge_source)
        if dedupe in edge_seen:
            return
        edge_seen.add(dedupe)
        item: dict[str, Any] = {
            "source_asset_key": src_key,
            "target_asset_key": tgt_key,
            "edge_source": edge_source,
        }
        if source_platform:
            item["source_platform"] = source_platform
        edges.append(item)

    for ws in workspaces:
        if not isinstance(ws, dict):
            continue
        ws_id = str(ws.get("id") or "").strip()
        ws_name = str(ws.get("name") or ws_id or "workspace").strip()
        ws_type = str(ws.get("type") or "").strip()
        if exclude_personal and ws_type.lower() == "personalgroup":
            continue
        if not matches_workspace_filters(ws_name, ws_id, include_ws, exclude_ws):
            continue

        ws_slug = disambiguate_slug(slugify_segment(ws_name, fallback="workspace"), ws_id, used_ws_slugs)
        scope_ws_slugs.append(ws_slug)

        used_ds_slugs: set[str] = set()
        used_rpt_slugs: set[str] = set()
        used_db_slugs: set[str] = set()
        used_df_slugs: set[str] = set()

        # --- 1. Dataflows ---
        if include_dataflows:
            for df in ws.get("dataflows") or []:
                if not isinstance(df, dict):
                    continue
                obj_id = str(df.get("objectId") or df.get("id") or "").strip()
                name = str(df.get("name") or obj_id or "dataflow").strip()
                obj_slug = disambiguate_slug(slugify_segment(name, fallback="dataflow"), obj_id, used_df_slugs)
                fqn = build_pbi_asset_key(service_name, ws_slug, "dataflow", obj_slug)
                if obj_id:
                    dataflow_key_by_id[obj_id] = fqn

                ds_usages = _resolve_datasources(df.get("datasourceUsages"), ds_instance_map)
                assets.append(
                    {
                        "asset_key": fqn,
                        "workspace_id": ws_id,
                        "workspace_name": ws_name,
                        "workspace_slug": ws_slug,
                        "schema": "dataflow",
                        "name": obj_slug,
                        "display_name": name,
                        "object_id": obj_id,
                        "asset_type": "dataflow",
                        "description": str(df.get("description") or "").strip(),
                        "web_url": f"https://app.powerbi.com/groups/{ws_id}/dataflows/{obj_id}" if ws_id and obj_id else "",
                        "endorsement": _endorsement_of(df),
                        "sensitivity_label": _sensitivity_label_of(df),
                        "configured_by": str(df.get("configuredBy") or "").strip(),
                        "modified_at": str(df.get("modifiedDateTime") or "").strip(),
                        "tags": [f"workspace:{ws_name}"],
                        "meta": {
                            "datasources": ds_usages,
                            "generation": df.get("generation"),
                        },
                    }
                )

        # --- 2. Datasets (Semantic Models) ---
        if include_datasets:
            for ds in ws.get("datasets") or []:
                if not isinstance(ds, dict):
                    continue
                obj_id = str(ds.get("id") or "").strip()
                name = str(ds.get("name") or obj_id or "dataset").strip()
                obj_slug = disambiguate_slug(slugify_segment(name, fallback="dataset"), obj_id, used_ds_slugs)
                fqn = build_pbi_asset_key(service_name, ws_slug, "dataset", obj_slug)
                if obj_id:
                    dataset_key_by_id[obj_id] = fqn

                columns, ddl_text, m_exprs = _build_dataset_columns_and_ddl(
                    ds, include_expressions=include_expressions
                )
                ds_usages = _resolve_datasources(ds.get("datasourceUsages"), ds_instance_map)
                if not ds_usages and isinstance(ds.get("_workspace_datasources"), list):
                    ds_usages = list(ds["_workspace_datasources"])

                web_url = str(ds.get("webUrl") or "").strip()
                if not web_url and ws_id and obj_id:
                    web_url = f"https://app.powerbi.com/groups/{ws_id}/datasets/{obj_id}/details"

                table_summaries = [
                    {
                        "name": str(t.get("name") or ""),
                        "columns_count": len(t.get("columns") or []),
                        "measures_count": len(t.get("measures") or []),
                        "storage_mode": str(t.get("storageMode") or ""),
                    }
                    for t in (ds.get("tables") or [])
                    if isinstance(t, dict)
                    and t.get("name")
                    and not str(t.get("name")).startswith(("LocalDateTable_", "DateTableTemplate_"))
                ]

                assets.append(
                    {
                        "asset_key": fqn,
                        "workspace_id": ws_id,
                        "workspace_name": ws_name,
                        "workspace_slug": ws_slug,
                        "schema": "dataset",
                        "name": obj_slug,
                        "display_name": name,
                        "object_id": obj_id,
                        "asset_type": "dataset",
                        "description": str(ds.get("description") or "").strip(),
                        "web_url": web_url,
                        "endorsement": _endorsement_of(ds),
                        "sensitivity_label": _sensitivity_label_of(ds),
                        "configured_by": str(ds.get("configuredBy") or "").strip(),
                        "created_at": str(ds.get("createdDate") or "").strip(),
                        "ddl": ddl_text,
                        "columns": columns,
                        "tags": [f"workspace:{ws_name}"],
                        "meta": {
                            "target_storage_mode": str(ds.get("targetStorageMode") or ""),
                            "is_refreshable": ds.get("isRefreshable"),
                            "datasources": ds_usages,
                            "tables": table_summaries,
                            "tables_count": len(table_summaries),
                            "measures_count": sum(t["measures_count"] for t in table_summaries),
                        },
                    }
                )

                if include_lineage:
                    # Upstream dataflows -> dataset
                    for udf in ds.get("upstreamDataflows") or []:
                        if isinstance(udf, dict) and udf.get("targetDataflowId"):
                            pending_links.append(("dataflow", str(udf["targetDataflowId"]), fqn, "powerbi_lineage"))
                    # Upstream datasets -> dataset (composite/chained models)
                    for uds in ds.get("upstreamDatasets") or []:
                        if isinstance(uds, dict) and uds.get("targetDatasetId"):
                            pending_links.append(("dataset", str(uds["targetDatasetId"]), fqn, "powerbi_lineage"))

                    # Upstream warehouse tables from M expressions & datasources
                    default_plat = ""
                    default_db = ""
                    for dsu in ds_usages:
                        p, db = infer_platform_from_datasource(dsu)
                        if p:
                            default_plat = p
                            if db:
                                default_db = db
                            break
                    for expr in m_exprs:
                        for ref in parse_m_expression_lineage(expr, default_platform=default_plat, default_db=default_db):
                            svc_prefix = target_service_name if target_service_name else ref.platform
                            src_fqn = ref.to_asset_key(target_service_name=svc_prefix)
                            add_edge(src_fqn, fqn, "powerbi_datasource", source_platform=ref.platform)

        # --- 3. Reports ---
        if include_reports:
            for rpt in ws.get("reports") or []:
                if not isinstance(rpt, dict):
                    continue
                obj_id = str(rpt.get("id") or "").strip()
                name = str(rpt.get("name") or obj_id or "report").strip()
                obj_slug = disambiguate_slug(slugify_segment(name, fallback="report"), obj_id, used_rpt_slugs)
                fqn = build_pbi_asset_key(service_name, ws_slug, "report", obj_slug)
                if obj_id:
                    report_key_by_id[obj_id] = fqn

                web_url = str(rpt.get("webUrl") or "").strip()
                if not web_url and ws_id and obj_id:
                    web_url = f"https://app.powerbi.com/groups/{ws_id}/reports/{obj_id}"

                pages = [
                    str(p.get("displayName") or p.get("name") or "")
                    for p in (rpt.get("pages") or [])
                    if isinstance(p, dict)
                ]
                assets.append(
                    {
                        "asset_key": fqn,
                        "workspace_id": ws_id,
                        "workspace_name": ws_name,
                        "workspace_slug": ws_slug,
                        "schema": "report",
                        "name": obj_slug,
                        "display_name": name,
                        "object_id": obj_id,
                        "asset_type": "report",
                        "description": str(rpt.get("description") or "").strip(),
                        "web_url": web_url,
                        "endorsement": _endorsement_of(rpt),
                        "sensitivity_label": _sensitivity_label_of(rpt),
                        "configured_by": str(rpt.get("createdBy") or rpt.get("modifiedBy") or "").strip(),
                        "created_at": str(rpt.get("createdDateTime") or "").strip(),
                        "modified_at": str(rpt.get("modifiedDateTime") or "").strip(),
                        "tags": [f"workspace:{ws_name}"],
                        "meta": {
                            "report_type": str(rpt.get("reportType") or "PowerBIReport"),
                            "dataset_id": str(rpt.get("datasetId") or ""),
                            "pages": [p for p in pages if p],
                        },
                    }
                )
                if include_lineage and rpt.get("datasetId"):
                    pending_links.append(("dataset", str(rpt["datasetId"]), fqn, "powerbi_lineage"))

        # --- 4. Dashboards ---
        if include_dashboards:
            for db in ws.get("dashboards") or []:
                if not isinstance(db, dict):
                    continue
                obj_id = str(db.get("id") or "").strip()
                name = str(db.get("displayName") or db.get("name") or obj_id or "dashboard").strip()
                obj_slug = disambiguate_slug(slugify_segment(name, fallback="dashboard"), obj_id, used_db_slugs)
                fqn = build_pbi_asset_key(service_name, ws_slug, "dashboard", obj_slug)

                web_url = str(db.get("webUrl") or "").strip()
                if not web_url and ws_id and obj_id:
                    web_url = f"https://app.powerbi.com/groups/{ws_id}/dashboards/{obj_id}"

                tiles = [t for t in (db.get("tiles") or []) if isinstance(t, dict)]
                tile_summaries = [
                    {
                        "id": str(t.get("id") or ""),
                        "title": str(t.get("title") or ""),
                        "report_id": str(t.get("reportId") or ""),
                        "dataset_id": str(t.get("datasetId") or ""),
                    }
                    for t in tiles
                ]
                assets.append(
                    {
                        "asset_key": fqn,
                        "workspace_id": ws_id,
                        "workspace_name": ws_name,
                        "workspace_slug": ws_slug,
                        "schema": "dashboard",
                        "name": obj_slug,
                        "display_name": name,
                        "object_id": obj_id,
                        "asset_type": "dashboard",
                        "description": str(db.get("description") or "").strip(),
                        "web_url": web_url,
                        "endorsement": _endorsement_of(db),
                        "sensitivity_label": _sensitivity_label_of(db),
                        "tags": [f"workspace:{ws_name}"],
                        "meta": {
                            "is_read_only": db.get("isReadOnly"),
                            "tiles_count": len(tiles),
                            "tiles": tile_summaries[:50],
                        },
                    }
                )
                if include_lineage:
                    for t in tiles:
                        if t.get("reportId"):
                            pending_links.append(("report", str(t["reportId"]), fqn, "powerbi_lineage"))
                        elif t.get("datasetId"):
                            pending_links.append(("dataset", str(t["datasetId"]), fqn, "powerbi_lineage"))

    # Resolve internal Power BI lineage links
    for kind_src, id_src, tgt_key, edge_source in pending_links:
        src_key = ""
        if kind_src == "dataset":
            src_key = dataset_key_by_id.get(id_src, "")
        elif kind_src == "report":
            src_key = report_key_by_id.get(id_src, "")
        elif kind_src == "dataflow":
            src_key = dataflow_key_by_id.get(id_src, "")
        if src_key:
            add_edge(src_key, tgt_key, edge_source, source_platform="powerbi")

    return assets, edges, scope_ws_slugs, warnings


def _resolve_datasources(
    usages: Any,
    ds_instance_map: dict[str, dict[str, Any]],
) -> list[dict[str, Any]]:
    if not isinstance(usages, list):
        return []
    out: list[dict[str, Any]] = []
    for u in usages:
        if not isinstance(u, dict):
            continue
        ds_id = str(u.get("datasourceInstanceId") or u.get("datasourceId") or "")
        inst = ds_instance_map.get(ds_id)
        if inst:
            out.append(
                {
                    "datasourceType": inst.get("datasourceType", ""),
                    "connectionDetails": inst.get("connectionDetails") or {},
                    "datasourceId": ds_id,
                }
            )
    return out


def build_powerbi_events(
    *,
    run_id: str,
    event_time: str,
    service_id: str,
    service_name: str,
    assets: list[dict[str, Any]],
    edges: list[dict[str, Any]],
    scope_workspaces: list[str],
    warnings: list[str],
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
) -> list[dict[str, Any]]:
    """Split Power BI assets and edges into <=1 MiB schema-compliant ingestion events."""
    asset_chunks: list[list[dict[str, Any]]] = []
    cur: list[dict[str, Any]] = []
    cur_bytes = 0
    for asset in assets:
        sz = len(json.dumps(asset, separators=(",", ":")).encode("utf-8"))
        if cur and (len(cur) >= chunk_assets or cur_bytes + sz > chunk_bytes):
            asset_chunks.append(cur)
            cur = []
            cur_bytes = 0
        cur.append(asset)
        cur_bytes += sz
    if cur or not asset_chunks:
        asset_chunks.append(cur)

    # Edge batches (appended on final asset chunk or extra chunks if large)
    edge_batches: list[list[dict[str, Any]]] = []
    if edges:
        for i in range(0, len(edges), 1000):
            edge_batches.append(edges[i : i + 1000])

    total_batches = len(asset_chunks) + (max(0, len(edge_batches) - 1) if edge_batches else 0)
    events: list[dict[str, Any]] = []
    batch_idx = 0

    for i, a_chunk in enumerate(asset_chunks):
        is_last_asset = i == len(asset_chunks) - 1
        attached_edges = edge_batches[0] if (is_last_asset and edge_batches) else []
        is_final = is_last_asset and len(edge_batches) <= 1
        events.append(
            _make_event(
                run_id=run_id,
                event_time=event_time,
                service_id=service_id,
                service_name=service_name,
                batch_index=batch_idx,
                batch_total=total_batches,
                is_final=is_final,
                assets=a_chunk,
                edges=attached_edges,
                scope_workspaces=scope_workspaces,
                warnings=warnings if is_final else [],
            )
        )
        batch_idx += 1

    for j in range(1, len(edge_batches)):
        is_final = j == len(edge_batches) - 1
        events.append(
            _make_event(
                run_id=run_id,
                event_time=event_time,
                service_id=service_id,
                service_name=service_name,
                batch_index=batch_idx,
                batch_total=total_batches,
                is_final=is_final,
                assets=[],
                edges=edge_batches[j],
                scope_workspaces=scope_workspaces,
                warnings=warnings if is_final else [],
            )
        )
        batch_idx += 1

    return events


def _make_event(
    *,
    run_id: str,
    event_time: str,
    service_id: str,
    service_name: str,
    batch_index: int,
    batch_total: int,
    is_final: bool,
    assets: list[dict[str, Any]],
    edges: list[dict[str, Any]],
    scope_workspaces: list[str],
    warnings: list[str],
) -> dict[str, Any]:
    return {
        "event_type": "COMPLETE" if is_final else "RUNNING",
        "event_time": event_time,
        "producer": "https://lensadata.local/ingestion-worker/powerbi",
        "run_id": run_id,
        "job": {
            "namespace": f"powerbi://{service_name}",
            "name": "powerbi_metadata_scan",
        },
        "metadata": {
            "lensadata_powerbi": {
                "batch_index": batch_index,
                "batch_total": batch_total,
                "is_final": is_final,
                "finalize": is_final,
                "service_id": service_id,
                "service_name": service_name,
                "scope": {"workspaces": scope_workspaces},
                "assets": assets,
                "edges": edges,
                "warnings": warnings,
            }
        },
    }
