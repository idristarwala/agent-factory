#!/usr/bin/env python3
"""Wave 3 retail scoring and public submission tests. Offline and deterministic."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))

from harness.bizvalue import fixture_payload, load_assumptions, score, score_report, to_csv, validate_manifest
from harness.public import export_tsb_ad, local_status_record, pass_hat_k, run_tau_mock, validate_tsb_ad, vus_roc


class BusinessValueTests(unittest.TestCase):
    def setUp(self) -> None:
        self.cfg = {
            "id": "hand",
            "version": "1.0.0",
            "currency": "USD",
            "assumed": {
                "lost_margin_per_unit": 2,
                "stockout_penalty_per_event": 1,
                "unit_cost": 4,
                "annual_carrying_rate": 0.25,
                "holding_days": 73,
                "analyst_hourly_usd": 40,
                "manual_minutes_per_alert": 12,
                "review_minutes_per_finding": 4,
                "false_discovery_minutes": 15,
            },
            "sensitivity": {
                "low": {"lost_margin_per_unit": 1, "unit_cost": 2, "analyst_hourly_usd": 20},
                "high": {"lost_margin_per_unit": 4, "unit_cost": 8, "analyst_hourly_usd": 80},
            },
        }

    def test_manifest(self) -> None:
        validate_manifest(REPO)

    def test_hand_stockout(self) -> None:
        got = score({"method": "no_action", "periods": [{"demand": 10, "on_hand": 6, "available": 6}]}, self.cfg)
        self.assertEqual(got["stockout_dollars"], 9)

    def test_config_change(self) -> None:
        payload = {"method": "no_action", "periods": [{"demand": 10, "on_hand": 6, "available": 6}]}
        a = score(payload, self.cfg)["stockout_dollars"]
        self.cfg["assumed"]["lost_margin_per_unit"] = 5
        b = score(payload, self.cfg)["stockout_dollars"]
        self.assertNotEqual(a, b)

    def test_zero_correct_undefined(self) -> None:
        got = score({"method": "agent_factory", "compute_cost": 3, "findings": [{"confirmed": True, "correct": False}]}, self.cfg)
        self.assertIsNone(got["cost_per_correct_finding"])

    def test_csv_reproducible(self) -> None:
        report = score_report({"dataset_id": "hand", "method": "oracle", "periods": []}, self.cfg)
        self.assertEqual(to_csv([report]), to_csv([report]))

    def test_missing_config(self) -> None:
        with self.assertRaises(ValueError):
            load_assumptions(ROOT / "costs" / "missing.json")


class PublicSubmissionTests(unittest.TestCase):
    def test_validator_rejects_bad_rows(self) -> None:
        with self.assertRaises(ValueError):
            validate_tsb_ad([])
        with self.assertRaises(ValueError):
            validate_tsb_ad([{"series_id": "a", "timestamp": "1", "score": float("nan")}])
        with self.assertRaises(ValueError):
            export_tsb_ad(Path(tempfile.mkdtemp()), [{"series_id": "a", "timestamp": "1", "score": 0.1}], True)

    def test_vus_hand(self) -> None:
        scores = [0.1, 0.4, 0.35, 0.8]
        labels = [0, 0, 1, 1]
        self.assertAlmostEqual(vus_roc(scores, labels, 0), 0.75)

    def test_tau_mock_pass_hat_k(self) -> None:
        report = run_tau_mock(2)
        self.assertEqual(report["trials"], 2)
        self.assertEqual(report["pass_hat_k"], 1.0)
        self.assertFalse(report["network"])
        self.assertEqual(pass_hat_k([[True, False], [True, True]]), 0.5)

    def test_status_stays_local(self) -> None:
        rec = local_status_record("m5-style", True)
        self.assertEqual(rec["status"], "local")
        self.assertFalse(rec["auto_submitted"])
        self.assertFalse(rec["official"])


if __name__ == "__main__":
    unittest.main()
