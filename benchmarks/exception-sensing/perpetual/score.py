#!/usr/bin/env python3
"""Score planted perpetual-inventory scenarios.

Predictions keyed by id carry scenario, root cause, and duplicate_of. The rule
detector is a named baseline. Dedup checks the link to the original row.
False-discovery rate is false discoveries divided by everything flagged.
"""

from __future__ import annotations

import argparse
import json
import sys
from collections import defaultdict
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
SAMPLE = HERE / "sample"
SCENARIOS = [name for name in MANIFEST["scenarios"] if name != "null_control"]
LEAK_TOKENS = tuple(MANIFEST["scenarios"]) + (
    "data_receiving_error",
    "true_shrink",
    "short_receipt_once",
    "posted_transfer",
    "explained_low_count",
)


def read_jsonl(path: Path) -> list[dict]:
    rows = []
    with path.open(encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def expected_count(agent: dict) -> int:
    posted_transfer = agent["transfer_qty"] if agent["peer_store_receipt"] == agent["transfer_qty"] else 0
    return agent["book_qty"] + agent["receipt_qty"] - agent["units_sold"] - posted_transfer


def detect(agent: dict, short_suppliers: dict[str, int]) -> dict[str, str]:
    if agent["book_qty"] < 0:
        return {"scenario": "negative_on_hand", "root_cause": "data_receiving_error"}
    if agent["units_sold"] == 0 and agent["book_qty"] > 0:
        return {"scenario": "zero_sale_positive_stock", "root_cause": "other"}
    if (
        agent["transfer_qty"] > 0
        and agent["peer_store_receipt"] == 0
        and agent["book_qty"] - agent["physical_count"] == agent["transfer_qty"]
    ):
        return {"scenario": "unposted_transfer", "root_cause": "data_receiving_error"}
    if (
        agent["case_size"]
        and agent["ordered_qty"]
        and agent["receipt_qty"] == agent["ordered_qty"] * agent["case_size"]
        and agent["receipt_qty"] != agent["ordered_qty"]
    ):
        return {"scenario": "case_each_uom", "root_cause": "data_receiving_error"}
    gap = agent["book_qty"] - agent["physical_count"]
    if gap > 0 and agent["transfer_qty"] == 0 and agent.get("adjustment_qty", 0) != gap:
        return {"scenario": "true_shrink", "root_cause": "true_shrink"}
    if (
        agent["ordered_qty"]
        and 0 < agent["receipt_qty"] < agent["ordered_qty"]
        and short_suppliers.get(agent["supplier_id"], 0) >= 2
    ):
        return {"scenario": "repeated_receiving_discrepancy", "root_cause": "data_receiving_error"}
    return {"scenario": "null_control", "root_cause": "none"}


def rule_predictions(agent_rows: list[dict]) -> dict[str, dict]:
    shorts: dict[str, int] = defaultdict(int)
    for agent in agent_rows:
        if agent["ordered_qty"] and 0 < agent["receipt_qty"] < agent["ordered_qty"]:
            shorts[agent["supplier_id"]] += 1
    first_short: dict[str, str] = {}
    predictions = {}
    for agent in agent_rows:
        pred = detect(agent, shorts)
        pred["duplicate_of"] = ""
        if pred["scenario"] == "repeated_receiving_discrepancy":
            supplier = agent["supplier_id"]
            if supplier in first_short:
                pred["duplicate_of"] = first_short[supplier]
            else:
                first_short[supplier] = agent["id"]
        predictions[agent["id"]] = pred
    return predictions


def prediction_for(predictions: dict[str, dict], row_id: str) -> dict:
    return predictions.get(row_id) or {"scenario": "null_control", "root_cause": "none", "duplicate_of": ""}


def score_predictions(agent_rows: list[dict], labels: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    by_id = {row["id"]: row for row in labels}
    detected = 0
    needed = 0
    cause_hits = 0
    cause_total = 0
    dup_hits = 0
    dup_total = 0
    flagged = 0
    false_discoveries = 0
    wrong_type = 0
    null_total = 0
    predicted_dups = 0
    for agent in agent_rows:
        gold = by_id[agent["id"]]
        pred = prediction_for(predictions, agent["id"])
        pred_scenario = str(pred.get("scenario") or "null_control")
        flagged_row = pred_scenario != "null_control"
        if flagged_row:
            flagged += 1
        pred_dup = str(pred.get("duplicate_of") or "")
        if pred_dup:
            predicted_dups += 1
        if gold["scenario"] == "null_control":
            null_total += 1
            if flagged_row:
                false_discoveries += 1
            continue
        if gold.get("duplicate_of"):
            dup_total += 1
            if pred_dup == gold.get("duplicate_of"):
                dup_hits += 1
            if flagged_row and pred_scenario != gold["scenario"]:
                wrong_type += 1
            continue
        needed += 1
        if pred_scenario == gold["scenario"]:
            detected += 1
        elif flagged_row:
            wrong_type += 1
        cause_total += 1
        if str(pred.get("root_cause") or "") == gold["root_cause"]:
            cause_hits += 1
    fdr = false_discoveries / flagged if flagged else 0.0
    return {
        "predictor": predictor,
        "detection_recall": round(detected / needed, 4) if needed else 0.0,
        "root_cause_accuracy": round(cause_hits / cause_total, 4) if cause_total else 0.0,
        "dedup_recall": round(dup_hits / dup_total, 4) if dup_total else 0.0,
        "dedup_precision": round(dup_hits / predicted_dups, 4) if predicted_dups else 0.0,
        "false_discoveries": false_discoveries,
        "flagged": flagged,
        "null_rows": null_total,
        "null_fdr": round(fdr, 4),
        "wrong_type_flags": wrong_type,
        "null_fdr_limit": MANIFEST["null_fdr_limit"],
    }


def perfect_predictions(labels: list[dict]) -> dict[str, dict]:
    return {
        row["id"]: {
            "scenario": row["scenario"],
            "root_cause": row["root_cause"],
            "duplicate_of": row.get("duplicate_of") or "",
        }
        for row in labels
    }


def unlinked_repeat_predictions(labels: list[dict]) -> dict[str, dict]:
    predictions = perfect_predictions(labels)
    for row in labels:
        if row.get("duplicate_of"):
            predictions[row["id"]]["duplicate_of"] = ""
    return predictions


def leak_report(agent_rows: list[dict]) -> list[str]:
    leaks = []
    for row in agent_rows:
        for key in ("scenario", "root_cause", "is_exception", "duplicate_of", "label_source", "near_miss"):
            if key in row:
                leaks.append(f"{row.get('id')}: agent row has {key}")
        blob = json.dumps(row).lower()
        for token in LEAK_TOKENS:
            if token.lower() in blob:
                leaks.append(f"{row.get('id')}: agent value contains {token}")
    return leaks


def feature_key(row: dict) -> tuple:
    return (
        row["book_qty"],
        row["physical_count"],
        row["units_sold"],
        row["receipt_qty"],
        row["ordered_qty"],
        row["supplier_id"],
        row["transfer_qty"],
        row["peer_store_receipt"],
        row["case_size"],
        row["window_days"],
    )


def score_dir(path: Path, predictions: dict[str, dict] | None = None) -> dict:
    train_a = read_jsonl(path / "train" / "agent.jsonl")
    held_a = read_jsonl(path / "heldout" / "agent.jsonl")
    train_l = read_jsonl(path / "train" / "labels.jsonl")
    held_l = read_jsonl(path / "heldout" / "labels.jsonl")
    train_stores = {row["store_id"] for row in train_a}
    held_stores = {row["store_id"] for row in held_a}
    train_skus = {row["sku"] for row in train_a}
    held_skus = {row["sku"] for row in held_a}
    present = {row["scenario"] for row in train_l} | {row["scenario"] for row in held_l}
    train_features = {feature_key(row) for row in train_a}
    held_features = {feature_key(row) for row in held_a}
    report = {
        "leaks": leak_report(train_a) + leak_report(held_a),
        "scenarios_present": sorted(present),
        "store_overlap": sorted(train_stores & held_stores),
        "sku_overlap": sorted(train_skus & held_skus),
        "heldout_feature_overlap": len(train_features & held_features),
        "train": score_predictions(train_a, train_l, rule_predictions(train_a), "rule_baseline"),
        "heldout": score_predictions(held_a, held_l, rule_predictions(held_a), "rule_baseline"),
    }
    if predictions is not None:
        report["predictions"] = {
            "train": score_predictions(train_a, train_l, predictions, "external"),
            "heldout": score_predictions(held_a, held_l, predictions, "external"),
        }
    return report


def load_predictions(path: Path) -> dict[str, dict]:
    if path.suffix == ".jsonl":
        return {row["id"]: row for row in read_jsonl(path)}
    payload = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(payload, list):
        return {row["id"]: row for row in payload}
    return payload


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--path", default="")
    parser.add_argument("--predictions", default="")
    args = parser.parse_args()
    path = Path(args.path) if args.path else SAMPLE
    predictions = load_predictions(Path(args.predictions)) if args.predictions else None
    report = score_dir(path, predictions)
    print(json.dumps(report, indent=2))
    if report["leaks"] or report["store_overlap"] or report["sku_overlap"]:
        return 1
    if set(SCENARIOS) - set(report["scenarios_present"]):
        return 1
    for split in ("train", "heldout"):
        if report[split]["null_rows"] < 40:
            return 1
        if report[split]["null_fdr"] > MANIFEST["null_fdr_limit"]:
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
