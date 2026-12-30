#!/usr/bin/env python3
"""Standing per-version suite integration for domains 13-15."""

from __future__ import annotations

import json
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(REPO / "benchmarks"))

from harness.lock import build_lock  # noqa: E402
from harness.suite_v170 import run_suite  # noqa: E402
from proveit.catalog import catalog  # noqa: E402

STANDING = (
    "phase-13-incident-cluster",
    "phase-14-inventory-censor",
    "phase-15-forecast-hierarchy",
)
MODES = ("autonomous", "human_governed", "hybrid")


def standing_domains() -> list[dict]:
    ids = {row["id"] for row in catalog()}
    missing = [name for name in STANDING if name not in ids]
    if missing:
        raise SystemExit("standing suite missing " + ", ".join(missing))
    return [row for row in catalog() if row["id"] in STANDING]


def mode_plan() -> list[dict]:
    rows = []
    for domain in STANDING:
        for mode in MODES:
            rows.append(
                {
                    "domain_id": domain,
                    "governance_mode": mode,
                    "intake": False if mode == "autonomous" else False,
                    "unattended": True,
                    "waits_for_person": False,
                }
            )
    return rows


def main() -> int:
    standing_domains()
    with tempfile.TemporaryDirectory() as tmp:
        suite = run_suite(Path(tmp))
    report = {
        "suite_domains": 15,
        "standing": list(STANDING),
        "modes": mode_plan(),
        "evaluator_hash": build_lock()["hash"],
        "offline": True,
        "llm_calls": 0,
        "domain13": {
            "slice_accuracy": suite["domain13"]["planted"]["slice_accuracy"],
            "mechanism_accuracy": suite["domain13"]["planted"]["mechanism_accuracy"],
            "joint_f1": suite["domain13"]["planted"]["joint_f1"],
            "false_discoveries": suite["domain13"]["planted"]["false_discoveries"],
            "skipped": suite["domain13"]["skipped"],
        },
        "domain14": {
            "eoq": suite["domain14"]["eoq"],
            "skipped": suite["domain14"]["skipped"],
        },
        "domain15": {
            "mase": suite["domain15"]["mase_seasonal_naive"],
            "forecast": {
                "joint_f1": suite["domain15"]["forecast"]["joint_f1"],
                "wrmsse": suite["domain15"]["forecast"].get("wrmsse"),
            },
            "skipped": suite["domain15"]["skipped"],
        },
        "fdr": suite["fdr"],
    }
    out = REPO / "eval-results"
    out.mkdir(exist_ok=True)
    (out / "standing-suite-v170.json").write_text(json.dumps(report, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(json.dumps({"ok": True, "evaluator_hash": report["evaluator_hash"], "domains": 15}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
