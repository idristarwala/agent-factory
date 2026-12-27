from __future__ import annotations

import threading

import pytest
from tests.conftest import attach_source, define_domain

from agent_factory.errors import Refused
from agent_factory.model import CheckFinding, EvidenceStatus, Person
from agent_factory.providers import OfflineProvider
from agent_factory.sources import Lookup, MemorySource


def test_define_refuses_when_nobody_holds_named_authority(factory, owner):
    with pytest.raises(Refused, match="nobody holds"):
        factory.define(
            goal="g",
            examples=[],
            authorities={"owner": ["decide"]},
            people=[Person(id="x", name="X", authorities=["clerk"])],
            allowed_answers=["complete"],
            allowed_actions=[],
            case_definition="parcel",
            risk="low",
            spending_limit=10,
            h_max=0.1,
            expert_time_limit=1,
            cannot_answer_score=0.0,
            person_must_decide_score=1.0,
        )
    domain, config = define_domain(factory, owner)
    assert domain.current_configuration_id == config.id


def test_admit_refuses_duplicate_and_groups_dependents(factory, owner):
    domain, _ = define_domain(factory, owner)
    first = factory.admit(domain.id, "parcel-1", related=["parcel-2"])
    assert set(first.members) == {"parcel-1", "parcel-2"}
    with pytest.raises(Refused, match="already"):
        factory.admit(domain.id, "parcel-2")


def test_concurrent_admit_creates_one_open_case(tmp_path, owner):
    from agent_factory.clock import FrozenClock
    from agent_factory.factory import Factory

    db = tmp_path / "admit.db"
    setup = Factory(db, clock=FrozenClock())
    domain, _ = define_domain(setup, owner)
    setup.close()
    results: list[str] = []
    errors: list[str] = []

    def worker() -> None:
        local = Factory(db, clock=FrozenClock())
        try:
            case = local.admit(domain.id, "parcel-9")
            results.append(case.id)
        except Refused as exc:
            errors.append(exc.reason)
        finally:
            local.close()

    threads = [threading.Thread(target=worker) for _ in range(8)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    assert len(results) == 1
    assert errors


def test_observe_records_failed_without_inventing(factory, owner):
    domain, _ = define_domain(factory, owner)
    source = MemorySource()
    source.fail_names.add("weight")
    source.put(
        "parcel-1",
        Lookup(name="destination", status=EvidenceStatus.ABSENT, value=None, source="memory"),
    )
    factory.register_source(domain.id, source)
    case = factory.admit(domain.id, "parcel-1")
    snapshot = factory.observe(case.id, ["weight", "destination", "color"])
    facts = {fact.name: fact for fact in factory.snapshot_facts(snapshot.id)}
    assert facts["weight"].status is EvidenceStatus.FAILED
    assert facts["weight"].value is None
    assert facts["destination"].status is EvidenceStatus.ABSENT
    assert facts["color"].status is EvidenceStatus.UNKNOWN
    assert facts["weight"].source and facts["weight"].observed_at


def test_propose_refuses_truncated_disallowed_and_missing_citation(factory, owner):
    domain, _ = define_domain(factory, owner)
    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    factory.observe(case.id)
    factory.provider = OfflineProvider(default_answer="complete", truncate=True)
    with pytest.raises(Refused, match="truncated"):
        factory.propose(case.id)
    factory.provider = OfflineProvider(default_answer="not-allowed")
    with pytest.raises(Refused, match="not allowed"):
        factory.propose(case.id)
    factory.provider = OfflineProvider(default_answer="complete", cite_missing=True)
    with pytest.raises(Refused, match="does not exist"):
        factory.propose(case.id)
    factory.provider = OfflineProvider(default_answer="complete", incomplete=True)
    with pytest.raises(Refused, match="incomplete"):
        factory.propose(case.id)


def test_propose_names_exactly_one_configuration(factory, owner):
    domain, config = define_domain(factory, owner)
    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    factory.observe(case.id)
    proposal = factory.propose(case.id)
    assert proposal.configuration_id == config.id
    assert proposal.complete
    assert proposal.reasons


def test_check_never_reports_skipped_as_passed(factory, owner):
    domain, _ = define_domain(factory, owner)
    attach_source(factory, domain.id)
    case = factory.admit(domain.id, "parcel-1")
    factory.observe(case.id)
    proposal = factory.propose(case.id)
    results = factory.check(proposal.id, skip={"format"})
    by_name = {item.check_name: item for item in results}
    assert by_name["format"].finding is CheckFinding.COULD_NOT_TELL
    assert by_name["format"].ran is False
    stats = factory.measure_checker("allowed", [proposal])
    assert "error_rate" in stats


def test_refusals_are_recorded(factory, owner):
    domain, _ = define_domain(factory, owner)
    factory.admit(domain.id, "parcel-1")
    with pytest.raises(Refused):
        factory.admit(domain.id, "parcel-1")
    reasons = [
        event["body"]["reason"]
        for event in factory.store.events()
        if event["kind"] == "refusal"
    ]
    assert any("already" in reason for reason in reasons)
