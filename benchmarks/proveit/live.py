#!/usr/bin/env python3
"""Cost-capped live Prove It sweep. Never used by pull-request CI."""

from __future__ import annotations

import json
import os
import sys
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT.parent))
sys.path.insert(0, str(REPO / "benchmarks" / "phase13"))

from integrity.cases import run_packs  # noqa: E402
from proveit.baselines.single_llm import SpendCapError, enforce_live_policy  # noqa: E402
from proveit.runner import run_forecast_baselines  # noqa: E402

DEFAULT_MODEL = "google/gemini-3.8-flash"


def _cap(spend_cap: float | None) -> float:
    cap = spend_cap
    if cap is None:
        env_cap = os.environ.get("PHASE13_SPEND_CAP_USD")
        cap = float(env_cap) if env_cap else None
    if cap is None or cap <= 0:
        raise SystemExit("live sweep requires --spend-cap-usd or PHASE13_SPEND_CAP_USD")
    return float(cap)


def refuse_live(spend_cap: float | None, model: str = "") -> float:
    if os.environ.get("CI") or os.environ.get("GITHUB_ACTIONS"):
        raise SystemExit("live sweep is refused in CI")
    cap = _cap(spend_cap)
    try:
        enforce_live_policy(cap, model or os.environ.get("OPENAI_COMPATIBLE_MODEL", DEFAULT_MODEL))
    except SpendCapError as exc:
        raise SystemExit(str(exc)) from exc
    if not os.environ.get("OPENAI_COMPATIBLE_API_KEY") and not os.environ.get("OPENROUTER_API_KEY"):
        raise SystemExit("live run needs OPENAI_COMPATIBLE_API_KEY or OPENROUTER_API_KEY")
    return cap


def _binary() -> str:
    env = os.environ.get("AGENT_FACTORY_BIN")
    candidates = [env, str(REPO / "agent-factory"), str(REPO / "agent-factory.exe")]
    for candidate in candidates:
        if candidate and Path(candidate).exists():
            return candidate
    raise SystemExit("agent-factory binary is required for a live sweep")


def run_live_sweep(spend_cap: float | None, model: str = "") -> dict[str, Any]:
    cap = refuse_live(spend_cap, model)
    history = [40 + (i % 24) * 0.2 for i in range(72)]
    actual = [40 + (i % 24) * 0.2 for i in range(72, 80)]
    baselines = run_forecast_baselines(history, 8, actual, full=True)
    model = model or os.environ.get("OPENAI_COMPATIBLE_MODEL") or DEFAULT_MODEL
    packs = sorted(path.parent for path in [*REPO.glob("examples/*/eval-cases.jsonl"), *REPO.glob("benchmarks/phase13/domains/*/eval-cases.jsonl")])
    run = run_packs(_binary(), packs, model=model, spend_cap_usd=cap)
    publishable = run["complete"] and run["integrity"]["publishable"]
    return {
        "status": "recorded" if publishable else "failed",
        "live": True,
        "spend_cap_usd": cap,
        "spent_usd": run["spent_usd"],
        "model": model,
        "baselines": {name: {"status": row.get("status"), "metrics": row.get("metrics")} for name, row in baselines.items()},
        "agent_factory_invoked": True,
        "notes": "Live results are stored separately from offline fixtures. Cases were answered in sealed runs and scored by id outside them.",
        "metrics": {"packs": run["packs"]},
        "integrity": run["integrity"],
    }


def main() -> int:
    import argparse

    parser = argparse.ArgumentParser(description="Live Prove It sweep")
    parser.add_argument("--spend-cap-usd", type=float, default=None)
    parser.add_argument("--model", default="")
    args = parser.parse_args()
    payload = run_live_sweep(args.spend_cap_usd, args.model)
    print(json.dumps(payload))
    return 0 if payload.get("status") == "recorded" else 1


if __name__ == "__main__":
    raise SystemExit(main())
