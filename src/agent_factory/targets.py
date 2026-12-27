"""Outside targets and a controllable fake for tests."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Protocol


@dataclass
class TargetCapabilities:
    remembers_key: bool
    can_lookup: bool
    conditional_on_facts: bool
    longest_delay_seconds: float


@dataclass
class SendResult:
    applied: bool | None
    proof: str
    lost_reply: bool = False


class Target(Protocol):
    name: str
    capabilities: TargetCapabilities

    def read_state(self) -> dict[str, Any]: ...

    def send(
        self,
        key: str,
        content: dict[str, Any],
        relied_on: dict[str, Any],
    ) -> SendResult: ...

    def lookup(self, key: str) -> SendResult | None: ...

    def remembers(self, key: str) -> bool: ...


@dataclass
class FakeTarget:
    name: str = "fake"
    capabilities: TargetCapabilities = field(
        default_factory=lambda: TargetCapabilities(
            remembers_key=True,
            can_lookup=True,
            conditional_on_facts=True,
            longest_delay_seconds=5.0,
        )
    )
    state: dict[str, Any] = field(default_factory=dict)
    applied: dict[str, dict[str, Any]] = field(default_factory=dict)
    effects: int = 0
    lose_next_reply: bool = False
    refuse_next: bool = False
    delay_apply: bool = False
    pending: dict[str, dict[str, Any]] = field(default_factory=dict)
    unreadable: bool = False
    now: float = 0.0
    pending_visible_at: dict[str, float] = field(default_factory=dict)

    def read_state(self) -> dict[str, Any]:
        if self.unreadable:
            raise RuntimeError("target state cannot be read")
        return dict(self.state)

    def send(
        self,
        key: str,
        content: dict[str, Any],
        relied_on: dict[str, Any],
    ) -> SendResult:
        if self.capabilities.remembers_key and key in self.applied:
            return SendResult(True, "repeat recognized; original effect kept")
        if self.capabilities.conditional_on_facts:
            for fact, expected in relied_on.items():
                if self.state.get(fact) != expected:
                    return SendResult(False, "relied-on facts changed")
        if self.refuse_next:
            self.refuse_next = False
            return SendResult(False, "target refused")
        if self.delay_apply:
            self.pending[key] = content
            self.pending_visible_at[key] = self.now + self.capabilities.longest_delay_seconds
            if self.lose_next_reply:
                self.lose_next_reply = False
                return SendResult(None, "reply lost", lost_reply=True)
            return SendResult(None, "accepted, not yet visible")
        self._apply(key, content)
        if self.lose_next_reply:
            self.lose_next_reply = False
            return SendResult(None, "reply lost", lost_reply=True)
        return SendResult(True, "applied")

    def lookup(self, key: str) -> SendResult | None:
        if not self.capabilities.can_lookup:
            return None
        self._reveal_due()
        if key in self.applied:
            return SendResult(True, "lookup found the change")
        if key in self.pending:
            return SendResult(None, "not found yet")
        return SendResult(None, "not found")

    def remembers(self, key: str) -> bool:
        if not self.capabilities.remembers_key:
            return False
        self._reveal_due()
        return key in self.applied or key in self.pending

    def advance(self, seconds: float) -> None:
        self.now += seconds
        self._reveal_due()

    def _apply(self, key: str, content: dict[str, Any]) -> None:
        if key in self.applied:
            return
        self.applied[key] = content
        self.state.update(content)
        self.effects += 1

    def _reveal_due(self) -> None:
        due = [key for key, when in self.pending_visible_at.items() if self.now >= when]
        for key in due:
            content = self.pending.pop(key)
            self.pending_visible_at.pop(key, None)
            self._apply(key, content)
