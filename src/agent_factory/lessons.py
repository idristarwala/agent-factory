"""Lesson lifecycle, conflicts, and settlement order."""

from __future__ import annotations

from typing import Any

from agent_factory.errors import Refused
from agent_factory.interpret import scope_applies
from agent_factory.model import Evidence, Lesson, LessonState

ALLOWED: dict[LessonState, set[LessonState]] = {
    LessonState.CAPTURED: {LessonState.UNDERSTOOD, LessonState.CLOSED},
    LessonState.UNDERSTOOD: {LessonState.UNDER_ASSESSMENT, LessonState.CLOSED},
    LessonState.UNDER_ASSESSMENT: {
        LessonState.ACTIVE,
        LessonState.ON_TRIAL,
        LessonState.HELD,
        LessonState.CLOSED,
    },
    LessonState.ON_TRIAL: {LessonState.UNDER_ASSESSMENT, LessonState.CLOSED},
    LessonState.HELD: {LessonState.UNDER_ASSESSMENT, LessonState.CLOSED},
    LessonState.ACTIVE: {LessonState.PAUSED, LessonState.CLOSED},
    LessonState.PAUSED: {LessonState.ACTIVE, LessonState.CLOSED},
    LessonState.CLOSED: set(),
}

SETTLEMENT_ORDER = [
    "higher authority wins",
    "more specific scope wins",
    "ask the people who own the lessons",
]

AUTHORITY_RANK = {"owner": 3, "policy": 3, "clerk": 1, "expert": 2}


def transition(lesson: Lesson, target: LessonState) -> Lesson:
    if target not in ALLOWED[lesson.state]:
        raise Refused(f"lesson cannot move from {lesson.state.value} to {target.value}")
    lesson.state = target
    lesson.learned = target is LessonState.ACTIVE
    if target is LessonState.ON_TRIAL:
        lesson.learned = False
    return lesson


def scopes_overlap(left: dict[str, Any], right: dict[str, Any]) -> bool:
    if left.get("kind") in {"all", "domain"} or right.get("kind") in {"all", "domain"}:
        return True
    if left.get("kind") == "case" or right.get("kind") == "case":
        return left.get("case_id") == right.get("case_id") or "all" in {
            left.get("kind"),
            right.get("kind"),
        }
    return left.get("field") == right.get("field") and (
        left.get("equals") == right.get("equals")
        or left.get("equals") is None
        or right.get("equals") is None
    )


def effects_conflict(left: dict[str, Any], right: dict[str, Any]) -> bool:
    if not left or not right:
        return False
    if "answer" in left and "answer" in right:
        return bool(left["answer"] != right["answer"])
    return False


def find_conflicts(candidate: Lesson, active: list[Lesson]) -> list[Lesson]:
    found = []
    for other in active:
        if other.id == candidate.id:
            continue
        if scopes_overlap(candidate.scope, other.scope) and effects_conflict(
            candidate.effect, other.effect
        ):
            found.append(other)
    return found


def run_conflict_on_facts(left: Lesson, right: Lesson, facts: list[Evidence]) -> bool:
    left_apply = scope_applies(left.scope, facts)
    right_apply = scope_applies(right.scope, facts)
    if left_apply == "applies" and right_apply == "applies":
        return effects_conflict(left.effect, right.effect)
    return False


def settle(left: Lesson, right: Lesson) -> dict[str, Any]:
    left_rank = AUTHORITY_RANK.get(left.authority, 0)
    right_rank = AUTHORITY_RANK.get(right.authority, 0)
    if left_rank != right_rank:
        winner = left if left_rank > right_rank else right
        return {
            "rule": SETTLEMENT_ORDER[0],
            "winner": winner.id,
            "ask_people": False,
        }
    left_specific = left.scope.get("kind") not in {"all", "domain"}
    right_specific = right.scope.get("kind") not in {"all", "domain"}
    if left_specific != right_specific:
        winner = left if left_specific else right
        return {
            "rule": SETTLEMENT_ORDER[1],
            "winner": winner.id,
            "ask_people": False,
        }
    return {
        "rule": SETTLEMENT_ORDER[2],
        "winner": None,
        "ask_people": True,
        "reason": "equal authorities disagree; people must settle it",
    }


def specificity(scope: dict[str, Any]) -> int:
    kind = scope.get("kind")
    if kind == "case":
        return 3
    if kind == "field":
        return 2
    return 1
