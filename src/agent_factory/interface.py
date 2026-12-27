"""Local HTTP interface for experts and operators. No steering defaults."""

from __future__ import annotations

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlparse

from agent_factory.factory import Factory

PAGE = """<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Agent Factory</title></head>
<body>
<h1>Agent Factory</h1>
<p>Teach in plain language. Review without a pre-selected answer.</p>
<form method="get" action="/explain">
<label>Proposal, decision, or action id <input name="id"></label>
<button type="submit">Explain</button>
</form>
<p><a href="/status">Operator status</a> · <a href="/lessons">Lessons</a></p>
</body></html>
"""


def serve(db_path: Path, host: str = "127.0.0.1", port: int = 8765) -> None:
    factory = Factory(db_path)

    class Handler(BaseHTTPRequestHandler):
        def _send(self, code: int, body: str, content_type: str = "text/html") -> None:
            data = body.encode("utf-8")
            self.send_response(code)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self) -> None:  # noqa: N802
            parsed = urlparse(self.path)
            if parsed.path == "/":
                self._send(200, PAGE)
                return
            if parsed.path == "/status":
                payload = {
                    "counts": factory.case_counts(),
                    "note": "unknown and failed work stay visible",
                }
                self._send(200, json.dumps(payload, indent=2), "application/json")
                return
            if parsed.path == "/lessons":
                lessons = factory.store.all_records("lesson")
                self._send(200, json.dumps(lessons, indent=2), "application/json")
                return
            if parsed.path == "/explain":
                subject = parse_qs(parsed.query).get("id", [""])[0]
                self._send(
                    200,
                    json.dumps(factory.explain(subject), indent=2, default=str),
                    "application/json",
                )
                return
            self._send(404, "not found")

        def log_message(self, format: str, *args: Any) -> None:
            return

    server = ThreadingHTTPServer((host, port), Handler)
    try:
        server.serve_forever()
    finally:
        factory.close()
