"""Snowflake extraction & stateful/legacy ingestion orchestrators."""

from __future__ import annotations

import contextlib
import os
import time
from datetime import datetime, timezone
from typing import Any

from .. import runlog
from ..runlog import log_event
from .catalog import (
    _attach_columns,
    _attach_constraints,
    _attach_ddl,
    _attach_tags,
    _extract_objects,
    build_assets_from_objects,
)
from .common import (
    DEFAULT_CHUNK_ASSETS,
    DEFAULT_CHUNK_BYTES,
    PRODUCER,
    _LoggingCursor,
    _as_bool,
    _fmt_sf_ts,
    _iso,
    _norm,
    _now_iso,
    _resolve_facade_attr,
    _sanitize_error,
    logger,
)
from .connection import build_connection
from .events import build_snowflake_events
from .lineage_core import extract_get_lineage_for_objects
from .lineage_ddl import (
    _schema_map_from_objects,
    build_snowflake_lineage,
    extract_object_dependencies,
)
from .lineage_history import (
    _qh_settings,
    effective_history_start,
    extract_query_history_lineage,
    fetch_access_history_edges_pushdown,
    fetch_access_history_rows,
    fetch_query_history_rows,
    parse_access_history_rows,
    parse_query_history_rows,
    windows_between,
)
from .marketplace import _extract_marketplace_listings
from .sampling import (
    _extract_sample_data,
    _extract_sample_queries,
    extract_dq_current_scores,
)
from .security import _attach_grants, _attach_policies, _extract_semantic_views


def extract_metadata(cfg: dict[str, Any], service_name: str) -> tuple[list[dict[str, Any]], list[str]]:
    """Extract Snowflake objects and convert them to lowercase-FQN asset dicts."""
    assets, _edges, _col_edges, _queries, warnings = extract_metadata_full(cfg, service_name)
    return assets, warnings


def extract_metadata_full(
    cfg: dict[str, Any],
    service_name: str,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]], list[dict[str, Any]], list[dict[str, Any]], list[str]]:
    """Extract Snowflake objects plus lineage (DDL + OBJECT_DEPENDENCIES + optional query history).

    Returns (assets, edges, column_edges, query_lineages, warnings).
    """
    warnings: list[str] = []
    log_event(
        "snowflake_connect_start",
        "info",
        account=str(cfg.get("account") or ""),
        username=str(cfg.get("username") or ""),
        role=str(cfg.get("role") or ""),
        warehouse=str(cfg.get("warehouse") or ""),
        auth_type=str(cfg.get("auth_type") or ""),
        databases_include=list(cfg.get("databases_include") or []),
        include_views=_as_bool(cfg.get("include_views"), True),
        include_ddl=_as_bool(cfg.get("include_ddl"), True),
        include_constraints=_as_bool(cfg.get("include_constraints"), True),
        include_object_tags=_as_bool(cfg.get("include_object_tags"), True),
        include_query_history=_as_bool(cfg.get("include_query_history"), False),
    )
    connect_fn = _resolve_facade_attr("build_connection", build_connection)
    conn = connect_fn(cfg)
    log_event("snowflake_connected", "info")
    try:
        with _LoggingCursor(conn.cursor()) as cur:
            prefix = (service_name or _norm(cfg.get("service_name")) or _norm(cfg.get("account")) or "snowflake").lower()
            t0 = time.monotonic()
            objects = _extract_objects(cur, cfg, warnings)
            log_event("phase_done", "info", phase="tables", objects=len(objects), duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            sv_objects, sv_edges = _extract_semantic_views(cur, cfg, prefix, warnings)
            if sv_objects:
                objects.extend(sv_objects)
            log_event("phase_done", "info", phase="semantic_views", count=len(sv_objects), edges=len(sv_edges), duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            _attach_columns(cur, cfg, objects, warnings)
            log_event("phase_done", "info", phase="columns", columns=sum(len(o["columns"]) for o in objects), duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            _attach_constraints(cur, cfg, objects, warnings)
            _attach_ddl(cur, cfg, objects, warnings)
            log_event("phase_done", "info", phase="constraints_ddl", duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            _attach_tags(cur, cfg, objects, warnings)
            log_event("phase_done", "info", phase="tags", tags=sum(len(o["tags"]) for o in objects), duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            policies_ok = _attach_policies(cur, cfg, objects, warnings)
            log_event("phase_done", "info", phase="policies", refs=sum(len(o.get("policies") or []) for o in objects), ok=policies_ok, duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            grants_ok = _attach_grants(cur, cfg, objects, warnings)
            log_event("phase_done", "info", phase="grants", grants=sum(len(o.get("grants") or []) for o in objects), ok=grants_ok, duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            sampled_n, skipped_n = _extract_sample_data(cur, cfg, objects, warnings)
            log_event("phase_done", "info", phase="sample_data", sampled=sampled_n, skipped=skipped_n, duration_ms=round((time.monotonic() - t0) * 1000, 1))
            t0 = time.monotonic()
            hist_n, starter_n = _extract_sample_queries(cur, cfg, prefix, objects, warnings)
            log_event("phase_done", "info", phase="sample_queries", assets_with_history=hist_n, starter_generated=starter_n, duration_ms=round((time.monotonic() - t0) * 1000, 1))
            dep_edges = extract_object_dependencies(cur, prefix, cfg.get("databases_include") or [], warnings)
            log_event("phase_done", "info", phase="object_dependencies", edges=len(dep_edges))
            query_lineages: list[dict[str, Any]] = []
            include_gl = _as_bool(cfg.get("include_get_lineage"), False)
            gl_table_edges: list[dict[str, Any]] = []
            gl_column_edges: list[dict[str, Any]] = []
            if include_gl:
                gl_table_edges, gl_column_edges, _ = extract_get_lineage_for_objects(
                    cfg, objects, prefix, warnings,
                )
                log_event("phase_done", "info", phase="get_lineage",
                          table_edges=len(gl_table_edges), column_edges=len(gl_column_edges))
            if _as_bool(cfg.get("include_query_history"), False):
                query_lineages = extract_query_history_lineage(
                    cur, cfg, prefix, warnings, schema=_schema_map_from_objects(objects),
                )
                log_event("phase_done", "info", phase="query_history", lineaged_queries=len(query_lineages))
    finally:
        try:
            conn.close()
        except Exception:  # noqa: BLE001
            pass

    assets = build_assets_from_objects(objects, prefix, policies_included=policies_ok, grants_included=grants_ok)
    edges, column_edges = build_snowflake_lineage(
        assets, prefix, list(dep_edges) + list(sv_edges) + gl_table_edges, warnings
    )
    if gl_column_edges:
        seen_col = {
            (c.get("source_asset_key"), c.get("source_column"), c.get("target_asset_key"), c.get("target_column"))
            for c in column_edges
        }
        for ce in gl_column_edges:
            key = (ce.get("source_asset_key"), ce.get("source_column"), ce.get("target_asset_key"), ce.get("target_column"))
            if key in seen_col:
                continue
            seen_col.add(key)
            column_edges.append(ce)
    return assets, edges, column_edges, query_lineages, warnings


def _post_progress(
    api_url: str,
    token: str,
    run_id: str,
    progress: dict[str, Any],
    *,
    status: str | None = None,
    checkpoint_path: str | None = None,
    best_effort: bool = True,
    query_history_watermark: str | None = None,
    access_history_watermark: str | None = None,
    client: Any = None,
) -> None:
    """Push progress (and optionally status) to the API control-plane endpoint."""
    if not api_url or not token or not run_id:
        return
    url = api_url.rstrip("/") + f"/api/v1/ingestion/runs/{run_id}/progress"
    body: dict[str, Any] = {"progress": progress}
    if status:
        body["status"] = status
    if checkpoint_path:
        body["checkpoint_path"] = checkpoint_path
    if query_history_watermark:
        body["query_history_watermark"] = query_history_watermark
    if access_history_watermark:
        body["access_history_watermark"] = access_history_watermark
    headers = {"Authorization": f"Bearer {token}"}
    try:
        if client is not None:
            resp = client.post(url, json=body, headers=headers)
        else:
            import httpx

            with httpx.Client(timeout=10.0) as local_client:
                resp = local_client.post(url, json=body, headers=headers)
        if resp.status_code >= 300 and not best_effort:
            logger.warning("snowflake_progress_failed", extra={"status": resp.status_code, "run_id": run_id})
    except Exception as exc:  # noqa: BLE001 - progress is advisory, never fail the run
        logger.debug("snowflake_progress_error %s", exc)


def _lineage_to_dict(lin: Any) -> dict[str, Any]:
    return {
        "query_id": lin.query_id,
        "dialect": lin.dialect,
        "executed_at": lin.executed_at,
        "target_asset_key": lin.target_asset_key,
        "table_edges": list(lin.table_edges or []),
        "column_edges": list(lin.column_edges or []),
        "target_columns": list(lin.target_columns or []),
        "target_table": dict(lin.target_table or {}),
    }


def _lineage_from_dict(d: dict[str, Any]) -> Any:
    from ..query_history_parser import QueryLineage

    return QueryLineage(
        query_id=str(d.get("query_id") or ""),
        dialect=str(d.get("dialect") or "snowflake"),
        executed_at=str(d.get("executed_at") or "1970-01-01T00:00:00Z"),
        target_asset_key=str(d.get("target_asset_key") or ""),
        table_edges=list(d.get("table_edges") or []),
        column_edges=list(d.get("column_edges") or []),
        target_columns=list(d.get("target_columns") or []),
        target_table=dict(d.get("target_table") or {}) or None,
    )


def _run_ingest_snowflake_legacy(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator=None,
    dry_run: bool = False,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
) -> tuple[int, dict[str, Any]]:
    """Non-resumable, non-checkpointed Snowflake ingest (kept for tests/CLI use)."""
    from ..client import IngestionClient

    cfg = dict(payload.get("connection_config") or {})
    run_id = _norm(payload.get("run_id")) or f"sf-{int(datetime.now(timezone.utc).timestamp())}"
    service_id = _norm(payload.get("service_id"))
    service_name = _norm(payload.get("service_name")) or _norm(cfg.get("service_name")) or "snowflake"

    with runlog.session(run_id, api_url=api_url, token=token):
        log_event(
            "snowflake_run_started",
            "info",
            run_id=run_id,
            service_id=service_id,
            service_name=service_name,
            databases_include=list(cfg.get("databases_include") or []),
        )
        try:
            assets, edges, column_edges, query_lineages, warnings = extract_metadata_full(cfg, service_name)
        except Exception as exc:  # noqa: BLE001 - logged then re-raised
            log_event("snowflake_extract_failed", "error", error=_sanitize_error(str(exc)), error_type=type(exc).__name__)
            raise
        log_event(
            "snowflake_extract_done",
            "info",
            assets=len(assets),
            edges=len(edges),
            column_edges=len(column_edges),
            query_lineages=len(query_lineages),
            warnings=len(warnings),
        )
        scope = {"databases": cfg.get("databases_include") or [], "schemas": cfg.get("schemas_exclude") or [],
                 "include_views": _as_bool(cfg.get("include_views"), True)}
        events = build_snowflake_events(
            assets,
            run_id=run_id,
            service_id=service_id,
            service_name=service_name,
            scope=scope,
            chunk_bytes=chunk_bytes,
            chunk_assets=chunk_assets,
            warnings=warnings,
            edges=edges,
            column_edges=column_edges,
        )
        query_events: list[dict[str, Any]] = []
        if query_lineages:
            from ..query_history_parser import build_query_events

            query_events = build_query_events(
                query_lineages,
                platform="snowflake",
                event_time=_now_iso(),
                batch_size=_qh_settings(cfg)["batch_size"],
                run_id=run_id,
            )
        if validator is not None:
            for ev in events:
                validator.validate(ev)
            for ev in query_events:
                validator.validate(ev)
        summary = {
            "run_id": run_id,
            "assets": len(assets),
            "edges": len(edges),
            "column_edges": len(column_edges),
            "query_events": len(query_events),
            "events": len(events),
            "warnings": warnings,
        }
        if dry_run:
            return 0, summary

        failures = 0
        with IngestionClient(api_url, token, timeout=60.0) as client:
            for i, ev in enumerate(events):
                resp = client.send_raw_event(ev)
                if resp.status_code >= 300:
                    failures += 1
                    logger.error("snowflake_chunk_failed", extra={"batch_index": i, "status": resp.status_code, "body": resp.text[:300], "kind": "snowflake_metadata"})
                else:
                    logger.debug("snowflake_chunk_sent", extra={"batch_index": i, "total": len(events), "status": resp.status_code, "kind": "snowflake_metadata"})
            for i, ev in enumerate(query_events):
                resp = client.send_raw_event(ev)
                if resp.status_code >= 300:
                    failures += 1
                    logger.warning("snowflake_query_chunk_failed", extra={"index": i, "status": resp.status_code, "body": resp.text[:300]})
                else:
                    logger.debug("snowflake_query_chunk_sent", extra={"index": i, "total": len(query_events), "status": resp.status_code})
        summary["failures"] = failures
        if failures:
            summary["error"] = "one or more chunks failed"
        return (1 if failures else 0), summary


def run_ingest_snowflake(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator=None,
    dry_run: bool = False,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
    use_checkpoint: bool | None = None,
) -> tuple[int, dict[str, Any]]:
    """Execute a Snowflake extraction + chunked POST with resumable checkpoints."""
    if use_checkpoint is None:
        env = os.environ.get("SNOWFLAKE_STATEFUL", "1").strip().lower()
        use_checkpoint = env not in ("0", "false", "no", "off")
    if not use_checkpoint:
        return _run_ingest_snowflake_legacy(
            payload, api_url, token, validator=validator, dry_run=dry_run,
            chunk_bytes=chunk_bytes, chunk_assets=chunk_assets,
        )
    return _run_ingest_snowflake_stateful(
        payload, api_url, token, validator=validator, dry_run=dry_run,
        chunk_bytes=chunk_bytes, chunk_assets=chunk_assets,
    )


def _run_ingest_snowflake_stateful(
    payload: dict[str, Any],
    api_url: str,
    token: str,
    *,
    validator=None,
    dry_run: bool = False,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
) -> tuple[int, dict[str, Any]]:
    """Stateful/resumable Snowflake ingest: checkpoint per phase, cursor per query window."""
    import httpx

    from .. import snowflake_checkpoint as ckpt
    from ..client import IngestionClient

    cfg = dict(payload.get("connection_config") or {})
    run_id = _norm(payload.get("run_id")) or f"sf-{int(datetime.now(timezone.utc).timestamp())}"
    service_id = _norm(payload.get("service_id"))
    service_name = _norm(payload.get("service_name")) or _norm(cfg.get("service_name")) or "snowflake"
    prefix = (service_name or "snowflake").lower()
    settings = _qh_settings(cfg)
    include_gl = _as_bool(cfg.get("include_get_lineage"), False)
    include_qh = _as_bool(cfg.get("include_query_history"), False)
    include_ah = _as_bool(cfg.get("include_access_history"), False)
    now = datetime.now(timezone.utc)
    qh_start = effective_history_start(now, settings["lookback_hours"], settings["incremental"], _norm(cfg.get("query_history_watermark")) or None)
    ah_start = effective_history_start(now, settings["lookback_hours"], True, _norm(cfg.get("access_history_watermark")) or None)
    connect_fn = _resolve_facade_attr("build_connection", build_connection)

    with contextlib.ExitStack() as stack:
        stack.enter_context(runlog.session(run_id, api_url=api_url, token=token))
        progress_client: Any = None
        if api_url and token and run_id:
            try:
                progress_client = stack.enter_context(httpx.Client(timeout=10.0))
            except Exception:  # noqa: BLE001
                progress_client = None

        state = ckpt.load_state(run_id)
        if state.get("status") == "completed":
            ckpt.clear_run(run_id)
            state = {}
        resumed = bool(state)
        phases: list[str] = list(state.get("phases") or [])
        progress: dict[str, Any] = dict(state.get("progress") or {})
        warnings: list[str] = list(state.get("warnings") or [])

        def _persist(status: str = "running", progress_extra: dict[str, Any] | None = None) -> str:
            payload_state: dict[str, Any] = {
                "status": status, "phases": phases, "progress": progress, "warnings": warnings,
                "query_history": qh_state,
                "access_history": ah_state,
            }
            path = ckpt.save_state(run_id, payload_state)
            p = progress if progress_extra is None else {**progress, **progress_extra}
            _post_progress(
                api_url, token, run_id, p,
                status="completed" if status == "completed" else None,
                checkpoint_path=path,
                query_history_watermark=qh_state.get("completed_through") if qh_state.get("done") else None,
                access_history_watermark=ah_state.get("completed_through") if ah_state.get("done") else None,
                client=progress_client,
            )
            return path

        def _mark(phase: str, **info: Any) -> None:
            if phase not in phases:
                phases.append(phase)
            progress["phase"] = phase
            progress["phases_done"] = list(phases)
            progress["updated_at"] = _now_iso()
            if info:
                progress.update(info)
            _persist()

        qh_state: dict[str, Any] = dict(state.get("query_history") or {})
        ah_state: dict[str, Any] = dict(state.get("access_history") or {})
        objects: list[dict[str, Any]] = ckpt.load_json(run_id, "objects.json", []) or []
        sv_edges: list[dict[str, Any]] = ckpt.load_json(run_id, "sv_edges.json", []) or []
        dep_edges: list[dict[str, Any]] = ckpt.load_json(run_id, "deps.json", []) or []
        dq_scores: list[dict[str, Any]] = ckpt.load_json(run_id, "dq_scores.json", []) or []
        marketplace_listings: list[dict[str, Any]] = ckpt.load_json(run_id, "marketplace_listings.json", []) or []
        policies_ok: bool = bool(progress.get("policies_ok", False))
        grants_ok: bool = bool(progress.get("grants_ok", False))
        mp_included: bool = bool(progress.get("marketplace_listings_included", False))
        gl_cached = ckpt.load_json(run_id, "get_lineage.json", {}) or {}
        gl_table_edges: list[dict[str, Any]] = list(gl_cached.get("table_edges") or [])
        gl_column_edges: list[dict[str, Any]] = list(gl_cached.get("column_edges") or [])
        ah_cached = ckpt.load_json(run_id, "access_history.json", {}) or {}
        ah_table_edges: list[dict[str, Any]] = list(ah_cached.get("table_edges") or [])
        ah_column_edges: list[dict[str, Any]] = list(ah_cached.get("column_edges") or [])
        cached_extract = ckpt.load_json(run_id, "extract.json", {}) or {}
        assets: list[dict[str, Any]] = cached_extract.get("assets") or []
        edges: list[dict[str, Any]] = cached_extract.get("edges") or []
        column_edges: list[dict[str, Any]] = cached_extract.get("column_edges") or []
        query_lineages: list[Any] = []
        if "query_history" in phases and include_qh:
            for line in ckpt.load_jsonl(run_id, "queries.jsonl"):
                lin = _lineage_from_dict(line)
                if lin.query_id:
                    query_lineages.append(lin)

        scope = {"databases": cfg.get("databases_include") or [], "schemas": cfg.get("schemas_exclude") or [],
                 "include_views": _as_bool(cfg.get("include_views"), True)}

        # --- Phase 1: metadata extract (resumable phase by phase) ------------------
        needs_metadata = ("extract" not in phases) and any(
            p not in phases
            for p in (
                "tables", "semantic_views", "columns", "constraints_ddl", "tags",
                "policies", "grants", "sample_data", "sample_queries", "object_dependencies",
                "dq_scores", "marketplace_listings",
            )
        )
        if needs_metadata:
            log_event("snowflake_run_started", "info", run_id=run_id, service_id=service_id,
                      service_name=service_name, resumed=resumed,
                      databases_include=list(cfg.get("databases_include") or []))
            progress["message"] = "extracting metadata"
            _persist()
            conn = connect_fn(cfg)
            log_event("snowflake_connected", "info")
            try:
                with _LoggingCursor(conn.cursor()) as cur:
                    if "tables" not in phases:
                        t0 = time.monotonic()
                        objects = _extract_objects(cur, cfg, warnings)
                        log_event("phase_done", "info", phase="tables", objects=len(objects),
                                  duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("tables", tables_total=len(objects))
                    else:
                        log_event("phase_resumed", "info", phase="tables", objects=len(objects))

                    if "semantic_views" not in phases:
                        t0 = time.monotonic()
                        sv_objects, sv_edges = _extract_semantic_views(cur, cfg, prefix, warnings)
                        if sv_objects:
                            existing_keys = {(o["database"], o["schema"], o["name"]) for o in objects}
                            for sv in sv_objects:
                                k = (sv["database"], sv["schema"], sv["name"])
                                if k not in existing_keys:
                                    objects.append(sv)
                                    existing_keys.add(k)
                        log_event("phase_done", "info", phase="semantic_views", count=len(sv_objects),
                                  edges=len(sv_edges), duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        ckpt.save_json(run_id, "sv_edges.json", sv_edges)
                        _mark("semantic_views", semantic_views_total=len(sv_objects))
                    else:
                        log_event("phase_resumed", "info", phase="semantic_views", edges=len(sv_edges))

                    if "columns" not in phases:
                        t0 = time.monotonic()
                        _attach_columns(cur, cfg, objects, warnings)
                        cols_total = sum(len(o["columns"]) for o in objects)
                        log_event("phase_done", "info", phase="columns", columns=cols_total,
                                  duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("columns", columns_total=cols_total)
                    else:
                        log_event("phase_resumed", "info", phase="columns")

                    if "constraints_ddl" not in phases:
                        t0 = time.monotonic()
                        _attach_constraints(cur, cfg, objects, warnings)
                        _attach_ddl(cur, cfg, objects, warnings)
                        log_event("phase_done", "info", phase="constraints_ddl",
                                  duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("constraints_ddl")
                    else:
                        log_event("phase_resumed", "info", phase="constraints_ddl")

                    if "tags" not in phases:
                        t0 = time.monotonic()
                        _attach_tags(cur, cfg, objects, warnings)
                        tags_total = sum(len(o["tags"]) for o in objects)
                        log_event("phase_done", "info", phase="tags", tags=tags_total,
                                  duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("tags", tags_total=tags_total)
                    else:
                        log_event("phase_resumed", "info", phase="tags")

                    if "policies" not in phases:
                        t0 = time.monotonic()
                        policies_ok = _attach_policies(cur, cfg, objects, warnings)
                        pol_total = sum(len(o.get("policies") or []) for o in objects)
                        log_event("phase_done", "info", phase="policies", refs=pol_total, ok=policies_ok,
                                  duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("policies", policies_total=pol_total, policies_ok=policies_ok)
                    else:
                        log_event("phase_resumed", "info", phase="policies")

                    if "grants" not in phases:
                        t0 = time.monotonic()
                        grants_ok = _attach_grants(cur, cfg, objects, warnings)
                        grants_total = sum(len(o.get("grants") or []) for o in objects)
                        log_event("phase_done", "info", phase="grants", grants=grants_total, ok=grants_ok,
                                  duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("grants", grants_total=grants_total, grants_ok=grants_ok)
                    else:
                        log_event("phase_resumed", "info", phase="grants")

                    if "sample_data" not in phases:
                        t0 = time.monotonic()
                        sampled_n, skipped_n = _extract_sample_data(cur, cfg, objects, warnings)
                        log_event("phase_done", "info", phase="sample_data", sampled=sampled_n, skipped=skipped_n,
                                  duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("sample_data", sampled_assets=sampled_n)
                    else:
                        log_event("phase_resumed", "info", phase="sample_data")

                    if "sample_queries" not in phases:
                        t0 = time.monotonic()
                        hist_n, starter_n = _extract_sample_queries(cur, cfg, prefix, objects, warnings)
                        log_event("phase_done", "info", phase="sample_queries", assets_with_history=hist_n,
                                  starter_generated=starter_n, duration_ms=round((time.monotonic() - t0) * 1000, 1))
                        ckpt.save_json(run_id, "objects.json", objects)
                        _mark("sample_queries", sample_queries_history=hist_n, sample_queries_starter=starter_n)
                    else:
                        log_event("phase_resumed", "info", phase="sample_queries")

                    if "object_dependencies" not in phases:
                        dep_edges = extract_object_dependencies(cur, prefix, cfg.get("databases_include") or [], warnings)
                        log_event("phase_done", "info", phase="object_dependencies", edges=len(dep_edges))
                        ckpt.save_json(run_id, "deps.json", dep_edges)
                        _mark("object_dependencies", dependencies_total=len(dep_edges))
                    else:
                        log_event("phase_resumed", "info", phase="object_dependencies", edges=len(dep_edges))

                    if "dq_scores" not in phases:
                        if _as_bool(cfg.get("include_dq_scores"), False):
                            t0 = time.monotonic()
                            dq_scores = extract_dq_current_scores(cur, cfg, prefix, warnings)
                            log_event("phase_done", "info", phase="dq_scores", count=len(dq_scores),
                                      duration_ms=round((time.monotonic() - t0) * 1000, 1))
                            ckpt.save_json(run_id, "dq_scores.json", dq_scores)
                        _mark("dq_scores", dq_scores_total=len(dq_scores))
                    else:
                        log_event("phase_resumed", "info", phase="dq_scores", count=len(dq_scores))

                    if "marketplace_listings" not in phases:
                        if _as_bool(cfg.get("include_marketplace_listings"), True):
                            t0 = time.monotonic()
                            marketplace_listings = _extract_marketplace_listings(cur, cfg, prefix, objects, warnings)
                            mp_included = True
                            members_total = sum(len(x.get("member_asset_keys") or []) for x in marketplace_listings)
                            log_event("phase_done", "info", phase="marketplace_listings", count=len(marketplace_listings),
                                      members=members_total, warnings=len(warnings),
                                      duration_ms=round((time.monotonic() - t0) * 1000, 1))
                            ckpt.save_json(run_id, "marketplace_listings.json", marketplace_listings)
                            _mark("marketplace_listings", marketplace_listings_total=len(marketplace_listings),
                                  marketplace_listings_included=True)
                        else:
                            _mark("marketplace_listings", marketplace_listings_total=0,
                                  marketplace_listings_included=False)
                    else:
                        log_event("phase_resumed", "info", phase="marketplace_listings", count=len(marketplace_listings))
            finally:
                try:
                    conn.close()
                except Exception:  # noqa: BLE001
                    pass

        # --- Phase 1b: GET_LINEAGE (opt-in, expensive; chunked checkpoint) ----------
        if include_gl and "get_lineage" not in phases and "get_lineage_unavailable" not in phases:
            gl_state = dict(state.get("get_lineage") or {})
            start_index = int(gl_state.get("next_index", 0) or 0)
            progress["phase"] = "get_lineage"
            progress["get_lineage_done"] = start_index
            progress["get_lineage_total"] = len(objects)
            progress["updated_at"] = _now_iso()
            _persist()

            def _on_gl_chunk(done: int, total: int, t_edges: list[dict[str, Any]], c_edges: list[dict[str, Any]]) -> None:
                ckpt.save_json(run_id, "get_lineage.json", {
                    "next_index": done, "table_edges": t_edges, "column_edges": c_edges,
                })
                progress["get_lineage_done"] = done
                progress["get_lineage_total"] = total
                progress["get_lineage_table_edges"] = len(t_edges)
                progress["get_lineage_column_edges"] = len(c_edges)
                progress["updated_at"] = _now_iso()
                _persist()

            try:
                if not objects:
                    _mark("get_lineage", get_lineage_done=0, get_lineage_total=0)
                else:
                    t_edges, c_edges, _done = extract_get_lineage_for_objects(
                        cfg, objects, prefix, warnings,
                        start_index=start_index,
                        on_chunk=_on_gl_chunk,
                        initial_table_edges=gl_table_edges,
                        initial_column_edges=gl_column_edges,
                    )
                    gl_table_edges, gl_column_edges = t_edges, c_edges
                    ckpt.save_json(run_id, "get_lineage.json", {
                        "next_index": len(objects), "table_edges": t_edges, "column_edges": c_edges,
                    })
                    log_event("phase_done", "info", phase="get_lineage", objects=len(objects),
                              table_edges=len(t_edges), column_edges=len(c_edges))
                    _mark("get_lineage", get_lineage_done=len(objects), get_lineage_total=len(objects),
                          get_lineage_table_edges=len(t_edges), get_lineage_column_edges=len(c_edges))
            except Exception as exc:  # noqa: BLE001 - opt-in capability degrades to warning
                warnings.append(f"GET_LINEAGE unavailable: {_sanitize_error(str(exc))}")
                log_event("get_lineage_failed", "warning", error=_sanitize_error(str(exc)))
                _mark("get_lineage_unavailable")
        elif include_gl and "get_lineage" in phases:
            log_event("phase_resumed", "info", phase="get_lineage", table_edges=len(gl_table_edges),
                      column_edges=len(gl_column_edges))

        if "extract" not in phases:
            t0 = time.monotonic()
            assets = build_assets_from_objects(objects, prefix, policies_included=policies_ok, grants_included=grants_ok)
            edges, column_edges = build_snowflake_lineage(
                assets, prefix, list(dep_edges) + list(sv_edges) + gl_table_edges, warnings
            )
            if gl_column_edges:
                seen_col = {
                    (c.get("source_asset_key"), c.get("source_column"), c.get("target_asset_key"), c.get("target_column"), c.get("edge_source", "snowflake_ddl"))
                    for c in column_edges
                }
                for ce in gl_column_edges:
                    key = (ce.get("source_asset_key"), ce.get("source_column"), ce.get("target_asset_key"), ce.get("target_column"), ce.get("edge_source", "snowflake_ddl"))
                    if key in seen_col:
                        continue
                    seen_col.add(key)
                    column_edges.append(ce)
            ckpt.save_json(run_id, "extract.json", {
                "assets": assets, "edges": edges, "column_edges": column_edges,
            })
            log_event("snowflake_extract_done", "info", assets=len(assets), edges=len(edges),
                      column_edges=len(column_edges), warnings=len(warnings),
                      duration_ms=round((time.monotonic() - t0) * 1000, 1))
            _mark("extract", assets_total=len(assets), edges_total=len(edges),
                  column_edges_total=len(column_edges))
        else:
            log_event("phase_resumed", "info", phase="extract", assets=len(assets), edges=len(edges))

        # --- Phase 2: query history (windowed + cursor + checkpoint) ---------------
        qh_done = ("query_history" in phases) or ("query_history_unavailable" in phases) or (not include_qh)
        if not qh_done:
            if not qh_state:
                qh_state = {
                    "lookback_hours": settings["lookback_hours"],
                    "window_hours": settings["window_hours"],
                    "limit": settings["limit"],
                    "batch_size": settings["batch_size"],
                    "workers": settings["workers"],
                    "incremental": settings["incremental"],
                    "windows": [
                        {"start": _fmt_sf_ts(ws), "end": _fmt_sf_ts(we)}
                        for ws, we in windows_between(qh_start, now, settings["window_hours"])
                    ],
                    "window_index": 0,
                    "cursor": None,
                    "fetched": 0,
                    "parsed_shapes": [],
                    "done": False,
                    "completed_through": None,
                    "truncated": False,
                }
                progress["message"] = "query history"
                progress["phase"] = "query_history"
                progress["updated_at"] = _now_iso()
                _persist()
            if not qh_state.get("done"):
                qconn = None
                try:
                    qconn = connect_fn(cfg)
                except Exception as exc:  # noqa: BLE001
                    warnings.append(f"QUERY_HISTORY connection failed: {_sanitize_error(str(exc))}")
                    log_event("query_history_connection_failed", "warning", error=_sanitize_error(str(exc)))
                if qconn is not None:
                    try:
                        with _LoggingCursor(qconn.cursor()) as qcur:
                            windows = qh_state.get("windows") or []
                            schema = _schema_map_from_objects(objects)
                            seen_shapes = set(qh_state.get("parsed_shapes") or [])
                            last_seen_ts: str | None = None
                            while qh_state["window_index"] < len(windows) and qh_state["fetched"] < qh_state["limit"]:
                                win = windows[qh_state["window_index"]]
                                win_start = datetime.fromisoformat(win["start"].replace("Z", "+00:00"))
                                win_end = datetime.fromisoformat(win["end"].replace("Z", "+00:00"))
                                remaining = qh_state["limit"] - qh_state["fetched"]
                                rows = fetch_query_history_rows(
                                    qcur, cfg.get("databases_include") or [],
                                    window_start=win_start, window_end=win_end,
                                    limit=remaining,
                                    cursor=tuple(qh_state["cursor"]) if qh_state.get("cursor") else None,
                                    include_copy_unload=settings["include_copy_unload"],
                                    prefilter=settings["prefilter_sql"],
                                    dedupe_sql=settings["dedupe_sql"],
                                )
                                if not rows:
                                    qh_state["window_index"] += 1
                                    qh_state["cursor"] = None
                                else:
                                    last = rows[-1]
                                    qh_state["cursor"] = [_iso(last.get("start_time")), _norm(last.get("query_id"))]
                                    last_seen_ts = _iso(last.get("start_time")) or None
                                    qh_state["fetched"] += len(rows)
                                    if len(rows) < remaining:
                                        qh_state["window_index"] += 1
                                        qh_state["cursor"] = None
                                    fresh = []
                                    for r in rows:
                                        h = _norm(r.get("query_parameterized_hash")) or ("text:" + str(hash(" ".join(str(r.get("query_text") or "").split()).lower())))
                                        if h in seen_shapes:
                                            continue
                                        seen_shapes.add(h)
                                        fresh.append(r)
                                    if fresh:
                                        batch_lineages = parse_query_history_rows(
                                            fresh, prefix, workers=qh_state.get("workers", 1), schema=schema,
                                        )
                                        query_lineages.extend(batch_lineages)
                                        ckpt.append_jsonl(run_id, "queries.jsonl", [_lineage_to_dict(l) for l in batch_lineages])
                                progress["query_history"] = {
                                    "fetched": qh_state.get("fetched", 0),
                                    "limit": qh_state.get("limit", settings["limit"]),
                                    "window_index": qh_state.get("window_index", 0),
                                    "windows_total": len(windows),
                                    "parsed": len(query_lineages),
                                    "distinct_shapes": len(seen_shapes),
                                    "incremental": bool(qh_state.get("incremental")),
                                }
                                progress["updated_at"] = _now_iso()
                                _persist(progress_extra={})
                            qh_state["parsed_shapes"] = sorted(seen_shapes)
                            qh_state["done"] = True
                            if qh_state["window_index"] >= len(windows):
                                qh_state["completed_through"] = _fmt_sf_ts(now)
                            else:
                                qh_state["truncated"] = True
                                qh_state["completed_through"] = last_seen_ts or _fmt_sf_ts(now)
                                warnings.append(
                                    f"QUERY_HISTORY hit the limit ({qh_state['limit']} shapes); "
                                    "watermark advanced to the last processed query — run again to continue"
                                )
                    except Exception as exc:  # noqa: BLE001 - degrade gracefully
                        warnings.append(f"QUERY_HISTORY unavailable (ACCOUNT_USAGE privileges?): {_sanitize_error(str(exc))}")
                        log_event("query_history_failed", "warning", error=_sanitize_error(str(exc)))
                        qh_state["done"] = True
                        _mark("query_history_unavailable")
                    finally:
                        try:
                            qconn.close()
                        except Exception:  # noqa: BLE001
                            pass
                else:
                    qh_state["done"] = True
                if qh_state.get("done") and "query_history" not in phases and "query_history_unavailable" not in phases:
                    log_event("phase_done", "info", phase="query_history", lineaged_queries=len(query_lineages),
                              fetched=qh_state.get("fetched", 0), limit=qh_state.get("limit", settings["limit"]),
                              watermark=qh_state.get("completed_through"))
                    _mark("query_history", lineaged_queries_total=len(query_lineages))
        _persist(progress_extra={})

        # --- Phase 2b: ACCESS_HISTORY (SQL pushdown native table + column lineage) --
        ah_done = ("access_history" in phases) or ("access_history_unavailable" in phases) or (not include_ah)
        if not ah_done:
            if not ah_state:
                ah_state = {
                    "lookback_hours": settings["lookback_hours"],
                    "mode": "sql_pushdown",
                    "start": _fmt_sf_ts(ah_start),
                    "end": _fmt_sf_ts(now),
                    "table_edges": 0,
                    "column_edges": 0,
                    "done": False,
                    "completed_through": None,
                }
                progress["message"] = "access history"
                progress["phase"] = "access_history"
                progress["updated_at"] = _now_iso()
                _persist()
            if not ah_state.get("done"):
                aconn = None
                try:
                    aconn = connect_fn(cfg)
                except Exception as exc:  # noqa: BLE001
                    warnings.append(f"ACCESS_HISTORY connection failed: {_sanitize_error(str(exc))}")
                if aconn is not None:
                    try:
                        with _LoggingCursor(aconn.cursor()) as acur:
                            dbs_inc = list(cfg.get("databases_include") or [])
                            t_ah = time.monotonic()
                            if dbs_inc:
                                t_edges, c_edges = fetch_access_history_edges_pushdown(
                                    acur, dbs_inc, window_start=ah_start, window_end=now, service_name=prefix,
                                )
                            else:
                                raw_rows = fetch_access_history_rows(
                                    acur, dbs_inc, window_start=ah_start, window_end=now,
                                    limit=settings["limit"], cursor=None,
                                )
                                t_edges, c_edges = parse_access_history_rows(raw_rows, prefix, db_scope=set())
                            ah_table_edges = list(t_edges)
                            ah_column_edges = list(c_edges)
                            ckpt.save_json(run_id, "access_history.json", {
                                "table_edges": ah_table_edges,
                                "column_edges": ah_column_edges,
                            })
                            ah_state["table_edges"] = len(ah_table_edges)
                            ah_state["column_edges"] = len(ah_column_edges)
                            ah_state["done"] = True
                            ah_state["completed_through"] = _fmt_sf_ts(now)
                            progress["access_history"] = {
                                "mode": "sql_pushdown" if dbs_inc else "row_scan",
                                "table_edges": len(ah_table_edges),
                                "column_edges": len(ah_column_edges),
                                "duration_ms": round((time.monotonic() - t_ah) * 1000, 1),
                            }
                            progress["updated_at"] = _now_iso()
                            _persist(progress_extra={})
                    except Exception as exc:  # noqa: BLE001
                        warnings.append(f"ACCESS_HISTORY unavailable (Enterprise edition / privileges?): {_sanitize_error(str(exc))}")
                        log_event("access_history_failed", "warning", error=_sanitize_error(str(exc)))
                        ah_state["done"] = True
                        _mark("access_history_unavailable")
                    finally:
                        try:
                            aconn.close()
                        except Exception:  # noqa: BLE001
                            pass
                else:
                    ah_state["done"] = True
                if ah_state.get("done") and "access_history" not in phases and "access_history_unavailable" not in phases:
                    log_event("phase_done", "info", phase="access_history",
                              table_edges=len(ah_table_edges), column_edges=len(ah_column_edges),
                              watermark=ah_state.get("completed_through"))
                    _mark("access_history")
        _persist(progress_extra={})

        # Merge ACCESS_HISTORY edges into the outbound snowflake edge lists (deduped).
        if ah_table_edges:
            seen_e = {
                (e.get("source_asset_key"), e.get("target_asset_key"), e.get("edge_source", "snowflake_ddl"))
                for e in edges
            }
            for te in ah_table_edges:
                k = (te.get("source_asset_key"), te.get("target_asset_key"), te.get("edge_source", "snowflake_access_history"))
                if k not in seen_e:
                    seen_e.add(k)
                    edges.append(te)
            progress["edges_total"] = len(edges)
        if ah_column_edges:
            seen_c = {
                (c.get("source_asset_key"), c.get("source_column"), c.get("target_asset_key"), c.get("target_column"), c.get("edge_source", "snowflake_ddl"))
                for c in column_edges
            }
            for ce in ah_column_edges:
                k = (ce.get("source_asset_key"), ce.get("source_column"), ce.get("target_asset_key"), ce.get("target_column"), ce.get("edge_source", "snowflake_access_history"))
                if k not in seen_c:
                    seen_c.add(k)
                    column_edges.append(ce)
            progress["column_edges_total"] = len(column_edges)

        # --- Phase 3: POST all events (idempotent on resume) ------------------------
        if "send" not in phases:
            from ..query_history_parser import build_query_events

            q_events: list[dict[str, Any]] = []
            if query_lineages:
                q_events = build_query_events(
                    query_lineages, platform="snowflake",
                    event_time=_now_iso(), batch_size=settings["batch_size"], run_id=run_id,
                )
            snow_events = build_snowflake_events(
                assets, run_id=run_id, service_id=service_id, service_name=service_name,
                scope=scope, chunk_bytes=chunk_bytes, chunk_assets=chunk_assets,
                warnings=warnings, edges=edges, column_edges=column_edges,
                finalize=len(q_events) == 0,
                policies_included=policies_ok,
                grants_included=grants_ok,
                dq_scores=dq_scores if len(q_events) == 0 else None,
                marketplace_listings=marketplace_listings,
                marketplace_listings_included=mp_included,
            )
            all_events = list(snow_events)
            if q_events:
                all_events.extend(q_events)
                all_events.append({
                    "event_type": "COMPLETE",
                    "event_time": _now_iso(),
                    "producer": PRODUCER,
                    "run_id": run_id,
                    "job": {"namespace": "snowflake", "name": service_name or "ingest"},
                    "metadata": {
                        "lensadata_snowflake": {
                            "batch_index": len(snow_events) + len(q_events),
                            "batch_total": len(snow_events) + len(q_events) + 1,
                            "is_final": True,
                            "finalize": True,
                            "policies_included": policies_ok,
                            "grants_included": grants_ok,
                            "marketplace_listings_included": mp_included,
                            "service_id": service_id,
                            "service_name": service_name,
                            "scope": scope,
                            "assets": [],
                            "edges": [],
                            "column_edges": [],
                            "dq_scores": dq_scores,
                            "marketplace_listings": [],
                            "warnings": warnings,
                        }
                    },
                })
            if validator is not None:
                for ev in all_events:
                    validator.validate(ev)
            if dry_run:
                return 0, {
                    "run_id": run_id, "assets": len(assets), "edges": len(edges),
                    "column_edges": len(column_edges), "query_lineages": len(query_lineages),
                    "events": len(all_events), "warnings": warnings, "failures": 0,
                }

            progress["events_total"] = len(all_events)
            progress["events_sent"] = 0
            progress["message"] = "sending events"
            progress["updated_at"] = _now_iso()
            _persist()
            failures: list[dict[str, Any]] = []
            with IngestionClient(api_url, token, timeout=60.0) as client:
                for idx, ev in enumerate(all_events):
                    resp = client.send_raw_event(ev)
                    if resp.status_code >= 300:
                        failures.append({"index": idx, "status": resp.status_code, "body": resp.text[:300]})
                        logger.error("snowflake_chunk_failed", extra={"batch_index": idx, "status": resp.status_code, "body": resp.text[:300]})
                    else:
                        logger.debug("snowflake_chunk_sent", extra={"batch_index": idx, "total": len(all_events), "status": resp.status_code})
                    progress["events_sent"] = idx + 1
                    if (idx + 1) % 5 == 0 or idx == len(all_events) - 1:
                        progress["updated_at"] = _now_iso()
                        _persist()
            if failures:
                err = "; ".join(f"#{f['index']} HTTP {f['status']}: {f['body']}" for f in failures[:5])
                log_event("snowflake_send_failed", "error", failures=len(failures), error=err)
                progress["message"] = "send failed"
                progress["send_failures"] = len(failures)
                progress["updated_at"] = _now_iso()
                _persist()
                return 1, {
                    "run_id": run_id, "assets": len(assets), "edges": len(edges),
                    "column_edges": len(column_edges), "query_lineages": len(query_lineages),
                    "events": len(all_events), "warnings": warnings, "failures": failures,
                    "error": "one or more chunks failed",
                }
            phases.append("send")
            phases.append("finalize")
            progress["phase"] = "completed"
            progress["phases_done"] = list(phases)
            progress["message"] = "completed"
            progress["updated_at"] = _now_iso()
            _persist(status="completed")
            return 0, {
                "run_id": run_id, "assets": len(assets), "edges": len(edges),
                "column_edges": len(column_edges), "query_lineages": len(query_lineages),
                "events": len(all_events), "warnings": warnings, "failures": 0,
            }

        # Resume path: send+finalize already completed.
        progress["phase"] = "completed"
        progress["message"] = "completed"
        progress["updated_at"] = _now_iso()
        _persist(status="completed")
        return 0, {
            "run_id": run_id, "assets": len(assets), "edges": len(edges),
            "column_edges": len(column_edges), "query_lineages": len(query_lineages),
            "events": int(progress.get("events_total", 0) or 0),
            "warnings": warnings, "failures": 0,
        }
