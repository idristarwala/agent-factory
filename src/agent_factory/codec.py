"""Serialize domain records to and from store documents."""

from __future__ import annotations

from enum import Enum, StrEnum
from typing import Any, TypeVar

from agent_factory.model import (
    Action,
    ActionState,
    AnswerKind,
    Authorization,
    Case,
    CaseCondition,
    CheckFinding,
    CheckResult,
    Configuration,
    Decision,
    Domain,
    Evidence,
    EvidenceStatus,
    Feedback,
    FeedbackOutcome,
    Gap,
    Lesson,
    LessonKind,
    LessonState,
    Person,
    Preview,
    Proposal,
    Receipt,
    ReceiptOutcome,
    Reversibility,
    Sensitivity,
    Snapshot,
    StandingPermission,
    WorkItem,
)

T = TypeVar("T")

ENUMS: dict[str, type[Enum]] = {
    "EvidenceStatus": EvidenceStatus,
    "CaseCondition": CaseCondition,
    "LessonKind": LessonKind,
    "LessonState": LessonState,
    "Reversibility": Reversibility,
    "ActionState": ActionState,
    "ReceiptOutcome": ReceiptOutcome,
    "CheckFinding": CheckFinding,
    "Sensitivity": Sensitivity,
    "FeedbackOutcome": FeedbackOutcome,
    "AnswerKind": AnswerKind,
}


def dump(obj: Any) -> dict[str, Any]:
    data: dict[str, Any] = {}
    for key, value in obj.__dict__.items():
        if isinstance(value, StrEnum):
            data[key] = value.value
        else:
            data[key] = value
    return data


def _enum(enum_cls: type[Enum], value: Any) -> Any:
    if value is None:
        return None
    if isinstance(value, enum_cls):
        return value
    return enum_cls(value)


def load_person(data: dict[str, Any]) -> Person:
    return Person(**data)


def load_domain(data: dict[str, Any]) -> Domain:
    return Domain(**data)


def load_case(data: dict[str, Any]) -> Case:
    payload = dict(data)
    payload["condition"] = _enum(CaseCondition, payload["condition"])
    return Case(**payload)


def load_evidence(data: dict[str, Any]) -> Evidence:
    payload = dict(data)
    payload["status"] = _enum(EvidenceStatus, payload["status"])
    payload["sensitivity"] = _enum(Sensitivity, payload["sensitivity"])
    return Evidence(**payload)


def load_snapshot(data: dict[str, Any]) -> Snapshot:
    return Snapshot(**data)


def load_configuration(data: dict[str, Any]) -> Configuration:
    return Configuration(**data)


def load_proposal(data: dict[str, Any]) -> Proposal:
    payload = dict(data)
    payload["answer_kind"] = _enum(AnswerKind, payload["answer_kind"])
    return Proposal(**payload)


def load_check(data: dict[str, Any]) -> CheckResult:
    payload = dict(data)
    payload["finding"] = _enum(CheckFinding, payload["finding"])
    return CheckResult(**payload)


def load_decision(data: dict[str, Any]) -> Decision:
    return Decision(**data)


def load_feedback(data: dict[str, Any]) -> Feedback:
    payload = dict(data)
    payload["outcome"] = _enum(FeedbackOutcome, payload.get("outcome"))
    return Feedback(**payload)


def load_lesson(data: dict[str, Any]) -> Lesson:
    payload = dict(data)
    payload["kind"] = _enum(LessonKind, payload.get("kind"))
    payload["state"] = _enum(LessonState, payload["state"])
    payload.setdefault("owner", payload.get("authority") or "")
    payload.setdefault("effect", {})
    payload.setdefault("trial_case_ids", [])
    payload.setdefault("origin_case_id", None)
    payload.setdefault("learned", payload.get("state") == "active")
    payload.setdefault("understood_by", None)
    payload.setdefault("policy_confirmed_by", None)
    payload.setdefault("family_id", None)
    return Lesson(**payload)


def load_action(data: dict[str, Any]) -> Action:
    payload = dict(data)
    payload["reversibility"] = _enum(Reversibility, payload["reversibility"])
    payload["state"] = _enum(ActionState, payload["state"])
    return Action(**payload)


def load_preview(data: dict[str, Any]) -> Preview:
    payload = dict(data)
    payload["reversibility"] = _enum(Reversibility, payload["reversibility"])
    return Preview(**payload)


def load_authorization(data: dict[str, Any]) -> Authorization:
    return Authorization(**data)


def load_receipt(data: dict[str, Any]) -> Receipt:
    payload = dict(data)
    payload["outcome"] = _enum(ReceiptOutcome, payload["outcome"])
    return Receipt(**payload)


def load_gap(data: dict[str, Any]) -> Gap:
    return Gap(**data)


def load_permission(data: dict[str, Any]) -> StandingPermission:
    return StandingPermission(**data)


def load_work(data: dict[str, Any]) -> WorkItem:
    return WorkItem(**data)
