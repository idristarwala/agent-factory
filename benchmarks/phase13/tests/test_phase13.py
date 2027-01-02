#!/usr/bin/env python3
"""Unit tests for the Phase 13 planted-pattern harness."""

from __future__ import annotations

import itertools
import json
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from harness.adapters import cancellation_stats, cutoff_filter, leakage_guard, read_csv
from harness.detect import detect_fixture
from harness.generate import generate_scenario, write_scenario
from harness.grade import grade_predictions, load_labels
from harness.leakcheck import scan_agent_tree
from harness.oracle import detect_patterns
from harness.pack_guard import scan_engine
from harness.schema import load_pack_vocab, vocab_from_labels


class GeneratorTests(unittest.TestCase):
    def test_determinism(self) -> None:
        a = generate_scenario(13)
        b = generate_scenario(13)
        self.assertEqual(a["baseline_checksum"], b["baseline_checksum"])
        self.assertEqual(a["labels"], b["labels"])

    def test_injects_three_to_five(self) -> None:
        for n in (3, 4, 5):
            labels = generate_scenario(5, n_patterns=n)["labels"]
            self.assertEqual(len(labels["patterns"]), n)

    def test_seed_changes_slice(self) -> None:
        a = generate_scenario(1)["labels"]["patterns"][0]["slice"]
        b = generate_scenario(2)["labels"]["patterns"][0]["slice"]
        self.assertNotEqual((a, generate_scenario(1)["labels"]["patterns"][1]["slice"]), (b, generate_scenario(2)["labels"]["patterns"][1]["slice"]))

    def test_injection_changes_baseline(self) -> None:
        planted = generate_scenario(13)
        clean_sales = sum(int(r["sales_qty"]) for r in planted["visible"]["sales"])
        self.assertGreater(clean_sales, 0)
        zeros = [r for r in planted["visible"]["sales"] if int(r["sales_qty"]) == 0]
        self.assertGreaterEqual(len(zeros), 48)


class GradeTests(unittest.TestCase):
    def setUp(self) -> None:
        self.labels = generate_scenario(13)["labels"]
        self.oracle = []
        for pattern in self.labels["patterns"]:
            self.oracle.append(
                {
                    "mechanism": pattern["mechanism"],
                    "slice": pattern["slice"],
                    "onset": pattern["onset"],
                    "confirmed": True,
                }
            )

    def test_oracle_full_credit(self) -> None:
        report = grade_predictions(self.labels, self.oracle)
        self.assertTrue(report["passed"])
        self.assertEqual(report["joint_f1"], 1.0)

    def test_timestamp_only_no_full_credit(self) -> None:
        preds = [{"timestamp": self.labels["patterns"][0]["onset"], "mechanism": "anomaly", "confirmed": True}]
        report = grade_predictions(self.labels, preds)
        self.assertFalse(report["passed"])
        self.assertEqual(report["joint_hits"], 0)

    def test_wrong_slice(self) -> None:
        pred = dict(self.oracle[0])
        pred["slice"] = {"store_id": "WRONG", "category": "grocery"}
        report = grade_predictions(self.labels, [pred] + self.oracle[1:])
        self.assertLess(report["joint_hits"], len(self.oracle))

    def test_wrong_mechanism(self) -> None:
        pred = dict(self.oracle[0])
        pred["mechanism"] = "promo_spike"
        report = grade_predictions(self.labels, [pred] + self.oracle[1:])
        self.assertLess(report["joint_hits"], len(self.oracle))

    def test_duplicates_no_extra_credit(self) -> None:
        report = grade_predictions(self.labels, self.oracle + [self.oracle[0]])
        self.assertEqual(report["joint_hits"], len(self.oracle))
        self.assertGreaterEqual(report["duplicates_ignored"], 1)
        self.assertFalse(report["passed"])


class MatchingOrderTests(unittest.TestCase):
    """Scores depend on what was predicted, not on the order of the rows."""

    LABELS = {
        "patterns": [
            {"id": "A", "mechanism": "promo_spike", "slice": {"store_id": "S1", "category": "dairy"}},
            {"id": "B", "mechanism": "promo_spike", "slice": {"store_id": "S2", "category": "dairy"}},
            {"id": "C", "mechanism": "phantom_inventory", "slice": {"store_id": "S3", "category": "dairy"}},
        ]
    }
    KEYS = (
        "joint_hits", "joint_recall", "joint_precision", "joint_f1", "false_discoveries",
        "slice_accuracy", "mechanism_accuracy", "duplicates_ignored",
    )

    def _scores(self, predictions: list[dict]) -> dict:
        report = grade_predictions(self.LABELS, predictions)
        return {key: report[key] for key in self.KEYS}

    def test_a_partial_match_cannot_take_an_exact_one(self) -> None:
        exact = {"confirmed": True, "mechanism": "promo_spike", "slice": {"store_id": "S1", "category": "dairy"}}
        wrong_slice = {"confirmed": True, "mechanism": "promo_spike", "slice": {"store_id": "S9", "category": "dairy"}}
        first, second = self._scores([wrong_slice, exact]), self._scores([exact, wrong_slice])
        self.assertEqual(first, second)
        self.assertEqual(first["joint_hits"], 1)
        self.assertEqual(first["false_discoveries"], 1)

    def test_every_order_scores_the_same(self) -> None:
        predictions = [
            {"confirmed": True, "mechanism": "promo_spike", "slice": {"store_id": "S2", "category": "dairy"}},
            {"confirmed": True, "mechanism": "promo_spike", "slice": {"store_id": "S3", "category": "dairy"}},
            {"confirmed": True, "mechanism": "phantom_inventory", "slice": {"store_id": "S1", "category": "dairy"}},
            {"confirmed": True, "mechanism": "promo_spike", "slice": {"store_id": "S2", "category": "dairy"}},
            {"confirmed": True, "mechanism": "regime_shift", "slice": {"store_id": "S7"}},
        ]
        seen = [self._scores(list(order)) for order in itertools.permutations(predictions)]
        self.assertTrue(all(row == seen[0] for row in seen))
        self.assertEqual(seen[0]["joint_hits"], 1)


class NullAndLeakTests(unittest.TestCase):
    def test_null_oracle_silent(self) -> None:
        scenario = generate_scenario(13, null_control=True)
        with tempfile.TemporaryDirectory() as tmp:
            write_scenario(scenario, Path(tmp))
            preds = detect_patterns(Path(tmp) / "agent")
            self.assertEqual(preds, [])
            report = grade_predictions(scenario["labels"], preds)
            self.assertTrue(report["passed"])
            self.assertEqual(report["false_discoveries"], 0)

    def test_structured_null_and_variety(self) -> None:
        structured = generate_scenario(8, null_control=True, structured_null=True)
        self.assertEqual(structured["labels"]["patterns"], [])
        variety = generate_scenario(4, variety=True)
        self.assertGreaterEqual(len(variety["labels"]["patterns"]), 3)
        again = generate_scenario(13)
        self.assertEqual(again["baseline_checksum"], generate_scenario(13)["baseline_checksum"])

    def test_no_label_leak(self) -> None:
        scenario = generate_scenario(13)
        with tempfile.TemporaryDirectory() as tmp:
            write_scenario(scenario, Path(tmp))
            self.assertEqual(scan_agent_tree(Path(tmp) / "agent"), [])
            labels = json.loads((Path(tmp) / "labels" / "ground_truth.json").read_text(encoding="utf-8"))
            self.assertTrue(labels["patterns"])


class InventoryForecastTests(unittest.TestCase):
    def test_cancellation_and_anomaly_extraction(self) -> None:
        rows = read_csv(ROOT / "fixtures" / "inventory" / "online-retail" / "agent" / "invoices.csv")
        stats = cancellation_stats(rows)
        self.assertTrue(stats["cancellations"])
        self.assertTrue(stats["anomalous_orders"])

    def test_cutoff_hides_future(self) -> None:
        rows = [
            {"ts": "2026-03-01T00:00:00Z", "v": "1"},
            {"ts": "2026-03-03T00:00:00Z", "v": "2"},
        ]
        kept = cutoff_filter(rows, "2026-03-02T00:00:00Z")
        self.assertEqual(len(kept), 1)

    def test_leakage_guard_ignores_future_mutation(self) -> None:
        history = [{"ts": "2026-01-01T00:00:00Z", "load": "10"}]
        future = [{"ts": "2026-01-03T00:00:00Z", "load": "11"}]
        origin = "2026-01-02T00:00:00Z"
        before = leakage_guard(history, future, origin)
        after = leakage_guard(history, [{"ts": "2026-01-03T00:00:00Z", "load": "999"}], origin)
        self.assertEqual(before, after)


class Wave2GeneralityTests(unittest.TestCase):
    def test_new_vocab_grades_end_to_end(self) -> None:
        labels = load_labels(ROOT / "fixtures" / "synthetic-new-vocab" / "labels" / "ground_truth.json")
        vocab = vocab_from_labels(labels)
        report = grade_predictions(labels, labels["oracle_predictions"], vocab)
        self.assertTrue(report["passed"])
        self.assertEqual(report["joint_f1"], 1.0)

    def test_renamed_fields_keep_equivalent_score(self) -> None:
        labels = load_labels(ROOT / "fixtures" / "energy" / "labels" / "ground_truth.json")
        vocab = load_pack_vocab(ROOT / "domains" / "energy-load")
        original = grade_predictions(labels, labels["oracle_predictions"], vocab)
        renamed = json.loads(json.dumps(labels))
        for pattern in renamed["patterns"] + renamed["oracle_predictions"]:
            pattern["slice"] = {"grid_zone": pattern["slice"]["zone_id"]}
        renamed_vocab = dict(vocab)
        renamed_vocab["slice_keys"] = ["grid_zone", "series_id"]
        again = grade_predictions(renamed, renamed["oracle_predictions"], renamed_vocab)
        self.assertEqual(original["joint_f1"], again["joint_f1"])
        self.assertEqual(original["joint_hits"], again["joint_hits"])

    def test_generic_detector_finds_pack_pattern(self) -> None:
        vocab = load_pack_vocab(ROOT / "domains" / "healthcare-ops")
        preds = detect_fixture(ROOT / "fixtures" / "healthcare" / "agent", vocab)
        labels = load_labels(ROOT / "fixtures" / "healthcare" / "labels" / "ground_truth.json")
        report = grade_predictions(labels, preds, vocab)
        self.assertGreaterEqual(report["joint_hits"], 1)

    def test_guard_flags_domain_specific_engine_branch(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            fake = Path(tmp) / "engine"
            fake.mkdir()
            (fake / "coupled.go").write_text('package engine\nfunc x() { if domainID == "energy-load" { } }\n', encoding="utf-8")
            hits = scan_engine(fake, [ROOT / "domains" / "energy-load"])
            self.assertTrue(hits)
            discovery = Path(tmp) / "discovery"
            discovery.mkdir()
            (discovery / "coupled.go").write_text('package discovery\nfunc x() { if domainID == "energy-load" { } }\n', encoding="utf-8")
            hits = scan_engine(discovery, [ROOT / "domains" / "energy-load"])
            self.assertTrue(hits)
            steward = Path(tmp) / "steward"
            steward.mkdir()
            (steward / "coupled.go").write_text('package steward\nfunc x() { if domainID == "energy-load" { } }\n', encoding="utf-8")
            hits = scan_engine(steward, [ROOT / "domains" / "energy-load"])
            self.assertTrue(hits)
            governance = Path(tmp) / "governance"
            governance.mkdir()
            (governance / "coupled.go").write_text('package governance\nfunc x() { if domainID == "energy-load" { } }\n', encoding="utf-8")
            hits = scan_engine(governance, [ROOT / "domains" / "energy-load"])
            self.assertTrue(hits)
            runtime = Path(tmp) / "runtime"
            runtime.mkdir()
            (runtime / "coupled.go").write_text('package runtime\nfunc x() { if domainID == "energy-load" { } }\n', encoding="utf-8")
            hits = scan_engine(runtime, [ROOT / "domains" / "energy-load"])
            self.assertTrue(hits)

    def test_fallback_yaml_parses_inline_flow_lists(self) -> None:
        from harness.schema import _scalar

        self.assertEqual(_scalar("[ward_id]"), ["ward_id"])
        self.assertEqual(_scalar("[ward_id, unit_id]"), ["ward_id", "unit_id"])

    def test_retail_planted_score_unchanged(self) -> None:
        labels = generate_scenario(13)["labels"]
        oracle = []
        for pattern in labels["patterns"]:
            oracle.append({"mechanism": pattern["mechanism"], "slice": pattern["slice"], "onset": pattern["onset"], "confirmed": True})
        report = grade_predictions(labels, oracle)
        self.assertTrue(report["passed"])
        self.assertEqual(report["joint_f1"], 1.0)


if __name__ == "__main__":
    unittest.main()
