#!/usr/bin/env python3
"""Run a case with tracing on and check what an OpenTelemetry Collector receives.

Usage: python3 scripts/trace_smoke.py --binary ./agent-factory [--protocol grpc]
Needs Docker. A small model server on this machine answers, so it needs no model key.
"""

from __future__ import annotations

import argparse
import http.server
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[1]
IMAGE = "otel/opentelemetry-collector:0.167.0"
CASE_SPANS = {"case.admit", "case.observe", "case.propose", "case.check", "case.decide"}
MODEL_ATTRIBUTES = {
    "gen_ai.operation.name",
    "gen_ai.provider.name",
    "gen_ai.request.model",
    "gen_ai.usage.input_tokens",
    "gen_ai.usage.output_tokens",
    "gen_ai.conversation.id",
}


class Model(http.server.BaseHTTPRequestHandler):
    """An OpenAI-compatible model that always gives one answer."""

    def do_POST(self) -> None:
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        answer = {"answer": "split", "reasons": ["the widths differ"], "doubt": 0.1, "cited_evidence": []}
        body = json.dumps({
            "id": "reply-1",
            "model": "smoke-model",
            "choices": [{"message": {"role": "assistant", "content": json.dumps(answer)}, "finish_reason": "stop"}],
            "usage": {"prompt_tokens": 12, "completion_tokens": 7, "total_tokens": 19},
        }).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_: object) -> None:
        pass


def value(raw: dict) -> object:
    return next(iter(raw.values()), None)


def attributes(holder: dict) -> dict[str, object]:
    return {item["key"]: value(item["value"]) for item in holder.get("attributes", [])}


def read_spans(path: pathlib.Path) -> list[dict]:
    spans = []
    for line in path.read_text().splitlines() if path.exists() else []:
        try:
            batch = json.loads(line)
        except json.JSONDecodeError:
            continue  # The collector is still writing this line.
        for resource in batch.get("resourceSpans", []):
            shared = attributes(resource.get("resource", {}))
            for scope in resource.get("scopeSpans", []):
                for span in scope.get("spans", []):
                    spans.append({**span, "attrs": attributes(span), "resource": shared})
    return spans


def problems(spans: list[dict]) -> list[str]:
    if not spans:
        return ["the collector received no spans"]
    found = []
    if any(span["resource"].get("service.name") != "agent-factory" for span in spans):
        found.append("a span has no service.name agent-factory")
    traces: dict[str, set[str]] = {}
    for span in spans:
        traces.setdefault(span["traceId"], set()).add(span["name"])
    best = max(traces, key=lambda trace: len(traces[trace] & CASE_SPANS))
    if missing := CASE_SPANS - traces[best]:
        found.append(f"no trace holds every step of a case; the fullest lacks {sorted(missing)}")
    # A call outside any case, such as one that reads a lesson, names no conversation.
    chats = [span for span in spans if span["traceId"] == best and span["attrs"].get("gen_ai.operation.name") == "chat"]
    if not chats:
        found.append("the trace of the case holds no model call")
    for span in chats:
        if missing := MODEL_ATTRIBUTES - span["attrs"].keys():
            found.append(f"model call {span['name']} lacks {sorted(missing)}; it has {sorted(span['attrs'])}")
            break
    if any(key.startswith(("gen_ai.input.", "gen_ai.output.messages")) for span in spans for key in span["attrs"]):
        found.append("prompt or reply content was exported while it is off")
    return found


def docker(*args: str) -> str:
    return subprocess.run(["docker", *args], check=True, capture_output=True, text=True).stdout.strip()


def wait_ready(port: str) -> None:
    request = urllib.request.Request(
        f"http://127.0.0.1:{port}/v1/traces", data=b"{}", headers={"Content-Type": "application/json"}
    )
    for _ in range(60):
        try:
            with urllib.request.urlopen(request, timeout=2):
                return
        except (urllib.error.URLError, OSError):
            time.sleep(0.5)
    raise SystemExit("the collector did not start")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", default="./agent-factory")
    parser.add_argument("--protocol", choices=["http/protobuf", "grpc"], default="http/protobuf")
    args = parser.parse_args()
    binary = str(pathlib.Path(args.binary).resolve())

    with tempfile.TemporaryDirectory() as tmp:
        work = pathlib.Path(tmp)
        out = work / "out"
        out.mkdir()
        model = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Model)
        threading.Thread(target=model.serve_forever, daemon=True).start()
        container = docker(
            "run", "-d", "--user", f"{os.getuid()}:{os.getgid()}",
            "-p", "127.0.0.1::4317", "-p", "127.0.0.1::4318",
            "-v", f"{ROOT / 'examples/tracing/collector.yaml'}:/etc/collector.yaml:ro", "-v", f"{out}:/out",
            IMAGE, "--config=/etc/collector.yaml",
        )
        try:
            ports = {inner: docker("port", container, inner).splitlines()[0].rsplit(":", 1)[1] for inner in ("4317", "4318")}
            wait_ready(ports["4318"])
            env = {key: val for key, val in os.environ.items() if not key.startswith(("OTEL_", "AGENT_FACTORY_"))}
            env.update(
                AGENT_FACTORY_PROVIDER="openai-compatible",
                OPENAI_COMPATIBLE_BASE_URL=f"http://127.0.0.1:{model.server_port}/v1",
                OPENAI_COMPATIBLE_API_KEY="placeholder",
                OPENAI_COMPATIBLE_MODEL="smoke-model",
                OTEL_EXPORTER_OTLP_ENDPOINT=f"http://127.0.0.1:{ports['4317' if args.protocol == 'grpc' else '4318']}",
                OTEL_EXPORTER_OTLP_PROTOCOL=args.protocol,
            )
            subprocess.run([binary, "quickstart"], cwd=work, env=env, check=True, stdout=subprocess.DEVNULL)
            found = ["not checked"]
            for _ in range(40):
                spans = read_spans(out / "traces.jsonl")
                found = problems(spans)
                if not found:
                    print(f"trace smoke ok over {args.protocol}: {len(spans)} spans")
                    return 0
                time.sleep(0.5)
            print("\n".join(found), file=sys.stderr)
            print(docker("logs", "--tail", "20", container), file=sys.stderr)
            return 1
        finally:
            subprocess.run(["docker", "rm", "-f", container], check=False, capture_output=True)


if __name__ == "__main__":
    raise SystemExit(main())
