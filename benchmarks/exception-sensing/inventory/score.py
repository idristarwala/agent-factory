#!/usr/bin/env python3
"""Score derived store-inventory exceptions."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
SAMPLE = HERE / "sample"
LABEL_KEYS = {"is_exception", "exception_code", "root_cause", "rule", "duplicate_of", "label_source"}


def read_jsonl(path: Path) -> list[dict]:
    rows = []
    with path.open(encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def leak_report(agent_rows: list[dict]) -> list[str]:
    leaks = []
    for row in agent_rows:
        for key in row:
            if key in LABEL_KEYS:
                leaks.append(f"{row.get('id')}: agent row has label column {key}")
    return leaks


def joined(agent_rows: list[dict], labels: list[dict]) -> list[dict]:
    by_id = {row["id"]: row for row in labels}
    out = []
    for agent in agent_rows:
        label = by_id.get(agent["id"])
        if not label:
            raise SystemExit(f"missing label for {agent['id']}")
        item = dict(agent)
        item.update(label)
        out.append(item)
    return out


def detection(rows: list[dict]) -> dict:
    scored = [row for row in rows if not row.get("duplicate_of")]
    gold = [row for row in scored if row.get("is_exception") == "true"]
    # Majority baseline: always predict the more common class.
    always = len(gold) >= (len(scored) - len(gold))
    tp = fp = fn = 0
    distractor_fp = 0
    distractors = 0
    for row in scored:
        promo = str(row.get("holiday_promotion")) == "1"
        weather = row.get("weather") in {"Rainy", "Snowy"}
        if promo or weather:
            distractors += 1
        pred = always
        actual = row.get("is_exception") == "true"
        if pred and actual:
            tp += 1
        elif pred and not actual:
            fp += 1
            if promo or weather:
                distractor_fp += 1
        elif not pred and actual:
            fn += 1
    precision = tp / (tp + fp) if tp + fp else 0.0
    recall = tp / (tp + fn) if tp + fn else 0.0
    fpr = distractor_fp / distractors if distractors else 0.0
    return {
        "predictor": "majority_exception" if always else "majority_clear",
        "precision": round(precision, 4),
        "recall": round(recall, 4),
        "promo_holiday_weather_fpr": round(fpr, 4),
        "distractor_days": distractors,
        "exceptions": len(gold),
        "scored_rows": len(scored),
    }


def attribution(rows: list[dict]) -> dict:
    exceptions = [row for row in rows if row.get("is_exception") == "true" and not row.get("duplicate_of")]
    promo = sum(1 for row in exceptions if row.get("root_cause") == "demand_promo_effect")
    stockout = sum(1 for row in exceptions if row.get("root_cause") == "true_stockout")
    return {"exceptions": len(exceptions), "promo_or_seasonal": promo, "true_stockout": stockout}


def dedup(labels: list[dict]) -> dict:
    clustered = sum(1 for row in labels if row.get("duplicate_of"))
    return {"consecutive_duplicates": clustered}


def score_dir(path: Path) -> dict:
    train_agent = read_jsonl(path / "train" / "agent.jsonl")
    held_agent = read_jsonl(path / "heldout" / "agent.jsonl")
    train_labels = read_jsonl(path / "train" / "labels.jsonl")
    held_labels = read_jsonl(path / "heldout" / "labels.jsonl")
    planted = json.loads((path / "planted.json").read_text(encoding="utf-8"))
    held = joined(held_agent, held_labels)
    return {
        "path": str(path),
        "leaks": leak_report(train_agent) + leak_report(held_agent),
        "planted_hidden_from_agent": all("kind" not in row for row in train_agent + held_agent),
        "planted": planted,
        "detection": {"heldout_majority_baseline": detection(held)},
        "attribution": attribution(held),
        "dedup": {"train": dedup(train_labels), "heldout": dedup(held_labels)},
        "label_source": "derived",
    }


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--path", default="")
    args = parser.parse_args()
    path = Path(args.path) if args.path else SAMPLE
    report = score_dir(path)
    print(json.dumps(report, indent=2))
    if report["leaks"] or not report["planted_hidden_from_agent"]:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
