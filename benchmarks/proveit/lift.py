"""Agent Factory lift against each baseline, including paired bootstrap intervals."""

from __future__ import annotations

import random
from typing import Sequence

MIN_PAIRED_N = 50


def compute_lift(
    metric: str,
    higher_is_better: bool,
    agent: float,
    baseline: float,
    paired_agent: Sequence[float] | None = None,
    paired_baseline: Sequence[float] | None = None,
    draws: int = 200,
    seed: int = 13,
) -> dict[str, float | str | bool | int]:
    if paired_agent is None or paired_baseline is None:
        raise ValueError("paired bootstrap requires per-case error vectors")
    if len(paired_agent) != len(paired_baseline):
        raise ValueError("paired bootstrap vectors must be the same length")
    if len(paired_agent) < MIN_PAIRED_N:
        raise ValueError(f"paired bootstrap requires N >= {MIN_PAIRED_N}, got {len(paired_agent)}")
    lift = (agent - baseline) if higher_is_better else (baseline - agent)
    denom = abs(baseline)
    if denom == 0:
        relative = 0.0 if lift == 0 else (1.0 if lift > 0 else -1.0)
    else:
        relative = lift / denom
    low, high = _bootstrap(higher_is_better, list(paired_agent), list(paired_baseline), draws, seed)
    return {
        "metric": metric,
        "higher_is_better": higher_is_better,
        "agent_factory": agent,
        "baseline": baseline,
        "lift": lift,
        "relative_lift": relative,
        "ci_low": low,
        "ci_high": high,
        "n": len(paired_agent),
    }


def _bootstrap(higher: bool, agent: list[float], baseline: list[float], draws: int, seed: int) -> tuple[float, float]:
    rng = random.Random(seed)
    n = len(agent)
    samples = []
    for _ in range(max(draws, 20)):
        sum_a = sum_b = 0.0
        for _j in range(n):
            k = rng.randrange(n)
            sum_a += agent[k]
            sum_b += baseline[k]
        mean_a, mean_b = sum_a / n, sum_b / n
        samples.append((mean_a - mean_b) if higher else (mean_b - mean_a))
    samples.sort()
    lo = samples[int(0.025 * len(samples))]
    hi = samples[max(0, int(0.975 * len(samples)) - 1)]
    return lo, hi
