"""Model policy for the live-domain proof."""

from __future__ import annotations

WORKER_MODEL = "google/gemini-3.8-flash"
STEWARD_MODEL = "x-ai/grok-4.7"
JUDGE_MODEL = "x-ai/grok-4.7"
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
}


def refuse_model(model: str) -> None:
    name = (model or "").strip()
    if name in EXPENSIVE_MODELS:
        raise SystemExit(f"refusing expensive model {name}")
    if name in FORBIDDEN_OLDER:
        raise SystemExit(f"refusing older model {name}; use {WORKER_MODEL} workers and {STEWARD_MODEL} steward/judge")


def token_cost_usd(model: str, prompt_tokens: int, completion_tokens: int) -> float:
    prompt_rate, completion_rate = PRICES.get(model, PRICES[WORKER_MODEL])
    return (prompt_tokens * prompt_rate + completion_tokens * completion_rate) / 1_000_000


def conservative_token_cost_usd(prompt_tokens: int, completion_tokens: int) -> float:
    """Price a mixed eval at the dearer of the worker and steward catalog rates."""
    prompt_rate = max(PRICES[WORKER_MODEL][0], PRICES[STEWARD_MODEL][0])
    completion_rate = max(PRICES[WORKER_MODEL][1], PRICES[STEWARD_MODEL][1])
    return (prompt_tokens * prompt_rate + completion_tokens * completion_rate) / 1_000_000
