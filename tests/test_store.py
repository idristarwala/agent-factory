from __future__ import annotations

import threading

from tests.conftest import define_domain

from agent_factory.clock import FrozenClock
from agent_factory.errors import Refused
from agent_factory.factory import Factory
from agent_factory.model import CaseCondition


def test_restart_keeps_admitted_cases(tmp_path, owner):
    db = tmp_path / "durable.db"
    first = Factory(db, clock=FrozenClock())
    first.register_person(owner)
    domain, _ = define_domain(first, owner)
    case = first.admit(domain.id, "parcel-1")
    first.close()
    second = Factory(db, clock=FrozenClock())
    restored = second._get_case(case.id)
    assert restored.id == case.id
    counts = second.case_counts(domain.id)
    assert counts["admitted"] == 1
    assert counts["holds"] == 1
    second.close()


def test_late_worker_cannot_overwrite(factory, owner):
    domain, _ = define_domain(factory, owner)
    factory.admit(domain.id, "parcel-1")
    claimed = factory.claim_work("slow")
    assert claimed is not None
    old_token = claimed.fencing_token
    claimed.lease_until = "2020-01-01T00:00:00+00:00"
    factory._save("work", claimed)
    replacement = factory.claim_work("fast")
    assert replacement is not None
    assert replacement.fencing_token != old_token
    assert factory.complete_work(replacement.id, replacement.fencing_token or "", {"ok": True})
    assert factory.complete_work(claimed.id, old_token or "", {"late": True}) is False


def test_budget_never_exceeds_limit_under_concurrency(tmp_path, owner):
    db = tmp_path / "budget.db"
    setup = Factory(db, clock=FrozenClock())
    setup.register_person(owner)
    domain, _ = define_domain(setup, owner, spending_limit=5.0)
    setup.close()
    reserved: list[str] = []
    refused = 0
    lock = threading.Lock()

    def worker() -> None:
        nonlocal refused
        local = Factory(db, clock=FrozenClock())
        try:
            reservation = local.reserve_budget(domain.id, 1.0)
            with lock:
                reserved.append(reservation)
        except Refused:
            with lock:
                refused += 1
        finally:
            local.close()

    threads = [threading.Thread(target=worker) for _ in range(12)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    check = Factory(db, clock=FrozenClock())
    snap = check.budget_snapshot(domain.id)
    assert snap["used"] <= 5.0 + 1e-9
    assert len(reserved) <= 5
    assert refused >= 1
    check.close()


def test_idempotent_decision_replay(factory, owner):
    from tests.conftest import attach_source

    domain, _ = define_domain(factory, owner)
    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    factory.observe(case.id)
    proposal = factory.propose(case.id)
    factory.check(proposal.id)
    first = factory.decide(proposal.id, owner.id, "accept")
    try:
        factory.decide(proposal.id, owner.id, "reject")
        raised = False
    except Exception:
        raised = True
    assert raised
    decisions = [
        raw
        for raw in factory.store.all_records("decision")
        if raw["proposal_id"] == proposal.id
    ]
    assert len(decisions) == 1
    assert decisions[0]["id"] == first.id


def test_backoff_and_waiting_does_not_block(factory, owner, clock):
    domain, _ = define_domain(factory, owner)
    first = factory.admit(domain.id, "parcel-1")
    second = factory.admit(domain.id, "parcel-2")
    factory._set_condition(first, CaseCondition.WAITING_FOR_PERSON)
    work = factory.claim_work("w1")
    assert work is not None
    factory.fail_work_with_backoff(work.id, work.fencing_token or "")
    stored = factory.store.get("work", work.id)
    assert stored["next_attempt_at"] > clock.now_iso()
    other = factory.advance_case(second.id)
    assert other.id == second.id


def test_cost_estimate_before_run(factory, owner):
    domain, _ = define_domain(factory, owner)
    estimate = factory.estimate_run_cost(domain.id, 10)
    assert estimate["likely_cost"] > 0
    report = factory.cost_per_accepted_case(
        domain.id, model_cost=4, tool_cost=1, review_minutes=30, accepted_cases=5
    )
    assert report["cost_per_accepted_case"] is not None
