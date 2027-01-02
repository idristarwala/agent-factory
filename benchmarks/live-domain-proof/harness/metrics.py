"""Scoring helpers for the live-domain proof."""

from __future__ import annotations

import json
import math
from typing import Any


def load_jsonl(path) -> list[dict[str, Any]]:
    rows = []
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


def evidence_map(case: dict[str, Any]) -> dict[str, Any]:
    out = {}
    for item in case.get("evidence") or []:
        out[item.get("name")] = item.get("value")
    return out


def exact_match(got: Any, expected: Any) -> bool:
    if isinstance(expected, dict):
        if not isinstance(got, dict):
            try:
                got = json.loads(got) if isinstance(got, str) else got
            except json.JSONDecodeError:
                return False
        if not isinstance(got, dict):
            return False
        return all(str(got.get(key, "")).strip().lower() == str(value).strip().lower() for key, value in expected.items())
    return str(got).strip() == str(expected).strip()


def field_accuracy(got: Any, expected: Any) -> float:
    if not isinstance(expected, dict):
        return 1.0 if exact_match(got, expected) else 0.0
    if not isinstance(got, dict):
        try:
            got = json.loads(got) if isinstance(got, str) else {}
        except json.JSONDecodeError:
            got = {}
    if not expected:
        return 0.0
    hits = 0
    for key, value in expected.items():
        if str((got or {}).get(key, "")).strip().lower() == str(value).strip().lower():
            hits += 1
    return hits / len(expected)


def as_float(value: Any) -> float | None:
    if isinstance(value, dict) and len(value) == 1:
        value = next(iter(value.values()))
    try:
        number = float(value)
    except (TypeError, ValueError):
        return None
    if math.isnan(number) or math.isinf(number):
        return None
    return number


def mae(pairs: list[tuple[float, float]]) -> float | None:
    if not pairs:
        return None
    return sum(abs(pred - actual) for pred, actual in pairs) / len(pairs)


def wape(pairs: list[tuple[float, float]]) -> float | None:
    if not pairs:
        return None
    denom = sum(abs(actual) for _, actual in pairs)
    numer = sum(abs(pred - actual) for pred, actual in pairs)
    if denom == 0:
        # A zero denominator is a perfect score only when every prediction is also zero.
        return 0.0 if numer == 0 else None
    return numer / denom


def budget_refusal(error: str | None) -> bool:
    text = (error or "").lower()
    return "spending" in text or "budget" in text or "spend cap" in text


def score_predictions(domain: dict[str, Any], cases: list[dict[str, Any]], predictions: list[Any]) -> dict[str, Any]:
    metric = domain["metric"]
    errors = 0
    if metric in {"mae", "wape"}:
        pairs = []
        for case, pred in zip(cases, predictions):
            actual = as_float(case.get("expected"))
            guess = as_float(pred)
            if actual is None:
                errors += 1
                continue
            if guess is None:
                # A missing forecast is a full miss: treat it as a zero forecast.
                errors += 1
                guess = 0.0
            pairs.append((guess, actual))
        return {
            "metric": metric,
            "n": len(cases),
            "scored": len(cases) - errors,
            "errors": errors,
            "mae": mae(pairs),
            "wape": wape(pairs),
            "value": wape(pairs) if metric == "wape" else mae(pairs),
            "higher_is_better": False,
        }
    hits = 0
    field_total = 0.0
    for case, pred in zip(cases, predictions):
        if pred is None:
            errors += 1
            continue
        if exact_match(pred, case.get("expected")):
            hits += 1
        field_total += field_accuracy(pred, case.get("expected"))
    n = len(cases)
    accuracy = hits / n if n else 0.0
    return {
        "metric": metric,
        "n": n,
        "scored": n - errors,
        "errors": errors,
        "exact_match": hits,
        "accuracy": accuracy,
        "field_accuracy": (field_total / n) if n else 0.0,
        "value": accuracy if metric == "accuracy" else (field_total / n if n else 0.0),
        "higher_is_better": True,
    }


def predictions_from_eval(scorecard: dict[str, Any], cases: list[dict[str, Any]]) -> tuple[list[Any], list[str]]:
    by_id = {}
    for row in scorecard.get("cases") or []:
        by_id[str(row.get("id"))] = row
    out = []
    errors = []
    for case in cases:
        row = by_id.get(str(case.get("id")))
        if not row or row.get("error"):
            out.append(None)
            errors.append(str((row or {}).get("error") or "missing eval row"))
        else:
            out.append(row.get("proposed"))
    return out, errors
