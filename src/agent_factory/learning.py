"""Learning-loop contracts. Phase 2 fills Interpret, Assess, and Diagnose."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Protocol

from agent_factory.model import Feedback, Lesson


@dataclass
class Interpretation:
    outcome: str
    reason: str
    lesson: Lesson | None = None
    question: str | None = None


class Interpreter(Protocol):
    def interpret(self, feedback: Feedback) -> Interpretation: ...


class Assessor(Protocol):
    def assess(self, lesson: Lesson, configuration_id: str) -> dict[str, Any]: ...


class Diagnostician(Protocol):
    def diagnose(self, domain_id: str, failed_case_ids: list[str]) -> dict[str, Any]: ...
