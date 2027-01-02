#!/usr/bin/env python3
"""Offline Prove It smoke: baselines, sealed-holdout policy, and the FDR gate."""

from __future__ import annotations

import argparse
import json
import os
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT.parent))
sys.path.insert(0, str(REPO / "benchmarks" / "phase13"))

from proveit.catalog import missing_holdouts, missing_null_controls  # noqa: E402
from proveit.fdr import evaluate_offline_gates, run_offline_trials  # noqa: E402
from proveit.holdouts import coverage_errors, refuse_pr_sealed_access  # noqa: E402
from proveit.pattern_eval import run_pattern_eval  # noqa: E402
from proveit.runner import run_offline_suite  # noqa: E402


def main() -> int:
    parser = argparse.ArgumentParser(description="Offline Prove It smoke check")
    parser.add_argument("--without-trials", action="store_true", help="Leave the false-discovery trials to reproduce.py --offline, which runs the same ones")
    args = parser.parse_args()
    os.environ.setdefault("AGENT_FACTORY_BIN", str(REPO / "agent-factory"))
    errors = coverage_errors()
    if missing_holdouts():
        errors.append("catalog domains missing sealed holdouts")
    if missing_null_controls():
        errors.append("pattern-finding packs missing null controls: " + ", ".join(missing_null_controls()))
    try:
        refuse_pr_sealed_access("offline_check")
    except PermissionError as exc:
        errors.append(str(exc))
    pattern: dict = {}
    suite = run_offline_suite()
    for name, row in suite["forecasts"].items():
        if row["status"] != "ok":
            errors.append(f"baseline {name} failed: {row.get('error')}")
    for name, row in suite["anomalies"].items():
        if row["status"] != "ok":
            errors.append(f"baseline {name} failed: {row.get('error')}")
    if not suite.get("agent_factory_invoked"):
        errors.append("offline suite did not invoke agent-factory")
    biz = suite.get("business_value") or {}
    if not biz.get("modeled") or "seasonal_naive" not in (biz.get("methods") or {}):
        errors.append("baseline runner omitted modeled retail business value")
    if "agent_factory" not in (biz.get("methods") or {}):
        errors.append("business value omitted agent_factory")
    try:
        pattern = run_pattern_eval()
    except Exception as exc:
        pattern = {"error": str(exc)}
        errors.append(f"pattern eval failed: {exc}")
    gates = {} if args.without_trials else evaluate_offline_gates(run_offline_trials())
    gate, agents = gates.get("detector_baseline") or {}, gates.get("agents") or {}
    out = REPO / "eval-results"
    out.mkdir(exist_ok=True)
    report = {"baselines": suite, "pattern_eval": pattern, "fdr_gate": gate, "agents_fdr_gate": agents, "errors": errors}
    (out / "proveit-smoke.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    if errors:
        print("proveit smoke failed:", "; ".join(errors), file=sys.stderr)
        return 1
    for failed in (gate, agents):
        if failed and not failed["passed"]:
            print("FDR gate failed:", failed.get("reason"), file=sys.stderr)
            print(json.dumps(failed, indent=2), file=sys.stderr)
            return 1
    print(
        json.dumps(
            {
                "ok": True,
                "detector_baseline": {"pooled_fdr": gate.get("pooled_fdr"), "pooled_recall": gate.get("pooled_recall")},
                "agents_offline": {"pooled_fdr": agents.get("pooled_fdr"), "pooled_recall": agents.get("pooled_recall")},
            }
        )
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
