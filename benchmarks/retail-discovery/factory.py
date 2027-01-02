"""Run the factory itself, and the fixed checks of its retail pack, on a dataset.

The factory gets a goal, the tables, and a model. It gets no labels and no fixed
checks. Its process has no key and no way out except a relay on this machine, which
passes calls to the allowed models, holds the spending cap, and keeps every message
for the audit.
"""

from __future__ import annotations

import csv
import datetime as dt
import json
import os
import subprocess
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Protocol

from agent import Scripted, Stopped

HERE = Path(__file__).resolve().parent
PACK = HERE.parents[0] / "phase13" / "domains" / "inventory-anomaly"
ROLES = ("worker", "steward", "judge", "arbiter")
KINDS = {"text": str, "date": str, "integer": int, "real": float}
MAX_SECONDS = 2400


class Relayed(Protocol):
    def complete(self, body: dict) -> dict:
        """Answer one chat-completions request, with its cost under usage.cost."""


class Relay:
    """A model endpoint on this machine for one run."""

    def __init__(self, provider: Relayed, models: dict):
        self.messages: list[dict] = []
        self.cost, self.calls, self.stopped = 0.0, 0, ""
        allowed, lock, relay = {models[role] for role in ROLES}, threading.Lock(), self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                status, answer = 200, {}
                if body.get("model") not in allowed or body.get("stream"):
                    status, answer = 403, {"error": {"message": "this model or mode is not part of the benchmark"}}
                else:
                    body.setdefault("temperature", models["temperature"])
                    body.setdefault("seed", models["seed"])
                    try:
                        answer = provider.complete(body)
                    except Stopped as problem:
                        status, answer = 402, {"error": {"message": str(problem)}}
                with lock:
                    relay.calls += 1
                    if status == 200:
                        relay.cost += float((answer.get("usage") or {}).get("cost") or 0.0)
                    else:
                        relay.stopped = answer["error"]["message"]
                    relay.messages.append({"model": body.get("model"), "asked": body.get("messages"), "answered": answer.get("choices") or answer.get("error")})
                raw = json.dumps(answer).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.server.server_port}/v1"

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()


def tables(folder: Path) -> dict[str, list[dict]]:
    schema = json.loads((folder / "schema.json").read_text(encoding="utf-8"))
    out = {}
    for name, columns in schema.items():
        with (folder / f"{name}.csv").open(encoding="utf-8", newline="") as handle:
            out[name] = [{c: KINDS[kind](row[c]) for c, kind in columns.items()} for row in csv.DictReader(handle)]
    return out


def goal(folder: Path) -> str:
    """The task that every method gets, in the words of a goal."""
    task = json.loads((folder / "task.json").read_text(encoding="utf-8"))
    return "\n".join([task["goal"], *task.get("how_dollars_are_counted", []), *task.get("rules", []),
                      'Return {"findings": [...]} where each finding has exactly these fields: ' + json.dumps(task["answer_format"])])


def environment(home: Path, **more: str) -> dict[str, str]:
    """No keys, no settings of the person running this, and no route to the internet."""
    nowhere = "http://127.0.0.1:9"
    return {"PATH": os.environ.get("PATH", ""), "HOME": str(home), "TMPDIR": str(home), "AGENT_FACTORY_DB": str(home / "run.db"),
            "HTTP_PROXY": nowhere, "HTTPS_PROXY": nowhere, "NO_PROXY": "127.0.0.1", **more}


def call(binary: Path, args: list[str], home: Path, env: dict[str, str]) -> dict:
    """The command's JSON. A build that failed still prints its record."""
    try:
        done = subprocess.run([str(binary), *args], cwd=home, env=env, capture_output=True, text=True, timeout=MAX_SECONDS)
    except subprocess.TimeoutExpired:
        raise Stopped("the run took too long") from None
    try:
        return json.loads(done.stdout)
    except ValueError:
        raise Stopped((done.stderr.strip() or "no output")[-300:]) from None


FIELDS = ("context", "from", "variables", "relationship", "cause", "impact_usd", "summary")


def investigate(binary: Path, folder: Path, provider: Relayed, models: dict, limit_usd: float) -> dict:
    """Build a swarm from the goal and take the findings of its investigation."""
    relay = Relay(provider, models)
    result = {"error": "the investigation did not finish"}
    try:
        with tempfile.TemporaryDirectory(prefix="factory-") as holder:
            home = Path(holder)
            (home / "tables.json").write_text(json.dumps(tables(folder)), encoding="utf-8")
            env = environment(
                home, AGENT_FACTORY_PROVIDER="openai-compatible", OPENAI_COMPATIBLE_BASE_URL=relay.url, OPENAI_COMPATIBLE_API_KEY="local",
                OPENAI_COMPATIBLE_MODEL=models["worker"], OPENAI_COMPATIBLE_TIMEOUT="300",
                AGENT_FACTORY_DISCOVERY_TEMPERATURE=str(models["temperature"]), AGENT_FACTORY_DISCOVERY_SEED=str(models["seed"]),
                **{f"AGENT_FACTORY_{role.upper()}_MODEL": models[role] for role in ROLES},
            )
            build = call(binary, ["build", "--mode", "investigation", "--goal", goal(folder), "--datasets", str(home / "tables.json"),
                                  "--spending-limit", f"{limit_usd:.2f}", "--json"], home, env)
            if not build.get("investigation_id"):
                raise Stopped(build.get("reason") or "no investigation started")
            run = call(binary, ["investigation", "--id", build["investigation_id"]], home, env)
            if run.get("status") != "completed":
                raise Stopped(run.get("error") or run.get("warning") or f"the investigation ended as {run.get('status')}")
            result = {"findings": [{key: found[key] for key in FIELDS if key in found} for found in run.get("patterns") or []]}
    except Stopped as problem:
        result = {"error": relay.stopped or str(problem)}
    finally:
        relay.close()
    return {**result, "cost_usd": round(relay.cost, 6), "turns": relay.calls, "transcript": relay.messages}


def joined(folder: Path) -> list[dict]:
    """The columns that the pack's checks know, one row for each product and day in a store, and one for each shipment."""
    data = tables(folder)
    products, orders = {p["product_id"]: p for p in data["products"]}, {o["po_id"]: o for o in data["purchase_orders"]}
    rows = [{"id": f"s{i}", "ts": r["date"], "store_id": r["store_id"], "sku": r["product_id"], "category": products[r["product_id"]]["category"],
             "sales_qty": r["units"]} for i, r in enumerate(data["sales"])]
    for i, shipment in enumerate(data["shipments"]):
        order = orders[shipment["po_id"]]
        days = (dt.date.fromisoformat(shipment["received_on"]) - dt.date.fromisoformat(order["ordered_on"])).days
        rows.append({"id": f"l{i}", "ts": order["ordered_on"], "supplier_id": products[order["product_id"]]["supplier_id"], "actual_lead_hours": 24 * days})
    return sorted(rows, key=lambda row: (row["ts"], row["id"]))


# What each column of the pack stands for in the tables, so that its findings can be scored.
MEASURES = {
    "sales_qty": (["sales.units"], "sales"),
    "actual_lead_hours": (["purchase_orders.ordered_on", "shipments.received_on"], "shipments"),
}


def pack_detectors(binary: Path, folder: Path) -> dict:
    """The pack's fixed checks alone. No model takes part."""
    with tempfile.TemporaryDirectory(prefix="detectors-") as holder:
        home = Path(holder)
        env = environment(home, AGENT_FACTORY_PROVIDER="offline")
        (home / "rows.json").write_text(json.dumps(joined(folder)), encoding="utf-8")
        try:
            call(binary, ["load-domain", str(PACK)], home, env)
            found = call(binary, ["proveit", "detectors", "--domain", PACK.name, "--records", str(home / "rows.json")], home, env)["findings"]
        except Stopped as problem:
            return {"error": str(problem)}
    findings = []
    for row in found:
        variables, table = MEASURES.get(row.get("measure"), ([str(row.get("measure"))], ""))
        place = {"product_id" if key == "sku" else key: value for key, value in (row.get("slice") or {}).items()}
        onset = str(row.get("onset") or "")[:10]
        findings.append({
            "context": place, "from": onset or None, "variables": variables,
            "relationship": "falls" if row["mechanism"] == "phantom_inventory" or float(row.get("effect") or 0) < 0 else "rises",
            "cause": {"table": table, "entity": place}, "impact_usd": None, "summary": row["mechanism"],
        })
    return {"findings": findings}


class StandIn:
    """Plays the steward and one investigator in the offline test, by the same rule as the scripted agent."""

    DESIGN = {
        "id": "retail-scan", "case_definition": "dataset", "skill": "Investigate the tables.", "allowed_answers": [], "tools": ["query_sql"],
        "agents": [{"id": "scout", "role": "scout", "prompt": "Investigate.", "tools": ["query_sql"]}], "assumptions": [], "questions": [], "change": "",
    }

    def complete(self, body: dict) -> dict:
        last = body["messages"][-1]
        message: dict = {"role": "assistant"}
        if not body.get("tools"):
            message["content"] = json.dumps(self.DESIGN)
        elif last["role"] != "tool":
            call_ = {"id": "c1", "type": "function", "function": {"name": "query_sql", "arguments": json.dumps({"query": Scripted.SQL})}}
            message.update(content="", tool_calls=[call_])
        else:
            rows = json.loads(last["content"])["result"]["rows"]
            shown = json.dumps({"rows": [[r["supplier_id"], r["late"], r["days"]] for r in rows]})
            message["content"] = Scripted().reply([{}, {}, {"content": shown}])["text"]
        return {"choices": [{"finish_reason": "stop", "message": message}], "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2, "cost": 0.0}}
