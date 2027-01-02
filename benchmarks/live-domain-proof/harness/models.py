"""Model policy for the live-domain proof."""

from __future__ import annotations

WORKER_MODEL = "deepseek/deepseek-v4.1-flash-1214"
STEWARD_MODEL = "moonshotai/kimi-k3.1-pro"
JUDGE_MODEL = "mistralai/mistral-large-4-0"
ARBITER_MODEL = "deepseek/deepseek-v4-pro-0813"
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

# USD per million tokens, matching internal/providers/pricing.go. Several hosts
# serve each open model at different prices, so the proxy also sends these as the
# most a call may cost.
PRICES = {
    "deepseek/deepseek-v4.1-flash-1214": (0.30, 1.20),
    "moonshotai/kimi-k3.1-pro": (2.00, 10.00),
    "mistralai/mistral-large-4-0": (0.70, 2.10),
    "deepseek/deepseek-v4-pro-0813": (1.32, 3.96),
    "google/gemini-3.8-flash": (1.50, 7.50),
    "gemini-3.8-flash": (1.50, 7.50),
    "anthropic/claude-sonnet-5.6": (2.00, 10.00),
    "claude-sonnet-5.6": (2.00, 10.00),
    "openai/gpt-6.3-astra": (8.00, 40.00),
    "gpt-6.3-astra": (8.00, 40.00),
}


def refuse_model(model: str, role: str = "worker") -> None:
    name = (model or "").strip()
    if name in FORBIDDEN_OLDER:
        raise SystemExit(f"refusing older model {name}; use {WORKER_MODEL} workers")
    # Only the arbiter may be an expensive model, because it is called rarely.
    if role != "arbiter" and name in EXPENSIVE_MODELS:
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
