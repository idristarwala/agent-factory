"""Stdio MCP server (2024-11-05 newline-delimited JSON-RPC)."""

from __future__ import annotations

import json
import sys
from typing import Any

from .backends import HANDLERS, MissingBackend, handle

TOOLS = [
    {
        "name": "forecast_series",
        "description": "Statistical forecast. Uses statsforecast when installed; otherwise a labeled python-stdlib-fallback.",
        "inputSchema": {"type": "object", "properties": {"values": {"type": "array"}, "horizon": {"type": "integer"}, "period": {"type": "integer"}, "backend": {"type": "string"}, "model": {"type": "string"}}},
    },
    {
        "name": "forecast_tsfm",
        "description": "Time-series foundation model adapter. Fails when weights are missing.",
        "inputSchema": {"type": "object", "properties": {"values": {"type": "array"}, "horizon": {"type": "integer"}, "model": {"type": "string"}, "covariates": {"type": "object"}}},
    },
    {
        "name": "forecast_global_panel",
        "description": "Global panel forecast. Uses LightGBM when installed; otherwise fails if LightGBM was requested.",
        "inputSchema": {"type": "object", "properties": {"rows": {"type": "array"}, "horizon": {"type": "integer"}, "backend": {"type": "string"}, "cutoff_time": {"type": "integer"}, "future": {"type": "array"}}},
    },
]


def reply(req_id: Any, result: Any = None, error: dict[str, Any] | None = None) -> dict[str, Any]:
    msg: dict[str, Any] = {"jsonrpc": "2.0", "id": req_id}
    if error is not None:
        msg["error"] = error
    else:
        msg["result"] = result
    return msg


def handle_rpc(req: dict[str, Any]) -> dict[str, Any] | None:
    method = req.get("method")
    req_id = req.get("id")
    if method == "initialize":
        return reply(req_id, {"protocolVersion": "2024-11-05", "capabilities": {"tools": {}}, "serverInfo": {"name": "agent-factory-forecast", "version": "1.0.0"}})
    if method == "notifications/initialized":
        return None
    if method == "tools/list":
        return reply(req_id, {"tools": TOOLS})
    if method == "tools/call":
        params = req.get("params") or {}
        name = params.get("name")
        args = params.get("arguments") or {}
        try:
            if name not in HANDLERS:
                raise MissingBackend(f"unknown tool {name}")
            body = handle(str(name), args)
            return reply(req_id, {"content": [{"type": "text", "text": json.dumps(body)}]})
        except Exception as exc:
            return reply(req_id, {"content": [{"type": "text", "text": str(exc)}], "isError": True})
    if req_id is None:
        return None
    return reply(req_id, error={"code": -32601, "message": f"unknown method {method}"})


def main() -> int:
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        req = json.loads(line)
        resp = handle_rpc(req)
        if resp is not None:
            sys.stdout.write(json.dumps(resp) + "\n")
            sys.stdout.flush()
    return 0
