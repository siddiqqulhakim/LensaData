"""Tests for the worker's internal HTTP endpoint (/internal/ingest-dbt)."""

from __future__ import annotations

import json
import threading
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest

from metadata_worker import internal_server
from metadata_worker.internal_server import _Handler

FIXTURE_DIR = Path(__file__).resolve().parent / "fixtures" / "dbt_target"


class _StubAPI(BaseHTTPRequestHandler):
    received: list[dict] = []

    def log_message(self, *args):  # noqa: D401
        pass

    def do_GET(self):  # noqa: N802
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"status":"ok"}')

    def do_POST(self):  # noqa: N802
        length = int(self.headers.get("Content-Length") or 0)
        payload = json.loads(self.rfile.read(length))
        if not self.path.endswith("/logs"):
            _StubAPI.received.append(payload)
        self.send_response(202)
        self.end_headers()
        self.wfile.write(b'{"accepted":true,"assets_upserted":4,"edges_upserted":4,"audit_log_id":"x"}')


@pytest.fixture()
def servers(monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok-internal")
    monkeypatch.setenv("DBT_ARTIFACTS_DIR", str(FIXTURE_DIR))
    import os
    schema = os.environ.get("INGESTION_SCHEMA_PATH") or str(Path(__file__).resolve().parents[2] / "api" / "ingestion-schema.json")
    monkeypatch.setenv("INGESTION_SCHEMA_PATH", schema)
    _StubAPI.received = []
    api = ThreadingHTTPServer(("127.0.0.1", 0), _StubAPI)
    threading.Thread(target=api.serve_forever, daemon=True).start()
    monkeypatch.setenv("INGESTION_API_URL", f"http://127.0.0.1:{api.server_address[1]}")
    worker = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    worker.validator = internal_server.self_check()  # type: ignore[attr-defined]
    threading.Thread(target=worker.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{worker.server_address[1]}", api
    worker.shutdown()
    api.shutdown()


def _post(url: str, body: dict, token: str | None) -> tuple[int, dict]:
    data = json.dumps(body).encode()
    req = urllib.request.Request(url + "/internal/ingest-dbt", data=data, method="POST")
    req.add_header("Content-Type", "application/json")
    if token is not None:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return resp.status, json.loads(resp.read() or b"{}")
    except urllib.error.HTTPError as err:
        return err.code, json.loads(err.read() or b"{}")


def test_internal_endpoint_rejects_wrong_token(servers):
    url, _ = servers
    status, _ = _post(url, {"run_id": "r1", "dir": str(FIXTURE_DIR)}, "wrong-token")
    assert status == 401
    status, _ = _post(url, {"run_id": "r1", "dir": str(FIXTURE_DIR)}, None)
    assert status == 401


def test_internal_endpoint_rejects_outside_allowed_roots(servers, tmp_path):
    url, _ = servers
    status, body = _post(url, {"run_id": "r-escape", "dir": str(tmp_path)}, "tok-internal")
    assert status == 403, body
    status, body = _post(url, {"run_id": "r-trav", "dir": str(FIXTURE_DIR / ".." / "..")}, "tok-internal")
    assert status == 403, body


def test_internal_endpoint_processes_fixture(servers):
    url, _ = servers
    status, body = _post(url, {"run_id": "upload-run-1", "dir": str(FIXTURE_DIR), "platform": "snowflake"}, "tok-internal")
    assert status == 200, body
    assert body["ok"] is True
    assert len(_StubAPI.received) >= 1
    first = _StubAPI.received[0]
    assert first["run_id"] == "upload-run-1"
    facet = first["metadata"]["lensadata_dbt"]
    assert len(facet["assets"]) >= 1
