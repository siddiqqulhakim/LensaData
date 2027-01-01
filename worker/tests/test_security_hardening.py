"""Security hardening unit tests for SSRF protection and SQL literal escaping."""

from __future__ import annotations

import pytest

from metadata_worker.snowflake.common import SnowflakeConfigError, _quote_sql_literal
from metadata_worker.snowflake.marketplace import _fetch_presigned_json, _validate_public_https_url


def test_quote_sql_literal_escapes_quotes_and_rejects_null_bytes():
    assert _quote_sql_literal("DB.SCH.TBL") == "'DB.SCH.TBL'"
    assert _quote_sql_literal("O'REILLY") == "'O''REILLY'"
    with pytest.raises(SnowflakeConfigError):
        _quote_sql_literal("bad\x00value")


@pytest.mark.parametrize(
    "url",
    [
        "http://example.com/file.json",
        "file:///etc/passwd",
        "https://127.0.0.1/internal",
        "https://localhost/internal",
        "https://169.254.169.254/latest/meta-data/",
        "https://10.0.0.5/secret.json",
        "https://192.168.1.1/secret.json",
        "https://[::1]/secret.json",
        "",
    ],
)
def test_validate_public_https_url_blocks_ssrf_targets(url: str):
    assert _validate_public_https_url(url) is False
    assert _fetch_presigned_json(url) is None
