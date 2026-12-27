"""Paired lesson assessment. The originating case never counts as evidence."""

from __future__ import annotations

import math
from typing import Any

ASSESS_REPEATS = 5
ALPHA = 0.05


def exclude_origin(
    case_ids: list[str],
    origin_case_id: str | None,
    families: dict[str, str],
    origin_family: str | None,
    final_ids: set[str],
) -> list[str]:
    kept = []
    for case_id in case_ids:
        if origin_case_id and case_id == origin_case_id:
            continue
        if origin_family and families.get(case_id) == origin_family:
            continue
        if case_id in final_ids:
            continue
        kept.append(case_id)
    return kept


def binomial_tail(k: int, n: int) -> float:
    """P(X >= k) for fair coin, used as a simple paired sign test."""
    if n == 0:
        return 1.0
    total = 0.0
    for i in range(k, n + 1):
        total += math.comb(n, i) / (2**n)
    return total


def assess_pairs(
    baseline: dict[str, list[float]],
    candidate: dict[str, list[float]],
    repeats: int = ASSESS_REPEATS,
) -> dict[str, Any]:
    if repeats < 5:
        raise ValueError("repeats are fixed in advance and must be at least 5")
    fixed = 0
    broken = 0
    unchanged = 0
    worse_cases: list[str] = []
    for case_id, before_runs in baseline.items():
        after_runs = candidate.get(case_id)
        if not after_runs:
            continue
        before = sum(before_runs[:repeats]) / min(len(before_runs), repeats)
        after = sum(after_runs[:repeats]) / min(len(after_runs), repeats)
        if after > before:
            fixed += 1
        elif after < before:
            broken += 1
            worse_cases.append(case_id)
        else:
            unchanged += 1
    changed = fixed + broken
    p_value = binomial_tail(fixed, changed) if changed else 1.0
    gain = (fixed - broken) / max(1, fixed + broken + unchanged)
    if changed == 0:
        verdict = "inconclusive"
    elif p_value <= ALPHA and fixed > broken:
        verdict = "supports"
    elif broken > fixed:
        verdict = "against"
    else:
        verdict = "inconclusive"
    harm = broken / max(1, fixed + broken + unchanged)
    return {
        "verdict": verdict,
        "fixed": fixed,
        "broken": broken,
        "unchanged": unchanged,
        "gain": gain,
        "p_value": p_value,
        "harm": harm,
        "harm_upper": min(
            1.0,
            harm + 1.96 * math.sqrt(max(harm * (1 - harm), 1e-9) / max(1, changed)),
        ),
        "worse_cases": worse_cases,
        "repeats": repeats,
        "ai_judge_only": False,
    }


def benjamini_hochberg(p_values: list[float], alpha: float = ALPHA) -> list[bool]:
    indexed = sorted(enumerate(p_values), key=lambda item: item[1])
    n = len(p_values)
    passed = [False] * n
    max_i = -1
    for rank, (_index, p_value) in enumerate(indexed, start=1):
        if p_value <= alpha * rank / n:
            max_i = rank
    if max_i >= 0:
        for rank, (index, _p) in enumerate(indexed, start=1):
            if rank <= max_i:
                passed[index] = True
    return passed
