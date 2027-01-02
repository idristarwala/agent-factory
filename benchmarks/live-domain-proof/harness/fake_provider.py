"""OpenAI-compatible fake provider for offline live-domain-proof runs."""

from __future__ import annotations

import json
import os
import re
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

from .baselines import extraction_baseline, incident_baseline, retail_baseline, support_baseline

COST_PER_CALL = 0.0002
SPENT = {"usd": 0.0, "calls": 0}
_INCIDENT_TRAIN: list[dict[str, Any]] | None = None


def incident_train() -> list[dict[str, Any]]:
    global _INCIDENT_TRAIN
    if _INCIDENT_TRAIN is None:
        path = Path(__file__).resolve().parents[1] / "domains" / "incident-triage" / "train.jsonl"
        rows = []
        if path.exists():
            for line in path.read_text(encoding="utf-8").splitlines():
                if line.strip():
                    rows.append(json.loads(line))
        _INCIDENT_TRAIN = rows
    return _INCIDENT_TRAIN


def _content(raw: str) -> str:
    try:
        payload = json.loads(raw)
    except json.JSONDecodeError:
        return raw
    parts = []
    for message in payload.get("messages") or []:
        content = message.get("content")
        if isinstance(content, str):
            parts.append(content)
        elif isinstance(content, list):
            for item in content:
                if isinstance(item, dict) and item.get("text"):
                    parts.append(str(item["text"]))
    return "\n".join(parts) if parts else raw


def _known_answers(text: str) -> list[str]:
    match = re.search(r'"known_answers"\s*:\s*(\[[^\]]*\])', text)
    if not match:
        return []
    try:
        values = json.loads(match.group(1))
    except json.JSONDecodeError:
        return []
    return [str(item) for item in values]


def _goal(text: str) -> str:
    match = re.search(r'"goal"\s*:\s*"([^"]+)"', text)
    return match.group(1) if match else ""


def _evidence_value(text: str, name: str) -> Any:
    pattern = rf'\\*"name\\*"\s*:\s*\\*"{re.escape(name)}\\*".*?\\*"value\\*"\s*:\s*(\\*".*?(?<!\\)\\*"|\[.*?\]|-?[0-9.]+)'
    match = re.search(pattern, text, re.DOTALL)
    if not match:
        # Unescaped JSON in the prompt.
        pattern = rf'"name"\s*:\s*"{re.escape(name)}".*?"value"\s*:\s*(".*?(?<!\\)"|\[.*?\]|-?[0-9.]+)'
        match = re.search(pattern, text, re.DOTALL)
    if not match:
        return None
    raw = match.group(1)
    try:
        return json.loads(raw)
    except json.JSONDecodeError:
        return raw.strip('"')


def _case_from_prompt(text: str) -> dict[str, Any]:
    names = (
        "category",
        "subcategory",
        "symptom",
        "contact_type",
        "impact",
        "urgency",
        "location",
        "stock_code",
        "description",
        "history",
        "today",
        "week_of",
        "text",
        "label_text",
    )
    evidence = []
    for name in names:
        value = _evidence_value(text, name)
        if value is not None:
            evidence.append({"name": name, "value": value})
    return {"evidence": evidence}


def design_reply(text: str) -> str:
    answers = _known_answers(text)
    goal = _goal(text) or "Answer the case from the evidence."
    skill = (
        "Read the evidence and return the labeled answer. "
        + goal
        + " Prefer the priority, queue, forecast, or extracted fields named in the goal."
    )
    payload = {
        "id": "live-domain-proof",
        "case_definition": "case",
        "skill": skill,
        "allowed_answers": answers,
        "tools": [],
        "agents": [
            {
                "id": "reader",
                "role": "reader",
                "prompt": "Read the evidence and propose the answer.",
                "tools": [],
                "after": [],
            },
            {
                "id": "checker",
                "role": "checker",
                "prompt": "Check the first reading against the evidence and keep the same answer labels.",
                "tools": [],
                "after": [],
            },
        ],
        "assumptions": ["The training labels are the answers to copy."],
        "questions": [],
        "change": "",
    }
    return json.dumps(payload)


def worker_answer(text: str) -> Any:
    case = _case_from_prompt(text)
    facts = {item["name"]: item["value"] for item in case["evidence"]}
    team = "Synthesize the specialist outputs" in text or "You are one member of a team" in text
    if "label_text" in facts:
        if team:
            return extraction_baseline(case)
        extracted = extraction_baseline(case)
        extracted["route"] = "ORAL"
        extracted["brand_name"] = extracted.get("brand_name") or "unknown"
        return extracted
    if "history" in facts or "today" in facts:
        guess = retail_baseline(case)
        history = facts.get("history") or []
        if team and isinstance(history, list) and history:
            try:
                return sum(float(item) for item in history) / len(history)
            except (TypeError, ValueError):
                return guess
        return guess
    if "text" in facts and "impact" not in facts:
        if team:
            return support_baseline(case, "card_arrival")
        return "card_arrival"
    if "category" in facts and "symptom" in facts:
        if team:
            return incident_baseline(case, "3 - Moderate", incident_train())
        return "3 - Moderate"
    answers = _known_answers(text)
    return answers[0] if answers else "unknown"


def worker_reply(text: str) -> str:
    if "You are one member of a team" in text:
        return json.dumps({"finding": "read the evidence", "reasons": ["evidence"], "questions": []})
    answer = worker_answer(text)
    if isinstance(answer, (int, float)) and not isinstance(answer, bool):
        value = float(answer)
        return json.dumps(
            {
                "answer": {"answer": value},
                "fields": [{"name": "answer", "value": value, "reason": "history", "cited_evidence": []}],
                "reasons": ["history"],
                "doubt": 0.1,
                "cited_evidence": [],
            }
        )
    if isinstance(answer, dict):
        fields = [
            {"name": key, "value": value, "reason": "extracted from the label", "cited_evidence": []}
            for key, value in answer.items()
        ]
        return json.dumps(
            {
                "answer": answer,
                "fields": fields,
                "reasons": ["label text"],
                "doubt": 0.1,
                "cited_evidence": [],
            }
        )
    return json.dumps({"answer": answer, "reasons": ["evidence"], "doubt": 0.1, "cited_evidence": []})


def reply_for(raw: str) -> str:
    text = _content(raw) + "\n" + raw
    if "You are the steward." in text:
        return design_reply(text)
    if "Find out why this design got past cases wrong" in text:
        return json.dumps({"causes": ["some held-back cases used a different label"]})
    if "Two answers were given for one case" in text:
        return json.dumps({"verdicts": []})
    if "Look for general rules this job is missing" in text:
        return json.dumps({"rules": []})
    if "The team has reported." in text or "You form the team for this job" in text:
        return json.dumps({"specialists": []})
    if "You are the coordinator" in text:
        return json.dumps({"specialists": []})
    return worker_reply(text)


class FakeHandler(BaseHTTPRequestHandler):
    cost = COST_PER_CALL

    def log_message(self, format: str, *args: Any) -> None:  # noqa: A003
        return

    def do_POST(self) -> None:  # noqa: N802
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length).decode("utf-8", "replace")
        text = reply_for(raw)
        SPENT["usd"] += float(self.cost)
        SPENT["calls"] += 1
        ledger = os.environ.get("LIVE_DOMAIN_PROOF_FAKE_LEDGER")
        if ledger:
            Path(ledger).write_text(json.dumps(SPENT), encoding="utf-8")
        body = {
            "choices": [{"finish_reason": "stop", "message": {"role": "assistant", "content": text}}],
            "usage": {
                "prompt_tokens": 20,
                "completion_tokens": 20,
                "total_tokens": 40,
                "cost": self.cost,
            },
        }
        payload = json.dumps(body).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_GET(self) -> None:  # noqa: N802
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"ok":true}')


class FakeProvider:
    def __init__(self, cost: float = COST_PER_CALL) -> None:
        handler = type("CostHandler", (FakeHandler,), {"cost": cost})
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    @property
    def url(self) -> str:
        host, port = self.server.server_address[:2]
        return f"http://{host}:{port}"

    def start(self) -> "FakeProvider":
        SPENT["usd"] = 0.0
        SPENT["calls"] = 0
        self.thread.start()
        return self

    def stop(self) -> None:
        self.server.shutdown()
        self.server.server_close()
