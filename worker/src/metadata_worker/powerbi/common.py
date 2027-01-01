"""Shared Power BI configuration, FQN slugification, and filtering helpers."""

from __future__ import annotations

import hashlib
import re
from typing import Any

_NON_FQN_RE = re.compile(r"[^a-z0-9_$-]+")
_MULTI_UNDERSCORE_RE = re.compile(r"_+")


class PowerBIConfigError(ValueError):
    """Raised when Power BI connector configuration or credentials are invalid."""


def parse_bool(val: Any, default: bool = False) -> bool:
    if val is None:
        return default
    if isinstance(val, bool):
        return val
    s = str(val).strip().lower()
    if s in ("true", "1", "yes", "on"):
        return True
    if s in ("false", "0", "no", "off"):
        return False
    return default


def parse_int(val: Any, default: int, minimum: int = 1, maximum: int = 10000) -> int:
    try:
        n = int(val)
    except (TypeError, ValueError):
        return default
    return max(minimum, min(maximum, n))


def parse_list(val: Any) -> list[str]:
    if val is None:
        return []
    if isinstance(val, (list, tuple, set)):
        return [str(x).strip() for x in val if str(x).strip()]
    if isinstance(val, str):
        return [x.strip() for x in re.split(r"[\n,]", val) if x.strip()]
    return []


def slugify_segment(raw: str, fallback: str = "unnamed", max_len: int = 96) -> str:
    """Normalize an arbitrary Power BI name into a valid lowercase FQN segment (^[a-z0-9_$-]+$)."""
    s = (raw or "").strip().lower()
    s = _NON_FQN_RE.sub("_", s)
    s = _MULTI_UNDERSCORE_RE.sub("_", s).strip("_")
    if not s:
        s = fallback
    if len(s) > max_len:
        h = hashlib.sha1((raw or fallback).encode("utf-8")).hexdigest()[:8]
        s = f"{s[: max_len - 9].rstrip('_')}_{h}"
    return s


def disambiguate_slug(base_slug: str, object_id: str, used: set[str]) -> str:
    """Ensure uniqueness within a workspace+kind scope using a deterministic ID suffix on collision."""
    if base_slug not in used:
        used.add(base_slug)
        return base_slug
    suffix = slugify_segment(object_id[:8] if object_id else "dup", fallback="dup")
    candidate = f"{base_slug}_{suffix}"
    if candidate not in used:
        used.add(candidate)
        return candidate
    h = hashlib.sha1((object_id or base_slug).encode("utf-8")).hexdigest()[:8]
    candidate = f"{base_slug}_{h}"
    used.add(candidate)
    return candidate


def build_pbi_asset_key(service_name: str, workspace_slug: str, kind: str, object_slug: str) -> str:
    return ".".join(
        [
            slugify_segment(service_name, fallback="powerbi"),
            slugify_segment(workspace_slug, fallback="workspace"),
            slugify_segment(kind, fallback="dataset"),
            slugify_segment(object_slug, fallback="object"),
        ]
    )


def matches_workspace_filters(
    workspace_name: str,
    workspace_id: str,
    include_list: list[str],
    exclude_list: list[str],
) -> bool:
    """Filter workspaces by case-insensitive exact match or substring/glob pattern."""
    name_low = (workspace_name or "").strip().lower()
    id_low = (workspace_id or "").strip().lower()

    def _matches_any(patterns: list[str]) -> bool:
        for raw_pat in patterns:
            pat = raw_pat.strip().lower()
            if not pat:
                continue
            if pat == id_low or pat == name_low:
                return True
            if "*" in pat:
                rx = "^" + re.escape(pat).replace(r"\*", ".*") + "$"
                if re.match(rx, name_low):
                    return True
            elif pat in name_low:
                return True
        return False

    if include_list and not _matches_any(include_list):
        return False
    if exclude_list and _matches_any(exclude_list):
        return False
    return True
