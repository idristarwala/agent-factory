"""Lesson health, detection delay, and gap classification."""

from __future__ import annotations

from typing import Any

PATTERNS = [
    ("unknown", "a source, or permission to use one"),
    ("misread", "a tool, or a better method"),
    ("disagree", "a policy decision by people"),
    ("repeat", "a lesson that is too narrow, or ignored"),
    ("passed", "a better check"),
    ("partial", "a specialist, or different instructions for that part"),
]


def detection_delay(
    cases_per_day: int, random_review_rate: float, needed: int = 185
) -> dict[str, Any]:
    reviewed_per_day = max(cases_per_day * random_review_rate, 0.001)
    days = needed / reviewed_per_day
    return {
        "cases_needed": needed,
        "reviewed_per_day": reviewed_per_day,
        "expected_days": days,
    }


def classify_gap(signals: list[str]) -> str:
    joined = " ".join(signals).lower()
    for token, missing in PATTERNS:
        if token in joined:
            return missing
    return "perhaps nothing; it may be the limit of the task"


def merge_lessons(statements: list[str]) -> str:
    return " ".join(statements)
