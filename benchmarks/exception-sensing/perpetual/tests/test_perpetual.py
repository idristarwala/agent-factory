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
SCENARIO_TOKENS = tuple(MANIFEST["scenarios"]) + (
    "data_receiving_error",
    "true_shrink",
    "short_receipt_once",
    "posted_transfer",
    "explained_low_count",
)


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

    def test_ids_and_values_hide_scenario_names(self) -> None:
        for split in ("train", "heldout"):
            for row in score.read_jsonl(SAMPLE / split / "agent.jsonl"):
                blob = json.dumps(row).lower()
                self.assertTrue(row["id"].startswith("PI-"))
                for token in SCENARIO_TOKENS:
                    self.assertNotIn(token.lower(), blob)
                    self.assertNotIn(token.lower(), row["id"].lower())

    def test_id_suffix_lookup_does_not_beat_majority(self) -> None:
        train_labels = {row["id"]: row for row in score.read_jsonl(SAMPLE / "train" / "labels.jsonl")}
        held_labels = score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl")
        lookup = {row_id[-4:]: label["scenario"] for row_id, label in train_labels.items()}
        hits = sum(1 for row in held_labels if lookup.get(row["id"][-4:]) == row["scenario"])
        majority = max(
            sum(1 for row in held_labels if row["scenario"] == name)
            for name in {row["scenario"] for row in held_labels}
        )
        self.assertLessEqual(hits, majority)
        train_order = [row["scenario"] for row in score.read_jsonl(SAMPLE / "train" / "labels.jsonl")]
        held_order = [row["scenario"] for row in held_labels]
        self.assertNotEqual(train_order, held_order)

    def test_repeat_suppliers_are_not_unique_to_that_scenario(self) -> None:
        for split in ("train", "heldout"):
            agents = {row["id"]: row for row in score.read_jsonl(SAMPLE / split / "agent.jsonl")}
            labels = score.read_jsonl(SAMPLE / split / "labels.jsonl")
            repeat_suppliers = {
                agents[row["id"]]["supplier_id"]
                for row in labels
                if row["scenario"] == "repeated_receiving_discrepancy"
            }
            self.assertTrue(repeat_suppliers)
            self.assertFalse(any(name.startswith("SUP-R") and name[-1].isdigit() for name in repeat_suppliers))
            for supplier in repeat_suppliers:
                clean = [
                    row for row in labels
                    if agents[row["id"]]["supplier_id"] == supplier and row["scenario"] == "null_control"
                ]
                self.assertTrue(clean, supplier)
            shorts: dict[str, int] = {}
            for row in labels:
                agent = agents[row["id"]]
                if agent["ordered_qty"] and 0 < agent["receipt_qty"] < agent["ordered_qty"]:
                    shorts[agent["supplier_id"]] = shorts.get(agent["supplier_id"], 0) + 1
                    if row["scenario"] == "null_control":
                        self.assertEqual(shorts[agent["supplier_id"]], 1)

    def test_heldout_cases_are_not_copies_of_train(self) -> None:
        train = {score.feature_key(row) for row in score.read_jsonl(SAMPLE / "train" / "agent.jsonl")}
        held = {score.feature_key(row) for row in score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")}
        self.assertTrue(train)
        self.assertTrue(held)
        self.assertLess(len(train & held), min(len(train), len(held)))
        train_qty = {(row["book_qty"], row["physical_count"], row["receipt_qty"], row["case_size"]) for row in score.read_jsonl(SAMPLE / "train" / "agent.jsonl")}
        held_qty = {(row["book_qty"], row["physical_count"], row["receipt_qty"], row["case_size"]) for row in score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")}
        self.assertNotEqual(train_qty, held_qty)

    def test_root_cause_separates_receiving_errors_from_shrink(self) -> None:
        labels = score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl")
        causes = {row["scenario"]: row["root_cause"] for row in labels}
        self.assertEqual(causes["true_shrink"], "true_shrink")
        self.assertEqual(causes["unposted_transfer"], "data_receiving_error")
        self.assertEqual(causes["case_each_uom"], "data_receiving_error")
        agents = {row["id"]: row for row in score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")}
        for label in labels:
            if label["scenario"] != "unposted_transfer":
                continue
            agent = agents[label["id"]]
            self.assertEqual(agent["book_qty"] - agent["physical_count"], agent["transfer_qty"])
            self.assertEqual(agent["peer_store_receipt"], 0)

    def test_null_controls_stay_under_the_fdr_limit(self) -> None:
        report = score.score_dir(SAMPLE)
        self.assertGreaterEqual(report["train"]["null_rows"], 40)
        self.assertGreaterEqual(report["heldout"]["null_rows"], 40)
        self.assertLessEqual(report["train"]["null_fdr"], MANIFEST["null_fdr_limit"])
        self.assertLessEqual(report["heldout"]["null_fdr"], MANIFEST["null_fdr_limit"])
        flagged = report["heldout"]["flagged"]
        discoveries = report["heldout"]["false_discoveries"]
        expected = discoveries / flagged if flagged else 0.0
        self.assertEqual(report["heldout"]["null_fdr"], round(expected, 4))

    def test_unlinked_repeats_lower_the_dedup_score(self) -> None:
        train_a = score.read_jsonl(SAMPLE / "train" / "agent.jsonl")
        held_a = score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")
        train_l = score.read_jsonl(SAMPLE / "train" / "labels.jsonl")
        held_l = score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl")
        perfect = score.score_predictions(held_a, held_l, score.perfect_predictions(held_l), "perfect")
        unlinked = score.score_predictions(held_a, held_l, score.unlinked_repeat_predictions(held_l), "unlinked")
        self.assertEqual(perfect["dedup_recall"], 1.0)
        self.assertEqual(perfect["dedup_precision"], 1.0)
        linked_clear = score.perfect_predictions(held_l)
        clear_ids = [row["id"] for row in held_l if row["scenario"] == "null_control"]
        for row_id in clear_ids:
            linked_clear[row_id]["duplicate_of"] = clear_ids[0]
        noisy = score.score_predictions(held_a, held_l, linked_clear, "clear_links")
        self.assertLess(noisy["dedup_precision"], perfect["dedup_precision"])
        self.assertEqual(perfect["detection_recall"], 1.0)
        self.assertLess(unlinked["dedup_recall"], perfect["dedup_recall"])
        self.assertGreater(perfect["null_rows"], 0)
        self.assertGreaterEqual(len(train_a), 40)
        self.assertGreaterEqual(len(train_l), 40)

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
