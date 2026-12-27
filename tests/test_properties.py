"""Phase 1 coverage of the paper's property situations. Phase 2 adds the external harness."""

from __future__ import annotations

import threading

import pytest
from tests.conftest import attach_source, define_domain

from agent_factory.clock import FrozenClock
from agent_factory.errors import Refused
from agent_factory.factory import Factory
from agent_factory.model import LessonKind, Reversibility
from agent_factory.targets import FakeTarget


def test_property_1_no_send_without_authorization(factory, owner):
    domain, _ = define_domain(factory, owner)
    case = factory.admit(domain.id, "parcel-1")
    fake = FakeTarget()
    factory.register_target("fake", fake)
    action, preview = factory.preview(
        case.id,
        target_name="fake",
        content={"mark": "complete"},
        relied_on={},
        reversibility=Reversibility.RESTORED_EXACTLY,
    )
    with pytest.raises(Refused):
        factory.execute(action.id)
    auth = factory.authorize(preview.id, owner.id, hours=0)
    factory.clock.advance(1)
    with pytest.raises(Refused, match="expired"):
        factory.execute(action.id)
    assert fake.effects == 0
    assert auth.id


def test_property_20_proposal_pins_one_configuration(factory, owner):
    domain, config = define_domain(factory, owner)
    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    factory.observe(case.id)
    proposal = factory.propose(case.id, configuration_id=config.id)
    lesson = factory.capture_lesson(
        domain_id=domain.id,
        statement="A later lesson",
        authority="owner",
    )
    lesson.evidence = {"configuration_id": config.id}
    factory._save("lesson", lesson)
    factory.prepare_activation(lesson.id, owner.id, LessonKind.JUDGMENT)
    factory.preview_activation(
        lesson.id,
        settled={},
        candidate_runs={},
        baseline_scores={"z": [1]},
        candidate_scores={"z": [1]},
        identical_a={"z": [1]},
        identical_b={"z": [1]},
    )
    factory.activate_lesson(lesson.id, owner.id)
    stored = factory._get_proposal(proposal.id)
    assert stored.configuration_id == config.id


def test_property_13_counts_survive_worker_stops(tmp_path, owner):
    db = tmp_path / "p8.db"
    factory = Factory(db, clock=FrozenClock())
    factory.register_person(owner)
    domain, _ = define_domain(factory, owner)
    ids = [factory.admit(domain.id, f"parcel-{i}").id for i in range(20)]
    factory.close()

    def stop_and_count() -> None:
        local = Factory(db, clock=FrozenClock())
        local.case_counts(domain.id)
        local.close()

    threads = [threading.Thread(target=stop_and_count) for _ in range(5)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    check = Factory(db, clock=FrozenClock())
    counts = check.case_counts(domain.id)
    assert counts["admitted"] == 20
    assert counts["holds"] == 1
    assert len(ids) == 20
    check.close()


def test_evidence_rule_after_configuration_change(factory, owner):
    domain, config = define_domain(factory, owner)
    lesson = factory.capture_lesson(
        domain_id=domain.id,
        statement="Scoped statement",
        authority="owner",
    )
    lesson.evidence = {"configuration_id": config.id}
    factory._save("lesson", lesson)
    assert factory.evidence_still_counts(lesson.id, config.id)
    assert not factory.evidence_still_counts(lesson.id, "cfg_other")
