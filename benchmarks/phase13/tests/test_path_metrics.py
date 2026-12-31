#!/usr/bin/env python3
"""Offline discovery path metrics stay deterministic and label-free."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from harness.path_metrics import planted_records, report, scenario_records  # noqa: E402


class PathMetricsTests(unittest.TestCase):
    def test_planted_fixture_has_holdout(self) -> None:
        discovery, holdout = planted_records()
        self.assertGreaterEqual(len(discovery), 24)
        self.assertGreaterEqual(len(holdout), 8)
        self.assertTrue(all("sku" in row for row in discovery))
        planted, holdout, null, null_holdout, labels = scenario_records()
        self.assertGreaterEqual(len(planted), 24)
        self.assertGreaterEqual(len(holdout), 8)
        self.assertGreaterEqual(len(null), 8)
        self.assertGreaterEqual(len(null_holdout), 8)
        self.assertIn("patterns", labels)

    def test_report_is_offline(self) -> None:
        summary = report()
        self.assertTrue(summary["offline"])
        self.assertEqual(summary["llm_calls"], 0)
        self.assertIn("by_path", summary)
        self.assertIn("by_source", summary)
        self.assertIn("model_plan_recall", summary)
        self.assertIn("pack_detector_recall", summary)


if __name__ == "__main__":
    unittest.main()
