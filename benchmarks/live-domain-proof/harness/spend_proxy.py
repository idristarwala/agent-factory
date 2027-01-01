"""Hard pre-call spend cap for every live-domain-proof model call."""

from __future__ import annotations

import json
import threading
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

from .models import conservative_token_cost_usd, token_cost_usd

# One call is reserved at this amount before it is sent. The next call is
# refused unless the full reservation still fits under the cap.
DEFAULT_RESERVE_USD = 0.10


class CapReached(Exception):
    pass


class SpendCap:
    def __init__(
        self,
        limit: float,
        reserve: float = DEFAULT_RESERVE_USD,
        spent: float = 0.0,
        on_change: Any = None,
    ) -> None:
        self.limit = float(limit)
        self.reserve = float(reserve)
        self.spent = float(spent)
        self.held = 0.0
        self.refused = self.spent >= self.limit
        self.on_change = on_change
        self._lock = threading.Lock()
        self._ready = threading.Condition(self._lock)

    def _changed(self) -> None:
        if self.on_change is not None:
            self.on_change(self.snapshot())

    def take(self) -> float:
        with self._lock:
            while True:
                left = self.limit - self.spent - self.held
                # Refuse only when nothing is still held. Calls in progress may
                # settle for less than their reservation and free room.
                if self.spent >= self.limit or (left < self.reserve and self.held <= 1e-12):
                    self.refused = True
                    self._ready.notify_all()
                    raise CapReached("spend cap reached")
                if left >= self.reserve:
                    held = self.reserve
                    self.held += held
                    break
                self._ready.wait()
        self._changed()
        return held

    def pay(self, held: float, cost: float) -> None:
        with self._lock:
            self.held = max(0.0, self.held - held)
            if self.held < 1e-12:
                self.held = 0.0
            self.spent += max(0.0, cost)
            if self.spent >= self.limit:
                self.refused = True
            self._ready.notify_all()
        self._changed()

    def snapshot(self) -> dict[str, float | bool]:
        with self._lock:
            return {"limit": self.limit, "spent": self.spent, "held": self.held, "refused": self.refused}


def request_model(raw: bytes) -> str:
    try:
        payload = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return ""
    return str(payload.get("model") or "")


def response_cost(raw: bytes, model: str) -> float | None:
    try:
        payload = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return None
    usage = payload.get("usage")
    if not isinstance(usage, dict):
        return None
    if usage.get("cost") is not None:
        try:
            return float(usage["cost"])
        except (TypeError, ValueError):
            return None
    if "prompt_tokens" not in usage and "completion_tokens" not in usage:
        return None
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
            # The request was sent, so the provider may already have charged it.
            self.spend_cap.pay(held, held)
            body = json.dumps({"error": {"message": str(exc)}}).encode("utf-8")
            self.send_response(502)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        cost = response_cost(payload, request_model(raw))
        if cost is None:
            # An HTTP error with no usage can stay free. Any other unreadable
            # reply is charged the reservation, because the call already ran.
            cost = 0.0 if status >= 400 else held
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
