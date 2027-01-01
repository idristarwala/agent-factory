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
        self.assertEqual(MANIFEST["rules_version"], "2")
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
        self.assertIn("promo_holiday_fpr", report["detection"]["heldout_majority_baseline"])
        self.assertIn("weather_fpr", report["detection"]["heldout_majority_baseline"])
        self.assertEqual(report["majority_learned_on"], "train")
        self.assertGreater(
            report["dedup"]["train_gold_duplicates"] + report["dedup"]["heldout_gold_duplicates"],
            0,
        )
        agent_rows = score.read_jsonl(SAMPLE / "train" / "agent.jsonl") + score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")
        planted_ids = {item["id"] for item in report["planted"] if item["kind"] == "planted_stockout"}
        other_ids = {row["id"] for row in agent_rows if row["id"] not in planted_ids}
        for row in agent_rows:
            self.assertRegex(row["product_id"], r"^P\d{4}$")
            self.assertRegex(row["id"], r"^\d{4}-\d{2}-\d{2}:S\d{3}:P\d{4}$")
            self.assertNotIn("-X", row["id"])
            self.assertNotIn("-X", row["product_id"])
        planted_forms = {row["id"].split(":")[-1][:1] for row in agent_rows if row["id"] in planted_ids}
        other_forms = {row["id"].split(":")[-1][:1] for row in agent_rows if row["id"] in other_ids}
        self.assertEqual(planted_forms, other_forms)
        planted_qty = {
            (row["inventory_level"], row["units_sold"])
            for row in agent_rows
            if row["id"] in planted_ids
        }
        self.assertGreater(len(planted_qty), 1)

    def test_distractor_fpr_counts_only_clear_days(self) -> None:
        rows = [
            {"id": "a", "is_exception": "true", "holiday_promotion": "1", "weather": "Sunny", "duplicate_of": ""},
            {"id": "b", "is_exception": "true", "holiday_promotion": "1", "weather": "Rainy", "duplicate_of": ""},
            {"id": "c", "is_exception": "true", "holiday_promotion": "0", "weather": "Snowy", "duplicate_of": ""},
            {"id": "d", "is_exception": "false", "holiday_promotion": "1", "weather": "Sunny", "duplicate_of": ""},
        ]
        predictions = {row["id"]: {"is_exception": True} for row in rows}
        report = score.detection_score(rows, predictions, "flag_all")
        self.assertEqual(report["promo_holiday_clear_days"], 1)
        self.assertEqual(report["promo_holiday_fpr"], 1.0)

    def test_perfect_predictions_beat_wrong_predictions(self) -> None:
        train = score.joined(
            score.read_jsonl(SAMPLE / "train" / "agent.jsonl"),
            score.read_jsonl(SAMPLE / "train" / "labels.jsonl"),
        )
        held = score.joined(
            score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl"),
            score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl"),
        )
        perfect = score.score_predictions(held, score.perfect_predictions(held), "perfect")
        wrong = score.score_predictions(held, score.wrong_predictions(held), "wrong")
        self.assertEqual(perfect["detection"]["f1"], 1.0)
        self.assertEqual(perfect["dedup"]["recall"], 1.0)
        self.assertEqual(perfect["attribution"]["accuracy"], 1.0)
        self.assertLess(wrong["detection"]["f1"], perfect["detection"]["f1"])
        self.assertLess(wrong["dedup"]["recall"], perfect["dedup"]["recall"])
        self.assertLess(wrong["attribution"]["accuracy"], perfect["attribution"]["accuracy"])
        baseline = score.majority_predictions(train, held)
        majority = score.score_predictions(held, baseline, "majority")
        self.assertLessEqual(majority["detection"]["f1"], perfect["detection"]["f1"])
        train_cause = score.majority_root_cause(train)
        self.assertEqual(train_cause, "true_stockout")
        self.assertTrue(all(pred["root_cause"] == train_cause for pred in baseline.values()))
        self.assertGreater(majority["attribution"]["accuracy"], 0.5)
        report = score.score_dir(SAMPLE)
        self.assertEqual(report["majority_root_cause"], train_cause)
        self.assertEqual(
            report["attribution"]["heldout_majority_baseline"]["accuracy"],
            majority["attribution"]["accuracy"],
        )
        empty = score.score_predictions(held, {}, "empty")
        self.assertEqual(empty["detection"]["missing_predictions"], empty["detection"]["scored_rows"])
        self.assertEqual(empty["detection"]["f1"], 0.0)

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
