#!/usr/bin/env python3
"""Offline discovery path metrics stay deterministic and label-free."""

from __future__ import annotations

import sys
import unittest
import unittest.mock
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from harness.path_metrics import (  # noqa: E402
    _findings_by_source,
    _score_source,
    planted_records,
    report,
    scenario_records,
)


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

    def test_findings_by_source_keeps_model_and_detector_apart(self) -> None:
        grouped = _findings_by_source(
            {
                "path": "model_plan",
                "confirmed": [
                    {"mechanism": "phantom_inventory", "slice": {"sku": "SKU-G1"}, "source": "model_plan"},
                    {"mechanism": "regime_shift", "slice": {"series_id": "chain-demand"}, "source": "pack_detector"},
                ],
            }
        )
        self.assertEqual(len(grouped["model_plan"]), 1)
        self.assertEqual(len(grouped["pack_detector"]), 1)

    def test_detector_baseline_is_scored_apart_from_the_agents(self) -> None:
        gold = {"mechanism": "phantom_inventory", "slice": {"sku": "SKU-G1"}}
        labels = {"patterns": [gold]}
        planted = {"path": "hypothesis_loop", "confirmed": [], "detector_baseline": {"confirmed": [dict(gold, source="pack_detector")]}}
        null = {"path": "hypothesis_loop", "confirmed": [], "detector_baseline": {"confirmed": []}}

        def run(planted_result):
            def fake_run(binary, discovery, holdout, work):
                return planted_result if "planted" in str(work) else null

            with unittest.mock.patch("harness.path_metrics.scenario_records", return_value=([], [], [], [], labels)), unittest.mock.patch(
                "harness.path_metrics._run_discover", side_effect=fake_run
            ):
                return report(Path("/bin/true"))

        summary = run(planted)
        self.assertTrue(summary["detector_baseline_ran"])
        self.assertEqual(summary["pack_detector_recall"], 1.0)
        self.assertEqual(summary["model_plan_recall"], 0.0)
        self.assertEqual(summary["by_path"]["hypothesis_loop"]["recall"], 0.0)
        with self.assertRaises(RuntimeError):
            run({"path": "hypothesis_loop", "confirmed": [dict(gold, source="pack_detector")]})
        with self.assertRaises(RuntimeError):
            run({"path": "hypothesis_loop", "confirmed": [], "detector_baseline": {"error": "script failed"}})

    def test_by_path_counts_planted_false_discoveries(self) -> None:
        labels = {"patterns": [{"mechanism": "phantom_inventory", "slice": {"sku": "SKU-G1"}}]}
        planted = {
            "path": "model_plan",
            "confirmed": [{"mechanism": "promo_spike", "slice": {"store_id": "S1"}, "source": "model_plan"}],
        }
        null = {"path": "model_plan", "confirmed": []}

        def fake_run(binary, discovery, holdout, work):
            return planted if "planted" in str(work) else null

        with unittest.mock.patch("harness.path_metrics._binary", return_value=Path("/bin/true")), unittest.mock.patch(
            "harness.path_metrics.scenario_records",
            return_value=([], [], [], [], labels),
        ), unittest.mock.patch("harness.path_metrics._run_discover", side_effect=fake_run):
            summary = report(Path("/bin/true"))
        row = summary["by_path"]["model_plan"]
        self.assertEqual(row["false_discoveries"], 1)
        self.assertEqual(row["fdr"], 1.0)

    def test_score_source_counts_planted_false_discoveries(self) -> None:
        labels = {"patterns": [{"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "sku": "SKU-G1"}}]}
        wrong = [{"mechanism": "promo_spike", "slice": {"store_id": "S1"}, "source": "model_plan"}]
        score = _score_source(wrong, labels, True)
        self.assertEqual(score["hits"], 0)
        self.assertEqual(score["false_discoveries"], 1)
        self.assertEqual(score["fdr"], 1.0)
        extra = [{"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "sku": "SKU-G1", "category": "grocery"}}]
        self.assertEqual(_score_source(extra, labels, True)["hits"], 0)
        correct = {"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "sku": "SKU-G1"}, "source": "model_plan"}
        once = _score_source([correct, wrong[0]], labels, True)
        repeated = _score_source([correct, correct, wrong[0]], labels, True)
        self.assertEqual(once["hits"], 1)
        self.assertEqual(once["false_discoveries"], 1)
        self.assertEqual(once["fdr"], 0.5)
        self.assertEqual(repeated["hits"], 1)
        self.assertEqual(repeated["false_discoveries"], 2)
        self.assertEqual(repeated["recall"], once["recall"])
        self.assertGreater(repeated["fdr"], once["fdr"])


if __name__ == "__main__":
    unittest.main()
