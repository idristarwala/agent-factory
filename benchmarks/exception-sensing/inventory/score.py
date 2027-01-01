#!/usr/bin/env python3
"""Score derived store-inventory exceptions.

Detection, consecutive-day dedup, and root-cause attribution take predictions
keyed by id. The majority baseline is learned on train and scored through the
same code. Distractor false-positive rates count only clear days.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
SAMPLE = HERE / "sample"
LABEL_KEYS = {"is_exception", "exception_code", "root_cause", "rule", "duplicate_of", "label_source"}
PRODUCT_ID = re.compile(r"^P\d{4}$")
ROW_ID = re.compile(r"^\d{4}-\d{2}-\d{2}:S\d{3}:P\d{4}$")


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
        product_id = str(row.get("product_id") or "")
        row_id = str(row.get("id") or "")
        if not PRODUCT_ID.match(product_id):
            leaks.append(f"{row_id}: product id {product_id} is not in P00NN form")
        if not ROW_ID.match(row_id):
            leaks.append(f"{row_id}: row id is not in the ordinary form")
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
    return str(value).strip().lower() in {"1", "true", "yes"}


def prediction_for(predictions: dict[str, dict], row_id: str) -> dict | None:
    if row_id not in predictions:
        return None
    return predictions[row_id]


def scored_rows(rows: list[dict]) -> list[dict]:
    return [row for row in rows if not row.get("duplicate_of")]


def detection_score(rows: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    scored = scored_rows(rows)
    gold = [row for row in scored if row.get("is_exception") == "true"]
    tp = fp = fn = 0
    promo_clear = 0
    promo_fp = 0
    weather_clear = 0
    weather_fp = 0
    missing = 0
    for row in scored:
        pred_row = prediction_for(predictions, row["id"])
        actual = row.get("is_exception") == "true"
        promo = str(row.get("holiday_promotion")) == "1"
        weather = row.get("weather") in {"Rainy", "Snowy"}
        if pred_row is None or "is_exception" not in pred_row:
            missing += 1
            if actual:
                fn += 1
            else:
                fp += 1
            pred = True
        else:
            pred = as_bool(pred_row.get("is_exception"))
            if pred and actual:
                tp += 1
            elif pred and not actual:
                fp += 1
            elif not pred and actual:
                fn += 1
        if not actual and promo:
            promo_clear += 1
            if pred:
                promo_fp += 1
        if not actual and weather:
            weather_clear += 1
            if pred:
                weather_fp += 1
    precision = tp / (tp + fp) if tp + fp else 0.0
    recall = tp / (tp + fn) if tp + fn else 0.0
    f1 = (2 * precision * recall / (precision + recall)) if precision + recall else 0.0
    return {
        "predictor": predictor,
        "precision": round(precision, 4),
        "recall": round(recall, 4),
        "f1": round(f1, 4),
        "promo_holiday_fpr": round(promo_fp / promo_clear, 4) if promo_clear else 0.0,
        "weather_fpr": round(weather_fp / weather_clear, 4) if weather_clear else 0.0,
        "promo_holiday_clear_days": promo_clear,
        "weather_clear_days": weather_clear,
        "exceptions": len(gold),
        "scored_rows": len(scored),
        "false_positives": fp,
        "missing_predictions": missing,
    }


def attribution_score(rows: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    exceptions = [row for row in scored_rows(rows) if row.get("is_exception") == "true"]
    hits = 0
    missing = 0
    for row in exceptions:
        pred_row = prediction_for(predictions, row["id"])
        if pred_row is None:
            missing += 1
            continue
        pred = str(pred_row.get("root_cause") or "")
        if pred == row.get("root_cause"):
            hits += 1
    accuracy = hits / len(exceptions) if exceptions else 0.0
    return {
        "predictor": predictor,
        "exceptions": len(exceptions),
        "hits": hits,
        "accuracy": round(accuracy, 4),
        "promo_or_seasonal": sum(1 for row in exceptions if row.get("root_cause") == "demand_promo_effect"),
        "true_stockout": sum(1 for row in exceptions if row.get("root_cause") == "true_stockout"),
        "missing_predictions": missing,
    }


def dedup_score(labels: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    gold = [row for row in labels if row.get("duplicate_of")]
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
    recall = hits / len(gold) if gold else 0.0
    precision = hits / predicted if predicted else 0.0
    return {
        "predictor": predictor,
        "gold_duplicates": len(gold),
        "predicted_duplicates": predicted,
        "hits": hits,
        "precision": round(precision, 4),
        "recall": round(recall, 4),
        "consecutive_duplicates": len(gold),
        "missing_predictions": missing,
    }


def majority_exception(train_rows: list[dict]) -> bool:
    scored = scored_rows(train_rows)
    exceptions = sum(1 for row in scored if row.get("is_exception") == "true")
    return exceptions >= (len(scored) - exceptions)


def majority_root_cause(train_rows: list[dict]) -> str:
    causes = [
        str(row.get("root_cause") or "")
        for row in scored_rows(train_rows)
        if row.get("is_exception") == "true" and row.get("root_cause")
    ]
    if not causes:
        return "other"
    counts: dict[str, int] = {}
    for cause in causes:
        counts[cause] = counts.get(cause, 0) + 1
    return sorted(counts, key=lambda cause: (-counts[cause], cause))[0]


def majority_predictions(train_rows: list[dict], target_rows: list[dict]) -> dict[str, dict]:
    flag = majority_exception(train_rows)
    cause = majority_root_cause(train_rows) if flag else "none"
    return {
        row["id"]: {
            "is_exception": flag,
            "root_cause": cause,
            "duplicate_of": "",
        }
        for row in target_rows
    }


def perfect_predictions(rows: list[dict]) -> dict[str, dict]:
    return {
        row["id"]: {
            "is_exception": row.get("is_exception") == "true",
            "root_cause": row.get("root_cause") or "none",
            "duplicate_of": row.get("duplicate_of") or "",
        }
        for row in rows
    }


def wrong_predictions(rows: list[dict]) -> dict[str, dict]:
    return {
        row["id"]: {
            "is_exception": row.get("is_exception") != "true",
            "root_cause": "none" if row.get("is_exception") == "true" else "other",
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


def score_predictions(held: list[dict], predictions: dict[str, dict], predictor: str) -> dict:
    return {
        "detection": detection_score(held, predictions, predictor),
        "attribution": attribution_score(held, predictions, predictor),
        "dedup": dedup_score(held, predictions, predictor),
    }


def planted_ids_match_form(agent_rows: list[dict], planted: list[dict]) -> bool:
    by_id = {row["id"]: row for row in agent_rows}
    for item in planted:
        row = by_id.get(item["id"])
        if not row:
            return False
        if not PRODUCT_ID.match(str(row.get("product_id") or "")):
            return False
        if not ROW_ID.match(str(row.get("id") or "")):
            return False
    return True


def score_dir(path: Path, predictions: dict[str, dict] | None = None) -> dict:
    train_agent = read_jsonl(path / "train" / "agent.jsonl")
    held_agent = read_jsonl(path / "heldout" / "agent.jsonl")
    train_labels = read_jsonl(path / "train" / "labels.jsonl")
    held_labels = read_jsonl(path / "heldout" / "labels.jsonl")
    planted = json.loads((path / "planted.json").read_text(encoding="utf-8"))
    train = joined(train_agent, train_labels)
    held = joined(held_agent, held_labels)
    majority = majority_predictions(train, held)
    report = {
        "path": str(path),
        "leaks": leak_report(train_agent) + leak_report(held_agent),
        "planted_hidden_from_agent": all("kind" not in row for row in train_agent + held_agent)
        and planted_ids_match_form(train_agent + held_agent, planted),
        "planted": planted,
        "majority_learned_on": "train",
        "majority_exception": majority_exception(train),
        "majority_root_cause": majority_root_cause(train),
        "detection": {
            "heldout_majority_baseline": detection_score(
                held,
                majority,
                "majority_exception" if majority_exception(train) else "majority_clear",
            )
        },
        "attribution": {
            "heldout_majority_baseline": attribution_score(held, majority, "majority"),
        },
        "dedup": {
            "heldout_majority_baseline": dedup_score(held, majority, "no_duplicate_links"),
            "train_gold_duplicates": sum(1 for row in train_labels if row.get("duplicate_of")),
            "heldout_gold_duplicates": sum(1 for row in held_labels if row.get("duplicate_of")),
        },
        "label_source": "derived",
    }
    if predictions is not None:
        report["predictions"] = score_predictions(held, predictions, "external")
    return report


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
    if report["leaks"] or not report["planted_hidden_from_agent"]:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
