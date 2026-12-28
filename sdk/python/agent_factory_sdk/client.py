"""Typed Python client for the Agent Factory HTTP API."""

from __future__ import annotations

import json
import urllib.error
import urllib.parse
import urllib.request
from typing import Any


class AgentFactoryClient:
    def __init__(self, base_url: str, token: str = "", timeout: float = 30.0) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.timeout = timeout

    def _request(self, method: str, path: str, body: Any | None = None) -> Any:
        data = None if body is None else json.dumps(body).encode("utf-8")
        req = urllib.request.Request(self.base_url + path, data=data, method=method)
        if body is not None:
            req.add_header("Content-Type", "application/json")
        if self.token:
            req.add_header("Authorization", "Bearer " + self.token)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read()
        except urllib.error.HTTPError as err:
            detail = err.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"agent-factory {method} {path}: HTTP {err.code}: {detail}") from err
        if not raw:
            return {}
        return json.loads(raw.decode("utf-8"))

    def health(self) -> dict[str, Any]:
        return self._request("GET", "/healthz")

    def ready(self) -> dict[str, Any]:
        return self._request("GET", "/readyz")

    def openapi(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/openapi.json")

    def status(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/status")

    def load_domain(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/domains/load", body)

    def admit(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/cases", body)

    def get_case(self, case_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/cases/" + urllib.parse.quote(case_id, safe=""))

    def list_cases(self) -> Any:
        return self._request("GET", "/api/v1/cases")

    def decide(self, proposal_id: str, verdict: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/decide", {"proposal_id": proposal_id, "verdict": verdict})
