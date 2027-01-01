#!/usr/bin/env python3
"""Offline tests for the store-inventory exception rules."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(HERE))

import prepare  # noqa: E402
import score  # noqa: E402

SAMPLE = HERE / "sample"
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))


class InventoryRuleTests(unittest.TestCase):
    def test_manifest_records_source_license_checksum_and_rules(self) -> None:
        self.assertEqual(MANIFEST["license"], "CC0")
        self.assertEqual(MANIFEST["checksum"], "194293b4bf66914491c4c56797b3a279f0f072a067e8a4f94921dae6b89b0169")
        self.assertEqual(MANIFEST["rules_version"], "1")
        self.assertEqual(MANIFEST["thresholds"]["forecast_ape"], 0.50)

    def test_checksum_mismatch_is_refused(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "bad.zip"
            with zipfile.ZipFile(path, "w") as archive:
                archive.writestr("retail_store_inventory.csv", "Date\n")
            with self.assertRaises(SystemExit):
                prepare.verify_zip(path)

    def test_rules_are_deterministic(self) -> None:
        stockout = {
            "Inventory Level": "50",
            "Units Sold": "80",
            "Demand Forecast": "70",
            "Holiday/Promotion": "0",
            "Seasonality": "Autumn",
        }
        self.assertEqual(prepare.classify(stockout)["exception_code"], "P-STK")
        promo = {
            "Inventory Level": "400",
            "Units Sold": "50",
            "Demand Forecast": "52",
            "Holiday/Promotion": "1",
            "Seasonality": "Winter",
        }
        self.assertEqual(prepare.classify(promo)["exception_code"], "P-EXC")
        self.assertEqual(prepare.classify(promo)["root_cause"], "demand_promo_effect")
        clear = {
            "Inventory Level": "200",
            "Units Sold": "80",
            "Demand Forecast": "82",
            "Holiday/Promotion": "1",
            "Seasonality": "Spring",
        }
        self.assertEqual(prepare.classify(clear)["is_exception"], "false")

    def test_committed_sample_hides_labels_and_planted_manifest(self) -> None:
        report = score.score_dir(SAMPLE)
        self.assertEqual(report["leaks"], [])
        self.assertTrue(report["planted_hidden_from_agent"])
        self.assertTrue(report["planted"])
        self.assertEqual(report["label_source"], "derived")
        self.assertIn("promo_holiday_weather_fpr", report["detection"]["heldout_majority_baseline"])
        self.assertGreater(report["dedup"]["train"]["consecutive_duplicates"] + report["dedup"]["heldout"]["consecutive_duplicates"], 0)

    def test_heldout_starts_after_train(self) -> None:
        train = score.read_jsonl(SAMPLE / "train" / "agent.jsonl")
        held = score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")
        self.assertLess(max(row["date"] for row in train), min(row["date"] for row in held))

    def test_offline_prepare_does_not_need_a_download(self) -> None:
        import subprocess

        proc = subprocess.run(
            [sys.executable, str(HERE / "prepare.py"), "--offline"],
            check=False,
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)


if __name__ == "__main__":
    unittest.main()
