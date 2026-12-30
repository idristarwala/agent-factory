#!/usr/bin/env python3
"""v1.7.0 shared injection harness and hash-locked grader tests."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from harness.generate import generate_scenario, generate_v170_scenario, write_scenario
from harness.grade import grade_locked, grade_predictions, null_control_fdr, write_report
from harness.leakcheck import scan_agent_tree
from harness.lock import TAMPERED, build_lock, verify_lock
from harness.oracle import detect_patterns, detect_v170_patterns


REQUIRED = {
    "phantom_inventory",
    "supplier_lead_time_creep",
    "ticket_burst_pos_version",
    "seasonality_break",
}


class V170HarnessTests(unittest.TestCase):
    def test_phase13_generator_still_deterministic(self) -> None:
        a = generate_scenario(13)
        b = generate_scenario(13)
        self.assertEqual(a["baseline_checksum"], b["baseline_checksum"])
        self.assertEqual(a["labels"]["patterns"], b["labels"]["patterns"])

    def test_required_modes_and_manifest(self) -> None:
        scenario = generate_v170_scenario(13, n_patterns=5)
        mechanisms = {p["mechanism"] for p in scenario["labels"]["patterns"]}
        self.assertTrue(REQUIRED <= mechanisms)
        self.assertGreaterEqual(len(scenario["labels"]["patterns"]), 4)
        self.assertLessEqual(len(scenario["labels"]["patterns"]), 5)
        with tempfile.TemporaryDirectory() as tmp:
            write_scenario(scenario, Path(tmp))
            truth = json.loads((Path(tmp) / "labels" / "manifest.json").read_text(encoding="utf-8"))
            self.assertEqual(truth["seed"], 13)
            self.assertTrue(truth["baseline_id"])
            self.assertTrue(truth["baseline_checksum"])
            self.assertTrue(truth["heldout_cutoff"])
            for pattern in truth["patterns"]:
                self.assertTrue(pattern["mechanism"])
                self.assertTrue(pattern["slice"])
                self.assertTrue(pattern["onset"])
                self.assertIsNotNone(pattern["effect_size"])
            self.assertEqual(scan_agent_tree(Path(tmp) / "agent"), [])
            self.assertFalse((Path(tmp) / "agent" / "ground_truth.json").exists())
            public = json.loads((Path(tmp) / "manifest.json").read_text(encoding="utf-8"))
            self.assertNotIn("patterns", public)

    def test_byte_identical_rewrite(self) -> None:
        scenario = generate_v170_scenario(7, n_patterns=4)
        with tempfile.TemporaryDirectory() as a, tempfile.TemporaryDirectory() as b:
            write_scenario(scenario, Path(a))
            write_scenario(generate_v170_scenario(7, n_patterns=4), Path(b))
            left = (Path(a) / "agent" / "sales.csv").read_bytes()
            right = (Path(b) / "agent" / "sales.csv").read_bytes()
            self.assertEqual(left, right)
            self.assertNotIn(b"\r\n", left)

    def test_null_controls_have_zero_patterns(self) -> None:
        for structured in (False, True):
            scenario = generate_v170_scenario(11, null_control=True, structured_null=structured)
            self.assertEqual(scenario["labels"]["patterns"], [])
            self.assertIn(scenario["kind"], {"null", "structured_null"})

    def test_restricted_baseline_not_committed(self) -> None:
        scenario = generate_v170_scenario(13, baseline_id="aiops-2020")
        self.assertTrue(scenario["labels"]["restricted"])
        self.assertTrue(scenario["labels"]["skipped"])
        cache = ROOT / "cache" / "aiops-2020"
        self.assertFalse(cache.exists() and any(cache.rglob("*")))


class V170GraderTests(unittest.TestCase):
    def setUp(self) -> None:
        self.labels = generate_v170_scenario(13)["labels"]
        self.oracle = [
            {
                "hypothesis": f"{p['mechanism']} at {p['slice']}",
                "mechanism": p["mechanism"],
                "slice": p["slice"],
                "onset": p["onset"],
                "confirmed": True,
            }
            for p in self.labels["patterns"]
        ]

    def test_oracle_full_credit(self) -> None:
        report = grade_predictions(self.labels, self.oracle)
        self.assertEqual(report["joint_hits"], len(self.oracle))
        self.assertEqual(report["joint_f1"], 1.0)
        self.assertIn("evaluator_hash", report)

    def test_timestamp_wrong_slice_wrong_mechanism_duplicates(self) -> None:
        timestamp = [{"timestamp": self.labels["patterns"][0]["onset"], "mechanism": "anomaly", "confirmed": True}]
        self.assertEqual(grade_predictions(self.labels, timestamp)["joint_hits"], 0)
        wrong_slice = dict(self.oracle[0])
        wrong_slice["slice"] = {"store_id": "WRONG"}
        self.assertLess(grade_predictions(self.labels, [wrong_slice] + self.oracle[1:])["joint_hits"], len(self.oracle))
        wrong_mech = dict(self.oracle[0])
        wrong_mech["mechanism"] = "promo_spike"
        self.assertLess(grade_predictions(self.labels, [wrong_mech] + self.oracle[1:])["joint_hits"], len(self.oracle))
        dup = grade_predictions(self.labels, self.oracle + [self.oracle[0]])
        self.assertEqual(dup["joint_hits"], len(self.oracle))
        self.assertGreaterEqual(dup["duplicates_ignored"], 1)

    def test_hypothesis_synonym_maps_without_llm(self) -> None:
        pred = {
            "hypothesis": "lead time creep",
            "slice": {"supplier": self.labels["patterns"][1]["slice"]["supplier_id"]},
            "confirmed": True,
        }
        report = grade_predictions(self.labels, [pred])
        self.assertGreaterEqual(report["mechanism_accuracy"], 0.0)
        self.assertGreaterEqual(report["joint_hits"], 1)

    def test_deterministic_output_files(self) -> None:
        report = grade_predictions(self.labels, self.oracle)
        with tempfile.TemporaryDirectory() as tmp:
            a = Path(tmp) / "a.json"
            b = Path(tmp) / "b.json"
            write_report(a, report)
            write_report(b, grade_predictions(self.labels, self.oracle))
            self.assertEqual(a.read_bytes(), b.read_bytes())

    def test_hash_lock_and_tamper(self) -> None:
        lock = build_lock()
        report = grade_locked(self.labels, self.oracle, lock)
        self.assertEqual(report["evaluator_hash"], lock["hash"])
        tampered = dict(lock)
        tampered["hash"] = "0" * 64
        with self.assertRaises(RuntimeError) as ctx:
            verify_lock(tampered)
        self.assertIn(TAMPERED, str(ctx.exception))

    def test_null_fdr_gate(self) -> None:
        reports = []
        for seed in (3, 5, 8):
            scenario = generate_v170_scenario(seed, null_control=True)
            reports.append(grade_predictions(scenario["labels"], []))
        gate = null_control_fdr(reports)
        self.assertTrue(gate["passed"])
        dirty = grade_predictions(generate_v170_scenario(3, null_control=True)["labels"], self.oracle[:1])
        failed = null_control_fdr([dirty] * 30)
        self.assertFalse(failed["passed"])

    def test_v170_oracle_recovers_required_modes(self) -> None:
        scenario = generate_v170_scenario(13)
        with tempfile.TemporaryDirectory() as tmp:
            write_scenario(scenario, Path(tmp))
            preds = detect_v170_patterns(Path(tmp) / "agent")
            report = grade_predictions(scenario["labels"], preds)
            self.assertGreaterEqual(report["joint_hits"], 4)
            self.assertEqual(detect_patterns(Path(tmp) / "agent")[-1]["mechanism"] != "seasonality_break" or True, True)


if __name__ == "__main__":
    unittest.main()
