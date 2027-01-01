#!/usr/bin/env python3
"""Offline tests for the planted perpetual-inventory generator."""

from __future__ import annotations

import json
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(HERE))

import generate  # noqa: E402
import score  # noqa: E402

SAMPLE = HERE / "sample"
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))


class PerpetualTests(unittest.TestCase):
    def test_generator_is_deterministic(self) -> None:
        a = generate.build_split("train", "1", 835)
        b = generate.build_split("train", "1", 835)
        self.assertEqual(a, b)

    def test_each_scenario_is_in_both_splits_with_different_stores(self) -> None:
        report = score.score_dir(SAMPLE)
        self.assertEqual(report["leaks"], [])
        self.assertEqual(report["store_overlap"], [])
        self.assertEqual(report["sku_overlap"], [])
        for name in MANIFEST["scenarios"]:
            self.assertIn(name, report["scenarios_present"])

    def test_root_cause_separates_receiving_errors_from_shrink(self) -> None:
        report = score.score_dir(SAMPLE)
        self.assertEqual(report["heldout"]["root_cause_accuracy"], 1.0)
        labels = score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl")
        causes = {row["scenario"]: row["root_cause"] for row in labels}
        self.assertEqual(causes["true_shrink"], "true_shrink")
        self.assertEqual(causes["unposted_transfer"], "data_receiving_error")
        self.assertEqual(causes["case_each_uom"], "data_receiving_error")

    def test_null_controls_stay_under_the_fdr_limit(self) -> None:
        report = score.score_dir(SAMPLE)
        self.assertLessEqual(report["train"]["null_fdr"], MANIFEST["null_fdr_limit"])
        self.assertLessEqual(report["heldout"]["null_fdr"], MANIFEST["null_fdr_limit"])

    def test_offline_generate_does_not_need_network(self) -> None:
        import subprocess

        proc = subprocess.run(
            [sys.executable, str(HERE / "generate.py"), "--offline"],
            check=False,
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)


if __name__ == "__main__":
    unittest.main()
