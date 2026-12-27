from __future__ import annotations

import threading

import pytest
from tests.conftest import attach_source, define_domain

from agent_factory.clock import FrozenClock
from agent_factory.errors import Conflict, Refused
from agent_factory.factory import Factory
from agent_factory.model import CaseCondition


def _ready(factory, owner):
    domain, config = define_domain(factory, owner)
    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    factory.observe(case.id)
    proposal = factory.propose(case.id)
    factory.check(proposal.id)
    return domain, config, case, proposal


def test_decide_refuses_stale_snapshot_and_missing_authority(factory, owner, outsider):
    domain, _config, case, proposal = _ready(factory, owner)
    factory.register_person(outsider)
    with pytest.raises(Refused, match="lacks authority"):
        factory.decide(proposal.id, outsider.id, "accept")
    factory.observe(case.id)
    with pytest.raises(Refused, match="out of date"):
        factory.decide(proposal.id, owner.id, "accept")


def test_concurrent_decide_keeps_one_decision(tmp_path, owner):
    db = tmp_path / "decide.db"
    setup = Factory(db, clock=FrozenClock())
    setup.register_person(owner)
    domain, _config, _case, proposal = _ready(setup, owner)
    setup.close()
    wins: list[str] = []
    losses: list[str] = []

    def worker(name: str) -> None:
        local = Factory(db, clock=FrozenClock())
        local.register_person(owner)
        try:
            decision = local.decide(proposal.id, owner.id, "accept", name)
            wins.append(decision.id)
        except (Conflict, Refused) as exc:
            losses.append(str(exc))
        finally:
            local.close()

    threads = [threading.Thread(target=worker, args=(f"p{i}",)) for i in range(6)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    assert len(wins) == 1
    assert losses


def test_standing_permission_limits_and_withdrawal(factory, owner, clock):
    domain, config, case, proposal = _ready(factory, owner)
    ends = "2026-12-31T00:00:00+00:00"
    permission = factory.grant_standing(
        grantor_id=owner.id,
        domain_id=domain.id,
        case_kind=case.kind,
        action="decide",
        configuration_min=config.version,
        configuration_max=config.version,
        max_amount=10,
        ends_at=ends,
        error_limit=0.5,
    )
    decision = factory.decide(
        proposal.id,
        owner.id,
        "accept",
        standing_permission_id=permission.id,
    )
    assert decision.standing_permission_id == permission.id
    with pytest.raises(Refused, match="never widens"):
        factory.widen_standing(permission.id, max_amount=100)
    factory.record_permission_error(permission.id)
    factory.record_permission_error(permission.id)
    stored = factory._get_permission(permission.id)
    stored.uses = 2
    stored.errors = 2
    factory._save("permission", stored)
    narrowed = factory.record_permission_error(permission.id)
    assert narrowed.active is False
    permission2 = factory.grant_standing(
        grantor_id=owner.id,
        domain_id=domain.id,
        case_kind=case.kind,
        action="act",
        configuration_min=1,
        configuration_max=9,
        max_amount=10,
        ends_at=ends,
        error_limit=0.5,
    )
    from agent_factory.model import Reversibility
    from agent_factory.targets import FakeTarget

    factory.register_target("fake", FakeTarget())
    action, preview = factory.preview(
        case.id,
        target_name="fake",
        content={"mark": "complete"},
        relied_on={},
        reversibility=Reversibility.RESTORED_EXACTLY,
    )
    factory.authorize(preview.id, owner.id, standing_permission_id=permission2.id)
    factory.withdraw_standing(permission2.id)
    action = factory._get_action(action.id)
    assert action.state.value == "void"


def test_people_prevail_and_lifecycle(factory, owner):
    _domain, _config, case, proposal = _ready(factory, owner)
    decision = factory.decide(proposal.id, owner.id, "accept", "keep")
    factory.contradict_with_evidence(case.id, "new fact")
    kept = factory.store.get("decision", decision.id)
    assert kept["reopened"] is True
    assert kept["verdict"] == "accept"
    case = factory._get_case(case.id)
    assert case.condition is CaseCondition.IN_PROGRESS


def test_freedom_needs_random_review(factory, owner):
    domain, config, case, _proposal = _ready(factory, owner)
    permission = factory.grant_standing(
        grantor_id=owner.id,
        domain_id=domain.id,
        case_kind=case.kind,
        action="decide",
        configuration_min=config.version,
        configuration_max=config.version,
        max_amount=1,
        ends_at="2026-12-31T00:00:00+00:00",
        error_limit=0.2,
    )
    with pytest.raises(Refused, match="random review"):
        factory.extend_freedom(permission.id, owner.id)
