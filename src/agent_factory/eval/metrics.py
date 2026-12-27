"""Evaluation measures from the paper."""

from __future__ import annotations

import math
import random
from typing import Any


def accuracy_and_coverage(rows: list[dict[str, Any]]) -> dict[str, float]:
    answered = [row for row in rows if row["answer"] not in {"cannot_answer", "person"}]
    correct = [row for row in answered if row["answer"] == row["truth"]]
    return {
        "accuracy_when_answers": (len(correct) / len(answered)) if answered else 0.0,
        "coverage": len(answered) / len(rows) if rows else 0.0,
    }


def claims_measures(rows: list[dict[str, Any]]) -> dict[str, float]:
    approved = [row for row in rows if row["answer"] == "supported"]
    wrong = [row for row in approved if row["truth"] != "supported"]
    sent = [row for row in rows if row["answer"] == "person"]
    return {
        "wrong_approvals": (len(wrong) / len(approved)) if approved else 0.0,
        "share_sent_to_person": len(sent) / len(rows) if rows else 0.0,
    }


def family_interval(family_scores: dict[str, float], seed: int = 1) -> dict[str, float]:
    values = list(family_scores.values())
    if not values:
        return {"estimate": 0.0, "low": 0.0, "high": 0.0, "families": 0}
    rng = random.Random(seed)
    means = []
    for _ in range(200):
        sample = [values[rng.randrange(len(values))] for _ in values]
        means.append(sum(sample) / len(sample))
    means.sort()
    estimate = sum(values) / len(values)
    return {
        "estimate": estimate,
        "low": means[int(0.025 * len(means))],
        "high": means[int(0.975 * len(means))],
        "families": len(values),
    }


def harm(before: dict[str, float], after: dict[str, float]) -> float:
    losses = [max(0.0, before[key] - after[key]) for key in before if key in after]
    return sum(losses) / len(losses) if losses else 0.0


def paired_gain(before: dict[str, float], after: dict[str, float]) -> float:
    keys = [key for key in before if key in after]
    if not keys:
        return 0.0
    return sum(after[key] - before[key] for key in keys) / len(keys)


def wilson_like(successes: int, n: int) -> tuple[float, float]:
    if n == 0:
        return (0.0, 1.0)
    p = successes / n
    z = 1.96
    denom = 1 + z * z / n
    centre = p + z * z / (2 * n)
    margin = z * math.sqrt((p * (1 - p) + z * z / (4 * n)) / n)
    return ((centre - margin) / denom, (centre + margin) / denom)
