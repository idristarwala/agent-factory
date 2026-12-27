"""Evidence sources. A failed lookup stays failed."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Protocol

from agent_factory.model import EvidenceStatus, Sensitivity


@dataclass
class Lookup:
    name: str
    status: EvidenceStatus
    value: Any = None
    source: str = "source"
    sensitivity: Sensitivity = Sensitivity.INTERNAL
    provenance: str = "source"
    copied_from: str | None = None


class EvidenceSource(Protocol):
    def lookup(self, case_id: str, member_ids: list[str], fact_name: str) -> Lookup: ...


@dataclass
class MemorySource:
    """In-memory synthetic source for tests and keyless runs."""

    name: str = "memory"
    facts: dict[str, dict[str, Lookup]] = field(default_factory=dict)
    fail_names: set[str] = field(default_factory=set)

    def put(self, case_key: str, lookup: Lookup) -> None:
        self.facts.setdefault(case_key, {})[lookup.name] = lookup

    def lookup(self, case_id: str, member_ids: list[str], fact_name: str) -> Lookup:
        if fact_name in self.fail_names:
            return Lookup(
                name=fact_name,
                status=EvidenceStatus.FAILED,
                value=None,
                source=self.name,
                provenance=self.name,
            )
        for key in [case_id, *member_ids]:
            found = self.facts.get(key, {}).get(fact_name)
            if found is not None:
                return found
        return Lookup(
            name=fact_name,
            status=EvidenceStatus.UNKNOWN,
            value=None,
            source=self.name,
            provenance=self.name,
        )
