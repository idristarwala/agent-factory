"""Answer labeled cases with Agent Factory in a sealed run, and score them outside it.

The product gets a neutral case number and the evidence. The answers, and the
original case ids, which often describe the answer, stay with the scorer.
"""

from __future__ import annotations

import json
import os
from pathlib import Path
from typing import Any

from .seal import MODEL_PORT, REPO, ModelRecorder, Seal, is_answer_field, merge

OPENROUTER = "https://openrouter.ai/api/v1"


def read_cases(path: Path) -> list[dict[str, Any]]:
    """Read eval-cases.jsonl as {id, record, expected}. Evidence becomes one field per name."""
    out = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        row = json.loads(line)
        record = {item["name"]: item.get("value") if item.get("status") == "present" else None for item in row.get("evidence") or []}
        out.append({"id": str(row["id"]), "record": record or dict(row.get("input") or {}), "expected": row["expected"]})
    return out


def _strings(value: Any) -> set[str]:
    if isinstance(value, dict):
        return set().union(*map(_strings, value.values())) if value else set()
    if isinstance(value, (list, tuple)):
        return set().union(*map(_strings, value)) if value else set()
    return {value} if isinstance(value, str) else set()


def _strip(value: Any) -> Any:
    if isinstance(value, dict):
        return {key: _strip(item) for key, item in value.items() if not is_answer_field(key)}
    if isinstance(value, list):
        return [_strip(item) for item in value]
    return value


def live_model(model: str) -> dict[str, str]:
    """Settings that point the product at the recorder. The real key is not among them."""
    return {
        "AGENT_FACTORY_PROVIDER": "openai-compatible",
        "OPENAI_COMPATIBLE_BASE_URL": f"http://127.0.0.1:{MODEL_PORT}",
        "OPENAI_COMPATIBLE_API_KEY": "held-outside",
        "OPENAI_COMPATIBLE_MODEL": model,
    }


def answer_cases(
    binary: str | Path,
    pack: Path,
    cases: list[dict[str, Any]],
    *,
    model: str = "",
    spend_cap_usd: float = 0.0,
    keep_ids: bool = False,
) -> dict[str, Any]:
    """Run the cases on one pack. With no model the product's offline rules answer.

    Set keep_ids when the id is part of the data, for example when a case can name
    another one as its duplicate.
    """
    domain = pack.name
    with Seal(binary, give=[pack]) as seal:
        names = {case["id"]: case["id"] if keep_ids else f"case-{number:04d}" for number, case in enumerate(cases, 1)}
        rows = []
        for case in cases:
            text = json.dumps(_strip(case["record"]), ensure_ascii=False)
            rows.append(json.loads(text if keep_ids else text.replace(case["id"], names[case["id"]])))
        # An answer that the pack or the evidence does not mention must not appear in anything the product gets.
        public = json.dumps(rows, ensure_ascii=False) + "".join(
            path.read_text(encoding="utf-8", errors="replace") for path in sorted(seal.root.rglob("*")) if path.is_file()
        )
        private = {text for case in cases for text in _strings(case["expected"]) if text not in public}
        seal.hold({case["id"]: case["expected"] for case in cases}, ids=[] if keep_ids else list(names), values=private)
        work = seal.workspace / "domain"
        work.mkdir()
        recorder, socket_path, env = None, None, {}
        if model:
            if spend_cap_usd <= 0:
                raise ValueError("a live run needs a spending cap")
            socket_path, env = seal.workspace / "model.sock", live_model(model)
            upstream = os.environ.get("OPENAI_COMPATIBLE_BASE_URL") or OPENROUTER
            key = os.environ.get("OPENAI_COMPATIBLE_API_KEY") or os.environ.get("OPENROUTER_API_KEY") or ""
            recorder = ModelRecorder(upstream, key, spend_cap_usd, socket_path)
        try:
            loaded = seal.run(["load-domain", str(seal.root / pack.resolve().relative_to(REPO))], env=env, recorder=recorder, recorder_path=socket_path, cwd=work)
            if loaded.returncode != 0:
                raise RuntimeError(f"{domain} did not load: {loaded.stderr[-500:]}")
            proc = seal.run(["run", "--domain", domain, "--cases", "{cases.jsonl}"], {"cases.jsonl": "\n".join(json.dumps(row, ensure_ascii=False) for row in rows)}, env=env, recorder=recorder, recorder_path=socket_path, cwd=work)
        finally:
            if recorder:
                recorder.close()
        lines = [json.loads(line) for line in proc.stdout.splitlines() if line.startswith("{")]
        if len(lines) != len(cases):
            raise RuntimeError(f"{domain} answered {len(lines)} of {len(cases)} cases: {proc.stderr[-500:]}")
        return {
            "predictions": {case["id"]: line.get("answer") for case, line in zip(cases, lines)},
            "errors": {case["id"]: line["error"] for case, line in zip(cases, lines) if line.get("error")},
            "integrity": seal.audit(),
            "model_calls": len(recorder.calls) if recorder else 0,
            "spent_usd": round(recorder.spent, 6) if recorder else 0.0,
            "stopped": recorder.refused if recorder else "",
        }


def score(cases: list[dict[str, Any]], predictions: dict[str, Any]) -> dict[str, Any]:
    """Exact matches by id. A case without an answer is wrong."""
    hits = sum(1 for case in cases if case["id"] in predictions and predictions[case["id"]] == case["expected"])
    return {"cases": len(cases), "correct": hits, "exact_match": round(hits / len(cases), 4) if cases else 0.0}


def run_packs(binary: str | Path, packs: list[Path], *, model: str = "", spend_cap_usd: float = 0.0) -> dict[str, Any]:
    """Answer and score each pack's own cases under one spending cap."""
    results, audits, spent = [], [], 0.0
    for pack in packs:
        cases = read_cases(pack / "eval-cases.jsonl")
        left = spend_cap_usd - spent
        if model and left <= 0:
            results.append({"pack": pack.name, "status": "not_run", "reason": "spend cap reached", "cases": len(cases)})
            continue
        run = answer_cases(binary, pack, cases, model=model, spend_cap_usd=left)
        spent += run["spent_usd"]
        audits.append(run["integrity"])
        results.append(
            {
                "pack": pack.name,
                "status": "incomplete" if run["errors"] or run["stopped"] else "ok",
                **score(cases, run["predictions"]),
                "errors": len(run["errors"]),
                "model_calls": run["model_calls"],
                "spent_usd": run["spent_usd"],
                "stopped": run["stopped"],
            }
        )
    return {
        "packs": results,
        "complete": bool(results) and all(row["status"] == "ok" for row in results),
        "spent_usd": round(spent, 6),
        "integrity": merge(*audits),
    }

