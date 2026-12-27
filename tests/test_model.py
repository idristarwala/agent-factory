from __future__ import annotations

import pytest
from tests.conftest import define_domain

from agent_factory.errors import FactoryError
from agent_factory.metrics import (
    decision_would_change,
    estimate_quality,
    paired_gain_and_harm,
    score_answer,
)
from agent_factory.model import (
    Action,
    ActionState,
    AnswerKind,
    Case,
    CaseCondition,
    Configuration,
    Decision,
    Domain,
    Evidence,
    EvidenceStatus,
    Feedback,
    Gap,
    Lesson,
    LessonKind,
    LessonState,
    Proposal,
    Receipt,
    ReceiptOutcome,
    Reversibility,
    Sensitivity,
    Snapshot,
    collapse_missing,
    evidence_is_known,
)


def test_twelve_concepts_carry_required_fields(factory, owner):
    domain, config = define_domain(factory, owner)
    assert domain.goal and domain.case_definition and domain.allowed_answers
    assert domain.allowed_actions and domain.authorities and domain.risk
    assert domain.spending_limit and domain.h_max and domain.expert_time_limit
    case = factory.admit(domain.id, "parcel-1")
    assert case.id and case.members == ["parcel-1"]
    evidence = Evidence(
        id="ev1",
        case_id=case.id,
        name="weight",
        value=2,
        source="memory",
        observed_at="t",
        status=EvidenceStatus.PRESENT,
        sensitivity=Sensitivity.INTERNAL,
        provenance="memory",
    )
    snapshot = Snapshot(id="snap1", case_id=case.id, evidence_ids=["ev1"], created_at="t")
    proposal = Proposal(
        id="p1",
        case_id=case.id,
        snapshot_id=snapshot.id,
        configuration_id=config.id,
        answer_kind=AnswerKind.ANSWER,
        answer="complete",
        reasons=["weight present"],
        doubt=0.1,
        lesson_ids=[],
        cited_evidence=["ev1"],
        complete=True,
        truncated=False,
        created_at="t",
    )
    decision = Decision(
        id="d1",
        proposal_id=proposal.id,
        case_id=case.id,
        actor_id=owner.id,
        actor_kind="person",
        standing_permission_id=None,
        verdict="accept",
        comment="ok",
        decided_at="t",
    )
    feedback = Feedback(
        id="f1",
        speaker_id=owner.id,
        original_words="this looks complete",
        looking_at={"proposal_id": proposal.id},
        case_id=case.id,
        proposal_id=proposal.id,
        created_at="t",
    )
    lesson = Lesson(
        id="l1",
        domain_id=domain.id,
        statement="A parcel with weight and destination is complete",
        kind=LessonKind.JUDGMENT,
        scope={"kind": "parcel"},
        origin_feedback_id=feedback.id,
        authority="owner",
        state=LessonState.CAPTURED,
        evidence={},
        related_lesson_ids=[],
        created_at="t",
    )
    action = Action(
        id="a1",
        case_id=case.id,
        domain_id=domain.id,
        target="fake",
        content={"mark": "complete"},
        relied_on={"weight": 2},
        key="key-1",
        reversibility=Reversibility.RESTORED_EXACTLY,
        state=ActionState.PROPOSED,
        preview_id=None,
        authorization_id=None,
        standing_permission_id=None,
        lesson_ids=[],
        created_at="t",
    )
    receipt = Receipt(
        id="r1",
        action_id=action.id,
        outcome=ReceiptOutcome.CONFIRMED,
        proof="applied",
        recorded_at="t",
    )
    gap = Gap(
        id="g1",
        domain_id=domain.id,
        example_case_ids=[case.id],
        suspected_missing="destination source",
        created_at="t",
    )
    assert evidence.source and evidence.observed_at and evidence.status
    assert snapshot.evidence_ids
    assert config.goal and config.instructions and config.models is not None
    assert proposal.configuration_id == config.id
    assert decision.verdict and feedback.original_words
    assert lesson.kind and lesson.scope and lesson.state
    assert action.key and action.reversibility
    assert receipt.outcome and gap.example_case_ids
    assert isinstance(domain, Domain)
    assert isinstance(case, Case)
    assert isinstance(config, Configuration)


def test_evidence_states_stay_distinct():
    states = [
        EvidenceStatus.PRESENT,
        EvidenceStatus.ABSENT,
        EvidenceStatus.UNKNOWN,
        EvidenceStatus.FAILED,
    ]
    assert len({state.value for state in states}) == 4
    assert evidence_is_known(EvidenceStatus.PRESENT)
    for status in (EvidenceStatus.ABSENT, EvidenceStatus.UNKNOWN, EvidenceStatus.FAILED):
        assert not evidence_is_known(status)
        with pytest.raises(FactoryError):
            collapse_missing(status)
    with pytest.raises(FactoryError):
        Evidence(
            id="e",
            case_id="c",
            name="weight",
            value=0,
            source="s",
            observed_at="t",
            status=EvidenceStatus.FAILED,
            sensitivity=Sensitivity.INTERNAL,
            provenance="s",
        )


def test_snapshot_immutable_after_use(factory, owner):
    domain, _config = define_domain(factory, owner)
    case = factory.admit(domain.id, "parcel-1")
    snapshot = factory.observe(case.id, ["weight"])
    factory.propose(case.id)
    with pytest.raises(Exception, match="never changes after use"):
        factory.mutate_snapshot(snapshot.id, [])


def test_configuration_change_creates_new_version(factory, owner):
    domain, config = define_domain(factory, owner)
    lesson = factory.capture_lesson(
        domain_id=domain.id,
        statement="Weight is enough when destination is present",
        authority="owner",
        kind=LessonKind.POLICY,
    )
    lesson.evidence = {"configuration_id": config.id}
    factory._save("lesson", lesson)
    factory.prepare_activation(lesson.id, owner.id, LessonKind.POLICY)
    factory.preview_activation(
        lesson.id,
        settled={},
        candidate_runs={},
        baseline_scores={"c": [1.0]},
        candidate_scores={"c": [1.0]},
        identical_a={"c": [1.0]},
        identical_b={"c": [1.0]},
    )
    new_config = factory.activate_lesson(lesson.id, owner.id)
    assert new_config.id != config.id
    assert new_config.version == config.version + 1
    stored = factory.store.get("configuration", config.id)
    assert stored["version"] == config.version


def test_case_has_one_condition_and_reopen_keeps_history(factory, owner):
    domain, _config = define_domain(factory, owner)
    from tests.conftest import attach_source

    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    factory.observe(case.id)
    proposal = factory.propose(case.id)
    factory.check(proposal.id)
    decision = factory.decide(proposal.id, owner.id, "accept", "ok")
    case = factory._get_case(case.id)
    assert case.condition is CaseCondition.COMPLETED
    reopened = factory.reopen(case.id, "new evidence")
    assert reopened.condition is CaseCondition.IN_PROGRESS
    assert decision.id in reopened.history_decision_ids
    kept = factory.store.get("decision", decision.id)
    assert kept["verdict"] == "accept"


def test_quality_gain_harm_and_noise():
    cannot = score_answer(
        AnswerKind.CANNOT_ANSWER,
        None,
        "complete",
        cannot_answer_score=0.0,
        person_must_decide_score=1.0,
    )
    assert cannot.became_cannot_answer
    assert cannot.value == 0.0
    person = score_answer(
        AnswerKind.CANNOT_ANSWER,
        None,
        "person",
        cannot_answer_score=0.0,
        person_must_decide_score=1.0,
        correct_is_person=True,
    )
    assert person.value == 1.0
    quality = estimate_quality([1.0, 0.0, 1.0, 1.0])
    assert quality.n == 4
    assert quality.low <= quality.estimate <= quality.high
    baseline = {"a": [1.0, 1.0], "b": [1.0, 1.0], "c": [0.0, 0.0]}
    candidate = {"a": [1.0, 1.0], "b": [0.0, 0.0], "c": [1.0, 1.0]}
    identical_a = {"a": [1.0, 0.0], "b": [1.0, 1.0], "c": [0.0, 0.0]}
    identical_b = {"a": [0.0, 1.0], "b": [1.0, 1.0], "c": [0.0, 0.0]}
    paired = paired_gain_and_harm(baseline, candidate, identical_a, identical_b)
    assert paired.harm.estimate == pytest.approx(1.0 / 3.0)
    assert paired.delta.estimate == pytest.approx(0.0)
    assert paired.noise_harm.n == 3
    assert decision_would_change(["x", "x", "x", "y", "y"], "y", 5)
    assert not decision_would_change(["y", "y", "y", "x", "x"], "y", 5)
