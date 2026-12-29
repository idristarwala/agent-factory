#!/usr/bin/env python3
"""Fail when the Prove It scorecard for the version being prepared is missing."""

from __future__ import annotations

import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "benchmarks"))

from proveit.scorecard import REQUIRED_FILES, SCORECARD_VERSION  # noqa: E402


def prepared_scorecard_dir(version: str | None = None) -> Path:
    ver = (version or SCORECARD_VERSION).lstrip("v")
    return ROOT / "benchmarks" / "proveit" / "scorecards" / f"v{ver}"


def missing_prepared_scorecard(version: str | None = None) -> list[str]:
    scorecard_dir = prepared_scorecard_dir(version)
    errors: list[str] = []
    if not scorecard_dir.is_dir():
        errors.append(f"missing scorecard directory {scorecard_dir.relative_to(ROOT).as_posix()}")
        return errors
    for name in REQUIRED_FILES:
        if not (scorecard_dir / name).is_file():
            errors.append(f"missing {scorecard_dir.relative_to(ROOT).as_posix()}/{name}")
    return errors


def main() -> int:
    version = sys.argv[1] if len(sys.argv) > 1 else SCORECARD_VERSION
    errors = missing_prepared_scorecard(version)
    if errors:
        print("prepared scorecard check failed:", file=sys.stderr)
        for err in errors:
            print(" -", err, file=sys.stderr)
        print(
            f"Generate it before tagging with `make release-prep VERSION={version.lstrip('v')}`.",
            file=sys.stderr,
        )
        return 1
    print(f"prepared scorecard present for v{version.lstrip('v')}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
