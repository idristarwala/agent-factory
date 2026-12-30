#!/usr/bin/env python3
"""Opt-in live Phase 13 runner. Refuses to start without a spending cap."""

from __future__ import annotations

import argparse
import json
import os
import sys
from pathlib import Path

EXPENSIVE_MODELS = {
    "anthropic/claude-opus-5.6",
    "openai/gpt-6.3-astra",
    "google/gemini-4-carbon",
}
TRIMMED_MATRIX = (
    {"worker": "google/gemini-3.8-flash", "steward": "anthropic/claude-sonnet-5.6"},
    {"worker": "google/gemini-3.8-flash", "steward": "x-ai/grok-4.7"},
    {"worker": "openai/gpt-6-luna", "steward": "anthropic/claude-sonnet-5.6"},
)
DOMAIN_COST_USD = {
    "phase-13-incident-cluster": 0.40,
    "phase-14-inventory-censor": 0.45,
    "phase-15-forecast-hierarchy": 0.50,
}


def main() -> int:
    parser = argparse.ArgumentParser(description="Live Phase 13 evaluation (opt-in)")
    parser.add_argument("--spend-cap-usd", type=float, default=None)
    parser.add_argument("--model", default=os.environ.get("OPENAI_COMPATIBLE_MODEL", ""))
    parser.add_argument("--include-expensive", action="store_true")
    args = parser.parse_args()
    cap = args.spend_cap_usd
    if cap is None:
        env_cap = os.environ.get("PHASE13_SPEND_CAP_USD")
        cap = float(env_cap) if env_cap else None
    if cap is None or cap <= 0:
        print("live Phase 13 runs require --spend-cap-usd or PHASE13_SPEND_CAP_USD", file=sys.stderr)
        return 2
    if args.model in EXPENSIVE_MODELS and not args.include_expensive:
        print(f"refusing expensive model {args.model} without --include-expensive", file=sys.stderr)
        return 2
    if not os.environ.get("OPENAI_COMPATIBLE_API_KEY") and not os.environ.get("OPENROUTER_API_KEY"):
        print("live run needs OPENAI_COMPATIBLE_API_KEY or OPENROUTER_API_KEY", file=sys.stderr)
        return 2
    report = {
        "phase": 13,
        "live": True,
        "spend_cap_usd": cap,
        "model": args.model,
        "status": "configured",
        "note": "Spending cap and model policy passed. Drive Agent Factory and the single-LLM baseline through agent-factory eval/serve; CI never makes paid calls.",
        "baselines": ["seasonal_naive", "ets", "prophet", "lightgbm", "isolation_forest", "stl_residuals", "sql_group_by", "single_llm"],
        "trimmed_matrix": list(TRIMMED_MATRIX),
        "domain_cost_usd": DOMAIN_COST_USD,
        "modes": ["autonomous", "human_governed", "hybrid"],
        "unattended_intake": False,
        "note_modes": "Unattended suite runs pass intake: false. Hybrid and human-governed attended jobs still wait for confirmation.",
    }
    out = Path("eval-results")
    out.mkdir(exist_ok=True)
    (out / "phase13-live-gate.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
