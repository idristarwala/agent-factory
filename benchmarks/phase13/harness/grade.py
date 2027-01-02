"""Grade Phase 13 predictions against planted slice and mechanism labels."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from .lock import build_lock, verify_lock
from .schema import normalize_slice, slice_tuple, vocab_from_labels

HARNESS = Path(__file__).resolve().parent
SYNONYMS = json.loads((HARNESS / "synonyms.json").read_text(encoding="utf-8"))
THRESHOLDS = json.loads((HARNESS / "thresholds.json").read_text(encoding="utf-8"))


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


def _norm_text(value: Any) -> str:
    return " ".join(str(value or "").strip().lower().replace("_", " ").replace("-", " ").split())


def canonicalize_mechanism(value: Any) -> str:
    raw = str(value or "").strip()
    if not raw:
        return ""
    table = SYNONYMS.get("mechanisms") or {}
    needle = _norm_text(raw)
    for canonical, aliases in table.items():
        names = [_norm_text(canonical)] + [_norm_text(alias) for alias in aliases]
        if needle in names:
            return canonical
    return raw


def canonicalize_slice(raw: Any) -> dict[str, str]:
    if not isinstance(raw, dict):
        return {}
    aliases = SYNONYMS.get("slice_keys") or {}
    reverse = {}
    for canonical, names in aliases.items():
        reverse[_norm_text(canonical)] = canonical
        for name in names:
            reverse[_norm_text(name)] = canonical
    canonical = {_norm_text(key) for key in aliases}
    out: dict[str, str] = {}
    for key, value in raw.items():
        needle = _norm_text(key)
        mapped = str(key) if needle in canonical else reverse.get(needle, str(key))
        text = str(value).strip()
        if text:
            out[mapped] = text
    return out


def normalize_prediction(pred: dict[str, Any]) -> dict[str, Any]:
    """Map hypothesis text onto structured mechanism and slice fields."""
    out = dict(pred)
    mechanism = canonicalize_mechanism(out.get("mechanism") or "")
    slice_vals = canonicalize_slice(out.get("slice") if isinstance(out.get("slice"), dict) else {})
    hypothesis = str(out.get("hypothesis") or out.get("answer") or "")
    if not mechanism and hypothesis:
        mechanism = canonicalize_mechanism(hypothesis)
        if mechanism == hypothesis:
            for canonical, aliases in (SYNONYMS.get("mechanisms") or {}).items():
                blob = _norm_text(hypothesis)
                if any(_norm_text(alias) in blob for alias in [canonical, *aliases]):
                    mechanism = canonical
                    break
    if not slice_vals and hypothesis:
        tokens = hypothesis.replace(",", " ").split()
        guessed: dict[str, str] = {}
        for idx, token in enumerate(tokens[:-1]):
            key = canonicalize_slice({token: tokens[idx + 1]})
            guessed.update(key)
        slice_vals = guessed
    if mechanism:
        out["mechanism"] = mechanism
    if slice_vals:
        out["slice"] = slice_vals
    return out


def _partial_slice(pred_slice: tuple, gold_slice: tuple) -> float:
    if not gold_slice:
        return 0.0
    gold = dict(gold_slice)
    pred = dict(pred_slice)
    if not gold:
        return 0.0
    hits = sum(1 for key, value in gold.items() if pred.get(key) == value)
    return hits / len(gold)


def _confirmed(pred: dict[str, Any]) -> bool:
    pred = normalize_prediction(pred)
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
    confirmed = [normalize_prediction(p) for p in predictions if _confirmed(normalize_prediction(p))]
    matches: list[dict[str, Any]] = []
    slice_hits = 0
    mechanism_hits = 0
    joint_hits = 0
    timestamp_only = 0
    duplicates = 0
    partial_slice_scores: list[float] = []
    used_gold: set[int] = set()

    golds = [(slice_tuple(gold.get("slice"), vocab), str(gold.get("mechanism") or "").strip()) for gold in planted]
    pairs: list[tuple[int, int, int, str, int]] = []
    touches: dict[int, tuple[int, int, bool, bool]] = {}
    for pred_idx, pred in enumerate(confirmed):
        if _timestamp_only(pred, vocab):
            timestamp_only += 1
            continue
        pred_slice = slice_tuple(pred.get("slice") if isinstance(pred.get("slice"), dict) else pred, vocab)
        pred_mech = str(pred.get("mechanism") or "").strip()
        for gold_idx, (gold_slice, gold_mech) in enumerate(golds):
            slice_ok = pred_slice == gold_slice and bool(gold_slice)
            mech_ok = pred_mech == gold_mech and bool(gold_mech)
            partial_slice_scores.append(_partial_slice(pred_slice, gold_slice))
            if slice_ok or mech_ok:
                score = int(slice_ok) + int(mech_ok)
                # Settle equal scores by content, never by where a row stands in the file.
                pairs.append((-score, gold_idx, 0 if slice_ok else 1, str((pred_mech, pred_slice)), pred_idx))
                if pred_idx not in touches or score > touches[pred_idx][0]:
                    touches[pred_idx] = (score, gold_idx, slice_ok, mech_ok)

    # Exact matches are assigned first, so a partial match cannot take the pattern
    # that another prediction names in full.
    assigned: dict[int, tuple[int, bool, bool]] = {}
    for score, gold_idx, rank, _, pred_idx in sorted(pairs):
        if pred_idx in assigned or gold_idx in used_gold:
            continue
        used_gold.add(gold_idx)
        assigned[pred_idx] = (gold_idx, score == -2 or rank == 0, score == -2 or rank == 1)

    for pred_idx in sorted(touches):
        duplicate = pred_idx not in assigned
        if duplicate:
            _, gold_idx, slice_ok, mech_ok = touches[pred_idx]
            duplicates += 1
        else:
            gold_idx, slice_ok, mech_ok = assigned[pred_idx]
            slice_hits += int(slice_ok)
            mechanism_hits += int(mech_ok)
            joint_hits += int(slice_ok and mech_ok)
        matches.append(
            {
                "prediction_index": pred_idx,
                "gold_id": planted[gold_idx].get("id"),
                "duplicate": duplicate,
                "slice_match": slice_ok,
                "mechanism_match": mech_ok,
                "joint_match": not duplicate and slice_ok and mech_ok,
            }
        )

    n_gold = len(planted)
    n_pred = len(confirmed)
    # Every confirmed prediction that is not an exact match is a false discovery.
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
        "partial_slice_diagnostic": round(sum(partial_slice_scores) / len(partial_slice_scores), 4) if partial_slice_scores else 0.0,
        "evaluator_hash": build_lock()["hash"],
        "thresholds": THRESHOLDS,
    }


def grade_locked(
    labels: dict[str, Any],
    predictions: list[dict[str, Any]],
    lock: dict[str, Any],
    vocab: dict[str, Any] | None = None,
    extra_paths: list[Path] | None = None,
) -> dict[str, Any]:
    verify_lock(lock, extra_paths)
    report = grade_predictions(labels, predictions, vocab)
    verify_lock(lock, extra_paths)
    return report


def null_control_fdr(reports: list[dict[str, Any]]) -> dict[str, Any]:
    discoveries = sum(int(row.get("false_discoveries") or 0) for row in reports)
    trials = max(1, len(reports))
    fdr = discoveries / trials if reports else 0.0
    # Each confirmed pattern on a null control is a false discovery.
    confirmed = sum(int(row.get("n_confirmed_predictions") or 0) for row in reports)
    rate = (confirmed / trials) if reports else 0.0
    limit = float(THRESHOLDS.get("null_fdr_max") or 0.05)
    return {
        "null_scenarios": len(reports),
        "false_discoveries": discoveries,
        "confirmed_patterns": confirmed,
        "fdr": round(rate if confirmed else fdr, 4),
        "limit": limit,
        "passed": rate <= limit,
    }


def write_report(path: Path, report: dict[str, Any]) -> None:
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(report, indent=2, sort_keys=True) + "\n", encoding="utf-8")
