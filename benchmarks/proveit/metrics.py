"""Forecast and anomaly metrics aligned with internal/learning/score.go."""

from __future__ import annotations

import math
from typing import Iterable, Sequence


def _finite(value: float) -> bool:
    return not math.isnan(value) and not math.isinf(value)


def mae(forecast: Sequence[float], actual: Sequence[float]) -> float:
    if not forecast:
        return 0.0
    return sum(abs(f - a) for f, a in zip(forecast, actual)) / len(forecast)


def mape(forecast: Sequence[float], actual: Sequence[float]) -> float:
    vals = []
    for f, a in zip(forecast, actual):
        denom = abs(a)
        vals.append(0.0 if denom == 0 else abs(f - a) / denom)
    return sum(vals) / len(vals) if vals else 0.0


def smape(forecast: Sequence[float], actual: Sequence[float]) -> float:
    vals = []
    for f, a in zip(forecast, actual):
        denom = abs(f) + abs(a)
        vals.append(0.0 if denom == 0 else 2.0 * abs(f - a) / denom)
    return sum(vals) / len(vals) if vals else 0.0


def pinball(forecast: Sequence[float], actual: Sequence[float], quantile: float = 0.5) -> float:
    vals = []
    for f, a in zip(forecast, actual):
        err = a - f
        vals.append(quantile * err if err >= 0 else (quantile - 1.0) * err)
    return sum(vals) / len(vals) if vals else 0.0


def anomaly_scores(predicted: Iterable[int], actual: Iterable[int]) -> dict[str, float]:
    pred = list(predicted)
    gold = list(actual)
    tp = sum(1 for p, g in zip(pred, gold) if p and g)
    fp = sum(1 for p, g in zip(pred, gold) if p and not g)
    fn = sum(1 for p, g in zip(pred, gold) if not p and g)
    precision = tp / (tp + fp) if tp + fp else 0.0
    recall = tp / (tp + fn) if tp + fn else 0.0
    f1 = 2 * precision * recall / (precision + recall) if precision + recall else 0.0
    return {"precision": precision, "recall": recall, "f1": f1, "false_positives": float(fp)}
