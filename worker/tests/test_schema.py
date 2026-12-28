"""Unit tests for the ingestion worker skeleton."""

from __future__ import annotations

import json
import os
from pathlib import Path

import pytest
from jsonschema import Draft202012Validator, ValidationError

from metadata_worker.client import IngestionEvent
from metadata_worker.main import load_schema

REPO_ROOT = Path(__file__).resolve().parents[2]


def _resolve_schema_path() -> Path:
    env_path = os.environ.get("INGESTION_SCHEMA_PATH")
    if env_path and Path(env_path).is_file():
        return Path(env_path)
    for candidate in (
        REPO_ROOT / "api" / "ingestion-schema.json",
        Path("/app/ingestion-schema.json"),
    ):
        if candidate.is_file():
            return candidate
    raise FileNotFoundError("ingestion-schema.json not found")


SCHEMA_PATH = _resolve_schema_path()


@pytest.fixture(scope="module")
def validator() -> Draft202012Validator:
    schema = json.loads(SCHEMA_PATH.read_text(encoding="utf-8"))
    Draft202012Validator.check_schema(schema)
    return Draft202012Validator(schema)


def _valid_event() -> dict:
    return IngestionEvent(
        event_type="COMPLETE",
        event_time="2026-01-01T00:00:00Z",
        producer="https://lensadata.local/ingestion-worker",
        run_id="run-001",
        job={"namespace": "mining", "name": "scan.bronze"},
        inputs=[],
        outputs=[{"namespace": "mining", "name": "eqt"}],
        metadata={"row_count": 10},
    ).to_dict()


def test_valid_event_passes(validator: Draft202012Validator) -> None:
    validator.validate(_valid_event())


def test_missing_required_field_fails(validator: Draft202012Validator) -> None:
    event = _valid_event()
    del event["job"]
    with pytest.raises(ValidationError):
        validator.validate(event)


def test_invalid_event_type_fails(validator: Draft202012Validator) -> None:
    event = _valid_event()
    event["event_type"] = "BOGUS"
    with pytest.raises(ValidationError):
        validator.validate(event)


def test_empty_producer_fails(validator: Draft202012Validator) -> None:
    event = _valid_event()
    event["producer"] = ""
    with pytest.raises(ValidationError):
        validator.validate(event)


def test_extra_top_level_field_rejected(validator: Draft202012Validator) -> None:
    event = _valid_event()
    event["unexpected"] = True
    with pytest.raises(ValidationError):
        validator.validate(event)


def test_bad_dataset_ref_fails(validator: Draft202012Validator) -> None:
    event = _valid_event()
    event["outputs"] = [{"namespace": "mining"}]
    with pytest.raises(ValidationError):
        validator.validate(event)


def test_load_schema_default_path(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("INGESTION_SCHEMA_PATH", str(SCHEMA_PATH))
    schema = load_schema()
    assert schema["title"] == "LensaData Metadata Ingestion Event"
