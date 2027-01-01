"""Typed HTTP client for the LensaData Control Plane ingestion API."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any

import httpx


@dataclass
class IngestionEvent:
    """Neutral metadata scan event (OpenLineage-like)."""

    event_type: str
    event_time: str
    producer: str
    job: dict[str, str]
    run_id: str | None = None
    inputs: list[dict[str, Any]] | None = None
    outputs: list[dict[str, Any]] | None = None
    metadata: dict[str, Any] | None = None

    def to_dict(self) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "event_type": self.event_type,
            "event_time": self.event_time,
            "producer": self.producer,
            "job": self.job,
        }
        if self.run_id is not None:
            payload["run_id"] = self.run_id
        if self.inputs is not None:
            payload["inputs"] = self.inputs
        if self.outputs is not None:
            payload["outputs"] = self.outputs
        if self.metadata is not None:
            payload["metadata"] = self.metadata
        return payload


class IngestionClient:
    """HTTP client for the Control Plane API with persistent connection pooling."""

    def __init__(self, base_url: str, service_token: str, timeout: float = 10.0) -> None:
        self._base_url = base_url.rstrip("/")
        self._service_token = service_token
        self._timeout = timeout
        self._client: httpx.Client | None = None

    def _get_client(self) -> httpx.Client:
        if self._client is None:
            self._client = httpx.Client(timeout=self._timeout)
        return self._client

    def close(self) -> None:
        if self._client is not None:
            try:
                self._client.close()
            finally:
                self._client = None

    def __enter__(self) -> IngestionClient:
        return self

    def __exit__(self, *_exc: Any) -> None:
        self.close()

    def health(self) -> bool:
        """Return True when GET /healthz responds 200."""
        try:
            resp = self._get_client().get(f"{self._base_url}/healthz")
            return resp.status_code == 200
        except httpx.HTTPError:
            return False

    def send_raw_event(self, payload: dict[str, Any]) -> httpx.Response:
        """POST an already-built event payload dict."""
        return self._get_client().post(
            f"{self._base_url}/api/v1/ingestion/events",
            json=payload,
            headers={"Authorization": f"Bearer {self._service_token}"},
        )
