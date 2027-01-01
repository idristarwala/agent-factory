#!/usr/bin/env python3
"""Write tools/engine_test_durations.txt from `go test -json` output.

Usage:
  go test -race -json -count=1 ./internal/engine | python3 scripts/record_engine_durations.py
"""

from __future__ import annotations

import json
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
DEST = ROOT / "tools" / "engine_test_durations.txt"


def main() -> int:
    durations: dict[str, float] = {}
    for raw in sys.stdin:
        raw = raw.strip()
        if not raw:
            continue
        event = json.loads(raw)
        name = event.get("Test")
        action = event.get("Action")
        if not name or "/" in name:
            continue
        if action not in {"pass", "fail", "skip"}:
            continue
        durations[name] = float(event.get("Elapsed") or 0)
    if not durations:
        print("no top-level test durations found", file=sys.stderr)
        return 1
    lines = [
        "# Recorded seconds for internal/engine tests. CI packs shards from this file.",
        "# Refresh:",
        "#   go test -race -json -count=1 ./internal/engine | python3 scripts/record_engine_durations.py",
        "# Unknown tests still run; they receive the mean recorded duration.",
    ]
    for name in sorted(durations):
        lines.append(f"{name} {durations[name]:.3f}")
    DEST.write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(f"wrote {len(durations)} durations to {DEST.relative_to(ROOT)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
