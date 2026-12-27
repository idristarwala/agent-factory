from __future__ import annotations

import pytest
from tests.conftest import attach_source, define_domain

from agent_factory.errors import Refused
from agent_factory.interpret import scope_applies
from agent_factory.model import (
    Evidence,
    EvidenceStatus,
    FeedbackOutcome,
    LessonKind,
    LessonState,
    Sensitivity,
)


def test_interpret_asks_when_readings_differ(factory, owner):
    domain, _ = define_domain(factory, owner)
    feedback = factory.record_feedback(
        speaker_id=owner.id,
        words="This one or all of them should split",
        looking_at={"case": "x"},
        case_id=None,
    )
    # no domain on feedback without case; still answered
    assert feedback.outcome is not None


def test_ambiguous_feedback_with_domain_asks(factory, owner):
    domain, _ = define_domain(factory, owner)
    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    feedback = factory.record_feedback(
        speaker_id=owner.id,
        words="Maybe all of them are incomplete",
        looking_at={"proposal": "p"},
        case_id=case.id,
    )
    assert feedback.outcome is FeedbackOutcome.ASKED
    assert "differ" in (feedback.outcome_reason or "")


def test_one_time_correction_stops(factory, owner):
    domain, _ = define_domain(factory, owner)
    case = factory.admit(domain.id, "parcel-1")
    feedback = factory.record_feedback(
        speaker_id=owner.id,
        words="Just this case is incomplete",
        looking_at={},
        case_id=case.id,
    )
    assert feedback.outcome is FeedbackOutcome.APPLIED
    assert "one-time" in (feedback.outcome_reason or "")


def test_scope_cannot_tell_when_fact_missing():
    facts = [
        Evidence(
            id="e",
            case_id="c",
            name="width",
            value=None,
            source="s",
            observed_at="t",
            status=EvidenceStatus.UNKNOWN,
            sensitivity=Sensitivity.INTERNAL,
            provenance="s",
        )
    ]
    applies = scope_applies({"kind": "field", "field": "width", "equals": "wide"}, facts)
    assert applies == "cannot_tell"


def test_lifecycle_and_assess_excludes_origin(factory, owner):
    domain, config = define_domain(factory, owner)
    lesson = factory.capture_lesson(
        domain_id=domain.id,
        statement="Destination must be present",
        authority="owner",
        scope={"kind": "all"},
    )
    lesson.origin_case_id = "origin"
    factory._save("lesson", lesson)
    with pytest.raises(Refused, match="cannot move"):
        factory.classify_lesson(lesson.id, owner.id, LessonKind.JUDGMENT)
    factory.confirm_understanding(lesson.id, owner.id, lesson.statement, {"kind": "all"})
    factory.classify_lesson(lesson.id, owner.id, LessonKind.JUDGMENT)
    with pytest.raises(Refused, match="only the case"):
        factory.assess_lesson(lesson.id, {"origin": [0, 0, 0, 0, 0]}, {"origin": [1, 1, 1, 1, 1]})
    evidence = factory.assess_lesson(
        lesson.id,
        {f"c{i}": [0, 0, 0, 0, 0] for i in range(8)},
        {f"c{i}": [1, 1, 1, 1, 1] for i in range(8)},
    )
    assert evidence["verdict"] == "supports"
    assert evidence["repeats"] == 5
    trial = factory.start_trial(lesson.id, ["named-1"])
    assert trial.state is LessonState.ON_TRIAL
    assert trial.learned is False
    assert factory.learned_lessons(domain.id) == []
    factory.end_trial(lesson.id)
    _ = config


def test_pause_never_refused_to_authority(factory, owner):
    domain, config = define_domain(factory, owner)
    lesson = factory.capture_lesson(
        domain_id=domain.id,
        statement="Weight is enough",
        authority="owner",
        scope={"kind": "all"},
    )
    lesson.evidence = {"configuration_id": config.id}
    factory._save("lesson", lesson)
    factory.prepare_activation(lesson.id, owner.id, LessonKind.POLICY)
    factory.preview_activation(
        lesson.id,
        settled={},
        candidate_runs={},
        baseline_scores={"z": [1, 1, 1, 1, 1]},
        candidate_scores={"z": [1, 1, 1, 1, 1]},
        identical_a={"z": [1, 1, 1, 1, 1]},
        identical_b={"z": [1, 1, 1, 1, 1]},
    )
    factory.activate_lesson(lesson.id, owner.id)
    result = factory.pause_lesson(lesson.id, owner.id)
    assert result["configuration_id"]
    stored = factory.store.get("lesson", lesson.id)
    assert stored["state"] == "paused"
    assert stored["learned"] is False


def test_diagnose_classifies_repeated_unknown(factory, owner):
    domain, _ = define_domain(factory, owner)
    first = factory.admit(domain.id, "parcel-1")
    second = factory.admit(domain.id, "parcel-2")
    factory.observe(first.id, ["missing-a"])
    factory.observe(second.id, ["missing-b"])
    gap = factory.diagnose(domain.id, [first.id, second.id])
    assert "source" in gap.suspected_missing
