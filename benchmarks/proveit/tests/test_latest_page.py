#!/usr/bin/env python3
"""The latest-scorecard page must say whether its results are offline or live."""

from __future__ import annotations

import re
import sys
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(REPO / "benchmarks"))

from proveit.reproduce import latest_page  # noqa: E402


class LatestPageTest(unittest.TestCase):
    def test_offline_page_says_live_results_were_not_run(self) -> None:
        page = latest_page("1.7.2", "offline")
        self.assertIn("on offline fixtures", page)
        self.assertIn("Live results were not run", page)

    def test_live_page_keeps_the_two_apart(self) -> None:
        page = latest_page("1.7.2", "offline_plus_live")
        self.assertIn("live results are reported separately", page)
        self.assertNotIn("not run", page)

    def test_published_page_matches_the_generator(self) -> None:
        published = (REPO / "benchmarks" / "PROVEIT_SCORECARD.md").read_text(encoding="utf-8")
        version = re.search(r"\[v(\d+\.\d+\.\d+(?:-corrected)?)\]", published).group(1)
        self.assertIn(published, [latest_page(version, mode) for mode in ("offline", "offline_plus_live")])


if __name__ == "__main__":
    unittest.main()
