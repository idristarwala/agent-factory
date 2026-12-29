#!/usr/bin/env python3
"""Mock tau-bench Retail stdio MCP server for offline CI. No network."""

from __future__ import annotations

import hashlib
import json
import sys

DB = {"orders": {"o1": {"status": "pending", "user": "u1"}}, "users": {"u1": {"zip": "94107"}}}
GOLDEN = None


def db_hash() -> str:
    raw = json.dumps(DB, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()


def reset(task_id: str) -> None:
    global DB, GOLDEN
    DB = {"orders": {"o1": {"status": "pending", "user": "u1", "task": task_id}}, "users": {"u1": {"zip": "94107"}}}
    if task_id in {"cancel", "114"}:
        GOLDEN = dict(DB)
        GOLDEN["orders"] = {"o1": {"status": "cancelled", "user": "u1", "task": task_id}}
        GOLDEN = hashlib.sha256(json.dumps(GOLDEN, sort_keys=True, separators=(",", ":")).encode("utf-8")).hexdigest()
    else:
        GOLDEN = db_hash()


def handle(req: dict) -> dict | None:
    method = req.get("method")
    req_id = req.get("id")
    if method == "initialize":
        return {"jsonrpc": "2.0", "id": req_id, "result": {"protocolVersion": "2024-11-05", "capabilities": {"tools": {}}, "serverInfo": {"name": "tau-retail-mock", "version": "1.0.0"}}}
    if method == "notifications/initialized":
        return None
    if method == "tools/list":
        tools = [
            {"name": "reset_task", "description": "Reset the retail DB", "inputSchema": {"type": "object", "properties": {"task_id": {"type": "string"}}}},
            {"name": "cancel_pending_order", "description": "Cancel a pending order", "inputSchema": {"type": "object", "properties": {"order_id": {"type": "string"}}}},
            {"name": "get_db_hash", "description": "Return the current DB hash", "inputSchema": {"type": "object"}},
            {"name": "get_golden_hash", "description": "Return the task golden hash", "inputSchema": {"type": "object"}},
        ]
        return {"jsonrpc": "2.0", "id": req_id, "result": {"tools": tools}}
    if method == "tools/call":
        params = req.get("params") or {}
        name = params.get("name")
        args = params.get("arguments") or {}
        if name == "reset_task":
            reset(str(args.get("task_id") or "cancel"))
            text = "reset"
        elif name == "cancel_pending_order":
            order = DB["orders"].get(str(args.get("order_id") or "o1"))
            if order:
                order["status"] = "cancelled"
            text = "cancelled"
        elif name == "get_db_hash":
            text = db_hash()
        elif name == "get_golden_hash":
            text = GOLDEN or ""
        else:
            return {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32601, "message": "unknown tool"}}
        return {"jsonrpc": "2.0", "id": req_id, "result": {"content": [{"type": "text", "text": text}]}}
    if req_id is None:
        return None
    return {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32601, "message": "unknown method"}}


def main() -> int:
    reset("cancel")
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        req = json.loads(line)
        resp = handle(req)
        if resp is not None:
            sys.stdout.write(json.dumps(resp) + "\n")
            sys.stdout.flush()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
