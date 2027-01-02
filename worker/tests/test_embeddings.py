"""Tests for local CPU embeddings module and POST /internal/embed endpoint."""

from __future__ import annotations

import hashlib
import json
import math
import threading
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer

import pytest

from metadata_worker import embeddings
from metadata_worker.internal_server import _Handler


class _FakeEmbeddingModel:
    """Deterministic lightweight stub returning 384-dim vectors without ONNX downloads."""

    def __init__(self, dim: int = 384) -> None:
        self.dim = dim
        self.seen_inputs: list[str] = []

    def embed(self, texts: list[str]):
        self.seen_inputs.extend(texts)
        for text in texts:
            digest = hashlib.sha256(text.encode("utf-8")).digest()
            # Generate deterministic non-unit floats so we verify L2 normalization.
            vec = [float((digest[i % len(digest)] % 20) + 1) for i in range(self.dim)]
            yield vec


def test_apply_mode_prefix_for_e5_and_non_e5():
    e5_passages = embeddings.apply_mode_prefix(
        ["pendapatan kotor cabang", "passage: already prefixed"],
        mode="passage",
        model_name="intfloat/multilingual-e5-small",
    )
    assert e5_passages == [
        "passage: pendapatan kotor cabang",
        "passage: already prefixed",
    ]

    e5_queries = embeddings.apply_mode_prefix(
        ["gross revenue"],
        mode="query",
        model_name="intfloat/multilingual-e5-small",
    )
    assert e5_queries == ["query: gross revenue"]

    non_e5 = embeddings.apply_mode_prefix(
        ["gross revenue"],
        mode="query",
        model_name="BAAI/bge-small-en-v1.5",
    )
    assert non_e5 == ["gross revenue"]


def test_normalize_vector_produces_unit_norm():
    vec = embeddings.normalize_vector([3.0, 4.0, 0.0])
    norm = math.sqrt(sum(v * v for v in vec))
    assert math.isclose(norm, 1.0, rel_tol=1e-6)
    assert math.isclose(vec[0], 0.6, rel_tol=1e-6)
    assert math.isclose(vec[1], 0.8, rel_tol=1e-6)


def test_embed_texts_normalizes_and_caches_singleton(monkeypatch: pytest.MonkeyPatch):
    embeddings.reset_model_cache()
    fake = _FakeEmbeddingModel(dim=384)
    load_calls = {"count": 0}

    def fake_load(model_name: str, cache_dir: str):
        load_calls["count"] += 1
        return fake

    monkeypatch.setenv("VECTOR_SEARCH_ENABLED", "true")
    monkeypatch.setenv("EMBEDDING_MODEL", "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2")
    monkeypatch.setattr(embeddings, "_load_model", fake_load)

    res1 = embeddings.embed_texts(["nomor hp pelanggan", "pendapatan kotor"], mode="passage")
    res2 = embeddings.embed_texts(["nomor hp pelanggan"], mode="query")

    assert load_calls["count"] == 1
    assert res1["model"] == "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
    assert res1["dim"] == 384
    assert len(res1["vectors"]) == 2
    for vec in res1["vectors"]:
        assert len(vec) == 384
        assert math.isclose(math.sqrt(sum(v * v for v in vec)), 1.0, rel_tol=1e-6)
    assert fake.seen_inputs == [
        "nomor hp pelanggan",
        "pendapatan kotor",
        "nomor hp pelanggan",
    ]
    assert len(res2["vectors"]) == 1

    # Legacy alias intfloat/multilingual-e5-small resolves to default multilingual 384-dim model.
    monkeypatch.setenv("EMBEDDING_MODEL", "intfloat/multilingual-e5-small")
    assert embeddings.get_embedding_model_name() == embeddings.DEFAULT_EMBEDDING_MODEL
    embeddings.reset_model_cache()


def test_embed_texts_disabled_raises_unavailable(monkeypatch: pytest.MonkeyPatch):
    embeddings.reset_model_cache()
    monkeypatch.setenv("VECTOR_SEARCH_ENABLED", "false")
    with pytest.raises(embeddings.EmbeddingUnavailableError):
        embeddings.embed_texts(["hello"], mode="query")


def _post_embed(url: str, body: dict, token: str | None) -> tuple[int, dict]:
    data = json.dumps(body).encode("utf-8")
    req = urllib.request.Request(url + "/internal/embed", data=data, method="POST")
    req.add_header("Content-Type", "application/json")
    if token is not None:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, json.loads(resp.read() or b"{}")
    except urllib.error.HTTPError as err:
        return err.code, json.loads(err.read() or b"{}")


@pytest.fixture()
def embed_server(monkeypatch: pytest.MonkeyPatch):
    embeddings.reset_model_cache()
    monkeypatch.setenv("INGESTION_SERVICE_TOKEN", "tok-embed")
    monkeypatch.setenv("VECTOR_SEARCH_ENABLED", "true")
    fake = _FakeEmbeddingModel(dim=384)
    monkeypatch.setattr(embeddings, "_load_model", lambda model_name, cache_dir: fake)
    srv = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{srv.server_address[1]}", fake
    srv.shutdown()
    embeddings.reset_model_cache()


def test_internal_embed_endpoint_auth_validation_and_success(embed_server, monkeypatch: pytest.MonkeyPatch):
    url, _ = embed_server

    # Unauthorized
    status, _ = _post_embed(url, {"texts": ["a"]}, "wrong")
    assert status == 401

    # Invalid mode
    status, _ = _post_embed(url, {"texts": ["a"], "mode": "invalid"}, "tok-embed")
    assert status == 422

    # Batch cap exceeded
    status, _ = _post_embed(url, {"texts": ["x"] * (embeddings.MAX_EMBED_BATCH + 1)}, "tok-embed")
    assert status == 422

    # Success
    status, body = _post_embed(url, {"texts": ["gross revenue", "customer phone"], "mode": "query"}, "tok-embed")
    assert status == 200
    assert body["dim"] == 384
    assert len(body["vectors"]) == 2
    assert math.isclose(math.sqrt(sum(v * v for v in body["vectors"][0])), 1.0, rel_tol=1e-6)

    # Disabled via env -> 503
    monkeypatch.setenv("VECTOR_SEARCH_ENABLED", "false")
    status, body = _post_embed(url, {"texts": ["gross revenue"], "mode": "query"}, "tok-embed")
    assert status == 503
    assert body["error"] == "embedding_unavailable"
