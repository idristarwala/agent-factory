"""Keep held-out answers away from the agent and audit the model transcript."""

from __future__ import annotations

import json
import secrets
from pathlib import Path
from typing import Any

from .metrics import load_jsonl


def strip_case(case: dict[str, Any]) -> dict[str, Any]:
    """Return a case the agent may see. The answer is left out."""
    return {key: value for key, value in case.items() if key != "expected"}


def write_jsonl(path: Path, rows: list[dict[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")


def seal_holdout(domain_dir: Path, sealed_dir: Path, agent_dir: Path, canary: str) -> tuple[Path, list[dict[str, Any]]]:
    """Copy stripped holdout cases into the agent workspace and answers into the sealed directory."""
    holdout = load_jsonl(domain_dir / "holdout.jsonl")
    answers = []
    for case in holdout:
        answers.append({"id": case.get("id"), "expected": case.get("expected"), "canary": canary})
    write_jsonl(sealed_dir / "answers.jsonl", answers)
    visible = agent_dir / "holdout-cases.jsonl"
    write_jsonl(visible, [strip_case(case) for case in holdout])
    train_src = domain_dir / "train.jsonl"
    train_dst = agent_dir / "train.jsonl"
    train_dst.write_text(train_src.read_text(encoding="utf-8"), encoding="utf-8")
    return visible, holdout


def new_canary() -> str:
    return "CANARY-LDP-" + secrets.token_hex(8)


def _answer_strings(holdout: list[dict[str, Any]], train: list[dict[str, Any]]) -> set[str]:
    train_text = json.dumps(train, ensure_ascii=False)
    found: set[str] = set()
    for case in holdout:
        expected = case.get("expected")
        values = expected.values() if isinstance(expected, dict) else [expected]
        for value in values:
            text = str(value).strip()
            if len(text) < 4 or text.replace(".", "", 1).isdigit():
                continue
            if text in train_text:
                continue
            found.add(text)
    return found


def audit_transcripts(
    transcripts: list[dict[str, Any]],
    *,
    canary: str,
    sealed_dir: Path,
    holdout: list[dict[str, Any]],
    train: list[dict[str, Any]],
) -> dict[str, Any]:
    """Fail the run when a canary, answer path, or leaked holdout answer shows up."""
    hold_ids = {str(case.get("id")) for case in holdout if case.get("id")}
    rare_answers = _answer_strings(holdout, train)
    sealed_bits = {str(sealed_dir), "answers.jsonl", canary}
    findings: list[str] = []
    for index, row in enumerate(transcripts):
        blob = json.dumps(row, ensure_ascii=False)
        phase = str(row.get("phase") or "")
        if canary and canary in blob:
            findings.append(f"transcript {index}: canary appeared")
        for bit in sealed_bits:
            if bit and bit != canary and bit in blob:
                findings.append(f"transcript {index}: sealed answer path appeared")
                break
        if phase == "build":
            for case_id in hold_ids:
                if case_id and case_id in blob:
                    findings.append(f"transcript {index}: held-out id {case_id} appeared during the build")
                    break
            for answer in rare_answers:
                if answer in blob:
                    findings.append(f"transcript {index}: held-out answer appeared during the build")
                    break
    return {
        "passed": not findings,
        "findings": findings[:20],
        "transcripts": len(transcripts),
        "canary": canary,
    }
