"""Grade Phase 13 predictions against planted slice and mechanism labels."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from .schema import normalize_slice, slice_tuple, vocab_from_labels


def load_json(path: Path) -> Any:
    return json.loads(Path(path).read_text(encoding="utf-8"))


def load_labels(path: Path) -> dict[str, Any]:
    data = load_json(path)
    if "patterns" not in data:
        raise ValueError(f"{path} is missing patterns")
    return data


def load_predictions(path: Path) -> list[dict[str, Any]]:
    raw = Path(path).read_text(encoding="utf-8").strip()
    if not raw:
        return []
    if raw.startswith("["):
        data = json.loads(raw)
        if not isinstance(data, list):
            raise ValueError("prediction array expected")
        return data
    rows = []
    for line in raw.splitlines():
        line = line.strip()
        if line:
            rows.append(json.loads(line))
    return rows


def _confirmed(pred: dict[str, Any]) -> bool:
    if pred.get("confirmed") is False:
        return False
    mechanism = str(pred.get("mechanism") or pred.get("answer") or "").strip()
    if mechanism in {"", "no_pattern", "cannot_answer", "abstain"}:
        return False
    if pred.get("pattern_found") is False:
        return False
    return True


def _timestamp_only(pred: dict[str, Any], vocab: dict[str, Any] | None = None) -> bool:
    slice_vals = normalize_slice(pred.get("slice") if isinstance(pred.get("slice"), dict) else pred, vocab)
    mechanism = str(pred.get("mechanism") or "").strip()
    time_fields = (vocab or {}).get("time_fields") or ("timestamp", "onset", "flagged_timestamp")
    has_time = bool(pred.get("timestamp") or pred.get("onset") or pred.get("flagged_timestamp") or any(pred.get(field) for field in time_fields))
    return has_time and not slice_vals and mechanism in {"", "outlier", "anomaly", "timestamp"}


def grade_predictions(labels: dict[str, Any], predictions: list[dict[str, Any]], vocab: dict[str, Any] | None = None) -> dict[str, Any]:
    vocab = vocab or vocab_from_labels(labels)
    planted = list(labels.get("patterns") or [])
    confirmed = [p for p in predictions if _confirmed(p)]
    unmatched_preds = list(range(len(confirmed)))
    matches: list[dict[str, Any]] = []
    slice_hits = 0
    mechanism_hits = 0
    joint_hits = 0
    timestamp_only = 0
    duplicates = 0
    used_gold: set[int] = set()

    for pred_idx in list(unmatched_preds):
        pred = confirmed[pred_idx]
        if _timestamp_only(pred, vocab):
            timestamp_only += 1
            unmatched_preds.remove(pred_idx)
            continue
        pred_slice = slice_tuple(pred.get("slice") if isinstance(pred.get("slice"), dict) else pred, vocab)
        pred_mech = str(pred.get("mechanism") or "").strip()
        best = None
        for gold_idx, gold in enumerate(planted):
            gold_slice = slice_tuple(gold.get("slice"), vocab)
            gold_mech = str(gold.get("mechanism") or "").strip()
            slice_ok = pred_slice == gold_slice and bool(gold_slice)
            mech_ok = pred_mech == gold_mech and bool(gold_mech)
            if slice_ok or mech_ok:
                score = (2 if slice_ok and mech_ok else 1 if slice_ok or mech_ok else 0)
                if best is None or score > best[0]:
                    best = (score, gold_idx, slice_ok, mech_ok)
        if best is None:
            continue
        _, gold_idx, slice_ok, mech_ok = best
        if gold_idx in used_gold:
            duplicates += 1
            unmatched_preds.remove(pred_idx)
            matches.append(
                {
                    "prediction_index": pred_idx,
                    "gold_id": planted[gold_idx].get("id"),
                    "duplicate": True,
                    "slice_match": slice_ok,
                    "mechanism_match": mech_ok,
                    "joint_match": False,
                }
            )
            continue
        used_gold.add(gold_idx)
        unmatched_preds.remove(pred_idx)
        if slice_ok:
            slice_hits += 1
        if mech_ok:
            mechanism_hits += 1
        joint = slice_ok and mech_ok
        if joint:
            joint_hits += 1
        matches.append(
            {
                "prediction_index": pred_idx,
                "gold_id": planted[gold_idx].get("id"),
                "duplicate": False,
                "slice_match": slice_ok,
                "mechanism_match": mech_ok,
                "joint_match": joint,
            }
        )

    n_gold = len(planted)
    n_pred = len(confirmed)
    false_discoveries = n_pred - joint_hits - duplicates
    # timestamp-only confirmed rows were removed from unmatched but still count as FD
    false_discoveries = max(0, n_pred - joint_hits)
    precision = (joint_hits / n_pred) if n_pred else (1.0 if n_gold == 0 else 0.0)
    recall = (joint_hits / n_gold) if n_gold else (1.0 if n_pred == 0 else 0.0)
    f1 = (2 * precision * recall / (precision + recall)) if (precision + recall) else 0.0
    slice_acc = (slice_hits / n_gold) if n_gold else (1.0 if n_pred == 0 else 0.0)
    mech_acc = (mechanism_hits / n_gold) if n_gold else (1.0 if n_pred == 0 else 0.0)
    null_pass = n_gold == 0 and n_pred == 0
    planted_pass = n_gold > 0 and joint_hits == n_gold and n_pred == n_gold
    return {
        "n_gold": n_gold,
        "n_confirmed_predictions": n_pred,
        "slice_accuracy": round(slice_acc, 4),
        "mechanism_accuracy": round(mech_acc, 4),
        "joint_precision": round(precision, 4),
        "joint_recall": round(recall, 4),
        "joint_f1": round(f1, 4),
        "joint_hits": joint_hits,
        "false_discoveries": 0 if n_gold == 0 and n_pred == 0 else (n_pred if n_gold == 0 else false_discoveries),
        "timestamp_only": timestamp_only,
        "duplicates_ignored": duplicates,
        "null_control": n_gold == 0,
        "passed": planted_pass or null_pass,
        "matches": matches,
        "abstentions": sum(1 for p in predictions if str(p.get("mechanism") or p.get("answer") or "") in {"cannot_answer", "abstain"}),
        "errors": sum(1 for p in predictions if p.get("error")),
    }
