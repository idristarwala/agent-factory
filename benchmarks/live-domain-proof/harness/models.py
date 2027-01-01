"""Model policy for the live-domain proof."""

from __future__ import annotations

WORKER_MODEL = "google/gemini-3.8-flash"
STEWARD_MODEL = "x-ai/grok-4.7"
JUDGE_MODEL = "anthropic/claude-sonnet-5.6"
ARBITER_MODEL = "openai/gpt-6.3-astra"
OPENROUTER_BASE = "https://openrouter.ai/api/v1"

EXPENSIVE_MODELS = {
    "anthropic/claude-opus-5.6",
    "openai/gpt-6.3-astra",
    "google/gemini-4-carbon",
    "anthropic/claude-fable-5.2",
    "anthropic/claude-fable-5",
}

FORBIDDEN_OLDER = {
    "google/gemini-2.5-flash",
    "google/gemini-2.5-flash-lite",
    "google/gemini-2.0-flash",
    "gemini-2.5-flash",
}

# USD per million tokens, matching internal/providers/pricing.go.
PRICES = {
    "google/gemini-3.8-flash": (1.50, 7.50),
    "gemini-3.8-flash": (1.50, 7.50),
    "x-ai/grok-4.7": (2.00, 6.00),
    "grok-4.7": (2.00, 6.00),
    "anthropic/claude-sonnet-5.6": (2.00, 10.00),
    "claude-sonnet-5.6": (2.00, 10.00),
    "openai/gpt-6.3-astra": (8.00, 40.00),
    "gpt-6.3-astra": (8.00, 40.00),
}


def refuse_model(model: str, role: str = "worker") -> None:
    name = (model or "").strip()
    if name in FORBIDDEN_OLDER:
        raise SystemExit(f"refusing older model {name}; use {WORKER_MODEL} workers")
    # The arbiter default is astra. Other roles still refuse the expensive set,
    # except a role the operator named explicitly is checked by the caller.
    if role == "worker" and name in EXPENSIVE_MODELS:
        raise SystemExit(f"refusing expensive model {name}")
    if role != "arbiter" and name in EXPENSIVE_MODELS and name != ARBITER_MODEL:
        raise SystemExit(f"refusing expensive model {name}")


def refuse_shared_roles(steward: str, judge: str, arbiter: str) -> None:
    roles = {"steward": steward.strip(), "judge": judge.strip(), "arbiter": arbiter.strip()}
    seen: dict[str, str] = {}
    for role, model in roles.items():
        if not model:
            raise SystemExit(f"{role} model is required")
        if model in seen:
            raise SystemExit(f"steward, judge, and arbiter must be different models; {seen[model]} and {role} are both {model}")
        seen[model] = role


def token_cost_usd(model: str, prompt_tokens: int, completion_tokens: int) -> float:
    prompt_rate, completion_rate = PRICES.get(model, dearest_rate())
    return (prompt_tokens * prompt_rate + completion_tokens * completion_rate) / 1_000_000


def dearest_rate() -> tuple[float, float]:
    prompt = max(rate[0] for rate in PRICES.values())
    completion = max(rate[1] for rate in PRICES.values())
    return prompt, completion


def conservative_token_cost_usd(prompt_tokens: int, completion_tokens: int) -> float:
    """Price a call with no model name at the dearest catalog rate in this harness."""
    prompt_rate, completion_rate = dearest_rate()
    return (prompt_tokens * prompt_rate + completion_tokens * completion_rate) / 1_000_000
