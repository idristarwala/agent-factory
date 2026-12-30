#!/usr/bin/env python3
"""Domain 13-15 offline acceptance tests."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from harness.eoq import eoq, reorder_point
from harness.forecast import baseline_forecast, choose_strategy, mase, wrmsse
from harness.leakcheck import scan_agent_tree
from harness.suite_v170 import run_suite


class DomainSuiteTests(unittest.TestCase):
    def test_suite_offline(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            report = run_suite(Path(tmp))
        self.assertTrue(report["offline"])
        self.assertEqual(report["llm_calls"], 0)
        self.assertGreaterEqual(report["domain13"]["planted"]["joint_hits"], 4)
        self.assertGreaterEqual(report["domain13"]["duplicates"]["duplicate_recall"], 1)
        self.assertTrue(report["domain14"]["eoq"]["passed"])
        self.assertGreaterEqual(report["domain14"]["primaforja"]["joint_hits"], 2)
        self.assertIsNotNone(report["domain14"]["inventory"]["stockout_classification_n"])
        self.assertTrue(report["domain15"]["baseline_forecast_repeat"])
        self.assertEqual(report["domain15"]["strategy"], "croston")
        self.assertTrue(report["fdr"]["passed"])
        skipped = {row["id"] for row in report["domain13"]["skipped"] + report["domain14"]["skipped"] + report["domain15"]["skipped"]}
        self.assertIn("primaforja", skipped)
        self.assertIn("aiops-2020", skipped)
        self.assertIn("gefcom2014", skipped)

    def test_primaforja_fixture_has_no_labels(self) -> None:
        leaks = scan_agent_tree(ROOT / "fixtures" / "inventory" / "primaforja" / "agent")
        self.assertEqual(leaks, [])

    def test_forecast_metrics_and_eoq(self) -> None:
        history = [8, 9, 10, 8, 9, 11, 8, 9]
        fc = baseline_forecast(history, 3, "seasonal_naive", 7)
        again = baseline_forecast(history, 3, "seasonal_naive", 7)
        self.assertEqual(fc, again)
        self.assertGreaterEqual(mase([8, 9, 10], fc["forecast"], history, 7), 0)
        score = wrmsse([{"weight": 1, "history": history, "actual": [8, 9, 10], "forecast": fc["forecast"]}])
        self.assertGreaterEqual(score, 0)
        self.assertEqual(choose_strategy([0, 0, 3, 0, 0, 4, 0]), "croston")
        self.assertAlmostEqual(eoq(800, 50, 2), 200.0)
        self.assertAlmostEqual(reorder_point(6, 5, 16), 46.0)

    def test_catalog_never_commits_restricted(self) -> None:
        manifest = json.loads((ROOT / "manifests" / "datasets.json").read_text(encoding="utf-8"))
        by_id = {row["id"]: row for row in manifest["datasets"]}
        for dataset_id in ("primaforja", "aiops-2020", "gefcom2014", "ubuntu-dialogue", "github-duplicates"):
            row = by_id[dataset_id]
            self.assertFalse(row.get("redistribute_in_git"))
        self.assertEqual(by_id["msds"]["license"], "CC-BY-4.0")
        self.assertEqual(by_id["primaforja"]["license"], "CC-BY-NC-4.0")
        self.assertEqual(by_id["m5-uncertainty"]["license"], "unverified")


if __name__ == "__main__":
    unittest.main()
