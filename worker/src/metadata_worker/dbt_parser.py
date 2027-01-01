"""dbt artifact parser: manifest.json (+ optional catalog.json, run_results.json)
to LensaData ingestion events (``metadata.lensadata_dbt`` facet).

Also derives best-effort column lineage from compiled SQL (``sql_lineage.py``)
and explicit ``column.meta.source_column`` references.
"""

from __future__ import annotations

import heapq
import json
import logging
import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from . import runlog
from .sql_lineage import extract_column_edges

logger = logging.getLogger("metadata_worker.dbt")

_SOURCE_COL_REF_RE = re.compile(r"^([\w$]+)\.([\w$]+)$")


def _log_dbt(message: str, level: str = "debug", **extra) -> None:
    runlog.log_event(message, level, name="metadata_worker.dbt", **extra)

RESOURCE_TYPES = {"model", "seed", "snapshot", "source"}
MAX_CODE_BYTES = 8192
MAX_MESSAGE_CHARS = 500
DEFAULT_CHUNK_BYTES = 750_000
DEFAULT_CHUNK_ASSETS = 200
DEFAULT_PLATFORM = "unknown"

@dataclass
class DbtModel:
    """Normalized dbt asset ready for ingestion."""

    asset_key: str
    platform: str
    database: str
    schema: str
    name: str
    asset_type: str
    description: str = ""
    domain_slug: str = "default"
    dbt_unique_id: str = ""
    materialization: str = ""
    package_name: str = ""
    tags: list[str] = field(default_factory=list)
    meta: dict[str, Any] = field(default_factory=dict)
    owner_hint: str = ""
    catalog_stats: dict[str, Any] = field(default_factory=dict)
    catalog_comment: str = ""
    columns: list[dict[str, Any]] = field(default_factory=list)
    run_status: dict[str, Any] | None = None
    depends_on: list[str] = field(default_factory=list)


def _truncate_bytes(value: str | None, limit: int) -> str:
    if not value:
        return ""
    encoded = value.encode("utf-8", errors="ignore")
    if len(encoded) <= limit:
        return value
    return encoded[:limit].decode("utf-8", errors="ignore")


def _truncate_chars(value: str | None, limit: int) -> str:
    if not value:
        return ""
    return value[:limit]


def canonical_asset_key(platform: str, database: str, schema: str, name: str) -> str:
    """Return canonical lowercase 4-segment FQN."""
    return f"{platform}.{database}.{schema}.{name}".lower().strip()


def resolve_domain(meta: dict[str, Any], tags: list[str], known_slugs: set[str] | None = None) -> str:
    """Pass through a lowercase domain candidate: meta.lensadata_domain -> first tag -> 'default'.

    Domains are dynamic (managed in the Admin panel); the backend resolves the
    candidate against the domains table (active only) and falls back to 'default'.
    """
    candidate = str(meta.get("lensadata_domain") or "").strip().lower()
    if candidate:
        return candidate
    for tag in tags:
        t = str(tag).strip().lower()
        if t:
            return t
    return "default"


def resolve_owner(meta: dict[str, Any]) -> str:
    for key in ("lensadata_owner", "owner"):
        value = meta.get(key)
        if value:
            return _truncate_chars(str(value), 256)
    return ""


def _load_json(path: Path) -> dict[str, Any] | None:
    if not path.is_file():
        return None
    with path.open(encoding="utf-8") as fh:
        return json.load(fh)


def _node_asset_type(node: dict[str, Any]) -> str:
    rt = node.get("resource_type", "")
    if rt == "model":
        return "model"
    if rt in ("seed", "snapshot", "source"):
        return rt
    return "model"


def _build_columns(
    node: dict[str, Any],
    catalog_node: dict[str, Any] | None,
) -> list[dict[str, Any]]:
    manifest_cols = node.get("columns") or {}
    catalog_cols = (catalog_node or {}).get("columns") or {}
    # Case-insensitive catalogs (Snowflake returns uppercase column names) must
    # match the manifest's lowercase keys; keep the manifest name when both exist.
    catalog_by_lower = {str(k).lower(): v for k, v in catalog_cols.items()}
    names: list[str] = []
    seen_lower: set[str] = set()
    for name in manifest_cols:
        key = str(name).lower()
        if key not in seen_lower:
            seen_lower.add(key)
            names.append(str(name))
    for name in catalog_cols:
        key = str(name).lower()
        if key not in seen_lower:
            seen_lower.add(key)
            names.append(str(name))

    columns: list[dict[str, Any]] = []
    for idx, name in enumerate(names):
        mcol = manifest_cols.get(name) or manifest_cols.get(name.upper()) or manifest_cols.get(name.lower()) or {}
        ccol = catalog_cols.get(name) or catalog_by_lower.get(str(name).lower()) or {}
        ordinal = ccol.get("index", idx + 1)
        data_type = str(ccol.get("type") or mcol.get("data_type") or "").strip()
        desc = mcol.get("description") or ccol.get("comment") or ""
        tags = list(mcol.get("tags") or [])
        meta = dict(mcol.get("meta") or {})
        if ccol.get("comment") and not mcol.get("description"):
            meta.setdefault("comment_source", "catalog")
        col_out: dict[str, Any] = {
            "name": str(name),
            "ordinal_position": int(ordinal),
            "data_type": data_type,
            "description": str(desc or ""),
            "tags": [str(t) for t in tags],
            "meta": meta,
        }
        constraints = list(mcol.get("constraints") or [])
        if constraints:
            col_out["constraints"] = constraints
        if mcol.get("quote") is not None:
            col_out["quote"] = bool(mcol.get("quote"))
        columns.append(col_out)
    columns.sort(key=lambda c: (c["ordinal_position"], c["name"]))
    return columns


def _run_status(result: dict[str, Any] | None) -> dict[str, Any] | None:
    if not result:
        return None
    status = str(result.get("status") or "").strip().lower()
    if not status:
        return None
    timing = result.get("timing") or []
    completed_at = ""
    for entry in reversed(timing):
        if entry.get("completed_at"):
            completed_at = str(entry["completed_at"])
            break
    duration_ms: float | None = None
    exec_time = result.get("execution_time")
    if isinstance(exec_time, (int, float)):
        duration_ms = round(float(exec_time) * 1000.0, 3)
    return {
        "status": status,
        "duration_ms": duration_ms,
        "completed_at": completed_at,
        "message": _truncate_chars(str(result.get("message") or ""), MAX_MESSAGE_CHARS),
    }


def _resolve_compiled_sql(target: Path, node: dict[str, Any]) -> str:
    """Return compiled SQL for a manifest node: compiled_code or target/compiled file."""
    code = node.get("compiled_code")
    if code:
        return str(code)
    original = node.get("original_file_path")
    package = node.get("package_name") or ""
    if original:
        candidates = [
            target / "compiled" / package / str(original),
            target / "compiled" / str(original),
        ]
        for path in candidates:
            if path.is_file():
                try:
                    return path.read_text(encoding="utf-8")
                except OSError:
                    pass
    return ""


def _derive_column_edges(
    target: Path,
    models: list[DbtModel],
    manifest_nodes: dict[str, Any],
    manifest_sources: dict[str, Any],
    platform: str | None = None,
) -> list[dict[str, Any]]:
    """Column lineage from compiled SQL plus explicit column.meta.source_column."""
    columns_by_uid = {m.dbt_unique_id: [{"name": c["name"]} for c in m.columns] for m in models}
    assets_by_uid: dict[str, dict[str, Any]] = {}
    for m in models:
        assets_by_uid[m.dbt_unique_id] = {
            "unique_id": m.dbt_unique_id,
            "asset_key": m.asset_key,
            "name": m.name,
            "columns": columns_by_uid[m.dbt_unique_id],
        }

    by_name: dict[str, dict[str, Any]] = {}
    for m in models:
        asset_entry = assets_by_uid[m.dbt_unique_id]
        by_name.setdefault(m.name.lower(), asset_entry)
        by_name.setdefault(m.asset_key.split(".")[-1].lower(), asset_entry)
        by_name.setdefault(m.asset_key.lower(), asset_entry)
        by_name.setdefault(f"{m.schema.lower()}.{m.name.lower()}", asset_entry)
        by_name.setdefault(f"{m.database.lower()}.{m.schema.lower()}.{m.name.lower()}", asset_entry)

    def resolve_base(table_name: str) -> dict[str, Any] | None:
        return by_name.get(str(table_name or "").strip().lower())

    edges: list[dict[str, Any]] = []
    seen: set[tuple[str, str, str, str]] = set()

    def add_edge(src_key: str, src_col: str, tgt_key: str, tgt_col: str, transform: str) -> None:
        if not src_key or not tgt_key or src_key == tgt_key:
            return
        key = (src_key, src_col.lower(), tgt_key, tgt_col.lower())
        if key in seen:
            return
        seen.add(key)
        edges.append(
            {
                "source_asset_key": src_key,
                "source_column": src_col,
                "target_asset_key": tgt_key,
                "target_column": tgt_col,
                "transform": transform,
            }
        )

    # 1) Explicit column.meta.source_column references ("table.column / other.col").
    for m in models:
        for col in m.columns:
            meta = col.get("meta") or {}
            ref = meta.get("source_column")
            if not ref or str(ref).startswith("derived:"):
                continue
            refs = [r.strip() for r in str(ref).split("/") if r.strip()]
            for r in refs:
                match = _SOURCE_COL_REF_RE.match(r)
                if not match:
                    continue
                src_asset = resolve_base(match.group(1))
                if not src_asset:
                    continue
                src_col = next(
                    (c["name"] for c in src_asset["columns"] if c["name"].upper() == match.group(2).upper()),
                    None,
                )
                tgt_col = next(
                    (c["name"] for c in columns_by_uid[m.dbt_unique_id] if c["name"].upper() == col["name"].upper()),
                    None,
                )
                if src_col and tgt_col:
                    add_edge(
                        src_asset["asset_key"],
                        src_col,
                        m.asset_key,
                        tgt_col,
                        "Derived" if len(refs) > 1 else "Direct",
                    )

    # 2) Compiled SQL lineage for model nodes.
    for m in models:
        if m.asset_type != "model":
            continue
        node = manifest_nodes.get(m.dbt_unique_id) or {}
        sql = _resolve_compiled_sql(target, node)
        if not sql:
            continue
        self_asset = assets_by_uid[m.dbt_unique_id]
        for edge in extract_column_edges(sql, self_asset, resolve_base, dialect=platform):
            src = edge["fromAsset"]
            # Normalize source column to the declared casing of the upstream asset.
            raw_col = edge["fromColumn"]
            canonical_col = next(
                (c["name"] for c in src["columns"] if c["name"].lower() == raw_col.lower()),
                raw_col.lower(),
            )
            add_edge(src["asset_key"], canonical_col, m.asset_key, edge["toColumn"], edge.get("transform", "SQL"))

    return edges


def _extract_quality_assertions(
    manifest: dict[str, Any],
    run_results: dict[str, Any] | None,
    models: list[DbtModel],
) -> list[dict[str, Any]]:
    """Map dbt test nodes to enriched quality_assertions (manifest + run_results)."""
    models_by_uid = {m.dbt_unique_id: m for m in models}
    run_by_uid: dict[str, dict[str, Any]] = {}
    for res in (run_results or {}).get("results") or []:
        uid = res.get("unique_id")
        if uid:
            run_by_uid[uid] = res

    assertions: list[dict[str, Any]] = []
    seen: set[tuple[str, str, str, str]] = set()
    for uid, node in (manifest.get("nodes") or {}).items():
        if node.get("resource_type") != "test":
            continue
        attached = str(node.get("attached_node") or "").strip()
        deps = list((node.get("depends_on") or {}).get("nodes") or [])
        targets: list[DbtModel] = []
        if attached in models_by_uid:
            targets.append(models_by_uid[attached])
        if not targets:
            for d in deps:
                if d in models_by_uid:
                    targets.append(models_by_uid[d])
            targets = targets[:1]
        if not targets:
            continue
        target = targets[0]

        test_meta = node.get("test_metadata") or {}
        kwargs = dict(test_meta.get("kwargs") or {})
        config = node.get("config") or {}
        cfg_meta = config.get("meta") if isinstance(config.get("meta"), dict) else {}
        top_meta = node.get("meta") if isinstance(node.get("meta"), dict) else {}
        # meta: combine config.meta + top-level meta (top-level fills gaps).
        node_meta: dict[str, Any] = {}
        node_meta.update(cfg_meta or {})
        for k, v in (top_meta or {}).items():
            node_meta.setdefault(k, v)

        col = str(kwargs.get("column_name") or node.get("column_name") or node_meta.get("column_name") or "")
        if not col:
            node_name = str(node.get("name") or "")
            for c in target.columns:
                cname = c["name"]
                if node_name.startswith(f"{cname}_") or node_name.endswith(f"_{cname}") or f"_{cname}_" in node_name:
                    col = cname
                    break

        test_name = str(test_meta.get("name") or node.get("name") or "")
        if "unique" in test_name:
            atype = "unique"
        elif "not_null" in test_name:
            atype = "not_null"
        elif "freshness" in test_name:
            atype = "freshness"
        else:
            atype = "custom"

        res = run_by_uid.get(uid) or {}
        raw_status = str(res.get("status") or "").strip().lower()
        if not raw_status:
            status = "not_run"
        else:
            status = {
                "pass": "pass", "success": "pass", "fail": "fail", "error": "error",
                "warn": "warn", "skipped": "skipped",
            }.get(raw_status, raw_status)
        run_at = ""
        for timing in reversed(res.get("timing") or []):
            if timing.get("completed_at"):
                run_at = str(timing["completed_at"])
                break

        dimension = str(node_meta.get("dimension") or kwargs.get("dimension") or "").strip().lower()
        severity = str(config.get("severity") or "").strip().lower()
        blocking_val = node_meta.get("blocking")
        if blocking_val is None:
            blocking_val = kwargs.get("blocking")
        blocking: bool | None = None
        if isinstance(blocking_val, bool):
            blocking = blocking_val
        elif isinstance(blocking_val, str) and blocking_val.lower() in ("true", "false"):
            blocking = blocking_val.lower() == "true"

        threshold_pct = kwargs.get("threshold_pct")
        if not isinstance(threshold_pct, (int, float)):
            threshold_pct = None

        name = str(node.get("name") or uid)
        key = (target.asset_key, atype, col.lower(), name)
        if key in seen:
            continue
        seen.add(key)
        failures = res.get("failures")
        if not isinstance(failures, int):
            failures = None
        exec_time = res.get("execution_time")
        if not isinstance(exec_time, (int, float)):
            exec_time = None
        compiled_code = str(res.get("compiled_code") or node.get("compiled_code") or "")
        last_result: dict[str, Any] = {"message": str(res.get("message") or "")[:500]}
        if failures is not None:
            last_result["failures"] = failures
        if exec_time is not None:
            last_result["execution_time"] = exec_time
        if res.get("status"):
            last_result["status"] = str(res.get("status"))
        if res.get("timing"):
            last_result["timing"] = res.get("timing")
        assertion: dict[str, Any] = {
            "asset_key": target.asset_key,
            "column_name": col,
            "assertion_type": atype,
            "name": name,
            "config": {"dbt_unique_id": uid, "test_metadata": test_meta} if test_meta else {"dbt_unique_id": uid},
            "status": status,
            "last_result": last_result,
            "last_run_at": run_at,
            "dimension": dimension,
            "severity": severity,
            "level": "column" if col else "model",
            "dbt_unique_id": uid,
            "attached_node": attached,
            "alias": str(config.get("alias") or node.get("alias") or ""),
            "original_file_path": str(node.get("original_file_path") or ""),
            "fail_calc": str(config.get("fail_calc") or ""),
            "warn_if": str(config.get("warn_if") or ""),
            "error_if": str(config.get("error_if") or ""),
            "where": str(config.get("where") or kwargs.get("filter") or ""),
            "raw_code": _truncate_bytes(str(node.get("raw_code") or ""), MAX_CODE_BYTES),
            "compiled_code": _truncate_bytes(compiled_code, MAX_CODE_BYTES),
            "tags": [str(t) for t in (node.get("tags") or config.get("tags") or [])],
            "message": str(res.get("message") or "")[:500],
            "source": "dbt",
            "kwargs": kwargs,
            "test_metadata": test_meta,
            "meta": node_meta,
            "timing": res.get("timing") or [],
        }
        if blocking is not None:
            assertion["blocking"] = blocking
        if threshold_pct is not None:
            assertion["threshold_pct"] = threshold_pct
        if failures is not None:
            assertion["failures"] = failures
        if exec_time is not None:
            assertion["execution_time"] = exec_time
        assertions.append(assertion)
    return assertions


def topological_order(models: list[DbtModel]) -> list[DbtModel]:
    """Order assets upstream-first using O((V+E) log V) Kahn's algorithm with deterministic tie-breaking."""
    by_key = {m.asset_key: m for m in models}
    in_degree: dict[str, int] = {key: 0 for key in by_key}
    dependents: dict[str, list[str]] = {key: [] for key in by_key}
    for m in models:
        seen_deps: set[str] = set()
        for dep in m.depends_on:
            if dep in by_key and dep != m.asset_key and dep not in seen_deps:
                seen_deps.add(dep)
                in_degree[m.asset_key] += 1
                dependents[dep].append(m.asset_key)

    ready = [key for key, deg in in_degree.items() if deg == 0]
    heapq.heapify(ready)
    ordered: list[DbtModel] = []
    emitted: set[str] = set()
    while ready:
        key = heapq.heappop(ready)
        ordered.append(by_key[key])
        emitted.add(key)
        for nxt in dependents[key]:
            in_degree[nxt] -= 1
            if in_degree[nxt] == 0:
                heapq.heappush(ready, nxt)

    if len(ordered) < len(by_key):
        # Cycle or unresolved dependency: keep deterministic sorted order for remaining nodes.
        for key in sorted(k for k in by_key if k not in emitted):
            ordered.append(by_key[key])
    return ordered


def load_dbt_artifacts(
    target_dir: str | Path,
) -> tuple[dict[str, Any], dict[str, Any] | None, dict[str, Any] | None]:
    """Load manifest.json, optional catalog.json, and optional run_results.json once."""
    target = Path(target_dir)
    manifest = _load_json(target / "manifest.json")
    if manifest is None:
        raise FileNotFoundError(f"manifest.json not found in {target}")
    catalog = _load_json(target / "catalog.json")
    run_results = _load_json(target / "run_results.json")
    return manifest, catalog, run_results


def parse_dbt_target(
    target_dir: str | Path,
    platform: str | None = None,
    known_domain_slugs: set[str] | None = None,
    service_name: str | None = None,
    *,
    manifest: dict[str, Any] | None = None,
    catalog: dict[str, Any] | None = None,
    run_results: dict[str, Any] | None = None,
) -> tuple[list[DbtModel], str, list[dict[str, Any]]]:
    """Parse dbt target dir and return (models, run_id, column_edges)."""
    target = Path(target_dir)
    if manifest is None:
        manifest, loaded_catalog, loaded_run_results = load_dbt_artifacts(target)
        if catalog is None:
            catalog = loaded_catalog
        if run_results is None:
            run_results = loaded_run_results
    _log_dbt("dbt_artifacts_loaded", target_dir=str(target), manifest=manifest is not None,
             catalog=catalog is not None, run_results=run_results is not None)
    if catalog is None:
        logger.warning("catalog.json not found in %s; physical column types unavailable", target)
    if run_results is None:
        logger.warning("run_results.json not found in %s; run status unavailable", target)

    manifest_meta = manifest.get("metadata") or {}
    resolved_platform = (platform or manifest_meta.get("adapter_type") or DEFAULT_PLATFORM).strip().lower()
    # `service` is the first FQN segment: explicit service_name, else platform.
    resolved_service = (service_name or resolved_platform).strip().lower() or resolved_platform
    invocation_id = str(manifest_meta.get("invocation_id") or "").strip()
    run_id = f"dbt-{invocation_id}" if invocation_id else "dbt-unknown"
    project_meta = {
        "dbt_version": str(manifest_meta.get("dbt_version") or ""),
        "dbt_schema_version": str(manifest_meta.get("dbt_schema_version") or ""),
        "project_name": str(manifest_meta.get("project_name") or ""),
        "adapter_type": str(manifest_meta.get("adapter_type") or ""),
        "generated_at": str(manifest_meta.get("generated_at") or ""),
        "invocation_id": invocation_id,
    }

    catalog_nodes = (catalog or {}).get("nodes") or {}
    catalog_sources = (catalog or {}).get("sources") or {}
    run_by_uid: dict[str, dict[str, Any]] = {}
    for res in (run_results or {}).get("results") or []:
        uid = res.get("unique_id")
        if uid:
            run_by_uid[uid] = res

    manifest_nodes = manifest.get("nodes") or {}
    manifest_sources = manifest.get("sources") or {}
    models_by_uid: dict[str, DbtModel] = {}

    def parse_node(node: dict[str, Any], is_source: bool) -> DbtModel | None:
        uid = str(node.get("unique_id") or "")
        rt = node.get("resource_type") or ("source" if is_source else "")
        if rt not in RESOURCE_TYPES:
            return None
        database = str(node.get("database") or "")
        schema = str(node.get("schema") or "")
        name = str(
            node.get("alias")
            if not is_source and node.get("alias")
            else node.get("identifier") or node.get("name") or ""
        )
        if not database or not schema or not name:
            logger.warning("skipping %s: incomplete database/schema/name", uid)
            return None
        asset_key = canonical_asset_key(resolved_service, database, schema, name)
        raw_meta = dict(node.get("meta") or {})
        config = node.get("config") or {}
        if not raw_meta and config.get("meta"):
            raw_meta = dict(config.get("meta") or {})
        tags = [str(t) for t in (node.get("tags") or config.get("tags") or [])]
        cat = (catalog_sources if is_source else catalog_nodes).get(uid) if catalog else None
        materialization = str(config.get("materialized") or "") if not is_source else "source"
        columns = _build_columns(node, cat)
        dbt_meta: dict[str, Any] = {}
        # Custom model meta: keep known keys at top level AND full raw meta for lossless storage.
        for key in ("data_product", "data_domain", "data_owner", "source_system", "dq_filter"):
            if key in raw_meta and raw_meta[key] is not None:
                dbt_meta[key] = raw_meta[key]
        if raw_meta:
            dbt_meta["meta"] = dict(raw_meta)
        dbt_section: dict[str, Any] = {}
        raw_code = node.get("raw_code") or ""
        compiled_code = node.get("compiled_code") or ""
        if raw_code:
            dbt_section["raw_code"] = _truncate_bytes(str(raw_code), MAX_CODE_BYTES)
        if compiled_code:
            dbt_section["compiled_code"] = _truncate_bytes(str(compiled_code), MAX_CODE_BYTES)
        # Model config (technical properties).
        config_out: dict[str, Any] = {}
        if not is_source:
            for cfg_key in (
                "materialized", "incremental_strategy", "unique_key", "on_schema_change", "full_refresh",
                "cluster_by", "transient", "access", "persist_docs", "contract", "post-hook", "pre-hook",
            ):
                if cfg_key in config and config.get(cfg_key) not in (None, "", [], {}):
                    config_out[cfg_key] = config[cfg_key]
        dbt_section["config"] = config_out
        for fld in ("unique_id", "version", "latest_version", "primary_key", "group"):
            if fld in node and node.get(fld) not in (None, "", [], {}):
                dbt_section[fld] = node.get(fld)
        dbt_section["uid"] = uid
        dbt_section["original_file_path"] = str(node.get("original_file_path") or "")
        dbt_section["patch_path"] = str(node.get("patch_path") or "")
        dbt_section["relation_name"] = str(node.get("relation_name") or "")
        dbt_section["fqn"] = list(node.get("fqn") or [])
        dbt_section["checksum"] = node.get("checksum") or {}
        dbt_section["refs"] = list(node.get("refs") or [])
        dbt_section["sources"] = list(node.get("sources") or [])
        dbt_section["project"] = project_meta
        dbt_meta["dbt"] = dbt_section
        catalog_stats: dict[str, Any] = {}
        catalog_comment = ""
        if cat:
            catalog_stats = dict(cat.get("stats") or {})
            catalog_comment = str(cat.get("comment") or "")
            if catalog_comment:
                dbt_meta.setdefault("dbt", {})["catalog_comment"] = catalog_comment
                dbt_meta["catalog_comment"] = catalog_comment
        if isinstance(raw_meta, dict):
            dbt_meta["raw_meta"] = dict(raw_meta)
        depends = list((node.get("depends_on") or {}).get("nodes") or [])
        return DbtModel(
            asset_key=asset_key,
            platform=resolved_platform,
            database=database,
            schema=schema,
            name=name,
            asset_type=_node_asset_type({"resource_type": rt}),
            description=str(node.get("description") or ""),
            domain_slug=resolve_domain(raw_meta, tags, known_domain_slugs),
            dbt_unique_id=uid,
            materialization=materialization,
            package_name=str(node.get("package_name") or ""),
            tags=tags,
            meta=dbt_meta,
            owner_hint=resolve_owner(raw_meta),
            catalog_stats=catalog_stats,
            catalog_comment=catalog_comment,
            columns=columns,
            run_status=_run_status(run_by_uid.get(uid)),
            depends_on=depends,
        )

    for node in manifest_nodes.values():
        model = parse_node(node, is_source=False)
        if model is not None:
            models_by_uid[model.dbt_unique_id] = model
    for source in manifest_sources.values():
        model = parse_node(source, is_source=True)
        if model is not None:
            models_by_uid[model.dbt_unique_id] = model

    # Pass 2: rebuild table edges from depends_on after all keys are known.
    for model in models_by_uid.values():
        edges: list[str] = []
        for dep_uid in model.depends_on:
            dep = models_by_uid.get(dep_uid)
            if dep is not None:
                edges.append(dep.asset_key)
        model.depends_on = edges

    models = topological_order(list(models_by_uid.values()))
    column_edges = _derive_column_edges(target, models, manifest_nodes, manifest_sources, resolved_platform)
    _log_dbt(
        "dbt_parse_done",
        run_id=run_id, platform=resolved_platform, service=resolved_service,
        models=len(models), column_edges=len(column_edges),
        manifest_nodes=len(manifest_nodes), manifest_sources=len(manifest_sources),
    )
    return models, run_id, column_edges


def extract_quality_assertions_for_target(
    target_dir: str | Path,
    models: list[DbtModel],
    *,
    manifest: dict[str, Any] | None = None,
    run_results: dict[str, Any] | None = None,
) -> list[dict[str, Any]]:
    target = Path(target_dir)
    if manifest is None:
        manifest = _load_json(target / "manifest.json") or {}
        if run_results is None:
            run_results = _load_json(target / "run_results.json")
    return _extract_quality_assertions(manifest, run_results, models)


def _chunk_models_serialized(
    models: list[DbtModel],
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
) -> list[tuple[list[DbtModel], list[dict[str, Any]], int]]:
    """Split models into chunks while caching each model's dict and JSON byte length."""
    chunks: list[tuple[list[DbtModel], list[dict[str, Any]], int]] = []
    cur_models: list[DbtModel] = []
    cur_dicts: list[dict[str, Any]] = []
    cur_bytes = 2  # []
    for model in models:
        mdict = model_to_dict(model)
        m_bytes = len(json.dumps(mdict, ensure_ascii=False).encode("utf-8")) + 2
        if cur_models and (cur_bytes + m_bytes > chunk_bytes or len(cur_models) >= chunk_assets):
            chunks.append((cur_models, cur_dicts, cur_bytes))
            cur_models = []
            cur_dicts = []
            cur_bytes = 2
        cur_models.append(model)
        cur_dicts.append(mdict)
        cur_bytes += m_bytes
    if cur_models:
        chunks.append((cur_models, cur_dicts, cur_bytes))
    return chunks


def chunk_models(
    models: list[DbtModel],
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
) -> list[list[DbtModel]]:
    """Split models into chunks bounded by serialized byte size and count."""
    return [chunk for chunk, _, _ in _chunk_models_serialized(models, chunk_bytes=chunk_bytes, chunk_assets=chunk_assets)]


def model_to_dict(model: DbtModel) -> dict[str, Any]:
    out: dict[str, Any] = {
        "asset_key": model.asset_key,
        "platform": model.platform,
        "database": model.database,
        "schema": model.schema,
        "name": model.name,
        "asset_type": model.asset_type,
    }
    if model.description:
        out["description"] = model.description
    if model.domain_slug:
        out["domain_slug"] = model.domain_slug
    if model.dbt_unique_id:
        out["dbt_unique_id"] = model.dbt_unique_id
    if model.materialization:
        out["materialization"] = model.materialization
    if model.package_name:
        out["package_name"] = model.package_name
    if model.tags:
        out["tags"] = model.tags
    if model.meta:
        out["meta"] = model.meta
    if model.owner_hint:
        out["owner_hint"] = model.owner_hint
    if model.columns:
        out["columns"] = model.columns
    if model.run_status:
        rs = {k: v for k, v in model.run_status.items() if v is not None and v != ""}
        out["run_status"] = rs
    if model.catalog_stats:
        out["catalog_stats"] = model.catalog_stats
    if model.catalog_comment:
        out["catalog_comment"] = model.catalog_comment
    return out


def _chunk_list_by_bytes(items: list[dict[str, Any]], max_bytes: int) -> list[list[dict[str, Any]]]:
    """Split items into groups whose serialized size stays under max_bytes (at least one per group)."""
    groups: list[list[dict[str, Any]]] = []
    current: list[dict[str, Any]] = []
    current_bytes = 2  # []
    for item in items:
        item_bytes = len(json.dumps(item, ensure_ascii=False).encode("utf-8")) + 2
        if current and current_bytes + item_bytes > max_bytes:
            groups.append(current)
            current = []
            current_bytes = 2
        current.append(item)
        current_bytes += item_bytes
    if current:
        groups.append(current)
    return groups


def build_events(
    models: list[DbtModel],
    run_id: str,
    producer: str = "https://lensadata.local/ingestion-worker",
    event_time: str = "2026-01-01T00:00:00Z",
    platform: str | None = None,
    chunk_bytes: int = DEFAULT_CHUNK_BYTES,
    chunk_assets: int = DEFAULT_CHUNK_ASSETS,
    column_edges: list[dict[str, Any]] | None = None,
    quality_assertions: list[dict[str, Any]] | None = None,
    service_id: str | None = None,
) -> list[dict[str, Any]]:
    """Build chunked ingestion event payloads for the given models.

    Edges are included in the chunk that contains the target model; a stub is
    created by the backend when a source key is not present in the batch.
    Column edges are included in the chunk of their target asset.

    Quality assertions (and any column edges that would overflow an asset
    chunk) are emitted as additional metadata-only batches sharing the same
    run_id, so every HTTP event stays below the API's 1 MiB body limit.
    """
    serialized_chunks = _chunk_models_serialized(models, chunk_bytes=chunk_bytes, chunk_assets=chunk_assets)
    edges_by_target: dict[str, list[dict[str, Any]]] = {}
    for ce in column_edges or []:
        edges_by_target.setdefault(str(ce.get("target_asset_key", "")), []).append(ce)

    raw_facets: list[dict[str, Any]] = []
    base_sizes: list[int] = []
    for chunk, asset_dicts, assets_bytes in serialized_chunks:
        edges = [
            {"source_asset_key": src, "target_asset_key": m.asset_key}
            for m in chunk
            for src in m.depends_on
            if src
        ]
        seen: set[tuple[str, str]] = set()
        unique_edges = []
        for e in edges:
            key = (e["source_asset_key"], e["target_asset_key"])
            if key[0] != key[1] and key not in seen:
                seen.add(key)
                unique_edges.append(e)

        chunk_col_edges: list[dict[str, Any]] = []
        col_seen: set[tuple[str, str, str, str]] = set()
        for m in chunk:
            for ce in edges_by_target.get(m.asset_key, []):
                key = (ce["source_asset_key"], ce["source_column"], ce["target_asset_key"], ce["target_column"])
                if key not in col_seen:
                    col_seen.add(key)
                    chunk_col_edges.append(ce)

        facet: dict[str, Any] = {
            "assets": asset_dicts,
            "edges": unique_edges,
        }
        if chunk_col_edges:
            facet["column_edges"] = chunk_col_edges
        edges_bytes = len(json.dumps(unique_edges, ensure_ascii=False).encode("utf-8")) if unique_edges else 2
        raw_facets.append(facet)
        base_sizes.append(assets_bytes + edges_bytes + 32)

    # Keep enough headroom for the event envelope and the other facet fields.
    facet_budget = max(1000, int(chunk_bytes) - 1000)

    # Column edges are tied to their target asset's chunk so lineage does not get
    # lost across batches; if an asset chunk is already near the budget, move the
    # overflow column edges into standalone batches.
    overflow_facets: list[dict[str, Any]] = []
    for idx, facet in enumerate(raw_facets):
        col_edges = facet.get("column_edges") or []
        if not col_edges:
            continue
        base_size = base_sizes[idx]
        kept: list[dict[str, Any]] = []
        overflow: list[dict[str, Any]] = []
        used = base_size
        for ce in col_edges:
            ce_bytes = len(json.dumps(ce, ensure_ascii=False).encode("utf-8")) + 2
            if not overflow and used + ce_bytes <= facet_budget:
                kept.append(ce)
                used += ce_bytes
            else:
                overflow.append(ce)
        if kept:
            facet["column_edges"] = kept
        else:
            facet.pop("column_edges", None)
        if overflow:
            overflow_facets.extend(
                {"assets": [], "edges": [], "column_edges": group}
                for group in _chunk_list_by_bytes(overflow, facet_budget)
            )
    if overflow_facets:
        raw_facets.extend(overflow_facets)

    if quality_assertions:
        for group in _chunk_list_by_bytes(list(quality_assertions), facet_budget):
            raw_facets.append({"assets": [], "edges": [], "quality_assertions": group})

    total = len(raw_facets)
    if total == 0:
        raw_facets.append({"assets": [], "edges": []})
        total = 1

    events: list[dict[str, Any]] = []
    for idx, facet in enumerate(raw_facets):
        facet_out: dict[str, Any] = {
            "batch_index": idx,
            "batch_total": total,
            "is_final": idx == total - 1,
            "assets": facet.get("assets", []),
            "edges": facet.get("edges", []),
        }
        if service_id:
            facet_out["service_id"] = service_id
        for key in ("column_edges", "quality_assertions"):
            if facet.get(key):
                facet_out[key] = facet[key]
        events.append(
            {
                "event_type": "COMPLETE",
                "event_time": event_time,
                "producer": producer,
                "run_id": run_id,
                "job": {"namespace": "dbt", "name": "ingest"},
                "metadata": {"lensadata_dbt": facet_out},
            }
        )
    return events
