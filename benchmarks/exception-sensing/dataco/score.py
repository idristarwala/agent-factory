#!/usr/bin/env python3
"""Score the DataCo late-delivery sample.

Detection leaves canceled shipments out and reports them separately. Dedup
groups items of one order. Slice attribution is compared with the Phase 13
late-delivery-slice fixture. Routing fields are derived.

Detection, dedup, and slice scorers take predictions keyed by id. The majority
and per-mode baselines are learned on train and scored through the same code.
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


def as_bool(value: object) -> bool:
    if isinstance(value, bool):
        return value
    return str(value).strip().lower() in {"1", "true", "yes", "late"}


def scored_rows(rows: list[dict]) -> list[dict]:
    return [row for row in rows if row.get("canceled") != "true" and not row.get("duplicate_of")]


def prediction_for(predictions: dict[str, dict], row_id: str) -> dict | None:
    if row_id not in predictions:
        return None
    return predictions[row_id]


def missing_prediction_count(rows: list[dict], predictions: dict[str, dict]) -> int:
    return sum(1 for row in rows if row["id"] not in predictions)


def detection_score(rows: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    scored = scored_rows(rows)
    canceled = [row for row in rows if row.get("canceled") == "true"]
    tp = fp = fn = tn = 0
    missing = 0
    for row in scored:
        gold = row.get("late") == "true"
        pred_row = prediction_for(predictions, row["id"])
        if pred_row is None or "late" not in pred_row:
            missing += 1
            if gold:
                fn += 1
            else:
                fp += 1
            continue
        pred = as_bool(pred_row.get("late"))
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
    f1 = (2 * precision * recall / (precision + recall)) if precision + recall else 0.0
    return {
        "predictor": predictor,
        "scored_rows": len(scored),
        "canceled_excluded": len(canceled),
        "canceled_counted_as_on_time": False,
        "precision": round(precision, 4),
        "recall": round(recall, 4),
        "f1": round(f1, 4),
        "late_rows": sum(1 for row in scored if row.get("late") == "true"),
        "on_time_rows": sum(1 for row in scored if row.get("late") != "true"),
        "true_positives": tp,
        "false_positives": fp,
        "false_negatives": fn,
        "true_negatives": tn,
        "missing_predictions": missing,
    }


def dedup_score(labels: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    gold_dups = [row for row in labels if row.get("duplicate_of")]
    hits = 0
    predicted = 0
    missing = 0
    for row in labels:
        pred_row = prediction_for(predictions, row["id"])
        if pred_row is None:
            missing += 1
            pred = ""
        else:
            pred = str(pred_row.get("duplicate_of") or "")
        if pred:
            predicted += 1
        if row.get("duplicate_of") and pred == row.get("duplicate_of"):
            hits += 1
    recall = hits / len(gold_dups) if gold_dups else 0.0
    precision = hits / predicted if predicted else 0.0
    return {
        "predictor": predictor,
        "gold_duplicates": len(gold_dups),
        "predicted_duplicates": predicted,
        "hits": hits,
        "precision": round(precision, 4),
        "recall": round(recall, 4),
        "missing_predictions": missing,
    }


def slice_key(row: dict) -> tuple[str, str, str]:
    return (row.get("shipping_mode") or "", row.get("order_region") or "", row.get("category") or "")


def slice_rates(rows: list[dict], predictions: dict[str, dict] | None = None) -> list[dict]:
    counts: dict[tuple[str, str, str], list[int]] = defaultdict(lambda: [0, 0])
    for row in scored_rows(rows):
        key = slice_key(row)
        counts[key][1] += 1
        if predictions is None:
            late = row.get("late") == "true"
        else:
            pred_row = prediction_for(predictions, row["id"])
            late = bool(pred_row) and as_bool(pred_row.get("late"))
        if late:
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


def slice_score(rows: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    gold = {(item["shipping_mode"], item["region"], item["category"]): item for item in slice_rates(rows)}
    pred = {(item["shipping_mode"], item["region"], item["category"]): item for item in slice_rates(rows, predictions)}
    keys = sorted(set(gold) | set(pred))
    if not keys:
        mae = 0.0
    else:
        mae = sum(abs((gold.get(key) or {}).get("late_rate", 0.0) - (pred.get(key) or {}).get("late_rate", 0.0)) for key in keys) / len(keys)
    gold_top = slice_rates(rows)[:1]
    pred_top = slice_rates(rows, predictions)[:1]
    predicted_rate = (pred_top[0]["late_rate"] if pred_top else 0.0)
    top_match = bool(
        gold_top
        and pred_top
        and predicted_rate > 0
        and slice_key_from_rate(gold_top[0]) == slice_key_from_rate(pred_top[0])
    )
    return {
        "predictor": predictor,
        "slices": len(keys),
        "late_rate_mae": round(mae, 4),
        "score": round(1.0 - mae, 4),
        "top_slice_match": top_match,
        "missing_predictions": missing_prediction_count(scored_rows(rows), predictions),
        "gold_top": gold_top,
        "predicted_top": pred_top,
    }


def slice_key_from_rate(item: dict) -> tuple[str, str, str]:
    return (item.get("shipping_mode") or "", item.get("region") or "", item.get("category") or "")


def majority_late(train_rows: list[dict]) -> bool:
    scored = scored_rows(train_rows)
    late = sum(1 for row in scored if row.get("late") == "true")
    return late >= (len(scored) - late)


def mode_late_rates(train_rows: list[dict]) -> dict[str, float]:
    counts: dict[str, list[int]] = defaultdict(lambda: [0, 0])
    for row in scored_rows(train_rows):
        mode = row.get("shipping_mode") or ""
        counts[mode][1] += 1
        if row.get("late") == "true":
            counts[mode][0] += 1
    return {mode: (late / total if total else 0.0) for mode, (late, total) in counts.items()}


def majority_predictions(train_rows: list[dict], target_rows: list[dict]) -> dict[str, dict]:
    late = majority_late(train_rows)
    return {row["id"]: {"late": late, "duplicate_of": ""} for row in target_rows}


def mode_predictions(train_rows: list[dict], target_rows: list[dict]) -> dict[str, dict]:
    rates = mode_late_rates(train_rows)
    fallback = majority_late(train_rows)
    out = {}
    for row in target_rows:
        mode = row.get("shipping_mode") or ""
        late = rates[mode] >= 0.5 if mode in rates else fallback
        out[row["id"]] = {"late": late, "duplicate_of": ""}
    return out


def perfect_predictions(rows: list[dict]) -> dict[str, dict]:
    return {
        row["id"]: {
            "late": row.get("late") == "true",
            "duplicate_of": row.get("duplicate_of") or "",
        }
        for row in rows
    }


def wrong_predictions(rows: list[dict]) -> dict[str, dict]:
    return {
        row["id"]: {
            "late": row.get("late") != "true",
            "duplicate_of": "",
        }
        for row in rows
    }


def load_predictions(path: Path) -> dict[str, dict]:
    if path.suffix == ".jsonl":
        return {row["id"]: row for row in read_jsonl(path)}
    payload = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(payload, list):
        return {row["id"]: row for row in payload}
    return payload


def phase13_comparison(real_rows: list[dict], predictions: dict[str, dict] | None = None) -> dict:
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
    predicted_late = None
    if predictions is not None:
        predicted_late = sum(
            1
            for row in matching
            if (pred_row := prediction_for(predictions, row["id"])) is not None and as_bool(pred_row.get("late"))
        )
    return {
        "phase13_fixture_slice": fixture_slice,
        "phase13_fixture_late_rows": len(fixture_late),
        "phase13_fixture_rows": len(fixture_rows),
        "note": "The Phase 13 fixture is a 5-row synthetic stand-in. Real DataCo regions use names such as West of USA.",
        "real_sample_matching_category_mode_west": {
            "rows": len(matching),
            "late": late,
            "late_rate": round(late / len(matching), 4) if matching else None,
            "predicted_late": predicted_late,
        },
    }


def routing_report(rows: list[dict]) -> dict:
    derived = sum(1 for row in rows if row.get("routing_source") == "derived")
    return {
        "derived_rows": derived,
        "total_rows": len(rows),
        "note": "severity, owner_role, and resolution_kind are derived by RULES.md, not DataCo labels.",
    }


def score_predictions(train: list[dict], held: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    return {
        "detection": detection_score(held, predictions, predictor),
        "dedup": dedup_score(held, predictions, predictor),
        "slices": slice_score(held, predictions, predictor),
        "phase13": phase13_comparison(held, predictions),
    }


def score_dir(path: Path, predictions: dict[str, dict] | None = None) -> dict:
    train_agent = read_jsonl(path / "train" / "agent.jsonl")
    held_agent = read_jsonl(path / "heldout" / "agent.jsonl")
    train_labels = read_jsonl(path / "train" / "labels.jsonl")
    held_labels = read_jsonl(path / "heldout" / "labels.jsonl")
    leaks = leak_report(train_agent) + leak_report(held_agent)
    train = joined(train_agent, train_labels)
    held = joined(held_agent, held_labels)
    majority = majority_predictions(train, held)
    mode = mode_predictions(train, held)
    report = {
        "path": str(path),
        "leaks": leaks,
        "majority_learned_on": "train",
        "majority_late": majority_late(train),
        "mode_late_rates_train": {mode_name: round(rate, 4) for mode_name, rate in sorted(mode_late_rates(train).items())},
        "detection": {
            "heldout_majority_baseline": detection_score(held, majority, "majority_late" if majority_late(train) else "majority_on_time"),
            "heldout_mode_baseline": detection_score(held, mode, "train_mode_late_rate"),
        },
        "dedup": {
            "heldout_majority_baseline": dedup_score(held, majority, "no_duplicate_links"),
        },
        "slices": {
            "heldout_top": slice_rates(held)[:5],
            "heldout_majority_baseline": slice_score(held, majority, "majority_late" if majority_late(train) else "majority_on_time"),
            "heldout_mode_baseline": slice_score(held, mode, "train_mode_late_rate"),
            "phase13": phase13_comparison(held),
        },
        "routing": routing_report(train + held),
    }
    if predictions is not None:
        report["predictions"] = score_predictions(train, held, predictions, "external")
    return report


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--path", default="")
    parser.add_argument("--predictions", default="", help="JSON or JSONL predictions keyed by id")
    args = parser.parse_args()
    path = Path(args.path) if args.path else SAMPLE
    predictions = load_predictions(Path(args.predictions)) if args.predictions else None
    report = score_dir(path, predictions)
    print(json.dumps(report, indent=2))
    if report["leaks"]:
        return 1
    if report["detection"]["heldout_majority_baseline"]["canceled_counted_as_on_time"]:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
