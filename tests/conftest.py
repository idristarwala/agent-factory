from __future__ import annotations

from pathlib import Path

import pytest

from agent_factory.clock import FrozenClock
from agent_factory.factory import Factory
from agent_factory.model import EvidenceStatus, Person, Sensitivity
from agent_factory.providers import OfflineProvider
from agent_factory.sources import Lookup, MemorySource


@pytest.fixture
def clock() -> FrozenClock:
    return FrozenClock()


@pytest.fixture
def factory(tmp_path: Path, clock: FrozenClock) -> Factory:
    item = Factory(
        tmp_path / "factory.db",
        provider=OfflineProvider(default_answer="complete"),
        clock=clock,
    )
    yield item
    item.close()


@pytest.fixture
def owner() -> Person:
    return Person(id="owner-1", name="Owner", authorities=["owner", "clerk"])


@pytest.fixture
def clerk() -> Person:
    return Person(id="clerk-1", name="Clerk", authorities=["clerk"])


@pytest.fixture
def outsider() -> Person:
    return Person(id="out-1", name="Outsider", authorities=[])


def define_domain(factory: Factory, owner: Person, **overrides: object):
    params = dict(
        goal="Decide whether a synthetic parcel record is complete",
        examples=[{"id": "parcel-1"}],
        authorities={"clerk": ["decide", "act"], "owner": ["decide", "act", "policy"]},
        people=[owner],
        allowed_answers=["complete", "incomplete", "cannot_answer"],
        allowed_actions=["mark_complete"],
        case_definition="parcel",
        risk="low",
        spending_limit=50.0,
        h_max=0.05,
        expert_time_limit=20.0,
        cannot_answer_score=0.0,
        person_must_decide_score=1.0,
        sources=[{"name": "weight"}, {"name": "destination"}],
        checks=[{"name": "format"}, {"name": "allowed"}, {"name": "citations"}],
        random_review_rate=0.0,
    )
    params.update(overrides)
    return factory.define(**params)


def attach_source(factory: Factory, domain_id: str) -> MemorySource:
    source = MemorySource()
    source.put(
        "parcel-1",
        Lookup(
            name="weight",
            status=EvidenceStatus.PRESENT,
            value=2,
            source="memory",
            sensitivity=Sensitivity.INTERNAL,
        ),
    )
    source.put(
        "parcel-1",
        Lookup(
            name="destination",
            status=EvidenceStatus.PRESENT,
            value="north",
            source="memory",
            sensitivity=Sensitivity.INTERNAL,
        ),
    )
    factory.register_source(domain_id, source)
    return source
