#!/usr/bin/env python3
"""Published v1.3.0-v1.3.2 Prove It scorecards must carry the honesty disclaimer."""

from __future__ import annotations

import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[3]
DISCLAIMER = (
    "The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory."
)
PATHS = (
    REPO / "README.md",
    REPO / "benchmarks" / "PROVEIT_SCORECARD.md",
    REPO / "benchmarks" / "proveit" / "scorecards" / "v1.3.0" / "SCORECARD.md",
    REPO / "benchmarks" / "proveit" / "scorecards" / "v1.3.1" / "SCORECARD.md",
    REPO / "benchmarks" / "proveit" / "scorecards" / "v1.3.2" / "SCORECARD.md",
)


class DisclaimerTests(unittest.TestCase):
    def test_prior_scorecards_are_marked_superseded(self) -> None:
        for path in PATHS:
            text = path.read_text(encoding="utf-8")
            self.assertIn(DISCLAIMER, text, path.as_posix())
            self.assertIn("superseded", text.lower(), path.as_posix())


if __name__ == "__main__":
    unittest.main()
