"""Power BI connection testing and end-to-end ingestion orchestration."""

from __future__ import annotations

import logging
from datetime import datetime, timezone
from typing import Any

import httpx

from .. import runlog
from ..client import IngestionClient
from .auth import EntraTokenProvider
from .client import PowerBIAPIError, PowerBIClient
from .common import PowerBIConfigError, matches_workspace_filters, parse_bool, parse_list
from .extractor import build_powerbi_events, extract_powerbi_catalog

logger = logging.getLogger("metadata_worker.powerbi.orchestrator")


def _build_token_provider(cfg: dict[str, Any]) -> EntraTokenProvider:
    return EntraTokenProvider(
        tenant_id=str(cfg.get("tenant_id") or ""),
        client_id=str(cfg.get("client_id") or ""),
        client_secret=str(cfg.get("client_secret") or ""),
    )


def test_connection(cfg: dict[str, Any]) -> dict[str, Any]:
    """Validate Entra ID OAuth2 auth and probe Power BI Scanner API + Workspace API access."""
    api_mode = str(cfg.get("api_mode") or "auto").strip().lower() or "auto"
    exclude_personal = parse_bool(cfg.get("exclude_personal_workspaces"), default=True)
    caps: dict[str, Any] = {
        "platform": "powerbi",
        "api_mode": api_mode,
        "oauth_token_ok": False,
        "scanner_api_accessible": False,
        "workspace_api_accessible": False,
        "workspaces_found": [],
        "warnings": [],
    }

    provider = _build_token_provider(cfg)
    try:
        provider.get_token(force_refresh=True)
        caps["oauth_token_ok"] = True
        claims = provider.claims
        caps["tenant_id"] = claims.get("tid") or str(cfg.get("tenant_id") or "")
        caps["app_id"] = claims.get("appid") or str(cfg.get("client_id") or "")
        if claims.get("roles"):
            caps["token_roles"] = claims["roles"]

        scanner_err: str | None = None
        ws_err: str | None = None
        workspaces_found: list[str] = []

        with PowerBIClient(provider) as pbi:
            # 1. Probe Admin Scanner API
            try:
                mod = pbi.list_modified_workspaces(exclude_personal=exclude_personal, exclude_inactive=True)
                caps["scanner_api_accessible"] = True
                caps["scanner_workspaces_count"] = len(mod)
                try:
                    groups = pbi.list_admin_groups(top=50)
                    workspaces_found = [str(g.get("name") or g.get("id") or "") for g in groups if g.get("name") or g.get("id")][:25]
                except PowerBIAPIError:
                    workspaces_found = [str(w.get("id") or "") for w in mod[:25]]
            except PowerBIAPIError as exc:
                scanner_err = str(exc)
                caps["scanner_error_info"] = exc.error_info
                caps["warnings"].append(f"Admin Scanner API unavailable: {exc}")

            # 2. Probe standard Workspace API
            try:
                groups = pbi.list_groups()
                caps["workspace_api_accessible"] = True
                caps["workspace_api_groups_count"] = len(groups)
                if not workspaces_found:
                    workspaces_found = [str(g.get("name") or g.get("id") or "") for g in groups[:25]]
            except PowerBIAPIError as exc:
                ws_err = str(exc)
                caps["workspace_error_info"] = exc.error_info
                caps["warnings"].append(f"Workspace API unavailable: {exc}")

        caps["workspaces_found"] = workspaces_found

        if api_mode == "scanner":
            ok = bool(caps["scanner_api_accessible"])
            msg = (
                f"Connected to Power BI Admin Scanner API ({caps.get('scanner_workspaces_count', 0)} workspace(s) discovered)."
                if ok
                else (scanner_err or "Power BI Admin Scanner API is not accessible")
            )
        elif api_mode == "workspace":
            ok = bool(caps["workspace_api_accessible"])
            msg = (
                f"Connected to Power BI Workspace API ({caps.get('workspace_api_groups_count', 0)} workspace(s) accessible)."
                if ok
                else (ws_err or "Power BI Workspace API is not accessible")
            )
        else:
            ok = bool(caps["scanner_api_accessible"] or caps["workspace_api_accessible"])
            if caps["scanner_api_accessible"]:
                msg = f"Connected to Power BI via Admin Scanner API ({caps.get('scanner_workspaces_count', 0)} workspace(s))."
            elif caps["workspace_api_accessible"]:
                msg = (
                    f"Connected to Power BI via Workspace API ({caps.get('workspace_api_groups_count', 0)} workspace(s); "
                    "Admin Scanner API unavailable — using Workspace API fallback)."
                )
            else:
                msg = scanner_err or ws_err or "Power BI API access failed"

        return {"ok": ok, "message": msg, "capabilities": caps}
    finally:
        provider.close()


def _report_progress(api_url: str, token: str, run_id: str, progress: dict[str, Any], status: str = "") -> None:
    if not api_url or not run_id:
        return
    try:
        body: dict[str, Any] = {"progress": progress}
        if status:
            body["status"] = status
        httpx.post(
            f"{api_url.rstrip('/')}/api/v1/ingestion/runs/{run_id}/progress",
            json=body,
            headers={"Authorization": f"Bearer {token}"},
            timeout=10.0,
        )
    except Exception:  # noqa: BLE001
        pass


def _fetch_via_workspace_api(
    pbi: PowerBIClient,
    cfg: dict[str, Any],
    warnings: list[str],
) -> list[dict[str, Any]]:
    include_ws = parse_list(cfg.get("workspaces_include"))
    exclude_ws = parse_list(cfg.get("workspaces_exclude"))
    include_datasets = parse_bool(cfg.get("include_datasets"), default=True)
    include_reports = parse_bool(cfg.get("include_reports"), default=True)
    include_dashboards = parse_bool(cfg.get("include_dashboards"), default=True)
    include_dataflows = parse_bool(cfg.get("include_dataflows"), default=True)

    raw_groups = pbi.list_groups()
    enriched: list[dict[str, Any]] = []
    for g in raw_groups:
        gid = str(g.get("id") or "")
        gname = str(g.get("name") or gid)
        if not matches_workspace_filters(gname, gid, include_ws, exclude_ws):
            continue
        ws_obj: dict[str, Any] = {
            "id": gid,
            "name": gname,
            "type": g.get("type") or "Workspace",
            "datasets": [],
            "reports": [],
            "dashboards": [],
            "dataflows": [],
        }
        if include_datasets:
            try:
                datasets = pbi.list_group_datasets(gid)
                for ds in datasets:
                    ds_id = str(ds.get("id") or "")
                    if ds_id:
                        try:
                            ds["_workspace_datasources"] = pbi.list_dataset_datasources(gid, ds_id)
                        except PowerBIAPIError:
                            ds["_workspace_datasources"] = []
                ws_obj["datasets"] = datasets
            except PowerBIAPIError as exc:
                warnings.append(f"Workspace {gname}: failed to list datasets: {exc}")
        if include_reports:
            try:
                reports = pbi.list_group_reports(gid)
                for rpt in reports:
                    rid = str(rpt.get("id") or "")
                    if rid:
                        try:
                            rpt["pages"] = pbi.list_report_pages(gid, rid)
                        except PowerBIAPIError:
                            rpt["pages"] = []
                ws_obj["reports"] = reports
            except PowerBIAPIError as exc:
                warnings.append(f"Workspace {gname}: failed to list reports: {exc}")
        if include_dashboards:
            try:
                dashboards = pbi.list_group_dashboards(gid)
                for db in dashboards:
                    dbid = str(db.get("id") or "")
                    if dbid:
                        try:
                            db["tiles"] = pbi.list_dashboard_tiles(gid, dbid)
                        except PowerBIAPIError:
                            db["tiles"] = []
                ws_obj["dashboards"] = dashboards
            except PowerBIAPIError as exc:
                warnings.append(f"Workspace {gname}: failed to list dashboards: {exc}")
        if include_dataflows:
            try:
                ws_obj["dataflows"] = pbi.list_group_dataflows(gid)
            except PowerBIAPIError as exc:
                warnings.append(f"Workspace {gname}: failed to list dataflows: {exc}")
        enriched.append(ws_obj)
    return enriched


def run_ingest_powerbi(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator: Any = None,
    progress_cb: Any = None,
) -> tuple[int, dict[str, Any]]:
    """Run full Power BI metadata & lineage extraction and post chunked events to Control Plane."""
    run_id = str(payload.get("run_id") or "").strip()
    service_id = str(payload.get("service_id") or "").strip()
    service_name = str(payload.get("service_name") or "powerbi").strip().lower()
    cfg = payload.get("connection_config") or {}
    if not isinstance(cfg, dict):
        raise PowerBIConfigError("connection_config must be an object")

    api_mode = str(cfg.get("api_mode") or "auto").strip().lower() or "auto"
    exclude_personal = parse_bool(cfg.get("exclude_personal_workspaces"), default=True)
    include_expressions = parse_bool(cfg.get("include_expressions"), default=True)
    include_lineage = parse_bool(cfg.get("include_lineage"), default=True)

    def emit_progress(prog: dict[str, Any], status: str = "") -> None:
        if progress_cb:
            progress_cb(prog)
        _report_progress(api_url, token, run_id, prog, status=status)

    warnings: list[str] = []
    with runlog.session(run_id, api_url=api_url, token=token):
        runlog.record(
            run_id, "info", "powerbi_ingest_started", name="metadata_worker.powerbi",
            extra={"service_name": service_name, "api_mode": api_mode},
        )
        emit_progress({"phase": "authenticating", "message": "Acquiring Entra ID OAuth2 token"})

        provider = _build_token_provider(cfg)
        try:
            provider.get_token(force_refresh=True)
            workspaces_raw: list[dict[str, Any]] = []
            datasource_instances: list[dict[str, Any]] = []
            used_mode = api_mode

            with PowerBIClient(provider) as pbi:
                emit_progress({"phase": "discover_workspaces", "message": "Discovering Power BI workspaces"})
                use_scanner = api_mode in ("auto", "scanner")
                if use_scanner:
                    try:
                        mod_ws = pbi.list_modified_workspaces(
                            exclude_personal=exclude_personal,
                            exclude_inactive=True,
                        )
                        ws_ids = [str(w["id"]) for w in mod_ws if isinstance(w, dict) and w.get("id")]
                        runlog.record(
                            run_id, "info", "powerbi_scanner_workspaces_discovered",
                            name="metadata_worker.powerbi", extra={"workspaces_total": len(ws_ids)},
                        )
                        emit_progress({
                            "phase": "scan_workspaces",
                            "workspaces_total": len(ws_ids),
                            "message": f"Scanning {len(ws_ids)} workspace(s) via Admin Scanner API",
                        })
                        if ws_ids:
                            workspaces_raw, datasource_instances = pbi.scan_workspaces(
                                ws_ids,
                                lineage=include_lineage,
                                datasource_details=True,
                                dataset_schema=True,
                                dataset_expressions=include_expressions,
                                get_artifact_users=False,
                            )
                        used_mode = "scanner"
                    except PowerBIAPIError as exc:
                        if api_mode == "scanner":
                            raise
                        warnings.append(f"Admin Scanner API unavailable; falling back to Workspace API: {exc}")
                        runlog.record(
                            run_id, "warning", "powerbi_scanner_fallback",
                            name="metadata_worker.powerbi", extra={"error": str(exc)},
                        )
                        used_mode = "workspace"

                if used_mode == "workspace":
                    emit_progress({"phase": "scan_workspaces", "message": "Listing workspaces via Workspace REST API"})
                    workspaces_raw = _fetch_via_workspace_api(pbi, cfg, warnings)

            emit_progress({
                "phase": "extract",
                "workspaces_total": len(workspaces_raw),
                "message": f"Transforming metadata from {len(workspaces_raw)} workspace(s)",
            })
            assets, edges, scope_ws_slugs, ext_warnings = extract_powerbi_catalog(
                workspaces_raw,
                datasource_instances,
                service_name=service_name,
                cfg=cfg,
            )
            warnings.extend(ext_warnings)

            event_time = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
            events = build_powerbi_events(
                run_id=run_id,
                event_time=event_time,
                service_id=service_id,
                service_name=service_name,
                assets=assets,
                edges=edges,
                scope_workspaces=scope_ws_slugs,
                warnings=warnings,
            )
            if validator is not None:
                for ev in events:
                    validator.validate(ev)

            emit_progress({
                "phase": "sending",
                "workspaces_total": len(scope_ws_slugs),
                "assets_total": len(assets),
                "edges_total": len(edges),
                "events_total": len(events),
                "events_sent": 0,
                "message": f"Sending {len(events)} metadata batch(es) to LensaData API",
            })

            failures = 0
            with IngestionClient(api_url, token, timeout=60.0) as client:
                for idx, ev in enumerate(events):
                    resp = client.send_raw_event(ev)
                    if resp.status_code >= 300:
                        failures += 1
                        runlog.record(
                            run_id, "error", "powerbi_chunk_failed",
                            name="metadata_worker.powerbi",
                            extra={"batch_index": idx, "status": resp.status_code, "body": resp.text[:300]},
                        )
                    else:
                        emit_progress({
                            "phase": "sending",
                            "workspaces_total": len(scope_ws_slugs),
                            "assets_total": len(assets),
                            "edges_total": len(edges),
                            "events_total": len(events),
                            "events_sent": idx + 1,
                        })

            summary = {
                "api_mode": used_mode,
                "workspaces": len(scope_ws_slugs),
                "assets": len(assets),
                "edges": len(edges),
                "column_edges": 0,
                "warnings": warnings,
            }
            if failures:
                summary["error"] = f"{failures} of {len(events)} Power BI batch(es) failed"
                emit_progress({"phase": "send_failed", **summary}, status="failed")
                return 1, summary

            emit_progress({"phase": "completed", **summary}, status="completed")
            runlog.record(run_id, "info", "powerbi_ingest_finished", name="metadata_worker.powerbi", extra=summary)
            return 0, summary
        finally:
            provider.close()
