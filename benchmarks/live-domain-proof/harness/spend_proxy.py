"""Hard pre-call spend cap for every live-domain-proof model call."""

from __future__ import annotations

import json
import threading
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

from .models import conservative_token_cost_usd, token_cost_usd

# One call is reserved at this amount before it is sent. A dearer reply still
# settles at its real cost, and the next call is refused if nothing is left.
DEFAULT_RESERVE_USD = 0.02


class CapReached(Exception):
    pass


class SpendCap:
    def __init__(self, limit: float, reserve: float = DEFAULT_RESERVE_USD) -> None:
        self.limit = float(limit)
        self.reserve = float(reserve)
        self.spent = 0.0
        self.held = 0.0
        self.refused = False
        self._lock = threading.Lock()

    def take(self) -> float:
        with self._lock:
            left = self.limit - self.spent - self.held
            if self.refused or left <= 0:
                self.refused = True
                raise CapReached("spend cap reached")
            held = min(self.reserve, left)
            self.held += held
            return held

    def pay(self, held: float, cost: float) -> None:
        with self._lock:
            self.held = max(0.0, self.held - held)
            self.spent += max(0.0, cost)
            if self.spent >= self.limit:
                self.refused = True

    def snapshot(self) -> dict[str, float | bool]:
        with self._lock:
            return {"limit": self.limit, "spent": self.spent, "held": self.held, "refused": self.refused}


def request_model(raw: bytes) -> str:
    try:
        payload = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return ""
    return str(payload.get("model") or "")


def response_cost(raw: bytes, model: str) -> float:
    try:
        payload = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return 0.0
    usage = payload.get("usage") or {}
    if usage.get("cost") is not None:
        try:
            return float(usage["cost"])
        except (TypeError, ValueError):
            pass
    prompt = int(usage.get("prompt_tokens") or 0)
    completion = int(usage.get("completion_tokens") or 0)
    if model:
        return token_cost_usd(model, prompt, completion)
    return conservative_token_cost_usd(prompt, completion)


class ProxyHandler(BaseHTTPRequestHandler):
    spend_cap: SpendCap
    upstream: str
    api_key: str

    def log_message(self, format: str, *args: Any) -> None:  # noqa: A003
        return

    def do_POST(self) -> None:  # noqa: N802
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length)
        try:
            held = self.spend_cap.take()
        except CapReached:
            body = b'{"error":{"message":"spend cap reached"}}'
            self.send_response(402)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        url = self.upstream.rstrip("/") + self.path
        req = urllib.request.Request(url, data=raw, method="POST")
        req.add_header("Content-Type", self.headers.get("Content-Type") or "application/json")
        if self.api_key:
            req.add_header("Authorization", "Bearer " + self.api_key)
        cost = 0.0
        try:
            with urllib.request.urlopen(req, timeout=180) as resp:
                payload = resp.read()
                status = resp.status
                content_type = resp.headers.get("Content-Type") or "application/json"
        except urllib.error.HTTPError as exc:
            payload = exc.read()
            status = exc.code
            content_type = exc.headers.get("Content-Type") or "application/json"
        except Exception as exc:  # noqa: BLE001
            self.spend_cap.pay(held, 0.0)
            body = json.dumps({"error": {"message": str(exc)}}).encode("utf-8")
            self.send_response(502)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        cost = response_cost(payload, request_model(raw))
        self.spend_cap.pay(held, cost)
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_GET(self) -> None:  # noqa: N802
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"ok":true}')


class SpendProxy:
    def __init__(self, upstream: str, api_key: str, cap: SpendCap) -> None:
        handler = type(
            "BoundProxy",
            (ProxyHandler,),
            {"spend_cap": cap, "upstream": upstream, "api_key": api_key},
        )
        self.spend_cap = cap
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    @property
    def url(self) -> str:
        host, port = self.server.server_address[:2]
        return f"http://{host}:{port}"

    def start(self) -> "SpendProxy":
        self.thread.start()
        return self

    def stop(self) -> None:
        self.server.shutdown()
        self.server.server_close()
