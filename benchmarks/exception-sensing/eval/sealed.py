#!/usr/bin/env python3
"""Answer the held-out exception slices in sealed runs and record the predictions.

Agent Factory gets the agent-visible rows only. Labels, the repository, and the
network stay out of reach, and the audit result is saved as integrity.json next
to the predictions. Score them afterwards with run.py --predictions.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
REPO = HERE.parents[2]
PACK = REPO / "examples" / "exception-sensing"
DATASETS = ("heizen", "dataco", "inventory", "perpetual")
sys.path.insert(0, str(REPO / "benchmarks"))

from integrity.cases import answer_cases, read_cases  # noqa: E402
from integrity.seal import merge  # noqa: E402


def read_jsonl(path: Path) -> list[dict[str, Any]]:
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines() if line.strip()]


def dataset_cases(name: str) -> list[dict[str, Any]]:
    """Each row with the other rows of its slice, which is where a duplicate can be seen."""
    held = ROOT / name / "sample" / "heldout"
    rows = read_jsonl(held / "agent.jsonl")
    labels = {row["id"]: row for row in read_jsonl(held / "labels.jsonl")}
    return [
        {"id": row["id"], "record": {"record": row, "signal": None, "other_records": [other for other in rows if other is not row]}, "expected": labels[row["id"]]}
        for row in rows
    ]


def prediction(answer: Any) -> dict[str, Any]:
    """Name the answer fields the way the slice scorers do."""
    if not isinstance(answer, dict):
        return {}
    found = answer.get("is_exception") is True
    return {
        **answer,
        "code": answer.get("exception_code"),
        "late": found,
        # The pack does not name planted scenarios, so the perpetual slice is read by root cause and false discoveries.
        "scenario": "unnamed" if found else "null_control",
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Record exception-sensing answers in sealed runs")
    parser.add_argument("--out", required=True, help="Directory for the predictions and integrity.json")
    parser.add_argument("--binary", default=os.environ.get("AGENT_FACTORY_BIN") or str(REPO / "agent-factory"))
    parser.add_argument("--model", default="", help="Model to call. Leave empty to use the offline rules")
    parser.add_argument("--spend-cap-usd", type=float, default=0.0)
    parser.add_argument("--only", choices=(*DATASETS, "governance"), action="append", help="Run only this part")
    args = parser.parse_args()
    if args.model and args.spend_cap_usd <= 0:
        raise SystemExit("a live run needs --spend-cap-usd")
    if args.model and (os.environ.get("CI") or os.environ.get("GITHUB_ACTIONS")):
        raise SystemExit("live runs are refused in CI")
    out = Path(args.out)
    out.mkdir(parents=True, exist_ok=True)
    audits, spent, stopped = [], 0.0, ""
    for name in args.only or (*DATASETS, "governance"):
        cases = read_cases(PACK / "eval-cases.jsonl") if name == "governance" else dataset_cases(name)
        if args.model and spent >= args.spend_cap_usd:
            stopped = "spend cap reached"
            break
        run = answer_cases(args.binary, PACK, cases, model=args.model, spend_cap_usd=args.spend_cap_usd - spent, keep_ids=name != "governance")
        spent += run["spent_usd"]
        stopped = stopped or run["stopped"]
        audits.append(run["integrity"])
        rows = {row_id: prediction(answer) for row_id, answer in run["predictions"].items() if answer is not None}
        (out / f"{name}.json").write_text(json.dumps(rows, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    record = {**merge(*audits), "model": args.model or "offline rules", "spent_usd": round(spent, 6), "stopped": stopped}
    (out / "integrity.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(json.dumps(record))
    return 0 if record["passed"] and not stopped else 1


if __name__ == "__main__":
    raise SystemExit(main())
