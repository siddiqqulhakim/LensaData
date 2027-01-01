"""Microsoft Entra ID OAuth2 Client Credentials authentication and Power BI error diagnostics."""

from __future__ import annotations

import base64
import json
import time
from typing import Any

import httpx

from .common import PowerBIConfigError

POWERBI_SCOPE = "https://analysis.windows.net/powerbi/api/.default"
POWERBI_API_BASE = "https://api.powerbi.com/v1.0/myorg"


def inspect_token_claims(access_token: str) -> dict[str, Any]:
    """Decode non-sensitive JWT payload claims for diagnostics without logging the raw token."""
    try:
        parts = access_token.split(".")
        if len(parts) < 2:
            return {}
        b64 = parts[1] + "=" * ((4 - len(parts[1]) % 4) % 4)
        payload = json.loads(base64.urlsafe_b64decode(b64))
        return {
            k: payload[k]
            for k in ("aud", "iss", "tid", "appid", "azp", "roles", "scp", "idtyp")
            if k in payload
        }
    except Exception:  # noqa: BLE001
        return {}


def diagnose_powerbi_error(
    status_code: int,
    error_info: str = "",
    body_text: str = "",
    token_roles: list[str] | None = None,
) -> str:
    """Return an actionable diagnostic message for common Power BI REST API auth/permission errors."""
    info = (error_info or "").strip()
    roles = [str(r) for r in (token_roles or [])]
    if info == "ServicePrincipalIsNotAllowedByTenantAdminSwitch":
        return (
            "Power BI rejected the Service Principal (ServicePrincipalIsNotAllowedByTenantAdminSwitch). "
            "In Power BI / Fabric Admin Portal -> Tenant settings, enable "
            "'Service principals can call Fabric public APIs' (under Developer settings) and, for full Scanner API "
            "lineage/metadata, enable 'Service principals can access read-only admin APIs', "
            "'Enhance admin APIs responses with detailed metadata', and "
            "'Enhance admin APIs responses with DAX and mashup expressions' for the Security Group containing this app."
        )
    if status_code in (401, 403) and any(r in ("Tenant.Read.All", "Tenant.ReadWrite.All") for r in roles):
        return (
            f"HTTP {status_code} ({info or 'Forbidden/Unauthorized'}). "
            "Note: This Entra ID app has Tenant.Read.All / Tenant.ReadWrite.All application roles; "
            "Microsoft Power BI Read-Only Admin Scanner API requires removing Tenant.Read*.All app permissions "
            "and granting access solely via a Security Group in the Power BI Admin Portal."
        )
    if status_code == 401:
        detail = info or body_text[:200] or "Unauthorized"
        return (
            f"HTTP 401 from Power BI API ({detail}). Verify Power BI Admin Portal tenant settings "
            "allow this Service Principal and that the app is added to the allowed Security Group."
        )
    if status_code == 403:
        detail = info or body_text[:200] or "Forbidden"
        return (
            f"HTTP 403 from Power BI API ({detail}). The Service Principal lacks permission for this endpoint "
            "(for Scanner API, enable Read-Only Admin APIs in Power BI Admin Portal; for Workspace API, add the "
            "Service Principal as Viewer/Member on the target workspace)."
        )
    if status_code == 429:
        return "HTTP 429 Too Many Requests from Power BI API (rate limit exceeded)."
    detail = info or body_text[:240] or f"HTTP {status_code}"
    return f"Power BI API returned HTTP {status_code}: {detail}"


class EntraTokenProvider:
    """Acquires and caches OAuth2 access tokens via Microsoft Entra ID client_credentials flow."""

    def __init__(
        self,
        tenant_id: str,
        client_id: str,
        client_secret: str,
        scope: str = POWERBI_SCOPE,
        http_client: httpx.Client | None = None,
        timeout: float = 30.0,
    ) -> None:
        self.tenant_id = (tenant_id or "").strip()
        self.client_id = (client_id or "").strip()
        self.client_secret = (client_secret or "").strip()
        self.scope = (scope or POWERBI_SCOPE).strip()
        if not self.tenant_id:
            raise PowerBIConfigError("tenant_id is required for Power BI authentication")
        if not self.client_id:
            raise PowerBIConfigError("client_id is required for Power BI authentication")
        if not self.client_secret:
            raise PowerBIConfigError("client_secret is required for Power BI authentication")
        self._owns_client = http_client is None
        self._client = http_client or httpx.Client(timeout=timeout)
        self._access_token: str | None = None
        self._expires_at: float = 0.0
        self._claims: dict[str, Any] = {}

    def close(self) -> None:
        if self._owns_client:
            self._client.close()

    @property
    def claims(self) -> dict[str, Any]:
        return dict(self._claims)

    def get_token(self, force_refresh: bool = False) -> str:
        now = time.time()
        if not force_refresh and self._access_token and now < self._expires_at - 60:
            return self._access_token

        url = f"https://login.microsoftonline.com/{self.tenant_id}/oauth2/v2.0/token"
        resp = self._client.post(
            url,
            data={
                "grant_type": "client_credentials",
                "client_id": self.client_id,
                "client_secret": self.client_secret,
                "scope": self.scope,
            },
            headers={"Content-Type": "application/x-www-form-urlencoded"},
        )
        if resp.status_code != 200:
            err_msg = resp.text[:300]
            try:
                body = resp.json()
                err_msg = f"{body.get('error', '')}: {body.get('error_description', err_msg)}".strip(": ")
            except ValueError:
                pass
            raise PowerBIConfigError(f"Entra ID OAuth2 token request failed (HTTP {resp.status_code}): {err_msg}")

        data = resp.json()
        token = str(data.get("access_token") or "")
        if not token:
            raise PowerBIConfigError("Entra ID token response did not include access_token")
        expires_in = int(data.get("expires_in") or 3599)
        self._access_token = token
        self._expires_at = now + max(60, expires_in)
        self._claims = inspect_token_claims(token)
        return token
