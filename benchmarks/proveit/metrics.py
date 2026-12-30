"""Forecast and anomaly metrics aligned with internal/learning/score.go."""

from __future__ import annotations

import itertools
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


def vus_pr_roc(scores: list[float], labels: list[int], max_buffer: int = 0) -> dict[str, float]:
    """Range-based VUS-PR and VUS-ROC. Point-adjusted F1 is intentionally omitted."""
    n = min(len(scores), len(labels))
    if n == 0:
        return {"vus_pr": 0.0, "vus_roc": 0.0}
    if max_buffer <= 0:
        max_buffer = _mean_anomaly_length(labels[:n])
    if n >= 8:
        max_buffer = min(max_buffer, n // 4)
    pr_sum = 0.0
    roc_sum = 0.0
    count = roc_count = 0
    for buf in range(max_buffer + 1):
        ranged = _range_labels(labels[:n], buf)
        pr_sum += _pr_auc(scores[:n], ranged)
        # ROC is undefined when the widened label leaves no normal points.
        if not all(ranged):
            roc_sum += _roc_auc(scores[:n], ranged)
            roc_count += 1
        count += 1
    return {"vus_pr": pr_sum / count, "vus_roc": roc_sum / max(roc_count, 1)}


def _mean_anomaly_length(labels: list[int]) -> int:
    total = 0
    segs = 0
    run = 0
    for y in labels:
        if y:
            run += 1
            continue
        if run:
            total += run
            segs += 1
            run = 0
    if run:
        total += run
        segs += 1
    if segs == 0:
        return 1
    return max(1, total // segs)


def _range_labels(labels: list[int], buffer: int) -> list[int]:
    out = [0] * len(labels)
    for i, y in enumerate(labels):
        if not y:
            continue
        start = max(0, i - buffer)
        end = min(len(labels) - 1, i + buffer)
        for j in range(start, end + 1):
            out[j] = 1
    return out


def _rank_groups(scores: list[float]) -> list[list[int]]:
    """Indexes by descending score. Equal scores share one group."""
    order = sorted(range(len(scores)), key=lambda i: -scores[i])
    return [list(group) for _, group in itertools.groupby(order, key=lambda i: scores[i])]


def _pr_auc(scores: list[float], labels: list[int]) -> float:
    pos = sum(1 for y in labels if y)
    if pos == 0:
        return 0.0
    tp = seen = 0
    auc = 0.0
    for group in _rank_groups(scores):
        gained = sum(1 for idx in group if labels[idx])
        tp += gained
        seen += len(group)
        auc += gained / pos * tp / seen
    return auc


def _roc_auc(scores: list[float], labels: list[int]) -> float:
    pos = sum(1 for y in labels if y)
    neg = len(labels) - pos
    if pos == 0 or neg == 0:
        return 0.0
    tp = fp = 0
    prev_fpr, prev_tpr = 0.0, 0.0
    auc = 0.0
    for group in _rank_groups(scores):
        gained = sum(1 for idx in group if labels[idx])
        tp += gained
        fp += len(group) - gained
        tpr = tp / pos
        fpr = fp / neg
        auc += (fpr - prev_fpr) * (tpr + prev_tpr) / 2
        prev_fpr, prev_tpr = fpr, tpr
    return auc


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
