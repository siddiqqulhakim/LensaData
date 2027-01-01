"""Power BI REST API client supporting both Admin Scanner API and Workspace API."""

from __future__ import annotations

import logging
import time
from typing import Any

import httpx

from .auth import EntraTokenProvider, POWERBI_API_BASE, diagnose_powerbi_error

logger = logging.getLogger("metadata_worker.powerbi.client")


class PowerBIAPIError(RuntimeError):
    """Raised on Power BI REST API HTTP errors with parsed diagnostic metadata."""

    def __init__(
        self,
        status_code: int,
        message: str,
        error_info: str = "",
        body: str = "",
    ) -> None:
        super().__init__(message)
        self.status_code = status_code
        self.error_info = error_info
        self.body = body


class PowerBIClient:
    """HTTP client for Power BI REST APIs with persistent pooling and 429 retry/backoff."""

    def __init__(
        self,
        token_provider: EntraTokenProvider,
        base_url: str = POWERBI_API_BASE,
        http_client: httpx.Client | None = None,
        timeout: float = 60.0,
        max_retries: int = 4,
    ) -> None:
        self._token_provider = token_provider
        self._base_url = base_url.rstrip("/")
        self._owns_client = http_client is None
        self._client = http_client or httpx.Client(timeout=timeout)
        self._max_retries = max_retries

    def close(self) -> None:
        if self._owns_client:
            self._client.close()

    def __enter__(self) -> PowerBIClient:
        return self

    def __exit__(self, *_exc: Any) -> None:
        self.close()

    def _request(
        self,
        method: str,
        path: str,
        *,
        params: dict[str, Any] | None = None,
        json_body: Any = None,
    ) -> httpx.Response:
        url = f"{self._base_url}/{path.lstrip('/')}"
        last_resp: httpx.Response | None = None
        for attempt in range(self._max_retries + 1):
            token = self._token_provider.get_token()
            headers = {"Authorization": f"Bearer {token}"}
            resp = self._client.request(method, url, params=params, json=json_body, headers=headers)
            last_resp = resp
            if resp.status_code == 429 and attempt < self._max_retries:
                retry_after = resp.headers.get("Retry-After")
                try:
                    wait_s = max(1.0, min(60.0, float(retry_after))) if retry_after else float(2 ** attempt)
                except ValueError:
                    wait_s = float(2 ** attempt)
                logger.warning("powerbi_rate_limited", extra={"path": path, "wait_seconds": wait_s, "attempt": attempt + 1})
                time.sleep(wait_s)
                continue
            if resp.status_code >= 500 and attempt < self._max_retries:
                time.sleep(min(15.0, float(2 ** attempt)))
                continue
            if resp.status_code >= 400:
                err_info = resp.headers.get("X-PowerBI-Error-Info", "")
                roles = self._token_provider.claims.get("roles")
                msg = diagnose_powerbi_error(
                    resp.status_code,
                    error_info=err_info,
                    body_text=resp.text,
                    token_roles=roles if isinstance(roles, list) else None,
                )
                raise PowerBIAPIError(resp.status_code, msg, error_info=err_info, body=resp.text[:500])
            return resp
        assert last_resp is not None
        raise PowerBIAPIError(last_resp.status_code, f"Power BI request failed after retries: {path}")

    # ------------------------------------------------------------------
    # Admin Scanner API (Read-Only Admin APIs)
    # ------------------------------------------------------------------

    def list_modified_workspaces(
        self,
        *,
        exclude_personal: bool = True,
        exclude_inactive: bool = True,
    ) -> list[dict[str, Any]]:
        resp = self._request(
            "GET",
            "/admin/workspaces/modified",
            params={
                "excludePersonalWorkspaces": str(exclude_personal).lower(),
                "excludeInActiveWorkspaces": str(exclude_inactive).lower(),
            },
        )
        data = resp.json()
        return data if isinstance(data, list) else []

    def list_admin_groups(self, top: int = 5000) -> list[dict[str, Any]]:
        resp = self._request("GET", "/admin/groups", params={"$top": top})
        data = resp.json()
        return list(data.get("value") or []) if isinstance(data, dict) else []

    def start_workspace_scan(
        self,
        workspace_ids: list[str],
        *,
        lineage: bool = True,
        datasource_details: bool = True,
        dataset_schema: bool = True,
        dataset_expressions: bool = True,
        get_artifact_users: bool = False,
    ) -> dict[str, Any]:
        resp = self._request(
            "POST",
            "/admin/workspaces/getInfo",
            params={
                "lineage": str(lineage).lower(),
                "datasourceDetails": str(datasource_details).lower(),
                "datasetSchema": str(dataset_schema).lower(),
                "datasetExpressions": str(dataset_expressions).lower(),
                "getArtifactUsers": str(get_artifact_users).lower(),
            },
            json_body={"workspaces": workspace_ids},
        )
        return dict(resp.json())

    def get_scan_status(self, scan_id: str) -> dict[str, Any]:
        resp = self._request("GET", f"/admin/workspaces/scanStatus/{scan_id}")
        return dict(resp.json())

    def get_scan_result(self, scan_id: str) -> dict[str, Any]:
        resp = self._request("GET", f"/admin/workspaces/scanResult/{scan_id}")
        return dict(resp.json())

    def scan_workspaces(
        self,
        workspace_ids: list[str],
        *,
        lineage: bool = True,
        datasource_details: bool = True,
        dataset_schema: bool = True,
        dataset_expressions: bool = True,
        get_artifact_users: bool = False,
        batch_size: int = 100,
        poll_interval: float = 2.0,
        timeout_seconds: float = 300.0,
    ) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
        """Run Power BI Scanner API in batches of <= 100 workspaces and return (workspaces, datasource_instances)."""
        all_workspaces: list[dict[str, Any]] = []
        all_datasources: list[dict[str, Any]] = []
        seen_ds_ids: set[str] = set()

        step = max(1, min(100, batch_size))
        for idx in range(0, len(workspace_ids), step):
            batch = workspace_ids[idx : idx + step]
            started = self.start_workspace_scan(
                batch,
                lineage=lineage,
                datasource_details=datasource_details,
                dataset_schema=dataset_schema,
                dataset_expressions=dataset_expressions,
                get_artifact_users=get_artifact_users,
            )
            scan_id = str(started.get("id") or "")
            if not scan_id:
                raise PowerBIAPIError(500, "Scanner getInfo did not return a scan id")

            deadline = time.time() + timeout_seconds
            status = str(started.get("status") or "")
            while status not in ("Succeeded", "Failed"):
                if time.time() > deadline:
                    raise PowerBIAPIError(504, f"Power BI workspace scan {scan_id} timed out after {timeout_seconds}s")
                time.sleep(poll_interval)
                st = self.get_scan_status(scan_id)
                status = str(st.get("status") or "")
            if status != "Succeeded":
                raise PowerBIAPIError(500, f"Power BI workspace scan {scan_id} ended with status={status}")

            result = self.get_scan_result(scan_id)
            all_workspaces.extend(list(result.get("workspaces") or []))
            for ds in result.get("datasourceInstances") or []:
                ds_id = str(ds.get("datasourceId") or "")
                if ds_id and ds_id in seen_ds_ids:
                    continue
                if ds_id:
                    seen_ds_ids.add(ds_id)
                all_datasources.append(ds)

        return all_workspaces, all_datasources

    # ------------------------------------------------------------------
    # Standard Workspace REST API (non-admin fallback)
    # ------------------------------------------------------------------

    def list_groups(self) -> list[dict[str, Any]]:
        resp = self._request("GET", "/groups")
        data = resp.json()
        return list(data.get("value") or []) if isinstance(data, dict) else []

    def list_group_datasets(self, group_id: str) -> list[dict[str, Any]]:
        resp = self._request("GET", f"/groups/{group_id}/datasets")
        return list((resp.json() or {}).get("value") or [])

    def list_dataset_datasources(self, group_id: str, dataset_id: str) -> list[dict[str, Any]]:
        resp = self._request("GET", f"/groups/{group_id}/datasets/{dataset_id}/datasources")
        return list((resp.json() or {}).get("value") or [])

    def list_group_reports(self, group_id: str) -> list[dict[str, Any]]:
        resp = self._request("GET", f"/groups/{group_id}/reports")
        return list((resp.json() or {}).get("value") or [])

    def list_report_pages(self, group_id: str, report_id: str) -> list[dict[str, Any]]:
        resp = self._request("GET", f"/groups/{group_id}/reports/{report_id}/pages")
        return list((resp.json() or {}).get("value") or [])

    def list_group_dashboards(self, group_id: str) -> list[dict[str, Any]]:
        resp = self._request("GET", f"/groups/{group_id}/dashboards")
        return list((resp.json() or {}).get("value") or [])

    def list_dashboard_tiles(self, group_id: str, dashboard_id: str) -> list[dict[str, Any]]:
        resp = self._request("GET", f"/groups/{group_id}/dashboards/{dashboard_id}/tiles")
        return list((resp.json() or {}).get("value") or [])

    def list_group_dataflows(self, group_id: str) -> list[dict[str, Any]]:
        resp = self._request("GET", f"/groups/{group_id}/dataflows")
        return list((resp.json() or {}).get("value") or [])
