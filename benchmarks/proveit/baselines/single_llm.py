"""Single strong LLM baseline. Offline smoke uses a scripted provider; live runs need a spend cap."""

from __future__ import annotations

import os
from typing import Any

EXPENSIVE_MODELS = {
    "anthropic/claude-opus-5.6",
    "openai/gpt-6.3-astra",
    "google/gemini-4-carbon",
}


class SpendCapError(RuntimeError):
    pass


def enforce_live_policy(spend_cap_usd: float | None, model: str, include_expensive: bool = False) -> float:
    cap = spend_cap_usd
    if cap is None:
        env_cap = os.environ.get("PHASE13_SPEND_CAP_USD") or os.environ.get("PROVEIT_SPEND_CAP_USD")
        cap = float(env_cap) if env_cap else None
    if cap is None or cap <= 0:
        raise SpendCapError("live runs require --spend-cap-usd or PHASE13_SPEND_CAP_USD")
    if model in EXPENSIVE_MODELS and not include_expensive:
        raise SpendCapError(f"refusing expensive model {model} without --include-expensive")
    return cap


def scripted_single_llm(cases: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Deterministic stand-in used by CI. Never calls a paid API."""
    out = []
    for case in cases:
        expected = case.get("scripted_answer", case.get("majority", "cannot_answer"))
        out.append({"id": case.get("id"), "answer": expected, "method": "single_llm", "cost_usd": 0.0, "latency_ms": 1})
    return out
