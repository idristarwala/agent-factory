#!/usr/bin/env python3
"""Honesty gates for the Prove It scorecard pipeline."""

from __future__ import annotations

import json
import os
import re
import sys
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT.parent))
sys.path.insert(0, str(REPO / "benchmarks" / "phase13"))

from proveit.baselines.forecasting import (  # noqa: E402
    lightgbm_available,
    lightgbm_forecast,
    prophet_available,
    prophet_forecast,
)
from proveit.catalog import holdout_manifest  # noqa: E402
from proveit.fdr import _binary as find_binary  # noqa: E402
from proveit.fdr import clopper_pearson_interval  # noqa: E402
from proveit.lift import compute_lift  # noqa: E402
from proveit.runner import run_forecast_baselines, run_offline_suite  # noqa: E402

SHA256 = re.compile(r"^[0-9a-f]{64}$")


class LiftHonestyTests(unittest.TestCase):
    def test_compute_lift_rejects_short_vectors(self) -> None:
        with self.assertRaises(ValueError):
            compute_lift("mae", False, 0.4, 1.0, [0.4], [1.0])
        with self.assertRaises(ValueError):
            compute_lift("mae", False, 0.4, 1.0, [0.4] * 49, [1.0] * 49)

    def test_compute_lift_accepts_fifty_pairs(self) -> None:
        agent = [0.4 + (i % 5) * 0.03 for i in range(50)]
        baseline = [1.0 + (i % 7) * 0.04 for i in range(50)]
        result = compute_lift("mae", False, 0.5, 1.0, agent, baseline)
        self.assertNotEqual(result["ci_low"], result["ci_high"])


class BaselineHonestyTests(unittest.TestCase):
    def test_prophet_and_lightgbm_are_never_silently_aliased(self) -> None:
        history = [40 + (i % 24) * 0.2 for i in range(72)]
        actual = [40 + (i % 24) * 0.2 for i in range(72, 80)]
        rows = run_forecast_baselines(history, 8, actual, full=False)
        if prophet_available():
            self.assertIn("prophet", rows)
            self.assertEqual(rows["prophet"]["status"], "ok")
            pred = prophet_forecast(history, 8, require_full=False)
            self.assertEqual(len(pred), 8)
        else:
            self.assertNotIn("prophet", rows)
            self.assertIn("holt_linear", rows)
        if lightgbm_available():
            self.assertIn("lightgbm", rows)
            self.assertEqual(rows["lightgbm"]["status"], "ok")
            pred = lightgbm_forecast(history, 8, require_full=False)
            self.assertEqual(len(pred), 8)
        else:
            self.assertNotIn("lightgbm", rows)
            self.assertIn("seasonal_naive_24", rows)
        with mock.patch.dict(sys.modules, {"prophet": None, "pandas": None}):
            with self.assertRaises(Exception):
                prophet_forecast(history, 8, require_full=False)
        with mock.patch.dict(sys.modules, {"lightgbm": None, "numpy": None}):
            with self.assertRaises(Exception):
                lightgbm_forecast(history, 8, require_full=False)


class FDRHonestyTests(unittest.TestCase):
    def test_zero_of_eight_upper_bound(self) -> None:
        low, high = clopper_pearson_interval(0, 8)
        self.assertEqual(low, 0.0)
        self.assertAlmostEqual(high, 0.369, places=3)


class HoldoutHonestyTests(unittest.TestCase):
    def test_commitments_are_sha256(self) -> None:
        for row in holdout_manifest():
            self.assertRegex(str(row.get("commitment") or ""), SHA256, row.get("domain_id"))


class SuiteHonestyTests(unittest.TestCase):
    def test_offline_suite_invokes_agent_factory_and_reports_business_value(self) -> None:
        binary = os.environ.get("AGENT_FACTORY_BIN") or str(REPO / "agent-factory")
        if not Path(binary).exists() and Path(str(binary) + ".exe").exists():
            binary = str(binary) + ".exe"
        if not Path(binary).exists():
            self.skipTest("agent-factory binary is required")
        os.environ["AGENT_FACTORY_BIN"] = binary
        suite = run_offline_suite()
        self.assertTrue(suite.get("agent_factory_invoked"))
        self.assertNotEqual(suite.get("agent_scores", {}).get("mae"), 0.4)
        methods = (suite.get("business_value") or {}).get("methods") or {}
        self.assertIn("agent_factory", methods)
        for method, lift in (suite.get("lift") or {}).items():
            if lift.get("status") == "error":
                continue
            self.assertGreaterEqual(int(lift.get("n") or 0), 50, method)
            self.assertNotEqual(lift.get("ci_low"), lift.get("ci_high"), method)


class ForecastHonestyTests(unittest.TestCase):
    def test_cases_are_independent(self) -> None:
        from proveit.runner import forecast_cases

        cases = forecast_cases()
        self.assertGreaterEqual(len(cases), 50)
        self.assertEqual(len({tuple(case["history"]) for case in cases}), len(cases))
        self.assertEqual(len({case["seed"] for case in cases}), len(cases))
        # A shifted copy of another case would share its sorted values.
        self.assertEqual(len({tuple(sorted(case["history"][:24])) for case in cases if case["shape"] != "intermittent"}), 50)

    @unittest.skipUnless(find_binary(), "agent-factory binary is required")
    def test_forecasts_come_from_the_engine_not_the_last_value(self) -> None:
        from proveit.runner import forecast_cases, run_agent_factory_forecasts

        cases = [case for case in forecast_cases() if case["shape"] in ("daily_cycle", "rising_cycle")]
        result = run_agent_factory_forecasts(cases)
        # The engine may choose the last value for a noisy series, but a replayed
        # baseline would match it on every series.
        differs = [
            any(abs(value - case["history"][-1]) > 1e-6 for value in point)
            for case, point in zip(cases, result["predictions"])
        ]
        self.assertGreater(sum(differs), len(cases) / 2)
        naive = sum(sum(abs(case["history"][-1] - v) for v in case["actual"]) / len(case["actual"]) for case in cases) / len(cases)
        self.assertLess(result["mae"], naive)


class GateHonestyTests(unittest.TestCase):
    def test_false_finds_on_planted_trials_fail_the_gate(self) -> None:
        from proveit.fdr import evaluate_gate

        trials = [{"domain_id": "d", "seed": i, "kind": "null", "confirmed": 0, "false_discoveries": 0} for i in range(60)]
        planted = [{"domain_id": "d", "seed": i, "kind": "planted", "confirmed": 2, "false_discoveries": 1, "true_hits": 1, "planted": 1} for i in range(4)]
        with mock.patch("proveit.fdr.missing_null_controls", return_value=[]):
            report = evaluate_gate(trials + planted, ["d"])
            clean = evaluate_gate(trials + [{**row, "confirmed": 1, "false_discoveries": 0} for row in planted], ["d"])
        self.assertFalse(report["passed"])
        self.assertEqual(report["domains"]["d"]["null_fdr"], 0.0)
        self.assertEqual(report["domains"]["d"]["planted_fdr"], 0.5)
        self.assertIn("planted trials", report["domains"]["d"]["reason"])
        self.assertTrue(clean["passed"])

    def test_no_two_domains_share_planted_rows(self) -> None:
        from proveit.fdr import offline_scenarios

        scenarios = offline_scenarios([], [7])
        self.assertEqual(len({json.dumps(row["visible"], sort_keys=True) for row in scenarios}), len(scenarios))


if __name__ == "__main__":
    unittest.main()
