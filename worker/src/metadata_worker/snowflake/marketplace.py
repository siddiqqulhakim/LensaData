"""Snowflake Internal Marketplace / Organizational Listings extraction."""

from __future__ import annotations

import json
from typing import Any

import sqlglot
from sqlglot import exp

from ..query_history_parser import _is_tmp_name
from ..runlog import log_event
from .common import (
    _as_bool,
    _iso,
    _norm,
    _now_iso,
    _quote_ident,
    _resolve_facade_attr,
    _rows_as_dicts,
    _sanitize_error,
    _unquote_fqn_parts,
    build_fqn,
)

_DD_FETCH_MAX_BYTES = 6_000_000
_DD_EMBED_MAX_CHARS = 150_000
_DD_EMBED_MAX_OBJECTS = 300


def _unquote_yaml_scalar(val: str) -> str:
    s = val.strip()
    if len(s) >= 2 and ((s[0] == '"' and s[-1] == '"') or (s[0] == "'" and s[-1] == "'")):
        return s[1:-1]
    return s


def parse_listing_manifest(raw: Any) -> dict[str, Any]:
    """Parse a Snowflake listing manifest (YAML or JSON) safely without requiring pyyaml.

    Tries ``json.loads``, then ``yaml.safe_load`` if installed, and falls back to
    an indentation-aware parser for Snowflake listing manifest sections.
    """
    if isinstance(raw, dict):
        return dict(raw)
    text = str(raw or "").strip()
    if not text:
        return {}
    if text.startswith("{"):
        try:
            obj = json.loads(text)
            if isinstance(obj, dict):
                return obj
        except ValueError:
            pass
    try:
        import yaml  # type: ignore

        loaded = yaml.safe_load(text)
        if isinstance(loaded, dict):
            return loaded
    except Exception:  # noqa: BLE001
        pass

    lines = text.splitlines()
    out: dict[str, Any] = {}
    i = 0
    n = len(lines)

    def _read_block(start_idx: int, min_indent: int) -> tuple[str, int]:
        buf: list[str] = []
        j = start_idx
        block_indent: int | None = None
        while j < n:
            ln = lines[j]
            if not ln.strip():
                buf.append("")
                j += 1
                continue
            ind = len(ln) - len(ln.lstrip(" "))
            if ind < min_indent:
                break
            if block_indent is None:
                block_indent = ind
            buf.append(ln[block_indent:] if len(ln) >= block_indent else ln.lstrip())
            j += 1
        return "\n".join(buf).strip(), j

    while i < n:
        line = lines[i]
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            i += 1
            continue
        indent = len(line) - len(line.lstrip(" "))
        if indent > 0 or ":" not in stripped:
            i += 1
            continue
        key, _, rest = stripped.partition(":")
        key = key.strip().lower()
        rest = rest.strip()
        if rest in ("|", ">", "|-", ">-"):
            val, i = _read_block(i + 1, indent + 1)
            out[key] = val
            continue
        if rest.startswith("[") and rest.endswith("]"):
            inner = rest[1:-1].strip()
            out[key] = [_unquote_yaml_scalar(p) for p in inner.split(",") if _unquote_yaml_scalar(p)] if inner else []
            i += 1
            continue
        if rest != "":
            out[key] = _unquote_yaml_scalar(rest)
            i += 1
            continue

        i += 1
        list_items: list[Any] = []
        dict_items: dict[str, Any] = {}
        is_list = False
        cur_item: dict[str, Any] | None = None
        while i < n:
            sub = lines[i]
            s_strip = sub.strip()
            if not s_strip or s_strip.startswith("#"):
                i += 1
                continue
            s_ind = len(sub) - len(sub.lstrip(" "))
            if s_ind <= indent:
                break
            if s_strip.startswith("- "):
                is_list = True
                body = s_strip[2:].strip()
                if ":" in body and not body.startswith(("'", '"')):
                    k2, _, r2 = body.partition(":")
                    k2 = k2.strip().lower()
                    r2 = r2.strip()
                    cur_item = {}
                    list_items.append(cur_item)
                    if r2 in ("|", ">", "|-", ">-"):
                        blk, i = _read_block(i + 1, s_ind + 2)
                        cur_item[k2] = blk
                        continue
                    cur_item[k2] = _unquote_yaml_scalar(r2)
                else:
                    cur_item = None
                    list_items.append(_unquote_yaml_scalar(body))
                i += 1
                continue
            if ":" in s_strip:
                k2, _, r2 = s_strip.partition(":")
                k2 = k2.strip().lower()
                r2 = r2.strip()
                target = cur_item if (is_list and cur_item is not None) else dict_items
                if r2 in ("|", ">", "|-", ">-"):
                    blk, i = _read_block(i + 1, s_ind + 1)
                    target[k2] = blk
                    continue
                if r2.startswith("[") and r2.endswith("]"):
                    inner = r2[1:-1].strip()
                    target[k2] = [_unquote_yaml_scalar(p) for p in inner.split(",") if _unquote_yaml_scalar(p)] if inner else []
                else:
                    target[k2] = _unquote_yaml_scalar(r2)
            i += 1
        out[key] = list_items if is_list else dict_items
    return out


def _to_str_list(val: Any) -> list[str]:
    if val is None:
        return []
    if isinstance(val, str):
        raw = val.strip()
        if not raw:
            return []
        if raw.startswith("["):
            try:
                val = json.loads(raw)
            except ValueError:
                return [p.strip() for p in raw.split(",") if p.strip()]
        else:
            return [p.strip() for p in raw.split(",") if p.strip()]
    if isinstance(val, list):
        out: list[str] = []
        for x in val:
            if isinstance(x, dict):
                name = _norm(x.get("name") or x.get("title") or x.get("label"))
                desc = _norm(x.get("description") or x.get("value"))
                if name and desc and desc.lower() != name.lower():
                    out.append(f"{name}: {desc}")
                elif name:
                    out.append(name)
                elif desc:
                    out.append(desc)
            else:
                s = str(x).strip()
                if s:
                    out.append(s)
        return out
    return []


def _to_json_obj(val: Any) -> dict[str, Any]:
    if isinstance(val, dict):
        return dict(val)
    if isinstance(val, str) and val.strip().startswith("{"):
        try:
            parsed = json.loads(val)
            if isinstance(parsed, dict):
                return parsed
        except ValueError:
            pass
    return {}


def _to_json_arr(val: Any) -> list[Any]:
    if isinstance(val, list):
        return list(val)
    if isinstance(val, str) and val.strip().startswith("["):
        try:
            parsed = json.loads(val)
            if isinstance(parsed, list):
                return parsed
        except ValueError:
            pass
    return []


def _extract_usage_examples(raw_source: Any) -> list[dict[str, str]]:
    """Extract usage examples / quick start queries from a manifest dict, JSON string, or list."""
    raw: Any = raw_source
    if isinstance(raw_source, dict):
        raw = raw_source.get("usage_examples") or raw_source.get("quick_start_examples") or []
    elif isinstance(raw_source, str):
        text = raw_source.strip()
        if not text:
            return []
        try:
            raw = json.loads(text)
        except ValueError:
            return []
    if not isinstance(raw, list):
        return []
    out: list[dict[str, str]] = []
    seen_sql: set[str] = set()
    for idx, item in enumerate(raw):
        if not isinstance(item, dict):
            continue
        title = _norm(item.get("title") or item.get("name")) or f"Quick Start Example #{idx + 1}"
        sql_text = _norm(item.get("query") or item.get("sql") or item.get("sql_text") or item.get("code"))
        if not sql_text:
            continue
        norm_key = " ".join(sql_text.split()).lower()
        if norm_key in seen_sql:
            continue
        seen_sql.add(norm_key)
        desc = _norm(item.get("description"))
        out.append({"title": title, "description": desc, "sql_text": sql_text})
    return out


def _parse_data_dictionary(raw: Any) -> dict[str, Any]:
    """Parse Snowflake listing data_dictionary (JSON string, dict, or list) into normalized dict."""
    if raw is None:
        return {}
    if isinstance(raw, str):
        text = raw.strip()
        if not text:
            return {}
        try:
            raw = json.loads(text)
        except ValueError:
            return {}
    if isinstance(raw, dict):
        return dict(raw)
    if isinstance(raw, list):
        return {"objects": raw}
    return {}


def _validate_public_https_url(url: str) -> bool:
    """Reject non-HTTPS URLs and any host resolving to private/loopback/link-local IPs (anti-SSRF)."""
    import ipaddress
    import socket
    from urllib.parse import urlparse

    if not isinstance(url, str):
        return False
    parsed = urlparse(url.strip())
    if parsed.scheme.lower() != "https" or not parsed.hostname:
        return False
    host = parsed.hostname
    port = parsed.port or 443
    try:
        infos = socket.getaddrinfo(host, port, type=socket.SOCK_STREAM)
    except OSError:
        return False
    if not infos:
        return False
    for info in infos:
        ip_str = info[4][0]
        try:
            ip = ipaddress.ip_address(ip_str)
        except ValueError:
            return False
        if not ip.is_global:
            return False
    return True


def _fetch_presigned_json(url: str, timeout: float = 15.0, max_bytes: int = _DD_FETCH_MAX_BYTES) -> Any:
    """Best-effort GET of a presigned Snowflake HTTPS JSON document with SSRF protection."""
    import urllib.request

    if not _validate_public_https_url(url):
        return None

    class _SafeRedirectHandler(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):
            if not _validate_public_https_url(newurl):
                raise ValueError("Blocked redirect to non-public or non-HTTPS URL")
            return super().redirect_request(req, fp, code, msg, headers, newurl)

    try:
        opener = urllib.request.build_opener(_SafeRedirectHandler())
        req = urllib.request.Request(url, headers={"User-Agent": "LensaData-DictionaryFetcher"})
        # nosemgrep: python.lang.security.audit.dynamic-urllib-use-detected.dynamic-urllib-use-detected
        with opener.open(req, timeout=timeout) as resp:
            raw = resp.read(max_bytes + 1)
        if len(raw) > max_bytes:
            return None
        return json.loads(raw.decode("utf-8", "replace"))
    except Exception:  # noqa: BLE001 - best-effort external fetch
        return None


def _normalize_dictionary_object(db: str, schema: str, kind: str, obj: dict[str, Any]) -> dict[str, Any]:
    """Normalize one Snowflake data-dictionary object into the manifest shape consumed by the API."""
    cols: list[dict[str, Any]] = []
    for c in obj.get("columns") or []:
        if not isinstance(c, dict):
            continue
        name = _norm(c.get("name"))
        if not name:
            continue
        entry: dict[str, Any] = {"name": name}
        dtype = _norm(c.get("type") or c.get("data_type"))
        if dtype:
            entry["data_type"] = dtype
        cdesc = _norm(c.get("comment") or c.get("description"))
        if cdesc:
            entry["description"] = cdesc
        cols.append(entry)
    out: dict[str, Any] = {
        "database": db,
        "schema": schema,
        "name": _norm(obj.get("name")),
        "domain": kind,
        "columns": cols,
    }
    desc = _norm(obj.get("comment") or obj.get("description"))
    if desc:
        out["description"] = desc
    return out


def _load_data_dictionary_from_url(raw: Any) -> dict[str, Any]:
    """Resolve Snowflake's presigned ``data_dictionary_url`` into ``manifest.data_dictionary``."""
    if raw is None:
        return {}
    if isinstance(raw, str):
        text = raw.strip()
        if not text:
            return {}
        try:
            raw = json.loads(text)
        except ValueError:
            return {}
    if not isinstance(raw, dict):
        return {}
    url_map = raw.get("presigned_url_map")
    if not isinstance(url_map, dict) or not url_map:
        return {}

    fetch_fn = _resolve_facade_attr("_fetch_presigned_json", _fetch_presigned_json)
    db_name = ""
    featured_objs: list[dict[str, Any]] = []
    other_objs: list[dict[str, Any]] = []
    seen_f: set[str] = set()
    seen_o: set[str] = set()

    def _collect(doc: Any, into: list[dict[str, Any]], seen: set[str]) -> None:
        nonlocal db_name
        if not isinstance(doc, dict):
            return
        ddoc = doc.get("dataDictionaryObjects")
        if not isinstance(ddoc, dict):
            return
        doc_db = _norm(doc.get("database"))
        if doc_db and not db_name:
            db_name = doc_db
        for schema, kinds in ddoc.items():
            if not isinstance(kinds, dict):
                continue
            for kind, arr in kinds.items():
                if not isinstance(arr, list):
                    continue
                for obj in arr:
                    if not isinstance(obj, dict) or not _norm(obj.get("name")):
                        continue
                    key = f"{doc_db}|{schema}|{_norm(obj.get('name'))}".lower()
                    if key in seen or key in seen_o or key in seen_f:
                        continue
                    seen.add(key)
                    into.append(_normalize_dictionary_object(doc_db, _norm(schema), _norm(kind).replace("_", " ").upper(), obj))

    keys = sorted(str(k) for k in url_map.keys())

    def _fetch_key(key: str) -> Any:
        url = url_map.get(key)
        return fetch_fn(url) if isinstance(url, str) else None

    # Featured dictionary objects first (small file, always injected).
    for k in keys:
        if k.lower().endswith("featured.json"):
            _collect(_fetch_key(k), featured_objs, seen_f)

    # Prefer file order declared by the objects.json index, then remaining dictionary files.
    ordered_other: list[str] = []
    for k in keys:
        if not k.lower().endswith("objects.json"):
            continue
        idx_doc = _fetch_key(k)
        names = idx_doc.get("objectNames") if isinstance(idx_doc, dict) else None
        if isinstance(names, dict):
            for kinds in names.values():
                if not isinstance(kinds, dict):
                    continue
                for arr in kinds.values():
                    if not isinstance(arr, list):
                        continue
                    for o in arr:
                        fn = _norm(o.get("fileName")) if isinstance(o, dict) else ""
                        if not fn:
                            continue
                        for dk in keys:
                            if dk.split("/")[-1] == fn and dk not in ordered_other:
                                ordered_other.append(dk)
    for k in keys:
        low = k.lower()
        if low.endswith("dictionary") or "dictionary_" in low or "dictionary" in low.split("/")[-1]:
            if not low.endswith("featured.json") and not low.endswith("objects.json") and k not in ordered_other:
                ordered_other.append(k)

    for k in ordered_other:
        if len(other_objs) >= _DD_EMBED_MAX_OBJECTS:
            break
        _collect(_fetch_key(k), other_objs, seen_o)
        if len(other_objs) > _DD_EMBED_MAX_OBJECTS:
            del other_objs[_DD_EMBED_MAX_OBJECTS:]

    result: dict[str, Any] = {}
    if db_name:
        result["database"] = db_name
    if featured_objs:
        result["featured"] = {"database": db_name, "objects": featured_objs}
    if other_objs:
        result["objects"] = other_objs
    if not result:
        return {}

    # Enforce serialized size budget so a single listing never blows the API body limit.
    while len(json.dumps(result, ensure_ascii=False)) > _DD_EMBED_MAX_CHARS:
        if other_objs:
            del other_objs[-max(1, len(other_objs) // 4):]
            if other_objs:
                result["objects"] = other_objs
            else:
                result.pop("objects", None)
        elif featured_objs:
            del featured_objs[-max(1, len(featured_objs) // 4):]
            if featured_objs:
                result["featured"] = {"database": db_name, "objects": featured_objs}
            else:
                result.pop("featured", None)
        else:
            break
    return result


def _extract_dd_member_keys(data_dict: dict[str, Any], service_name: str) -> list[str]:
    """Extract 4-segment lowercase FQNs declared inside Snowflake listing data_dictionary."""
    if not isinstance(data_dict, dict) or not data_dict:
        return []
    svc = (service_name or "snowflake").strip().lower()
    keys: list[str] = []
    seen: set[str] = set()

    def _collect(objs: Any, default_db: str) -> None:
        if not isinstance(objs, list):
            return
        for obj in objs:
            if not isinstance(obj, dict):
                continue
            db = _norm(obj.get("database") or obj.get("database_name") or default_db)
            sch = _norm(obj.get("schema") or obj.get("schema_name"))
            name = _norm(obj.get("name") or obj.get("object_name") or obj.get("table_name"))
            if not (db and sch and name):
                parts = _unquote_fqn_parts(_norm(obj.get("fqn") or obj.get("full_name") or obj.get("name")))
                if len(parts) >= 3:
                    db, sch, name = parts[-3], parts[-2], parts[-1]
            if db and sch and name and not _is_tmp_name(name):
                fqn = build_fqn(svc, db, sch, name)
                if fqn not in seen:
                    seen.add(fqn)
                    keys.append(fqn)

    featured = data_dict.get("featured")
    if isinstance(featured, dict):
        _collect(featured.get("objects"), _norm(featured.get("database") or featured.get("database_name")))
    _collect(data_dict.get("objects"), _norm(data_dict.get("database") or data_dict.get("database_name")))
    return keys


def _resolve_share_member_keys(
    cur,
    *,
    service_name: str,
    share_name: str,
    provider_account: str,
    imported_database: str,
    is_consumer: bool,
    objects: list[dict[str, Any]],
) -> list[str]:
    """Resolve member catalog asset keys (4-seg lowercase FQNs) for a Snowflake Share."""
    svc = (service_name or "snowflake").strip().lower()
    keys: list[str] = []
    seen: set[str] = set()
    allowed_kinds = {"TABLE", "VIEW", "MATERIALIZED VIEW", "DYNAMIC TABLE", "SEMANTIC VIEW"}

    def _add_fqn(db: str, sch: str, tbl: str) -> None:
        if not db or not sch or not tbl or _is_tmp_name(tbl):
            return
        fqn = build_fqn(svc, db, sch, tbl)
        if fqn not in seen:
            seen.add(fqn)
            keys.append(fqn)

    def _add_from_account_usage_share_grants() -> None:
        """Fallback when SHOW GRANTS TO SHARE / DESC SHARE is not authorized for this role."""
        if not share_name:
            return
        safe_share = share_name.replace("'", "''")
        try:
            cur.execute(
                "SELECT GRANTED_ON, OBJECT_NAME, OBJECT_DATABASE, OBJECT_SCHEMA "
                "FROM SNOWFLAKE.ACCOUNT_USAGE.GRANTS_TO_SHARES "
                f"WHERE SHARE_NAME = '{safe_share}' AND DELETED_ON IS NULL"
            )
            for r in _rows_as_dicts(cur):
                kind = _norm(r.get("granted_on")).upper().replace("_", " ")
                if kind not in allowed_kinds:
                    continue
                _add_fqn(
                    _norm(r.get("object_database")),
                    _norm(r.get("object_schema")),
                    _norm(r.get("object_name")),
                )
        except Exception:  # noqa: BLE001 - best-effort fallback
            pass

    if is_consumer:
        if share_name:
            target = f"{provider_account}.{share_name}" if provider_account and "." not in share_name else share_name
            try:
                cur.execute(f"DESC SHARE {target}")
                for r in _rows_as_dicts(cur):
                    kind = _norm(r.get("kind")).upper()
                    if kind not in allowed_kinds:
                        continue
                    parts = _unquote_fqn_parts(str(r.get("name") or ""))
                    if len(parts) >= 3:
                        _add_fqn(parts[-3], parts[-2], parts[-1])
            except Exception:  # noqa: BLE001
                pass
            if not keys:
                _add_from_account_usage_share_grants()
        if not keys:
            imp_db = _norm(imported_database).upper()
            if imp_db:
                for o in objects:
                    if _norm(o.get("database")).upper() == imp_db:
                        _add_fqn(o["database"], o["schema"], o["name"])
        return keys

    if share_name:
        try:
            cur.execute(f"SHOW GRANTS TO SHARE {_quote_ident(share_name)}")
            for r in _rows_as_dicts(cur):
                granted_on = _norm(r.get("granted_on")).upper()
                if granted_on not in allowed_kinds:
                    continue
                parts = _unquote_fqn_parts(str(r.get("name") or ""))
                if len(parts) >= 3:
                    _add_fqn(parts[-3], parts[-2], parts[-1])
        except Exception:  # noqa: BLE001
            pass
        if not keys:
            _add_from_account_usage_share_grants()
    return keys


def _extract_marketplace_listings(
    cur,
    cfg: dict[str, Any],
    service_name: str,
    objects: list[dict[str, Any]],
    warnings: list[str],
) -> list[dict[str, Any]]:
    """Extract Snowflake Internal Marketplace / Organizational Listings (and opt-in tag fallback)."""
    if not _as_bool(cfg.get("include_marketplace_listings"), True):
        return []
    svc = (service_name or "snowflake").strip().lower()
    listings_by_global: dict[str, dict[str, Any]] = {}

    def _merge_listing(gname: str, patch: dict[str, Any]) -> dict[str, Any]:
        key = gname.strip().upper()
        cur_rec = listings_by_global.setdefault(
            key,
            {
                "global_name": gname.strip(),
                "listing_name": gname.strip(),
                "title": gname.strip(),
                "source_system": "snowflake_marketplace",
                "subtitle": "",
                "description": "",
                "state": "PUBLISHED",
                "distribution": "ORGANIZATION",
                "owner_name": None,
                "approver_contact": None,
                "support_contact": None,
                "share_name": None,
                "provider_account": "",
                "imported_database": "",
                "is_consumer": False,
                "categories": [],
                "business_needs": [],
                "data_attributes": {},
                "target_accounts": [],
                "manifest": {},
                "visibility": "public",
                "published_on": None,
                "source_updated_at": None,
                "member_asset_keys": [],
                "usage_examples": [],
            },
        )
        for k, v in patch.items():
            if v is None:
                continue
            if isinstance(v, str) and not v.strip():
                continue
            if isinstance(v, (list, dict)) and not v:
                continue
            cur_rec[k] = v
        return cur_rec

    def _apply_describe_row(rec: dict[str, Any], row: dict[str, Any]) -> None:
        manifest_raw = row.get("manifest_yaml") or row.get("manifest")
        manifest = parse_listing_manifest(manifest_raw)
        merged_manifest = dict(rec.get("manifest") or {})
        if manifest:
            merged_manifest.update(manifest)

        # Parse top-level data_dictionary (DESCRIBE AVAILABLE LISTING) or manifest.data_dictionary (DESCRIBE LISTING).
        dd_top = _parse_data_dictionary(row.get("data_dictionary"))
        dd_man = _parse_data_dictionary(manifest.get("data_dictionary"))
        dd = dd_top or dd_man
        if not dd and row.get("data_dictionary_url"):
            dd = _load_data_dictionary_from_url(row.get("data_dictionary_url"))
        if dd:
            merged_manifest["data_dictionary"] = dd
        if merged_manifest:
            rec["manifest"] = merged_manifest

        title = _norm(row.get("title") or manifest.get("title"))
        subtitle = _norm(row.get("subtitle") or manifest.get("subtitle"))
        desc = _norm(row.get("description") or row.get("overview") or manifest.get("description"))
        state = _norm(row.get("state")).upper()
        dist = _norm(
            row.get("distribution")
            or (manifest.get("organization_profile") if isinstance(manifest.get("organization_profile"), str) else "")
        ).upper()
        owner = (
            _norm(
                row.get("owner")
                or row.get("provider_name")
                or row.get("organization_profile_name")
                or row.get("profile")
                or manifest.get("owner")
            )
            or None
        )
        approver = _norm(row.get("approver_contact") or manifest.get("approver_contact")) or None
        support = _norm(row.get("support_contact") or row.get("contact_email") or manifest.get("support_contact")) or None
        share = _norm(row.get("share") or row.get("share_name") or manifest.get("share")) or None
        provider_acct = _norm(row.get("provider_account") or row.get("account"))
        imp_db = _norm(row.get("database_name") or row.get("imported_database") or row.get("mounted_database"))
        cats = _to_str_list(row.get("categories") or manifest.get("categories"))
        needs = _to_str_list(row.get("business_needs") or manifest.get("business_needs"))

        attrs = dict(rec.get("data_attributes") or {})
        attrs.update(_to_json_obj(manifest.get("data_attributes")))
        attrs.update(_to_json_obj(row.get("data_attributes")))
        custom_attrs = _to_json_obj(row.get("custom_attributes"))
        if custom_attrs:
            attrs.update(custom_attrs)
        for extra_k in (
            "regions", "profile", "organization_profile_name", "is_imported",
            "is_mountless_queryable", "is_by_request", "is_targeted", "unified_listing_locator",
        ):
            if row.get(extra_k) not in (None, "", "[]", "{}"):
                attrs.setdefault(extra_k, row.get(extra_k))

        targets = _to_json_arr(row.get("target_accounts") or row.get("detailed_target_accounts") or manifest.get("target_accounts"))

        examples: list[dict[str, str]] = []
        seen_ex: set[str] = set()
        for src in (
            rec.get("usage_examples"),
            _extract_usage_examples(row.get("usage_examples")),
            _extract_usage_examples(row.get("quick_start_examples")),
            _extract_usage_examples(manifest),
        ):
            for ex in src or []:
                k = " ".join(str(ex.get("sql_text") or "").split()).lower()
                if k and k not in seen_ex:
                    seen_ex.add(k)
                    examples.append(ex)

        pub_on = (
            _iso(row.get("published_on"))
            or _iso(row.get("last_published_on"))
            or _iso(row.get("first_published_on"))
            or None
        )
        upd_on = _iso(row.get("updated_on") or row.get("last_altered")) or None

        non_empty_keys = sorted(k for k, v in row.items() if v not in (None, "", "[]", "{}"))
        log_event(
            "marketplace_listing_described",
            "debug",
            global_name=rec["global_name"],
            state=state or rec["state"],
            distribution=dist or rec["distribution"],
            columns_present=non_empty_keys,
            usage_examples=len(examples),
            has_data_dictionary=bool(dd),
        )

        _merge_listing(
            rec["global_name"],
            {
                "listing_name": _norm(row.get("name")) or rec["listing_name"],
                "title": title,
                "subtitle": subtitle,
                "description": desc,
                "state": state,
                "distribution": dist or rec["distribution"],
                "owner_name": owner,
                "approver_contact": approver,
                "support_contact": support,
                "share_name": share,
                "provider_account": provider_acct,
                "imported_database": imp_db,
                "categories": cats,
                "business_needs": needs,
                "data_attributes": attrs,
                "target_accounts": targets,
                "published_on": pub_on,
                "source_updated_at": upd_on,
                "usage_examples": examples,
            },
        )

    def _ingest_available_rows(rows: list[dict[str, Any]], mode: str) -> int:
        added = 0
        for r in rows:
            gname = _norm(r.get("global_name") or r.get("name"))
            if not gname:
                continue
            dist = _norm(r.get("distribution")).upper()
            is_org = _as_bool(r.get("is_organization"), False)
            is_targeted = _as_bool(r.get("is_targeted"), False)
            if mode == "imported" and dist == "EXTERNAL" and not is_targeted and not is_org:
                continue
            rec = _merge_listing(
                gname,
                {
                    "listing_name": _norm(r.get("name")) or gname,
                    "title": _norm(r.get("title")) or _norm(r.get("name")) or gname,
                    "subtitle": _norm(r.get("subtitle")),
                    "state": _norm(r.get("state")).upper() or "PUBLISHED",
                    "distribution": dist or ("ORGANIZATION" if mode == "organization" else "INTERNAL"),
                    "owner_name": _norm(r.get("provider_name") or r.get("owner") or r.get("profile")) or None,
                    "share_name": _norm(r.get("share") or r.get("share_name")) or None,
                    "provider_account": _norm(r.get("provider_account")),
                    "imported_database": _norm(r.get("database_name") or r.get("imported_database")),
                    "is_consumer": True,
                    "published_on": _iso(r.get("published_on") or r.get("last_published_on") or r.get("first_published_on")) or None,
                },
            )
            added += 1
            try:
                cur.execute(f"DESCRIBE AVAILABLE LISTING {_quote_ident(gname)}")
                for dr in _rows_as_dicts(cur):
                    _apply_describe_row(rec, dr)
            except Exception as exc:  # noqa: BLE001
                warnings.append(f"DESCRIBE AVAILABLE LISTING {gname} skipped: {_sanitize_error(str(exc))}")
        return added

    # 1a. Consumer side — Internal Marketplace (Organizational Listings)
    avail_org_n = 0
    try:
        cur.execute("SHOW AVAILABLE LISTINGS IS_ORGANIZATION = TRUE")
        avail_org_n = _ingest_available_rows(_rows_as_dicts(cur), "organization")
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"SHOW AVAILABLE LISTINGS IS_ORGANIZATION unavailable: {_sanitize_error(str(exc))}")

    # 1b. Consumer side — Internal Sharing (privately/internally shared listings)
    avail_shared_n = 0
    try:
        cur.execute("SHOW AVAILABLE LISTINGS IS_SHARED_WITH_ME = TRUE")
        avail_shared_n = _ingest_available_rows(_rows_as_dicts(cur), "shared_with_me")
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"SHOW AVAILABLE LISTINGS IS_SHARED_WITH_ME unavailable: {_sanitize_error(str(exc))}")

    # 1c. Consumer side — Already-imported internal listings (captures mounted database_name)
    avail_imported_n = 0
    try:
        cur.execute("SHOW AVAILABLE LISTINGS IS_IMPORTED = TRUE")
        avail_imported_n = _ingest_available_rows(_rows_as_dicts(cur), "imported")
    except Exception:  # noqa: BLE001 - optional enrichment
        pass

    # 2. Provider side: SHOW LISTINGS (Internal Marketplace + Internal Sharing + Provider Studio listings)
    prov_n = 0
    try:
        cur.execute("SHOW LISTINGS")
        prov_rows = _rows_as_dicts(cur)
        for r in prov_rows:
            gname = _norm(r.get("global_name") or r.get("name"))
            lname = _norm(r.get("name")) or gname
            if not gname:
                continue
            dist = _norm(r.get("distribution")).upper()
            st = _norm(r.get("state")).upper()
            if dist == "EXTERNAL" and st != "PUBLISHED":
                continue
            rec = _merge_listing(
                gname,
                {
                    "listing_name": lname,
                    "title": _norm(r.get("title")) or lname,
                    "subtitle": _norm(r.get("subtitle")),
                    "state": st or "PUBLISHED",
                    "distribution": dist or "INTERNAL",
                    "owner_name": _norm(r.get("owner") or r.get("profile")) or None,
                    "share_name": _norm(r.get("share") or r.get("share_name")) or None,
                    "is_consumer": False,
                    "published_on": _iso(r.get("published_on") or r.get("last_published_on") or r.get("first_published_on")) or None,
                    "source_updated_at": _iso(r.get("updated_on")) or None,
                },
            )
            prov_n += 1
            try:
                cur.execute(f"DESCRIBE LISTING {_quote_ident(lname)}")
                for dr in _rows_as_dicts(cur):
                    _apply_describe_row(rec, dr)
            except Exception as exc:  # noqa: BLE001
                warnings.append(f"DESCRIBE LISTING {lname} skipped: {_sanitize_error(str(exc))}")
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"SHOW LISTINGS unavailable: {_sanitize_error(str(exc))}")

    log_event(
        "marketplace_discovery_counts",
        "info",
        avail_org=avail_org_n,
        avail_shared=avail_shared_n,
        avail_imported=avail_imported_n,
        provider_listings=prov_n,
        total_unique=len(listings_by_global),
    )

    # 3. Enrichment from <db>.INFORMATION_SCHEMA.LISTINGS & optional ORGANIZATION_USAGE.LISTINGS
    first_db = next((str(d).strip() for d in (cfg.get("databases_include") or []) if str(d).strip()), "")
    if not first_db and objects:
        first_db = _norm(objects[0].get("database"))
    info_schema_tbl = f"{_quote_ident(first_db)}.INFORMATION_SCHEMA.LISTINGS" if first_db else "INFORMATION_SCHEMA.LISTINGS"
    try:
        cur.execute(
            "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, CREATED_ON, PUBLISHED_ON "
            f"FROM {info_schema_tbl}"
        )
        for r in _rows_as_dicts(cur):
            gname = _norm(r.get("global_name") or r.get("name"))
            if not gname:
                continue
            dist = _norm(r.get("distribution")).upper()
            if dist == "EXTERNAL":
                continue
            _merge_listing(
                gname,
                {
                    "listing_name": _norm(r.get("name")) or gname,
                    "title": _norm(r.get("title")),
                    "state": _norm(r.get("state")).upper(),
                    "distribution": dist or "INTERNAL",
                    "published_on": _iso(r.get("published_on")) or None,
                },
            )
    except Exception:  # noqa: BLE001
        pass

    if _as_bool(cfg.get("include_org_usage_listings"), True):
        try:
            cur.execute(
                "SELECT GLOBAL_NAME, NAME, TITLE, STATE, DISTRIBUTION, PUBLISHED_ON "
                "FROM SNOWFLAKE.ORGANIZATION_USAGE.LISTINGS"
            )
            for r in _rows_as_dicts(cur):
                gname = _norm(r.get("global_name") or r.get("name"))
                if not gname:
                    continue
                _merge_listing(
                    gname,
                    {
                        "listing_name": _norm(r.get("name")) or gname,
                        "title": _norm(r.get("title")),
                        "state": _norm(r.get("state")).upper(),
                        "distribution": _norm(r.get("distribution")).upper() or "ORGANIZATION",
                        "published_on": _iso(r.get("published_on")) or None,
                    },
                )
        except Exception as exc:  # noqa: BLE001
            warnings.append(
                "Optional enrichment ORGANIZATION_USAGE.LISTINGS skipped "
                "(role lacks org-level privileges; listings still synced via SHOW AVAILABLE LISTINGS — "
                "disable 'Enrich with ORGANIZATION_USAGE.LISTINGS' in service settings to silence): "
                f"{_sanitize_error(str(exc))}"
            )

    # 3a. SNOWFLAKE.ACCOUNT_USAGE.LISTINGS: publisher/administrator view.
    try:
        cur.execute(
            "SELECT GLOBAL_NAME, NAME, TITLE, SUBTITLE, DESCRIPTION, STATE, DISTRIBUTION, "
            "SHARE, OWNER, PUBLISHED_ON, UPDATED_ON, DELETED_ON, DATA_ATTRIBUTES, CATEGORIES, TARGETS "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.LISTINGS"
        )
        for r in _rows_as_dicts(cur):
            gname = _norm(r.get("global_name") or r.get("name"))
            if not gname:
                continue
            if r.get("deleted_on") not in (None, "", "None"):
                continue
            state = _norm(r.get("state")).upper()
            dist = _norm(r.get("distribution")).upper()
            if dist == "EXTERNAL":
                continue
            targets = _to_json_obj(r.get("targets"))
            _merge_listing(
                gname,
                {
                    "listing_name": _norm(r.get("name")) or gname,
                    "title": _norm(r.get("title")) or gname,
                    "subtitle": _norm(r.get("subtitle")),
                    "description": _norm(r.get("description")),
                    "state": state or "PUBLISHED",
                    "distribution": dist or "ORGANIZATION",
                    "owner_name": _norm(r.get("owner")) or None,
                    "share_name": _norm(r.get("share")) or None,
                    "published_on": _iso(r.get("published_on")) or None,
                    "source_updated_at": _iso(r.get("updated_on")) or None,
                    "data_attributes": _to_json_obj(r.get("data_attributes")),
                    "categories": _to_str_list(r.get("categories")),
                    "target_accounts": targets.get("discovery", {}).get("accounts") if isinstance(targets.get("discovery"), dict) else [],
                },
            )
            try:
                cur.execute(f"DESCRIBE AVAILABLE LISTING {_quote_ident(gname)}")
                for dr in _rows_as_dicts(cur):
                    _apply_describe_row(listings_by_global[gname.upper()], dr)
            except Exception:  # noqa: BLE001 - optional enrichment
                pass
    except Exception as exc:  # noqa: BLE001
        warnings.append(f"ACCOUNT_USAGE.LISTINGS unavailable: {_sanitize_error(str(exc))}")

    # 3b. Map local mounted share databases via SHOW SHARES (best-effort) to resolve inbound share databases.
    share_to_db: dict[str, str] = {}
    listing_to_db: dict[str, str] = {}
    try:
        cur.execute("SHOW SHARES")
        for r in _rows_as_dicts(cur):
            sname = _norm(r.get("name")).upper()
            dbname = _norm(r.get("database_name")).upper()
            lglobal = _norm(r.get("listing_global_name")).upper()
            if sname and dbname:
                share_to_db[sname] = dbname
                if "." in sname:
                    share_to_db[sname.rsplit(".", 1)[-1]] = dbname
            if lglobal and dbname:
                listing_to_db[lglobal] = dbname
    except Exception:  # noqa: BLE001 - optional
        pass
    try:
        cur.execute(
            "SELECT NAME, DATABASE_NAME, LISTING_GLOBAL_NAME, TARGET_ACCOUNTS "
            "FROM SNOWFLAKE.ACCOUNT_USAGE.SHARES WHERE DELETED_ON IS NULL"
        )
        for r in _rows_as_dicts(cur):
            sname = _norm(r.get("name")).upper()
            dbname = _norm(r.get("database_name")).upper()
            lglobal = _norm(r.get("listing_global_name")).upper()
            if sname and dbname:
                share_to_db.setdefault(sname, dbname)
            if lglobal and dbname:
                listing_to_db.setdefault(lglobal, dbname)
    except Exception:  # noqa: BLE001 - optional
        pass

    # 4. Resolve member assets + visibility for every listing
    final_listings: list[dict[str, Any]] = []
    for rec in listings_by_global.values():
        imp_db = _norm(rec.get("imported_database"))
        if not imp_db:
            imp_db = listing_to_db.get(rec["global_name"].upper(), "")
        if not imp_db and rec.get("share_name"):
            imp_db = share_to_db.get(_norm(rec.get("share_name")).upper(), "")
        member_keys = _resolve_share_member_keys(
            cur,
            service_name=svc,
            share_name=_norm(rec.get("share_name")),
            provider_account=_norm(rec.get("provider_account")),
            imported_database=imp_db,
            is_consumer=bool(rec.get("is_consumer")),
            objects=objects,
        )
        manifest = rec.get("manifest") or {}
        dd_keys = _extract_dd_member_keys(manifest.get("data_dictionary") or {}, svc)
        seen_mk = set(member_keys)
        for dk in dd_keys:
            if dk not in seen_mk:
                seen_mk.add(dk)
                member_keys.append(dk)
        if not member_keys:
            for ex in rec.get("usage_examples") or []:
                sql_text = _norm(ex.get("sql_text"))
                if not sql_text:
                    continue
                try:
                    parsed_ex = sqlglot.parse_one(sql_text, read="snowflake")
                    ctes = {c.alias_or_name.upper() for c in parsed_ex.find_all(exp.CTE)}
                    for tbl in parsed_ex.find_all(exp.Table):
                        tdb = _norm(tbl.catalog)
                        tsch = _norm(tbl.db)
                        tname = _norm(tbl.name)
                        if tdb and tsch and tname and tname.upper() not in ctes:
                            fk = build_fqn(svc, tdb, tsch, tname)
                            if fk not in seen_mk:
                                seen_mk.add(fk)
                                member_keys.append(fk)
                except Exception:  # noqa: BLE001
                    continue

        dist = _norm(rec.get("distribution")).upper() or "ORGANIZATION"
        vis = _norm(manifest.get("visibility")).lower()
        if vis not in ("public", "internal", "restricted"):
            if dist in ("ORGANIZATION", "INTERNAL"):
                vis = "public"
            elif rec.get("target_accounts"):
                vis = "restricted"
            else:
                vis = "internal"
        final_listings.append(
            {
                "global_name": rec["global_name"],
                "listing_name": rec["listing_name"],
                "title": rec["title"] or rec["listing_name"],
                "source_system": "snowflake_marketplace",
                "subtitle": rec["subtitle"],
                "description": rec["description"],
                "state": rec["state"] or "PUBLISHED",
                "distribution": dist,
                "owner_name": rec["owner_name"],
                "approver_contact": rec["approver_contact"],
                "support_contact": rec["support_contact"],
                "share_name": rec["share_name"],
                "categories": rec["categories"],
                "business_needs": rec["business_needs"],
                "data_attributes": rec["data_attributes"],
                "target_accounts": rec["target_accounts"],
                "manifest": manifest,
                "visibility": vis,
                "published_on": rec["published_on"],
                "source_updated_at": rec["source_updated_at"],
                "member_asset_keys": member_keys,
                "usage_examples": rec["usage_examples"],
            }
        )

    # 5. Optional opt-in fallback ONLY when Organizational Listings returned empty
    if not final_listings and _as_bool(cfg.get("fallback_tag_data_product"), False):
        by_tag: dict[str, list[dict[str, Any]]] = {}
        for o in objects:
            for t in o.get("tags") or []:
                tname = _norm(t.get("tag_name")).upper()
                tval = _norm(t.get("tag_value"))
                if tname == "TAG_DATA_PRODUCT" and tval:
                    by_tag.setdefault(tval, []).append(o)
        if by_tag:
            warnings.append(
                "No Snowflake Organizational Listings found; generated virtual listings from Snowflake TAG_DATA_PRODUCT fallback."
            )
            for tag_val in sorted(by_tag.keys()):
                objs = by_tag[tag_val]
                members = sorted({build_fqn(svc, o["database"], o["schema"], o["name"]) for o in objs})
                final_listings.append(
                    {
                        "global_name": f"tag:{svc}:{tag_val}".lower(),
                        "listing_name": tag_val,
                        "title": tag_val.replace("_", " ").replace("-", " ").title(),
                        "source_system": "snowflake_tag_fallback",
                        "subtitle": f"Grouped via Snowflake TAG_DATA_PRODUCT={tag_val}",
                        "description": f"Curated Snowflake objects tagged with TAG_DATA_PRODUCT = '{tag_val}'.",
                        "state": "PUBLISHED",
                        "distribution": "ORGANIZATION",
                        "owner_name": None,
                        "approver_contact": None,
                        "support_contact": None,
                        "share_name": None,
                        "categories": [],
                        "business_needs": [],
                        "data_attributes": {"tag_name": "TAG_DATA_PRODUCT", "tag_value": tag_val},
                        "target_accounts": [],
                        "manifest": {},
                        "visibility": "public",
                        "published_on": None,
                        "source_updated_at": _now_iso(),
                        "member_asset_keys": members,
                        "usage_examples": [],
                    }
                )

    return final_listings
