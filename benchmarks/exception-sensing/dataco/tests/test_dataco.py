#!/usr/bin/env python3
"""Offline tests for the DataCo late-delivery adapter."""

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


class DataCoAdapterTests(unittest.TestCase):
    def test_manifest_records_source_license_and_checksum(self) -> None:
        self.assertIn("CC BY 4.0", MANIFEST["license"])
        self.assertEqual(MANIFEST["checksum"], "96f3a04ce2e5384248b393f20221ab9d16b33f94b9af72439170e8e220d7b0b1")
        self.assertFalse(MANIFEST["login_required"])
        self.assertTrue(MANIFEST["derived_routing"])

    def test_checksum_mismatch_is_refused(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "bad.zip"
            with zipfile.ZipFile(path, "w") as archive:
                archive.writestr("DataCoSupplyChainDataset.csv", "Order Id\n")
            with self.assertRaises(SystemExit):
                prepare.verify_zip(path)

    def test_pii_columns_are_dropped(self) -> None:
        row = {name: "secret" for name in MANIFEST["pii_columns"]}
        row.update({
            "Order Id": "1",
            "Order Item Id": "10",
            "order date (DateOrders)": "1/1/2015 0:00",
            "Shipping Mode": "Standard Class",
            "Order Region": "West of USA ",
            "Market": "USCA",
            "Category Name": "Cleats",
            "Department Name": "Fan Shop",
            "Days for shipment (scheduled)": "4",
            "Days for shipping (real)": "6",
            "Order Item Quantity": "1",
            "Delivery Status": "Late delivery",
            "Late_delivery_risk": "1",
        })
        cleaned = prepare.drop_pii(row)
        for name in MANIFEST["pii_columns"]:
            self.assertNotIn(name, cleaned)
        agent = prepare.agent_record(cleaned)
        blob = json.dumps(agent).lower()
        self.assertNotIn("secret", blob)
        self.assertNotIn("late_delivery_risk", agent)
        self.assertNotIn("delivery status", blob)

    def test_canceled_rows_are_not_on_time(self) -> None:
        row = {
            "Delivery Status": "Shipping canceled",
            "Late_delivery_risk": "0",
            "Shipping Mode": "Standard Class",
        }
        routing = prepare.derived_routing(row)
        self.assertEqual(routing["canceled"], "true")
        self.assertEqual(routing["late"], "false")
        self.assertEqual(routing["is_exception"], "false")
        report = score.score_dir(SAMPLE)
        held = report["detection"]["heldout_majority_baseline"]
        self.assertFalse(held["canceled_counted_as_on_time"])
        self.assertGreater(held["canceled_excluded"], 0)
        self.assertEqual(report["majority_learned_on"], "train")

    def test_committed_sample_hides_labels_and_pii(self) -> None:
        report = score.score_dir(SAMPLE)
        self.assertEqual(report["leaks"], [])
        self.assertEqual(report["routing"]["derived_rows"], report["routing"]["total_rows"])
        self.assertGreater(report["dedup"]["heldout_majority_baseline"]["gold_duplicates"], 0)
        self.assertEqual(report["slices"]["phase13"]["phase13_fixture_slice"]["category"], "Cleats")
        phase13_rows = report["slices"]["phase13"]["real_sample_matching_category_mode_west"]
        self.assertGreater(phase13_rows["rows"], 0)
        self.assertGreater(phase13_rows["late"], 0)
        self.assertLess(phase13_rows["late"], phase13_rows["rows"])
        held_labels = score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl")
        scored = [row for row in held_labels if row.get("canceled") != "true" and not row.get("duplicate_of")]
        late = sum(1 for row in scored if row.get("late") == "true")
        on_time = len(scored) - late
        self.assertGreaterEqual(late, 8)
        self.assertGreaterEqual(on_time, 8)
        self.assertAlmostEqual(late / len(scored), 0.57, delta=0.12)

    def test_perfect_predictions_beat_wrong_predictions(self) -> None:
        train_agent = score.read_jsonl(SAMPLE / "train" / "agent.jsonl")
        held_agent = score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")
        train = score.joined(train_agent, score.read_jsonl(SAMPLE / "train" / "labels.jsonl"))
        held = score.joined(held_agent, score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl"))
        perfect = score.score_predictions(train, held, score.perfect_predictions(held), "perfect")
        wrong = score.score_predictions(train, held, score.wrong_predictions(held), "wrong")
        self.assertEqual(perfect["detection"]["precision"], 1.0)
        self.assertEqual(perfect["detection"]["recall"], 1.0)
        self.assertEqual(perfect["dedup"]["recall"], 1.0)
        self.assertEqual(perfect["slices"]["late_rate_mae"], 0.0)
        self.assertLess(wrong["detection"]["f1"], perfect["detection"]["f1"])
        self.assertLess(wrong["dedup"]["recall"], perfect["dedup"]["recall"])
        self.assertLess(wrong["slices"]["score"], perfect["slices"]["score"])
        baseline = score.score_dir(SAMPLE)
        self.assertLess(
            baseline["detection"]["heldout_majority_baseline"]["f1"],
            perfect["detection"]["f1"],
        )
        matched = perfect["phase13"]["real_sample_matching_category_mode_west"]
        self.assertGreater(matched["rows"], 0)
        self.assertEqual(matched["predicted_late"], matched["late"])
        empty = score.score_predictions(train, held, {}, "empty")
        self.assertEqual(empty["detection"]["missing_predictions"], empty["detection"]["scored_rows"])
        self.assertEqual(empty["detection"]["true_negatives"], 0)
        self.assertFalse(empty["slices"]["top_slice_match"])

    def test_train_and_heldout_are_chronological(self) -> None:
        train = score.read_jsonl(SAMPLE / "train" / "agent.jsonl")
        held = score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")
        self.assertTrue(train and held)
        last_train = max(prepare.parse_order_date(row["order_date"]) for row in train)
        first_held = min(prepare.parse_order_date(row["order_date"]) for row in held)
        self.assertLess(last_train, first_held)

    def test_offline_prepare_does_not_need_a_download(self) -> None:
        import subprocess

        proc = subprocess.run(
            [sys.executable, str(HERE / "prepare.py"), "--offline"],
            check=False,
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("sample", proc.stdout)


if __name__ == "__main__":
    unittest.main()
