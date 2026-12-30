#!/usr/bin/env python3
"""Fail if internal/engine hot-path files call Store.All."""

from __future__ import annotations

import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
ENGINE = ROOT / "internal" / "engine"


def main() -> int:
    errors: list[str] = []
    for path in sorted(ENGINE.glob("*.go")):
        if path.name.endswith("_test.go"):
            continue
        for i, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
            if "Store.All(" in line:
                errors.append(f"{path.relative_to(ROOT)}:{i}: Store.All is forbidden in engine hot paths")
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print("engine Store.All lint passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
