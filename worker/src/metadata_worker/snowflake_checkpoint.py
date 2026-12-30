"""Checkpoint store for stateful async Snowflake ingestion.

Each run keeps a directory ``<UPLOADS_DIR>/checkpoints/<run_id>/`` on the shared
``lensadata_uploads`` volume (mounted in api, job-worker and ingestion-worker):

  - ``state.json``      small progress/phase state (safe to read by job-worker)
  - ``objects.json``    cached raw Snowflake objects (skips finished extract phases)
  - ``extract.json``    cached built assets/edges/column_edges
  - ``queries.jsonl``   parsed query-history lineages (audit/debug)

The ingestion worker writes after every phase/batch; a resumed run picks up from
the first unfinished step. The job-worker reads the state file to detect runs
interrupted by a worker restart.
"""

from __future__ import annotations

import json
import os
import re
import time
from typing import Any

DEFAULT_CHECKPOINTS_DIR = "/data/uploads/checkpoints"
_RUN_ID_RE = re.compile(r"^[A-Za-z0-9._-]+$")


def checkpoints_dir() -> str:
    return os.environ.get("SNOWFLAKE_CHECKPOINT_DIR", DEFAULT_CHECKPOINTS_DIR)


def _safe_run_id(run_id: str) -> str:
    rid = (run_id or "").strip()
    if not rid or not _RUN_ID_RE.match(rid) or ".." in rid or rid in (".", ".."):
        raise ValueError("invalid run_id for checkpoint")
    return rid


def run_dir(run_id: str) -> str:
    return os.path.join(checkpoints_dir(), _safe_run_id(run_id))


def state_path(run_id: str) -> str:
    return os.path.join(run_dir(run_id), "state.json")


def load_state(run_id: str) -> dict[str, Any]:
    try:
        with open(state_path(run_id), encoding="utf-8") as fh:
            data = json.load(fh)
        return data if isinstance(data, dict) else {}
    except (FileNotFoundError, ValueError, OSError):
        return {}


def save_state(run_id: str, state: dict[str, Any]) -> str:
    """Atomically write the state file. Returns its path."""
    path = state_path(run_id)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    payload = dict(state)
    payload["run_id"] = run_id
    payload["updated_at"] = time.time()
    tmp = f"{path}.tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        json.dump(payload, fh, ensure_ascii=False)
    os.replace(tmp, path)
    return path


def load_json(run_id: str, name: str, default: Any = None) -> Any:
    try:
        with open(os.path.join(run_dir(run_id), name), encoding="utf-8") as fh:
            return json.load(fh)
    except (FileNotFoundError, ValueError, OSError):
        return default


def save_json(run_id: str, name: str, data: Any) -> str:
    path = os.path.join(run_dir(run_id), name)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = f"{path}.tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        json.dump(data, fh, ensure_ascii=False)
    os.replace(tmp, path)
    return path


def append_jsonl(run_id: str, name: str, rows: list[dict[str, Any]]) -> None:
    if not rows:
        return
    path = os.path.join(run_dir(run_id), name)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "a", encoding="utf-8") as fh:
        for row in rows:
            fh.write(json.dumps(row, ensure_ascii=False) + "\n")


def load_jsonl(run_id: str, name: str) -> list[dict[str, Any]]:
    rows: list[dict[str, Any]] = []
    try:
        with open(os.path.join(run_dir(run_id), name), encoding="utf-8") as fh:
            for line in fh:
                line = line.strip()
                if not line:
                    continue
                try:
                    row = json.loads(line)
                except ValueError:
                    continue
                if isinstance(row, dict):
                    rows.append(row)
    except (FileNotFoundError, OSError):
        return []
    return rows


def clear_run(run_id: str) -> None:
    """Remove cached artifacts but keep the checkpoint directory itself."""
    d = run_dir(run_id)
    for name in ("objects.json", "extract.json", "queries.jsonl", "deps.json", "sv_edges.json", "dq_scores.json", "marketplace_listings.json", "get_lineage.json", "access_history.json"):
        try:
            os.remove(os.path.join(d, name))
        except OSError:
            pass


def delete_run(run_id: str) -> None:
    d = run_dir(run_id)
    try:
        for name in os.listdir(d):
            try:
                os.remove(os.path.join(d, name))
            except OSError:
                pass
        os.rmdir(d)
    except OSError:
        pass