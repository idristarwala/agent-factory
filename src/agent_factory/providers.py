"""Model providers. The offline provider needs no account or key."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Protocol

from agent_factory.redact import redact


@dataclass
class ModelRequest:
    instructions: str
    snapshot: dict[str, Any]
    lessons: list[str]
    allowed_answers: list[str]
    configuration_id: str


@dataclass
class ModelResponse:
    text: str
    parsed: dict[str, Any] | None
    truncated: bool = False
    failed: bool = False
    failure_reason: str | None = None


class ModelProvider(Protocol):
    name: str

    def complete(self, request: ModelRequest) -> ModelResponse: ...


@dataclass
class OfflineProvider:
    """Deterministic provider for tests and keyless runs."""

    name: str = "offline"
    scripted: dict[str, ModelResponse] = field(default_factory=dict)
    default_answer: str | None = None
    fail: bool = False
    truncate: bool = False
    incomplete: bool = False
    cite_missing: bool = False
    calls: list[ModelRequest] = field(default_factory=list)

    def complete(self, request: ModelRequest) -> ModelResponse:
        safe = ModelRequest(
            instructions=str(redact(request.instructions)),
            snapshot=redact(request.snapshot),
            lessons=[str(redact(lesson)) for lesson in request.lessons],
            allowed_answers=list(request.allowed_answers),
            configuration_id=request.configuration_id,
        )
        self.calls.append(safe)
        if self.fail:
            return ModelResponse(
                text="",
                parsed=None,
                failed=True,
                failure_reason="model service unavailable",
            )
        if request.configuration_id in self.scripted:
            return self.scripted[request.configuration_id]
        facts = safe.snapshot.get("facts", [])
        cited = [fact["id"] for fact in facts if isinstance(fact, dict) and "id" in fact]
        if self.cite_missing:
            cited = ["ev_does_not_exist"]
        answer = self.default_answer
        if answer is None:
            hinted = next(
                (
                    fact.get("value")
                    for fact in facts
                    if isinstance(fact, dict)
                    and fact.get("name") == "proposed_answer"
                    and fact.get("status") == "present"
                ),
                None,
            )
            answer = (
                str(hinted)
                if hinted is not None
                else (safe.allowed_answers[0] if safe.allowed_answers else "cannot_answer")
            )
        parsed: dict[str, Any] | None
        if self.incomplete:
            parsed = {"answer": answer}
        else:
            parsed = {
                "answer": answer,
                "reasons": ["offline provider used the snapshot and active lessons"],
                "doubt": 0.2,
                "cited_evidence": cited,
                "lessons_applied": list(safe.lessons),
            }
        text = str(parsed)
        if self.truncate:
            return ModelResponse(text=text[:12], parsed=parsed, truncated=True)
        return ModelResponse(text=text, parsed=parsed, truncated=False)


@dataclass
class HttpCompatibleProvider:
    """Optional remote provider. Unused unless the operator configures it."""

    name: str
    endpoint: str
    api_key_env: str

    def complete(self, request: ModelRequest) -> ModelResponse:
        raise RuntimeError(
            "remote providers are configured by the operator; "
            "the default path is the offline provider"
        )
