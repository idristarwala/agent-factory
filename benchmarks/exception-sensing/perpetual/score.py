#!/usr/bin/env python3
"""Score planted perpetual-inventory scenarios."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
SAMPLE = HERE / "sample"
SCENARIOS = [name for name in MANIFEST["scenarios"] if name != "null_control"]


def read_jsonl(path: Path) -> list[dict]:
    rows = []
    with path.open(encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def detect(agent: dict) -> dict[str, str]:
    if agent["book_qty"] < 0:
        return {"scenario": "negative_on_hand", "root_cause": "data_receiving_error"}
    if agent["units_sold"] == 0 and agent["book_qty"] > 0:
        return {"scenario": "zero_sale_positive_stock", "root_cause": "other"}
    if agent["transfer_qty"] > 0 and agent["peer_store_receipt"] == 0:
        return {"scenario": "unposted_transfer", "root_cause": "data_receiving_error"}
    if agent["case_size"] and agent["ordered_qty"] and agent["receipt_qty"] == agent["ordered_qty"] * agent["case_size"]:
        return {"scenario": "case_each_uom", "root_cause": "data_receiving_error"}
    if agent["physical_count"] < agent["book_qty"] and agent["receipt_qty"] == 0 and agent["transfer_qty"] == 0:
        return {"scenario": "true_shrink", "root_cause": "true_shrink"}
    if agent["ordered_qty"] and 0 < agent["receipt_qty"] < agent["ordered_qty"]:
        return {"scenario": "repeated_receiving_discrepancy", "root_cause": "data_receiving_error"}
    return {"scenario": "null_control", "root_cause": "none"}


def score_split(agent_rows: list[dict], labels: list[dict]) -> dict:
    by_id = {row["id"]: row for row in labels}
    detected = 0
    needed = 0
    cause_hits = 0
    cause_total = 0
    null_fp = 0
    null_total = 0
    dup_hits = 0
    dup_total = 0
    for agent in agent_rows:
        gold = by_id[agent["id"]]
        pred = detect(agent)
        if gold["scenario"] == "null_control":
            null_total += 1
            if pred["scenario"] != "null_control":
                null_fp += 1
            continue
        if gold.get("duplicate_of"):
            dup_total += 1
            if pred["scenario"] == gold["scenario"]:
                dup_hits += 1
            continue
        needed += 1
        if pred["scenario"] == gold["scenario"]:
            detected += 1
        cause_total += 1
        if pred["root_cause"] == gold["root_cause"]:
            cause_hits += 1
    fdr = null_fp / null_total if null_total else 0.0
    return {
        "detection_recall": round(detected / needed, 4) if needed else 0.0,
        "root_cause_accuracy": round(cause_hits / cause_total, 4) if cause_total else 0.0,
        "dedup_recall": round(dup_hits / dup_total, 4) if dup_total else 0.0,
        "null_false_discoveries": null_fp,
        "null_rows": null_total,
        "null_fdr": round(fdr, 4),
        "null_fdr_limit": MANIFEST["null_fdr_limit"],
    }


def leak_report(agent_rows: list[dict]) -> list[str]:
    leaks = []
    for row in agent_rows:
        for key in ("scenario", "root_cause", "is_exception", "duplicate_of", "label_source"):
            if key in row:
                leaks.append(f"{row.get('id')}: agent row has {key}")
    return leaks


def score_dir(path: Path) -> dict:
    train_a = read_jsonl(path / "train" / "agent.jsonl")
    held_a = read_jsonl(path / "heldout" / "agent.jsonl")
    train_l = read_jsonl(path / "train" / "labels.jsonl")
    held_l = read_jsonl(path / "heldout" / "labels.jsonl")
    train_stores = {row["store_id"] for row in train_a}
    held_stores = {row["store_id"] for row in held_a}
    train_skus = {row["sku"] for row in train_a}
    held_skus = {row["sku"] for row in held_a}
    present = {row["scenario"] for row in train_l} | {row["scenario"] for row in held_l}
    return {
        "leaks": leak_report(train_a) + leak_report(held_a),
        "scenarios_present": sorted(present),
        "store_overlap": sorted(train_stores & held_stores),
        "sku_overlap": sorted(train_skus & held_skus),
        "train": score_split(train_a, train_l),
        "heldout": score_split(held_a, held_l),
    }


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--path", default="")
    args = parser.parse_args()
    path = Path(args.path) if args.path else SAMPLE
    report = score_dir(path)
    print(json.dumps(report, indent=2))
    if report["leaks"] or report["store_overlap"] or report["sku_overlap"]:
        return 1
    if set(SCENARIOS) - set(report["scenarios_present"]):
        return 1
    for split in ("train", "heldout"):
        if report[split]["null_fdr"] > MANIFEST["null_fdr_limit"]:
            return 1
        if report[split]["detection_recall"] < 1 or report[split]["root_cause_accuracy"] < 1:
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
