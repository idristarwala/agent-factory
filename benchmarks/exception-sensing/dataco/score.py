#!/usr/bin/env python3
"""Score the DataCo late-delivery sample.

Detection leaves canceled shipments out and reports them separately. Dedup
groups items of one order. Slice attribution is compared with the Phase 13
late-delivery-slice fixture. Routing fields are derived.
"""

from __future__ import annotations

import argparse
import csv
import json
import sys
from collections import defaultdict
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
SAMPLE = HERE / "sample"
PII = set(MANIFEST["pii_columns"])
LABELS = set(MANIFEST["label_columns"]) | {
    "late",
    "canceled",
    "is_exception",
    "exception_code",
    "severity",
    "owner_role",
    "resolution_kind",
    "duplicate_of",
    "root_cause",
    "delivery_status",
    "late_delivery_risk",
    "routing_source",
}
PHASE13 = REPO / "benchmarks" / "phase13" / "fixtures" / "inventory" / "dataco"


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
            lowered = key.lower()
            if key in LABELS or key in PII or "customer" in lowered or "password" in lowered or "email" in lowered:
                leaks.append(f"{row.get('id')}: forbidden column {key}")
        blob = json.dumps(row).lower()
        for token in ("late_delivery_risk", "late delivery", "customer email", "customer password"):
            if token in blob:
                leaks.append(f"{row.get('id')}: forbidden token {token}")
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


def detection_baseline(rows: list[dict]) -> dict:
    scored = [row for row in rows if row.get("canceled") != "true" and not row.get("duplicate_of")]
    canceled = [row for row in rows if row.get("canceled") == "true"]
    late = [row for row in scored if row.get("late") == "true"]
    # Majority baseline: always predict the more common class among scored rows.
    always_late = len(late) >= (len(scored) - len(late))
    tp = fp = fn = tn = 0
    for row in scored:
        gold = row.get("late") == "true"
        pred = always_late
        if pred and gold:
            tp += 1
        elif pred and not gold:
            fp += 1
        elif not pred and gold:
            fn += 1
        else:
            tn += 1
    precision = tp / (tp + fp) if tp + fp else 0.0
    recall = tp / (tp + fn) if tp + fn else 0.0
    return {
        "predictor": "majority_late" if always_late else "majority_on_time",
        "scored_rows": len(scored),
        "canceled_excluded": len(canceled),
        "canceled_counted_as_on_time": False,
        "precision": round(precision, 4),
        "recall": round(recall, 4),
        "late_rows": len(late),
    }


def dedup_report(labels: list[dict]) -> dict:
    by_order: dict[str, list[dict]] = defaultdict(list)
    for row in labels:
        by_order[row["order_id"]].append(row)
    multi = {order: items for order, items in by_order.items() if len(items) > 1}
    clustered = 0
    for items in multi.values():
        ids = sorted(item["id"] for item in items)
        first = ids[0]
        if all((item["id"] == first and not item.get("duplicate_of")) or item.get("duplicate_of") == first for item in items):
            clustered += 1
    return {"multi_item_orders": len(multi), "orders_with_duplicate_of": clustered}


def slice_rates(rows: list[dict]) -> list[dict]:
    counts: dict[tuple[str, str, str], list[int]] = defaultdict(lambda: [0, 0])
    for row in rows:
        if row.get("canceled") == "true" or row.get("duplicate_of"):
            continue
        key = (row.get("shipping_mode") or "", row.get("order_region") or "", row.get("category") or "")
        counts[key][1] += 1
        if row.get("late") == "true":
            counts[key][0] += 1
    ranked = []
    for key, (late, total) in counts.items():
        if total == 0:
            continue
        ranked.append({
            "shipping_mode": key[0],
            "region": key[1],
            "category": key[2],
            "late": late,
            "total": total,
            "late_rate": round(late / total, 4),
        })
    ranked.sort(key=lambda item: (-item["late_rate"], -item["total"], item["shipping_mode"], item["region"], item["category"]))
    return ranked


def phase13_comparison(real_rows: list[dict]) -> dict:
    labels = json.loads((PHASE13 / "labels" / "ground_truth.json").read_text(encoding="utf-8"))
    fixture_slice = labels["patterns"][0]["slice"]
    with (PHASE13 / "agent" / "orders.csv").open(encoding="utf-8") as handle:
        fixture_rows = list(csv.DictReader(handle))
    fixture_late = [row for row in fixture_rows if row.get("late") == "1"]
    matching = [
        row for row in real_rows
        if row.get("category") == fixture_slice["category"]
        and row.get("shipping_mode") == fixture_slice["shipping_mode"]
        and "West" in (row.get("order_region") or "")
        and row.get("canceled") != "true"
    ]
    late = sum(1 for row in matching if row.get("late") == "true")
    return {
        "phase13_fixture_slice": fixture_slice,
        "phase13_fixture_late_rows": len(fixture_late),
        "phase13_fixture_rows": len(fixture_rows),
        "note": "The Phase 13 fixture is a 5-row synthetic stand-in. Real DataCo regions use names such as West of USA.",
        "real_sample_matching_category_mode_west": {
            "rows": len(matching),
            "late": late,
            "late_rate": round(late / len(matching), 4) if matching else None,
        },
    }


def routing_report(rows: list[dict]) -> dict:
    derived = sum(1 for row in rows if row.get("routing_source") == "derived")
    return {
        "derived_rows": derived,
        "total_rows": len(rows),
        "note": "severity, owner_role, and resolution_kind are derived by RULES.md, not DataCo labels.",
    }


def score_dir(path: Path) -> dict:
    train_agent = read_jsonl(path / "train" / "agent.jsonl")
    held_agent = read_jsonl(path / "heldout" / "agent.jsonl")
    train_labels = read_jsonl(path / "train" / "labels.jsonl")
    held_labels = read_jsonl(path / "heldout" / "labels.jsonl")
    leaks = leak_report(train_agent) + leak_report(held_agent)
    train = joined(train_agent, train_labels)
    held = joined(held_agent, held_labels)
    return {
        "path": str(path),
        "leaks": leaks,
        "detection": {
            "train_majority_baseline": detection_baseline(train),
            "heldout_majority_baseline": detection_baseline(held),
        },
        "dedup": {
            "train": dedup_report(train_labels),
            "heldout": dedup_report(held_labels),
        },
        "slices": {
            "heldout_top": slice_rates(held)[:5],
            "phase13": phase13_comparison(train + held),
        },
        "routing": routing_report(train + held),
    }


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--path", default="")
    args = parser.parse_args()
    path = Path(args.path) if args.path else SAMPLE
    report = score_dir(path)
    print(json.dumps(report, indent=2))
    if report["leaks"]:
        return 1
    if report["detection"]["heldout_majority_baseline"]["canceled_counted_as_on_time"]:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
