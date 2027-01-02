#!/usr/bin/env python3
"""Opt-in live Phase 13 runner. Refuses to start without a spending cap.

Each pack's labeled cases are answered in a sealed run: the answers stay with
this process, the product can reach only the model, and the audit decides
whether the result may be published.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT.parent))

from integrity.cases import run_packs  # noqa: E402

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
    parser.add_argument("--check-only", action="store_true", help="Check the cap, the model, and the key, then stop")
    parser.add_argument("--binary", default=os.environ.get("AGENT_FACTORY_BIN") or str(REPO / "agent-factory"))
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
        "note": "Spending cap and model policy passed. CI never makes paid calls.",
        "baselines": ["seasonal_naive", "ets", "prophet", "lightgbm", "isolation_forest", "stl_residuals", "sql_group_by", "single_llm"],
        "trimmed_matrix": list(TRIMMED_MATRIX),
        "domain_cost_usd": DOMAIN_COST_USD,
        "modes": ["autonomous", "human_governed", "hybrid"],
        "unattended_intake": False,
        "note_modes": "Unattended suite runs pass intake: false. Hybrid and human-governed attended jobs still wait for confirmation.",
    }
    if not args.check_only:
        if os.environ.get("CI") or os.environ.get("GITHUB_ACTIONS"):
            print("live Phase 13 runs are refused in CI", file=sys.stderr)
            return 2
        if not args.model:
            print("live Phase 13 runs need --model", file=sys.stderr)
            return 2
        packs = sorted(path.parent for path in (ROOT / "domains").glob("*/eval-cases.jsonl"))
        report.update(run_packs(args.binary, packs, model=args.model, spend_cap_usd=cap))
        report["status"] = "recorded" if report["complete"] and report["integrity"]["publishable"] else "not_publishable"
    out = Path("eval-results")
    out.mkdir(exist_ok=True)
    (out / "phase13-live-gate.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report))
    return 1 if report["status"] == "not_publishable" else 0


if __name__ == "__main__":
    raise SystemExit(main())
