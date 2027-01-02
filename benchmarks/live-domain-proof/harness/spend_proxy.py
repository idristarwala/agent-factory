"""Hard pre-call spend cap for every live-domain-proof model call."""

from __future__ import annotations

import json
import threading
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

from .models import OPENROUTER_BASE, PRICES, conservative_token_cost_usd, token_cost_usd

# Used only when a caller asks for the old fixed reservation. The proxy itself
# reserves the catalog cost of the prompt plus max_tokens for that request.
DEFAULT_RESERVE_USD = 0.10
# A request with no max_tokens is sent with this limit, and the reservation
# covers a reply of that length.
DEFAULT_MAX_TOKENS = 8192
# A reasoning model can take several minutes, and this proxy sends nothing until
# the reply is complete. A caller that gives up sooner pays for the reply, loses
# it, and asks again.
UPSTREAM_SECONDS = 900
CALLER_SECONDS = UPSTREAM_SECONDS + 30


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

    def take(self, reserve: float | None = None) -> float:
        need = self.reserve if reserve is None else float(reserve)
        if need < 0:
            need = 0.0
        with self._lock:
            while True:
                left = self.limit - self.spent - self.held
                # Refuse only when nothing is still held. Calls in progress may
                # settle for less than their reservation and free room.
                if self.spent >= self.limit or (left < need and self.held <= 1e-12):
                    self.refused = True
                    self._ready.notify_all()
                    raise CapReached("spend cap reached")
                if left >= need:
                    held = need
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


def prepare_request(raw: bytes) -> tuple[bytes, float, str]:
    """Return the request to send, the USD to reserve, and the model name.

    The reservation is the catalog price of the prompt plus max_tokens. A
    request with no max_tokens gets DEFAULT_MAX_TOKENS so the reply cannot
    outrun the reservation.
    """
    try:
        payload = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        payload = None
    if not isinstance(payload, dict):
        return raw, conservative_token_cost_usd(1, DEFAULT_MAX_TOKENS), ""
    model = str(payload.get("model") or "")
    max_tokens = payload.get("max_tokens")
    if max_tokens is None:
        max_tokens = payload.get("max_completion_tokens")
    try:
        max_tokens_n = int(max_tokens)
    except (TypeError, ValueError):
        max_tokens_n = 0
    if max_tokens_n <= 0:
        max_tokens_n = DEFAULT_MAX_TOKENS
        payload["max_tokens"] = max_tokens_n
        raw = json.dumps(payload).encode("utf-8")
    prompt_tokens = max(1, len(json.dumps(payload.get("messages") or payload, separators=(",", ":"))))
    if model:
        reserve = token_cost_usd(model, prompt_tokens, max_tokens_n)
    else:
        reserve = conservative_token_cost_usd(prompt_tokens, max_tokens_n)
    return raw, reserve, model


def limit_price(raw: bytes, model: str) -> bytes:
    """Ask OpenRouter for hosts that charge no more than the reserved rate."""
    if model not in PRICES:
        return raw
    payload = json.loads(raw.decode("utf-8"))
    prompt, completion = PRICES[model]
    payload["provider"] = {**(payload.get("provider") or {}), "max_price": {"prompt": prompt, "completion": completion}}
    return json.dumps(payload).encode("utf-8")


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

    def _record(self, request: bytes, response: bytes, model: str) -> None:
        log = getattr(self.server, "transcripts", None)
        lock = getattr(self.server, "transcript_lock", None)
        if log is None:
            return
        try:
            payload = json.loads(request.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError):
            payload = {}
        if not isinstance(payload, dict):
            payload = {}
        try:
            reply = json.loads(response.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError):
            reply = {"raw": response.decode("utf-8", "replace")[:4000]}
        row = {
            "phase": getattr(self.server, "phase", ""),
            "model": model or str(payload.get("model") or ""),
            "temperature": payload.get("temperature"),
            "seed": payload.get("seed"),
            "top_p": payload.get("top_p"),
            "messages": payload.get("messages"),
            "response": reply,
        }
        path = getattr(self.server, "transcript_path", None)
        with lock or threading.Lock():
            log.append(row)
            if path is not None:
                # Saved now, so a killed run can still be audited.
                with path.open("a", encoding="utf-8") as handle:
                    handle.write(json.dumps(row, ensure_ascii=False) + "\n")

    def do_POST(self) -> None:  # noqa: N802
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length)
        raw, reserve, model = prepare_request(raw)
        seen = getattr(self.server, "seen_models", None)
        if seen is not None and model:
            seen.add(model)
        try:
            held = self.spend_cap.take(reserve)
        except CapReached:
            body = b'{"error":{"message":"spend cap reached"}}'
            self.send_response(402)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        url = self.upstream.rstrip("/") + self.path
        if self.upstream.startswith(OPENROUTER_BASE):
            raw = limit_price(raw, model)
        req = urllib.request.Request(url, data=raw, method="POST")
        req.add_header("Content-Type", self.headers.get("Content-Type") or "application/json")
        if self.api_key:
            req.add_header("Authorization", "Bearer " + self.api_key)
        cost = 0.0
        try:
            with urllib.request.urlopen(req, timeout=UPSTREAM_SECONDS) as resp:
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
            self._record(raw, body, model)
            self.send_response(502)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        cost = response_cost(payload, model or request_model(raw))
        if cost is None:
            # An HTTP error with no usage can stay free. Any other unreadable
            # reply is charged the reservation, because the call already ran.
            cost = 0.0 if status >= 400 else held
        self.spend_cap.pay(held, cost)
        self._record(raw, payload, model)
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
        self.server.seen_models = set()
        self.server.transcripts = []
        self.server.transcript_lock = threading.Lock()
        self.server.phase = ""
        self.server.transcript_path = None
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def models_seen(self) -> list[str]:
        return sorted(getattr(self.server, "seen_models", set()))

    def set_phase(self, phase: str) -> None:
        self.server.phase = phase

    def save_transcripts_to(self, path: Path) -> None:
        self.server.transcript_path = path

    def transcripts(self) -> list[dict[str, Any]]:
        return list(getattr(self.server, "transcripts", []))

    def sampling(self) -> dict[str, Any]:
        temps = sorted({row.get("temperature") for row in self.transcripts()}, key=lambda item: str(item))
        seeds = sorted({row.get("seed") for row in self.transcripts()}, key=lambda item: str(item))
        return {
            "temperature": temps[0] if len(temps) == 1 else temps,
            "seed": seeds[0] if len(seeds) == 1 else seeds,
            "recorded_calls": len(self.transcripts()),
            "note": "null means the factory did not send that field, so the provider default applied",
        }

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
