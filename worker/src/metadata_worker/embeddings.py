"""100% local CPU text embedding service powered by FastEmbed (ONNX Runtime).

Zero external AI API calls and no GPU required. Uses ``intfloat/multilingual-e5-small``
(384 dimensions, Indonesian + English) by default, lazy-loaded and cached on disk.
"""

from __future__ import annotations

import logging
import math
import os
import threading
from typing import Any, Iterable

logger = logging.getLogger("metadata_worker.embeddings")

DEFAULT_EMBEDDING_MODEL = "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
DEFAULT_EMBEDDING_DIM = 384
MAX_EMBED_BATCH = 128

# Map legacy/unregistered model aliases to supported 384-dim FastEmbed models.
_MODEL_ALIASES: dict[str, str] = {
    "intfloat/multilingual-e5-small": DEFAULT_EMBEDDING_MODEL,
}

_model_lock = threading.Lock()
_cached_model: Any = None
_cached_model_name: str | None = None
_cached_cache_dir: str | None = None


class EmbeddingError(RuntimeError):
    """Base error raised by the local embedding engine."""


class EmbeddingUnavailableError(EmbeddingError):
    """Raised when vector search is disabled or the local ONNX model cannot load."""


def is_vector_search_enabled() -> bool:
    raw = os.environ.get("VECTOR_SEARCH_ENABLED", "true").strip().lower()
    return raw not in ("0", "false", "no", "off")


def get_embedding_model_name() -> str:
    raw = os.environ.get("EMBEDDING_MODEL", "").strip() or DEFAULT_EMBEDDING_MODEL
    mapped = _MODEL_ALIASES.get(raw)
    if mapped:
        logger.warning(
            "embedding_model_aliased",
            extra={"requested_model": raw, "resolved_model": mapped},
        )
        return mapped
    return raw


def get_embedding_cache_dir() -> str:
    return os.environ.get("EMBEDDING_CACHE_DIR", "").strip() or "/tmp/fastembed_cache"


def reset_model_cache() -> None:
    """Clear the cached model singleton (primarily for tests)."""
    global _cached_model, _cached_model_name, _cached_cache_dir
    with _model_lock:
        _cached_model = None
        _cached_model_name = None
        _cached_cache_dir = None


def _is_e5_model(model_name: str) -> bool:
    return "e5" in model_name.lower()


def apply_mode_prefix(texts: list[str], mode: str, model_name: str) -> list[str]:
    """Apply E5 instruction prefixes ('passage: ' / 'query: ') when using E5 models."""
    if mode not in ("passage", "query"):
        raise ValueError("mode must be 'passage' or 'query'")
    use_e5 = _is_e5_model(model_name)
    prefix = f"{mode}: "
    out: list[str] = []
    for raw in texts:
        cleaned = " ".join(str(raw or "").split())
        if not cleaned:
            cleaned = " "
        if use_e5:
            lower = cleaned.lower()
            if not (lower.startswith("passage: ") or lower.startswith("query: ")):
                cleaned = prefix + cleaned
        out.append(cleaned)
    return out


def normalize_vector(vec: Iterable[float]) -> list[float]:
    """L2-normalize a vector to unit length for exact cosine similarity."""
    vals = [float(x) for x in vec]
    norm = math.sqrt(sum(x * x for x in vals))
    if norm > 1e-12:
        return [x / norm for x in vals]
    return vals


def _load_model(model_name: str, cache_dir: str) -> Any:
    try:
        from fastembed import TextEmbedding  # type: ignore[import-not-found]
    except ImportError as exc:
        raise EmbeddingUnavailableError(
            "fastembed package is not installed; vector search unavailable"
        ) from exc

    os.makedirs(cache_dir, exist_ok=True)
    # Ensure HuggingFace / Xet caches live inside the writable cache_dir rather than
    # ~/.cache (non-root Docker containers with no /home/appuser hit EACCES otherwise).
    hf_home = os.environ.setdefault("HF_HOME", os.path.join(cache_dir, "hf"))
    hf_hub = os.environ.setdefault("HF_HUB_CACHE", os.path.join(hf_home, "hub"))
    xdg_cache = os.environ.setdefault("XDG_CACHE_HOME", os.path.join(cache_dir, "xdg"))
    for d in (hf_home, hf_hub, xdg_cache):
        os.makedirs(d, exist_ok=True)
    logger.info(
        "loading_local_embedding_model",
        extra={"model": model_name, "cache_dir": cache_dir},
    )
    try:
        return TextEmbedding(model_name=model_name, cache_dir=cache_dir)
    except Exception as exc:  # noqa: BLE001
        logger.error(
            "embedding_model_load_failed",
            extra={"model": model_name, "cache_dir": cache_dir, "error": str(exc)},
        )
        raise EmbeddingUnavailableError(
            f"failed to initialize local embedding model '{model_name}': {exc}"
        ) from exc


def _get_model(model_name: str, cache_dir: str) -> Any:
    global _cached_model, _cached_model_name, _cached_cache_dir
    with _model_lock:
        if (
            _cached_model is not None
            and _cached_model_name == model_name
            and _cached_cache_dir == cache_dir
        ):
            return _cached_model
        model = _load_model(model_name, cache_dir)
        _cached_model = model
        _cached_model_name = model_name
        _cached_cache_dir = cache_dir
        return model


def embed_texts(texts: list[str], mode: str = "passage") -> dict[str, Any]:
    """Embed a batch of texts into unit-normalized float vectors."""
    if not is_vector_search_enabled():
        raise EmbeddingUnavailableError("vector search is disabled via VECTOR_SEARCH_ENABLED")
    if mode not in ("passage", "query"):
        raise ValueError("mode must be 'passage' or 'query'")
    if not isinstance(texts, list):
        raise ValueError("texts must be a list of strings")
    if len(texts) > MAX_EMBED_BATCH:
        raise ValueError(f"batch size exceeds maximum of {MAX_EMBED_BATCH} texts")

    model_name = get_embedding_model_name()
    if len(texts) == 0:
        return {"model": model_name, "dim": DEFAULT_EMBEDDING_DIM, "vectors": []}

    for idx, item in enumerate(texts):
        if not isinstance(item, str):
            raise ValueError(f"texts[{idx}] must be a string")

    prefixed = apply_mode_prefix(texts, mode=mode, model_name=model_name)
    model = _get_model(model_name, get_embedding_cache_dir())

    try:
        raw_vectors = list(model.embed(prefixed))
    except EmbeddingUnavailableError:
        raise
    except Exception as exc:  # noqa: BLE001
        raise EmbeddingError(f"embedding inference failed: {exc}") from exc

    vectors = [normalize_vector(v) for v in raw_vectors]
    dim = len(vectors[0]) if vectors else DEFAULT_EMBEDDING_DIM
    return {
        "model": model_name,
        "dim": dim,
        "vectors": vectors,
    }
