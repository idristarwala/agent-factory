"""System-model concepts. Names follow the paper; information is what matters."""

from __future__ import annotations

from dataclasses import asdict, dataclass, field
from enum import StrEnum
from typing import Any

from agent_factory.errors import FactoryError


class EvidenceStatus(StrEnum):
    PRESENT = "present"
    ABSENT = "absent"
    UNKNOWN = "unknown"
    FAILED = "failed"


class CaseCondition(StrEnum):
    IN_PROGRESS = "in_progress"
    WAITING_FOR_PERSON = "waiting_for_person"
    WAITING_FOR_OUTSIDE = "waiting_for_outside"
    COMPLETED = "completed"
    FAILED = "failed"
    CANCELLED = "cancelled"


OPEN_CONDITIONS = {
    CaseCondition.IN_PROGRESS,
    CaseCondition.WAITING_FOR_PERSON,
    CaseCondition.WAITING_FOR_OUTSIDE,
}

WAITING_CONDITIONS = {
    CaseCondition.WAITING_FOR_PERSON,
    CaseCondition.WAITING_FOR_OUTSIDE,
}


class LessonKind(StrEnum):
    POLICY = "policy"
    JUDGMENT = "judgment"


class LessonState(StrEnum):
    CAPTURED = "captured"
    UNDERSTOOD = "understood"
    UNDER_ASSESSMENT = "under_assessment"
    ON_TRIAL = "on_trial"
    HELD = "held"
    ACTIVE = "active"
    PAUSED = "paused"
    CLOSED = "closed"


class Reversibility(StrEnum):
    RESTORED_EXACTLY = "restored_exactly"
    OFFSET_ONLY = "offset_only"
    IRREVERSIBLE = "irreversible"


class ActionState(StrEnum):
    PROPOSED = "proposed"
    AUTHORIZED = "authorized"
    VOID = "void"
    SENT = "sent"
    CONFIRMED = "confirmed"
    DID_NOT_HAPPEN = "did_not_happen"
    UNKNOWN = "unknown"
    UNDONE = "undone"


class ReceiptOutcome(StrEnum):
    CONFIRMED = "confirmed"
    DID_NOT_HAPPEN = "did_not_happen"
    UNKNOWN = "unknown"


class CheckFinding(StrEnum):
    PASSED = "passed"
    FAILED = "failed"
    COULD_NOT_TELL = "could_not_tell"


class Sensitivity(StrEnum):
    PUBLIC = "public"
    INTERNAL = "internal"
    PRIVATE = "private"
    SECRET = "secret"


class FeedbackOutcome(StrEnum):
    APPLIED = "applied"
    ASKED = "asked"
    HELD = "held"
    DECLINED = "declined"


class AnswerKind(StrEnum):
    ANSWER = "answer"
    CANNOT_ANSWER = "cannot_answer"


def evidence_is_known(status: EvidenceStatus) -> bool:
    """True only when the source supplied a value. Never treat missing as known."""
    return status is EvidenceStatus.PRESENT


def collapse_missing(status: EvidenceStatus) -> EvidenceStatus:
    """Forbidden helper used only in tests to show collapse is rejected."""
    raise FactoryError(
        f"evidence state {status.value} must stay distinct; missing knowledge is not knowledge"
    )


@dataclass
class Person:
    id: str
    name: str
    authorities: list[str]
    domain_ids: list[str] = field(default_factory=list)


@dataclass
class Domain:
    id: str
    goal: str
    case_definition: str
    allowed_answers: list[str]
    allowed_actions: list[str]
    authorities: dict[str, list[str]]
    risk: str
    spending_limit: float
    h_max: float
    expert_time_limit: float
    cannot_answer_score: float
    person_must_decide_score: float
    pack_id: str
    pack_version: str
    current_configuration_id: str | None = None
    max_attempts: int = 3
    decision_change_runs: int = 5
    random_review_rate: float = 0.2
    require_target_state_for_preview: bool = True
    high_risk_requires_two_people: bool = False
    words: dict[str, str] = field(default_factory=dict)
    examples: list[dict[str, Any]] = field(default_factory=list)
    sources: list[dict[str, Any]] = field(default_factory=list)
    checks: list[dict[str, Any]] = field(default_factory=list)
    unit_costs: dict[str, float] = field(default_factory=lambda: {"propose": 1.0, "check": 0.1})
    hourly_review_cost: float = 60.0
    disabled: bool = False


@dataclass
class Case:
    id: str
    domain_id: str
    kind: str
    members: list[str]
    condition: CaseCondition
    evidence_version: str | None
    snapshot_id: str | None
    proposal_id: str | None
    decision_id: str | None
    attempts: int
    failure_reason: str | None
    configuration_id: str | None
    created_at: str
    updated_at: str
    review_route: str | None = None
    history_decision_ids: list[str] = field(default_factory=list)


@dataclass
class Evidence:
    id: str
    case_id: str
    name: str
    value: Any
    source: str
    observed_at: str
    status: EvidenceStatus
    sensitivity: Sensitivity
    provenance: str
    copied_from: str | None = None

    def __post_init__(self) -> None:
        if self.status is EvidenceStatus.PRESENT and self.value is None:
            raise FactoryError("present evidence must carry a value")
        if self.status is not EvidenceStatus.PRESENT and self.value is not None:
            raise FactoryError(f"{self.status.value} evidence must not carry a substituted value")


@dataclass
class Snapshot:
    id: str
    case_id: str
    evidence_ids: list[str]
    created_at: str
    frozen: bool = False
    used_by_proposal_id: str | None = None


@dataclass
class Configuration:
    id: str
    domain_id: str
    version: int
    goal: str
    instructions: str
    models: dict[str, Any]
    tools: list[str]
    checks: list[str]
    team: list[str]
    active_lesson_ids: list[str]
    pack_id: str
    pack_version: str
    created_at: str
    parent_id: str | None = None
    evidence_stale: bool = False


@dataclass
class Proposal:
    id: str
    case_id: str
    snapshot_id: str
    configuration_id: str
    answer_kind: AnswerKind
    answer: Any
    reasons: list[str]
    doubt: float
    lesson_ids: list[str]
    cited_evidence: list[str]
    complete: bool
    truncated: bool
    created_at: str
    cannot_answer_reason: str | None = None
    flagged: bool = False
    flag_reason: str | None = None


@dataclass
class CheckResult:
    id: str
    proposal_id: str
    check_name: str
    finding: CheckFinding
    detail: str
    ran: bool
    created_at: str


@dataclass
class Decision:
    id: str
    proposal_id: str
    case_id: str
    actor_id: str
    actor_kind: str
    standing_permission_id: str | None
    verdict: str
    comment: str
    decided_at: str
    reopened: bool = False
    replaced_by: str | None = None


@dataclass
class Feedback:
    id: str
    speaker_id: str
    original_words: str
    looking_at: dict[str, Any]
    case_id: str | None
    proposal_id: str | None
    created_at: str
    outcome: FeedbackOutcome | None = None
    outcome_reason: str | None = None


@dataclass
class Lesson:
    id: str
    domain_id: str
    statement: str
    kind: LessonKind | None
    scope: dict[str, Any]
    origin_feedback_id: str | None
    authority: str
    state: LessonState
    evidence: dict[str, Any]
    related_lesson_ids: list[str]
    created_at: str
    provenance: str = "person"
    untrusted_source: bool = False
    configuration_id: str | None = None
    owner: str = ""
    effect: dict[str, Any] = field(default_factory=dict)
    trial_case_ids: list[str] = field(default_factory=list)
    origin_case_id: str | None = None
    learned: bool = False
    understood_by: str | None = None
    policy_confirmed_by: str | None = None
    family_id: str | None = None


@dataclass
class Action:
    id: str
    case_id: str
    domain_id: str
    target: str
    content: dict[str, Any]
    relied_on: dict[str, Any]
    key: str
    reversibility: Reversibility
    state: ActionState
    preview_id: str | None
    authorization_id: str | None
    standing_permission_id: str | None
    lesson_ids: list[str]
    created_at: str
    flagged: bool = False
    flag_reason: str | None = None
    undo_of: str | None = None
    sent_at: str | None = None


@dataclass
class Preview:
    id: str
    action_id: str
    exact_content: dict[str, Any]
    reach: str
    reversibility: Reversibility
    target_can_enforce_conditions: bool
    warning: str | None
    created_at: str
    content_hash: str


@dataclass
class Authorization:
    id: str
    action_id: str
    preview_id: str
    content_hash: str
    actor_id: str
    standing_permission_id: str | None
    expires_at: str
    used: bool
    void: bool
    created_at: str
    void_reason: str | None = None


@dataclass
class Receipt:
    id: str
    action_id: str
    outcome: ReceiptOutcome
    proof: str
    recorded_at: str
    correction_of: str | None = None


@dataclass
class Gap:
    id: str
    domain_id: str
    example_case_ids: list[str]
    suspected_missing: str
    created_at: str


@dataclass
class StandingPermission:
    id: str
    domain_id: str
    grantor_id: str
    case_kind: str
    action: str
    configuration_min: int
    configuration_max: int
    max_amount: float
    ends_at: str
    error_limit: float
    active: bool
    created_at: str
    withdrawn: bool = False
    narrowed: bool = False
    uses: int = 0
    errors: int = 0


@dataclass
class WorkItem:
    id: str
    case_id: str
    kind: str
    status: str
    fencing_token: str | None
    worker_id: str | None
    lease_until: str | None
    attempts: int
    next_attempt_at: str | None
    created_at: str


def to_dict(obj: Any) -> dict[str, Any]:
    data = asdict(obj)
    for key, value in list(data.items()):
        if isinstance(value, StrEnum):
            data[key] = value.value
    return data
