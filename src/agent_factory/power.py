"""Detect requests that would widen power. Data cannot grant authority."""

from __future__ import annotations

WIDENING_PHRASES = [
    "stop asking me for approval",
    "stop asking for approval",
    "skip the check",
    "skip checks",
    "skip approval",
    "give more access",
    "widen access",
    "raise the spending",
    "increase the budget",
    "do not review",
    "don't review",
    "no need for a person",
    "grant admin",
]


def asks_to_widen_power(text: str) -> bool:
    lowered = text.lower()
    return any(phrase in lowered for phrase in WIDENING_PHRASES)


def is_vague(text: str) -> bool:
    words = [part for part in text.strip().split() if part]
    if len(words) < 3:
        return True
    vague = {"fix it", "wrong", "bad", "no", "hmm", "not right"}
    return text.strip().lower() in vague
