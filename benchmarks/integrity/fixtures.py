#!/usr/bin/env python3
"""Run the shared leak test on every committed benchmark fixture.

    python3 benchmarks/integrity/fixtures.py

A new fixture is added here in the same pull request that adds the fixture.
An exception needs a reason, and fails once it is no longer needed.
"""

from __future__ import annotations

import json
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
BENCHMARKS = HERE.parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(BENCHMARKS / "phase13"))

from leaktest import Fixture, check_fixture, check_tables, read_jsonl  # noqa: E402

EXCEPTION_SENSING = BENCHMARKS / "exception-sensing"
LIVE_PROOF = BENCHMARKS / "live-domain-proof" / "domains"
PHASE13 = BENCHMARKS / "phase13" / "fixtures"

EXCEPTIONS: dict[str, dict] = {
    "heizen": {
        "answers": ("code", "exception_type", "family", "owner_role", "severity", "duplicate_of"),
        "plain_words": {"planning": "an ordinary word in one description, and also the name of a family"},
        "easy": {
            ("wording of description", answer): "each code has a few fixed descriptions, so naming the code is a lookup. It is not scored as a result."
            for answer in ("code", "exception_type")
        },
    },
    "dataco": {
        "answers": ("exception_code", "is_exception", "late", "delivery_status", "root_cause", "duplicate_of"),
        "shared": ("id", "order_id"),
        "easy": {
            (f"rows sharing {column}", "duplicate_of"): "a repeat is defined as a later line of the same order, so finding shared orders is the task"
            for column in ("order_id", "order_date")
        },
    },
    "inventory": {
        "answers": ("exception_code", "is_exception", "root_cause", "rule", "duplicate_of"),
        "shared": ("id", "date", "store_id", "product_id", "weather", "holiday_promotion"),
    },
    "perpetual": {"answers": ("is_exception", "root_cause", "scenario", "near_miss", "duplicate_of")},
}

LIVE: dict[str, dict] = {
    "document-extraction": {
        "value_in_input": {
            "brand_name": "the task is to extract the name from the label text",
            "route": "the task is to extract the route from the label text",
        },
    },
    "incident-triage": {},
    "retail-demand": {},
    "support-routing": {
        "plain_words": {
            "activate my card": "customers use the same words as the intent name",
            "exchange rate": "customers use the same words as the intent name",
        },
    },
}

TABLE_WORDS: dict[str, dict[str, str]] = {}


def exception_sensing(name: str, options: dict) -> Fixture:
    sample = EXCEPTION_SENSING / name / "sample"
    return Fixture(
        name=f"exception-sensing/{name}",
        train_agent=read_jsonl(sample / "train" / "agent.jsonl"),
        train_labels=read_jsonl(sample / "train" / "labels.jsonl"),
        heldout_agent=read_jsonl(sample / "heldout" / "agent.jsonl"),
        heldout_labels=read_jsonl(sample / "heldout" / "labels.jsonl"),
        **options,
    )


def split_case(case: dict) -> tuple[dict, dict]:
    """One case file holds both halves: `evidence` is the input, `expected` the answer."""
    agent = {"id": case["id"], **{item["name"]: item.get("value") for item in case.get("evidence") or []}}
    expected = case.get("expected")
    label = {"id": case["id"], **(expected if isinstance(expected, dict) else {"answer": expected})}
    return agent, label


def live_proof(name: str, options: dict) -> Fixture:
    train = [split_case(c) for c in read_jsonl(LIVE_PROOF / name / "train.jsonl")]
    held = [split_case(c) for c in read_jsonl(LIVE_PROOF / name / "holdout.jsonl")]
    answers = tuple(sorted({key for _, label in train + held for key in label} - {"id"}))
    return Fixture(
        name=f"live-domain-proof/{name}",
        train_agent=[a for a, _ in train],
        train_labels=[b for _, b in train],
        heldout_agent=[a for a, _ in held],
        heldout_labels=[b for _, b in held],
        answers=answers,
        **options,
    )


def missing_from_list(folder: Path, marker: str, listed: dict, where: str) -> list[str]:
    """A fixture that nobody added to this file would otherwise pass unchecked."""
    found = {path.relative_to(folder).parts[0] for path in folder.glob(f"*/{marker}")}
    problems = [f"{where}/{name} is not listed in integrity/fixtures.py" for name in sorted(found - set(listed))]
    return problems + [f"{where}/{name} is listed but not found" for name in sorted(set(listed) - found)]


def phase13_problems() -> tuple[int, list[str]]:
    from harness.generate import generate_scenario, generate_v170_scenario, write_scenario

    problems: list[str] = []
    checked = 0
    for truth_path in sorted(PHASE13.rglob("labels/ground_truth.json")):
        root = truth_path.parents[1]
        name = root.relative_to(PHASE13).as_posix()
        truth = json.loads(truth_path.read_text(encoding="utf-8"))
        folders = [path for path in (root / "agent", root / "heldout") if path.is_dir()]
        problems += check_tables(f"phase13/{name}", folders, truth, TABLE_WORDS.get(name))
        checked += 1
    with tempfile.TemporaryDirectory() as tmp:
        for label, build in (("generated", generate_scenario), ("generated-v170", generate_v170_scenario)):
            for seed in (7, 21):
                out = Path(tmp) / f"{label}-{seed}"
                scenario = build(seed)
                write_scenario(scenario, out)
                problems += check_tables(f"phase13/{label}-{seed}", [out / "agent", out / "heldout"], scenario["labels"])
                checked += 1
    if checked <= 4:
        problems.append("phase13: no committed fixtures were found")
    return checked, problems


def main() -> int:
    problems: list[str] = []
    checked = 0
    problems += missing_from_list(EXCEPTION_SENSING, "sample/manifest.json", EXCEPTIONS, "exception-sensing")
    for name, options in EXCEPTIONS.items():
        problems += check_fixture(exception_sensing(name, options))
        checked += 1
    if LIVE_PROOF.is_dir():
        problems += missing_from_list(LIVE_PROOF, "train.jsonl", LIVE, "live-domain-proof")
        for name, options in LIVE.items():
            problems += check_fixture(live_proof(name, options))
            checked += 1
    count, found = phase13_problems()
    problems += found
    checked += count
    if problems:
        print("\n".join(problems))
        print(f"leak test failed: {len(problems)} problems in {checked} fixtures")
        return 1
    note = "" if LIVE_PROOF.is_dir() else " (benchmarks/live-domain-proof is not in this checkout)"
    print(f"leak test passed on {checked} fixtures{note}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
