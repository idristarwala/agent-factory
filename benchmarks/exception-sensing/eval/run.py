#!/usr/bin/env python3
"""Offline exception-sensing eval across the four committed slices.

One command scores detection and dedup, attribution, and routing for Heizen,
DataCo, store inventory, and perpetual inventory. Baselines are learned on
train. The offline path uses the committed samples and recorded answers. It
makes no network or paid model calls.
"""

from __future__ import annotations

import argparse
import importlib.util
import json
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
REPO = HERE.parents[2]
sys.path.insert(0, str(REPO / "benchmarks"))

from integrity.seal import publishable  # noqa: E402

CASES = REPO / "examples" / "exception-sensing" / "eval-cases.jsonl"
MODES = ("autonomous", "hybrid", "human_governed")


def load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise SystemExit(f"cannot load {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def read_jsonl(path: Path) -> list[dict]:
    rows = []
    with path.open(encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def load_predictions(path: Path) -> dict[str, dict]:
    if path.suffix == ".jsonl":
        return {row["id"]: row for row in read_jsonl(path)}
    payload = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(payload, list):
        return {row["id"]: row for row in payload}
    return payload


def accuracy(hits: int, total: int) -> float:
    return round(hits / total, 4) if total else 0.0


def field_accuracy(labels: list[dict], predictions: dict[str, dict], field: str, skip_duplicates: bool = True) -> dict:
    hits = 0
    total = 0
    missing = 0
    for row in labels:
        if skip_duplicates and row.get("duplicate_of"):
            continue
        total += 1
        pred = predictions.get(row["id"])
        if pred is None or field not in pred:
            missing += 1
            continue
        if str(pred.get(field)) == str(row.get(field)):
            hits += 1
    return {
        "field": field,
        "correct": hits,
        "total": total,
        "missing": missing,
        "accuracy": accuracy(hits, total),
    }


def heizen_pair_score(agent_rows: list[dict], labels: list[dict], predictions: dict[str, dict]) -> dict:
    by_id = {row["id"]: row for row in agent_rows}
    lookalikes = set()
    originals = [row for row in labels if not row.get("duplicate_of")]
    for index, left in enumerate(originals):
        left_agent = by_id.get(left["id"]) or {}
        for right in originals[index + 1 :]:
            right_agent = by_id.get(right["id"]) or {}
            if (
                left_agent.get("site") == right_agent.get("site")
                and left_agent.get("supplier_id") == right_agent.get("supplier_id")
                and left_agent.get("created_date") == right_agent.get("created_date")
                and left.get("code") == right.get("code")
            ):
                lookalikes.add(frozenset((left["id"], right["id"])))
    gold_pairs = set()
    for row in labels:
        other = row.get("duplicate_of") or ""
        if other:
            gold_pairs.add(frozenset((row["id"], other)))
    predicted = set()
    hits = 0
    for row_id, pred in predictions.items():
        other = str(pred.get("duplicate_of") or "")
        if not other:
            continue
        pair = frozenset((row_id, other))
        if pair in lookalikes:
            continue
        predicted.add(pair)
        if pair in gold_pairs:
            hits += 1
    return {
        "gold_pairs": len(gold_pairs),
        "predicted_pairs": len(predicted),
        "hits": hits,
        "precision": accuracy(hits, len(predicted)),
        "recall": accuracy(hits, len(gold_pairs)),
        "lookalike_pairs_left_out": len(lookalikes),
        "scored_as": "unordered_pair",
    }


def heizen_report(predictions: dict[str, dict] | None) -> dict:
    score = load_module("heizen_score", ROOT / "heizen" / "score.py")
    sample = ROOT / "heizen" / "sample"
    base = score.score_dir(sample)
    held_agent = score.read_jsonl(sample / "heldout" / "agent.jsonl")
    held_labels = score.read_jsonl(sample / "heldout" / "labels.jsonl")
    report = {
        "dataset": "heizen",
        "label_source": "original",
        "detection": {
            "note": "Every Heizen row is an exception. Detection is the planted supplier-pattern check.",
            "supplier_patterns": base["patterns"],
        },
        "dedup": base["dedup"],
        "attribution": {
            "note": "Heizen labels the exception code. Root cause is not a Heizen column.",
        },
        "routing": {
            "severity": base["severity"],
            "resolution_kind": base["resolution_kind"],
            "owner_role_note": base["owner_role_note"],
        },
        "leaks": base["leaks"],
    }
    if predictions is not None:
        report["recorded"] = {
            "dedup": heizen_pair_score(held_agent, held_labels, predictions),
            "severity": field_accuracy(held_labels, predictions, "severity"),
            "owner_role": field_accuracy(held_labels, predictions, "owner_role"),
            "resolution_kind": field_accuracy(held_labels, predictions, "resolution_kind"),
            "exception_code": field_accuracy(held_labels, predictions, "code"),
        }
    return report


def dataco_report(predictions: dict[str, dict] | None) -> dict:
    score = load_module("dataco_score", ROOT / "dataco" / "score.py")
    sample = ROOT / "dataco" / "sample"
    base = score.score_dir(sample, predictions)
    held = score.joined(
        score.read_jsonl(sample / "heldout" / "agent.jsonl"),
        score.read_jsonl(sample / "heldout" / "labels.jsonl"),
    )
    routing = {"note": "DataCo routing fields are derived by RULES.md."}
    if predictions is not None:
        routing["recorded"] = {
            "severity": field_accuracy(held, predictions, "severity", skip_duplicates=False),
            "owner_role": field_accuracy(held, predictions, "owner_role", skip_duplicates=False),
            "resolution_kind": field_accuracy(held, predictions, "resolution_kind", skip_duplicates=False),
        }
    return {
        "dataset": "dataco",
        "label_source": "original late-delivery label; routing derived",
        "detection": base["detection"],
        "dedup": base["dedup"],
        "attribution": base["slices"],
        "routing": routing,
        "predictions": base.get("predictions"),
        "leaks": base["leaks"],
    }


def inventory_report(predictions: dict[str, dict] | None) -> dict:
    score = load_module("inventory_score", ROOT / "inventory" / "score.py")
    base = score.score_dir(ROOT / "inventory" / "sample", predictions)
    return {
        "dataset": "inventory",
        "label_source": "derived",
        "detection": base["detection"],
        "dedup": base["dedup"],
        "attribution": base["attribution"],
        "routing": {"note": "Store inventory labels do not include severity, owner role, or resolution kind."},
        "predictions": base.get("predictions"),
        "leaks": base["leaks"],
    }


def perpetual_report(predictions: dict[str, dict] | None) -> dict:
    score = load_module("perpetual_score", ROOT / "perpetual" / "score.py")
    base = score.score_dir(ROOT / "perpetual" / "sample", predictions)
    return {
        "dataset": "perpetual",
        "label_source": "planted",
        "detection": {
            "train_rule_baseline": {
                "recall": base["train"]["detection_recall"],
                "null_fdr": base["train"]["null_fdr"],
            },
            "heldout_rule_baseline": {
                "recall": base["heldout"]["detection_recall"],
                "null_fdr": base["heldout"]["null_fdr"],
            },
        },
        "dedup": {
            "heldout_rule_baseline": {
                "precision": base["heldout"]["dedup_precision"],
                "recall": base["heldout"]["dedup_recall"],
            }
        },
        "attribution": {
            "heldout_rule_baseline": {"accuracy": base["heldout"]["root_cause_accuracy"]},
        },
        "routing": {"note": "Perpetual labels plant scenario and root cause. Routing fields are not planted."},
        "predictions": base.get("predictions"),
        "leaks": base["leaks"],
    }


def person_required(answer: dict) -> bool:
    return str(answer.get("resolution_kind")) == "judgment" or str(answer.get("severity")) == "1"


PREDICTION_FILES = ("heizen", "dataco", "inventory", "perpetual", "governance")


def governance_report(predictions: dict[str, dict] | None) -> dict:
    cases = read_jsonl(CASES)
    key = {row["id"]: row["expected"] for row in cases}
    report = {}
    for mode in MODES:
        held = 0
        scored = 0
        hits = 0
        missing = 0
        for case in cases:
            expected = case["expected"]
            scored += 1
            if mode != "autonomous" and person_required(expected):
                held += 1
            if predictions is None:
                continue
            pred = predictions.get(case["id"])
            if pred is None:
                missing += 1
                continue
            if all(str(pred.get(field)) == str(expected.get(field)) for field in ("severity", "owner_role", "resolution_kind")):
                hits += 1
        item = {
            "cases": scored,
            "held_for_person": held,
            "held_for_person_source": "answer_key",
            "note": "Mode changes whether a judgment or severity 1 answer waits for a person. Held counts come from the answer key.",
        }
        if predictions is None:
            item["routing_accuracy"] = None
            item["scored"] = False
            item["note"] = "Routing accuracy is not scored without recorded answers. Held counts come from the answer key."
        else:
            item["routing_accuracy"] = accuracy(hits, scored)
            item["missing"] = missing
            item["scored"] = True
        report[mode] = item
    return report


def load_prediction_dir(prediction_dir: Path) -> tuple[dict[str, dict[str, dict]], list[str]]:
    if not prediction_dir.is_dir():
        raise SystemExit(f"predictions folder does not exist: {prediction_dir}")
    predictions = {}
    missing = []
    for name in PREDICTION_FILES:
        path = prediction_dir / f"{name}.json"
        if path.exists():
            predictions[name] = load_predictions(path)
        else:
            missing.append(name)
    if not predictions:
        raise SystemExit(f"predictions folder has none of the expected files: {', '.join(PREDICTION_FILES)}")
    return predictions, missing


def build_scorecard(prediction_dir: Path | None) -> dict:
    predictions = {}
    missing_predictions = []
    if prediction_dir is not None:
        predictions, missing_predictions = load_prediction_dir(prediction_dir)
    integrity = None
    if prediction_dir is not None and (prediction_dir / "integrity.json").exists():
        integrity = json.loads((prediction_dir / "integrity.json").read_text(encoding="utf-8"))
    # Baselines use no model. Recorded answers count only with a passing seal and audit record.
    refused = "" if prediction_dir is None else publishable(integrity)
    datasets = {
        "heizen": heizen_report(predictions.get("heizen")),
        "dataco": dataco_report(predictions.get("dataco")),
        "inventory": inventory_report(predictions.get("inventory")),
        "perpetual": perpetual_report(predictions.get("perpetual")),
    }
    leaks = []
    for name, report in datasets.items():
        leaks.extend(f"{name}: {item}" for item in report.get("leaks") or [])
    return {
        "offline": True,
        "paid_calls": False,
        "steps": ["detection_and_dedup", "attribution", "routing"],
        "datasets": datasets,
        "governance": governance_report(
            None if prediction_dir is None else predictions.get("governance", {})
        ),
        "missing_predictions": missing_predictions,
        "integrity": integrity,
        "publishable": not refused and not missing_predictions,
        "not_publishable_because": refused or ("predictions are missing for " + ", ".join(missing_predictions) if missing_predictions else ""),
        "live_domain_proof": {"included": False},
        "leaks": leaks,
    }


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--predictions", default="", help="Directory of recorded answers keyed by dataset")
    parser.add_argument("--out", default="", help="Write the scorecard JSON here")
    args = parser.parse_args()
    if not args.offline:
        raise SystemExit("this harness is offline only; pass --offline")
    prediction_dir = Path(args.predictions) if args.predictions else None
    scorecard = build_scorecard(prediction_dir)
    text = json.dumps(scorecard, indent=2)
    if args.out:
        Path(args.out).write_text(text + "\n", encoding="utf-8")
    print(text)
    if scorecard["leaks"]:
        return 1
    for name, report in scorecard["datasets"].items():
        for step in ("detection", "dedup", "attribution", "routing"):
            if step not in report:
                raise SystemExit(f"{name} scorecard is missing {step}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
