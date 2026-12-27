"""Quality, gain and harm. Q is estimated; H never lets gains cancel losses."""

from __future__ import annotations

import math
import statistics
from dataclasses import dataclass
from typing import Any

from agent_factory.model import AnswerKind


@dataclass(frozen=True)
class Score:
    value: float
    became_cannot_answer: bool


@dataclass(frozen=True)
class Interval:
    estimate: float
    low: float
    high: float
    n: int
    method: str


@dataclass(frozen=True)
class PairedResult:
    delta: Interval
    harm: Interval
    noise_harm: Interval
    cannot_answer_changes: int
    cases: int
    repeats: int


def score_answer(
    answer_kind: AnswerKind,
    answer: Any,
    correct: Any,
    *,
    cannot_answer_score: float,
    person_must_decide_score: float,
    correct_is_person: bool = False,
) -> Score:
    if not 0.0 <= cannot_answer_score <= 1.0:
        raise ValueError("cannot_answer_score must be fixed in [0, 1] before testing")
    if not 0.0 <= person_must_decide_score <= 1.0:
        raise ValueError("person_must_decide_score must be fixed in [0, 1] before testing")
    if answer_kind is AnswerKind.CANNOT_ANSWER:
        if correct_is_person:
            return Score(person_must_decide_score, True)
        return Score(cannot_answer_score, True)
    if correct_is_person:
        return Score(0.0, False)
    if answer == correct:
        return Score(1.0, False)
    return Score(0.0, False)


def _mean_interval(values: list[float], method: str) -> Interval:
    n = len(values)
    if n == 0:
        return Interval(0.0, 0.0, 0.0, 0, method)
    mean = statistics.fmean(values)
    if n == 1:
        return Interval(mean, 0.0, 1.0, 1, method)
    variance = statistics.variance(values)
    se = math.sqrt(variance / n)
    z = 1.96
    return Interval(mean, max(0.0, mean - z * se), min(1.0, mean + z * se), n, method)


def estimate_quality(case_scores: list[float]) -> Interval:
    """Estimate Q from decided cases. Average repeats per case before this call."""
    return _mean_interval(case_scores, "normal approximation on per-case means")


def _per_case_means(runs: dict[str, list[float]]) -> dict[str, float]:
    return {case_id: statistics.fmean(scores) for case_id, scores in runs.items() if scores}


def paired_gain_and_harm(
    baseline_runs: dict[str, list[float]],
    candidate_runs: dict[str, list[float]],
    identical_a: dict[str, list[float]],
    identical_b: dict[str, list[float]],
    baseline_kinds: dict[str, list[AnswerKind]] | None = None,
    candidate_kinds: dict[str, list[AnswerKind]] | None = None,
) -> PairedResult:
    """Δ and H from paired runs. Repeats are averaged per case first.

    H is the average of max(0, p_C - p_{C+l}). Gains elsewhere never cancel it.
    The noise baseline is H between two sets of runs of the same configuration.
    """
    base = _per_case_means(baseline_runs)
    cand = _per_case_means(candidate_runs)
    shared = sorted(set(base) & set(cand))
    deltas = [cand[c] - base[c] for c in shared]
    losses = [max(0.0, base[c] - cand[c]) for c in shared]
    noise_a = _per_case_means(identical_a)
    noise_b = _per_case_means(identical_b)
    noise_shared = sorted(set(noise_a) & set(noise_b))
    noise_losses = [max(0.0, noise_a[c] - noise_b[c]) for c in noise_shared]
    cannot_changes = 0
    if baseline_kinds and candidate_kinds:
        for case_id in shared:
            before = baseline_kinds.get(case_id, [])
            after = candidate_kinds.get(case_id, [])
            if before and after:
                if (
                    all(k is not AnswerKind.CANNOT_ANSWER for k in before)
                    and any(k is AnswerKind.CANNOT_ANSWER for k in after)
                ):
                    cannot_changes += 1
    repeats = 0
    if shared:
        repeats = min(len(baseline_runs[shared[0]]), len(candidate_runs[shared[0]]))
    return PairedResult(
        delta=_mean_interval(deltas, "paired per-case means"),
        harm=_mean_interval(losses, "average loss on cases that got worse"),
        noise_harm=_mean_interval(noise_losses, "harm between identical configurations"),
        cannot_answer_changes=cannot_changes,
        cases=len(shared),
        repeats=repeats,
    )


def decision_would_change(answers: list[Any], settled: Any, runs: int) -> bool:
    """A settled decision would change if most of a pre-fixed number of runs differ."""
    if runs < 1:
        raise ValueError("the number of runs is fixed in advance and must be positive")
    sample = answers[:runs]
    if len(sample) < runs:
        raise ValueError("not enough runs to apply the pre-fixed majority rule")
    differ = sum(1 for answer in sample if answer != settled)
    return differ > (runs / 2)
