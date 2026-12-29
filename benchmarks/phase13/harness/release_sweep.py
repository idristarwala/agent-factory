#!/usr/bin/env python3
"""Release sweep for public benchmarks. Writes local artifacts only. Never uploads."""

from __future__ import annotations

import argparse
import json
import os
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))

from harness.public import local_status_record, write_status  # noqa: E402


def main() -> int:
    parser = argparse.ArgumentParser(description="Refresh local public-benchmark status. Does not submit.")
    parser.add_argument("--spend-cap-usd", type=float, default=None)
    parser.add_argument("--out", default=str(REPO / "eval-results" / "public-submission-status.json"))
    args = parser.parse_args()
    cap = args.spend_cap_usd
    if cap is None:
        env_cap = os.environ.get("PHASE13_SPEND_CAP_USD")
        cap = float(env_cap) if env_cap else None
    cache = ROOT / "cache"
    real = cache.exists() and any(cache.iterdir())
    rows = []
    for name in ("tsb-ad", "m5-style", "tau-bench"):
        rec = local_status_record(name, synthetic=not real)
        rec["spend_cap_usd"] = cap
        rec["real_dataset_present"] = bool(real)
        if name == "m5-style":
            rec["leaderboard"] = "closed"
            rec["notes"] += " Document the closed M5 competition and keep the reproducible local result."
        rows.append(rec)
    out = Path(args.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    write_status(out, rows)
    print(json.dumps({"auto_submit": False, "wrote": str(out), "real_dataset_present": bool(real)}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
