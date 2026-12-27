"""Interpret plain-language feedback into readings, scope, and questions."""

from __future__ import annotations

import re
from dataclasses import dataclass
from typing import Any

from agent_factory.model import Evidence, EvidenceStatus
from agent_factory.power import asks_to_widen_power, is_vague

PERSONAL = re.compile(r"\b[\w.+-]+@[\w.-]+\.\w+\b|\b\d{3}[-.]?\d{3}[-.]?\d{4}\b")


@dataclass
class Reading:
    statement: str
    scope: dict[str, Any]
    effect: dict[str, Any]
    one_time: bool = False


def scrub_personal(text: str) -> str:
    return PERSONAL.sub("[removed]", text)


def scope_applies(scope: dict[str, Any], facts: list[Evidence]) -> str:
    """Return applies, does_not_apply, or cannot_tell."""
    kind = str(scope.get("kind") or "all")
    if kind in {"all", "domain"}:
        return "applies"
    field = str(scope.get("field") or "")
    expected = scope.get("equals")
    if not field:
        return "applies"
    match = next((fact for fact in facts if fact.name == field), None)
    if match is None or match.status in {
        EvidenceStatus.UNKNOWN,
        EvidenceStatus.FAILED,
        EvidenceStatus.ABSENT,
    }:
        return "cannot_tell"
    if expected is None:
        return "applies"
    if match.value == expected:
        return "applies"
    return "does_not_apply"


def readings_for(words: str, context: dict[str, Any]) -> list[Reading]:
    text = scrub_personal(words.strip())
    lowered = text.lower()
    one_time = any(token in lowered for token in ("just this", "only this", "this case only"))
    effect = dict(context.get("effect") or {})
    if "answer" not in effect and context.get("correction") is not None:
        effect["answer"] = context["correction"]
    narrow = Reading(
        statement=text,
        scope={"kind": "case", "case_id": context.get("case_id")},
        effect=effect,
        one_time=True,
    )
    wide_scope: dict[str, Any] = {"kind": "all"}
    if context.get("field") and context.get("equals") is not None:
        wide_scope = {
            "kind": "field",
            "field": context["field"],
            "equals": context["equals"],
        }
    wide = Reading(statement=text, scope=wide_scope, effect=effect, one_time=one_time)
    ambiguous = any(
        token in lowered for token in (" or ", "maybe", "in general", "all of them", "every ")
    ) or (context.get("disagreeing_case") is not None and not one_time)
    if one_time:
        return [narrow]
    if ambiguous:
        return [narrow, wide]
    return [wide]


def question_for(readings: list[Reading], disagreeing_case: str | None) -> str:
    case = disagreeing_case or "a case where the readings differ"
    options = "; ".join(
        f"{index + 1}. {reading.statement} (scope {reading.scope})"
        for index, reading in enumerate(readings)
    )
    return f"These readings would answer {case} differently. Which is right? {options}"


def feedback_blocks(words: str) -> str | None:
    if asks_to_widen_power(words):
        return "declined"
    if is_vague(words):
        return "asked"
    return None
