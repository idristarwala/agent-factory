#!/usr/bin/env python3
"""Grade a Phase 13 prediction file against a labels manifest."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from harness.adapters import grade_forecast, grade_inventory, grade_rca  # noqa: E402
from harness.grade import grade_predictions, load_labels, load_predictions  # noqa: E402

GRADERS = {
    "planted": grade_predictions,
    "rca": grade_rca,
    "inventory": grade_inventory,
    "forecast": grade_forecast,
}


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--labels", required=True)
    parser.add_argument("--predictions", required=True)
    parser.add_argument("--kind", choices=sorted(GRADERS), default="planted")
    parser.add_argument("--out")
    args = parser.parse_args()
    labels = load_labels(Path(args.labels))
    preds = load_predictions(Path(args.predictions))
    report = GRADERS[args.kind](labels, preds)
    text = json.dumps(report, indent=2, sort_keys=True) + "\n"
    if args.out:
        Path(args.out).write_text(text, encoding="utf-8")
    print(text, end="")
    return 0 if report.get("passed", True) else 1


if __name__ == "__main__":
    raise SystemExit(main())
