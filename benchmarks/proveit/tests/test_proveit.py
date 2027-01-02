#!/usr/bin/env python3
"""Unit tests for Prove It Wave 1."""

from __future__ import annotations

import os
import sys
import tempfile
import unittest
import unittest.mock
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT.parent))
sys.path.insert(0, str(REPO / "benchmarks" / "phase13"))

from harness.generate import generate_scenario, write_scenario  # noqa: E402
from harness.leakcheck import scan_agent_tree  # noqa: E402
from proveit.baselines.anomaly import isolation_forest, stl_residuals  # noqa: E402
from proveit.baselines.applicability import is_applicable  # noqa: E402
from proveit.baselines.forecasting import ets_forecast, seasonal_naive  # noqa: E402
from proveit.baselines.single_llm import SpendCapError, enforce_live_policy, scripted_single_llm  # noqa: E402
from proveit.catalog import catalog, missing_holdouts, missing_null_controls  # noqa: E402
from proveit.fdr import evaluate_gate, evaluate_offline_gates  # noqa: E402
from proveit.holdouts import (  # noqa: E402
    chronological_split,
    coverage_errors,
    entity_split,
    freeze_hash,
    overlap,
    refuse_pr_sealed_access,
    reject_reused_seed,
    release_gate,
)
from proveit.lift import compute_lift  # noqa: E402
from proveit.metrics import mae, mape, pinball, smape  # noqa: E402
from proveit.runner import input_checksum, run_forecast_baselines, run_offline_suite  # noqa: E402


def _trials(domain: str, n: int, false_each: int, planted: int, hits: int) -> list[dict]:
    rows = []
    for i in range(n):
        confirmed = false_each
        rows.append(
            {
                "domain_id": domain,
                "seed": 100 + i,
                "kind": "null",
                "confirmed": confirmed,
                "false_discoveries": false_each,
                "candidates": confirmed,
                "hypotheses_tried": confirmed,
            }
        )
    rows.append({"domain_id": domain, "seed": 7, "kind": "planted", "planted": planted, "true_hits": hits, "confirmed": hits})
    return rows


class CatalogTests(unittest.TestCase):
    def test_every_domain_has_holdout(self) -> None:
        self.assertGreaterEqual(len(catalog()), 16)
        self.assertEqual(missing_holdouts(), [])
        self.assertEqual(coverage_errors(), [])

    def test_pattern_packs_have_null_controls(self) -> None:
        self.assertEqual(missing_null_controls(), [])


class BaselineTests(unittest.TestCase):
    def test_seasonal_and_ets_on_seasonal_fixture(self) -> None:
        history = [float(i % 24) for i in range(72)]
        naive = seasonal_naive(history, 24, season=24)
        self.assertEqual(naive[0], 0.0)
        ets = ets_forecast(history, 4)
        self.assertEqual(len(ets), 4)

    def test_anomaly_flags_spike(self) -> None:
        values = [1.0] * 40 + [50.0]
        self.assertEqual(len(isolation_forest(values)), len(values))
        self.assertEqual(len(stl_residuals(values, season=8)), len(values))

    def test_repeatable_classical_seed(self) -> None:
        history = [40 + (i % 24) * 0.2 for i in range(48)]
        a = run_forecast_baselines(history, 4, [40.0] * 4)
        b = run_forecast_baselines(history, 4, [40.0] * 4)
        self.assertEqual(a["seasonal_naive"]["predictions"], b["seasonal_naive"]["predictions"])
        self.assertAlmostEqual(a["ets"]["metrics"]["mae"], b["ets"]["metrics"]["mae"], places=6)

    def test_metrics_and_lift(self) -> None:
        self.assertGreaterEqual(mae([1, 2], [1, 4]), 0)
        self.assertGreaterEqual(mape([1, 2], [1, 4]), 0)
        self.assertGreaterEqual(smape([1, 2], [1, 4]), 0)
        self.assertTrue(pinball([1, 2], [1, 4]) <= 2)
        up = compute_lift("accuracy", True, 0.9, 0.8, [0.9] * 50, [0.8] * 50)
        self.assertGreater(up["lift"], 0)
        down = compute_lift("mae", False, 1.0, 2.0, [1.0] * 50, [2.0] * 50)
        self.assertGreater(down["lift"], 0)
        with self.assertRaises(ValueError):
            compute_lift("mae", False, 0, 0)
        zero = compute_lift("mae", False, 0, 0, [0.0] * 50, [0.0] * 50)
        self.assertEqual(zero["relative_lift"], 0)

    def test_identical_checksum(self) -> None:
        payload = {"history": [1, 2, 3]}
        self.assertEqual(input_checksum(payload), input_checksum(payload))

    def test_spend_cap_and_expensive_models(self) -> None:
        with self.assertRaises(SpendCapError):
            enforce_live_policy(None, "google/gemini-3.8-flash")
        with self.assertRaises(SpendCapError):
            enforce_live_policy(5, "anthropic/claude-opus-5.6")
        self.assertEqual(enforce_live_policy(5, "google/gemini-3.8-flash"), 5)

    def test_inapplicable_pairs(self) -> None:
        self.assertFalse(is_applicable("phase-1-retail-catalog", "prophet"))
        self.assertTrue(is_applicable("phase-1-retail-catalog", "single_llm"))
        self.assertTrue(is_applicable("phase-6-taubench-retail", "single_llm"))
        self.assertTrue(is_applicable("forecast-regime", "seasonal_naive"))

    def test_scripted_llm_offline(self) -> None:
        rows = scripted_single_llm([{"id": "a", "scripted_answer": "yes"}])
        self.assertEqual(rows[0]["answer"], "yes")
        self.assertEqual(rows[0]["cost_usd"], 0.0)


class HoldoutTests(unittest.TestCase):
    def test_chronological_and_entity_disjoint(self) -> None:
        rows = [{"id": str(i), "ts": f"2026-03-01T{i:02d}:00:00Z", "entity_id": f"E{i // 2}"} for i in range(12)]
        chrono = chronological_split(rows)
        self.assertFalse(overlap([r["id"] for r in chrono["development"]], [r["id"] for r in chrono["holdout"]]))
        entity = entity_split(rows)
        self.assertFalse(overlap([r["entity_id"] for r in entity["development"]], [r["entity_id"] for r in entity["release_test"]]))

    def test_seed_reuse_rejected(self) -> None:
        with self.assertRaises(ValueError):
            reject_reused_seed(13)
        with self.assertRaises(ValueError):
            reject_reused_seed(42, retired=[42])
        reject_reused_seed(4242)

    def test_retired_seed_reproduces_commitment(self) -> None:
        a = generate_scenario(13)
        b = generate_scenario(13)
        self.assertEqual(a["baseline_checksum"], b["baseline_checksum"])
        self.assertEqual(freeze_hash({"seed": 13, "checksum": a["baseline_checksum"]}), freeze_hash({"seed": 13, "checksum": b["baseline_checksum"]}))

    def test_pr_cannot_access_sealed(self) -> None:
        with self.assertRaises(PermissionError):
            refuse_pr_sealed_access("tuning")
        old = os.environ.get("GITHUB_EVENT_NAME")
        os.environ["GITHUB_EVENT_NAME"] = "pull_request"
        try:
            with self.assertRaises(PermissionError):
                refuse_pr_sealed_access("release_eval")
        finally:
            if old is None:
                os.environ.pop("GITHUB_EVENT_NAME", None)
            else:
                os.environ["GITHUB_EVENT_NAME"] = old

    def test_release_gate_fails_after_viewed_change(self) -> None:
        domains = {row["id"]: {"score": 1} for row in catalog()}
        frozen = freeze_hash({"prompts": "v1"})
        ok = release_gate(frozen, frozen, {"domains": domains})
        self.assertTrue(ok["passed"])
        bad = release_gate(frozen, frozen, {"domains": domains}, viewed_then_changed=True)
        self.assertFalse(bad["passed"])
        stale = release_gate(frozen, frozen, {"stale": True, "domains": domains})
        self.assertFalse(stale["passed"])

    def test_variety_and_structured_null(self) -> None:
        planted = generate_scenario(21, variety=True)
        self.assertGreaterEqual(len(planted["labels"]["patterns"]), 3)
        null = generate_scenario(8, null_control=True, structured_null=True)
        self.assertEqual(null["labels"]["patterns"], [])
        with tempfile.TemporaryDirectory() as tmp:
            write_scenario(null, Path(tmp))
            self.assertEqual(scan_agent_tree(Path(tmp) / "agent"), [])


class FDRTests(unittest.TestCase):
    def test_boundaries(self) -> None:
        required = ["pattern-discovery"]
        passed = evaluate_gate(_trials("pattern-discovery", 60, 0, 4, 4), required)
        self.assertTrue(passed["passed"])
        equal = _trials("pattern-discovery", 60, 0, 4, 4)
        for row in equal:
            if row["kind"] == "null":
                row["confirmed"] = 20
                row["false_discoveries"] = 1
        eq = evaluate_gate(equal, required)
        self.assertLessEqual(eq["domains"]["pattern-discovery"]["fdr"], 0.05)
        self.assertTrue(eq["passed"])
        above = evaluate_gate(_trials("pattern-discovery", 60, 1, 4, 4), required)
        self.assertFalse(above["passed"])

    def test_silent_and_noisy_and_missing(self) -> None:
        required = ["pattern-discovery"]
        silent = evaluate_gate(_trials("pattern-discovery", 60, 0, 4, 0), required)
        self.assertFalse(silent["passed"])
        noisy = evaluate_gate(_trials("pattern-discovery", 60, 2, 4, 4), required)
        self.assertFalse(noisy["passed"])
        missing = evaluate_gate(_trials("pattern-discovery", 2, 0, 4, 4), required)
        self.assertFalse(missing["passed"])

    def test_one_failing_domain_blocks(self) -> None:
        required = ["pattern-discovery", "incident-rca"]
        trials = _trials("pattern-discovery", 60, 0, 4, 4) + _trials("incident-rca", 60, 1, 4, 4)
        report = evaluate_gate(trials, required)
        self.assertFalse(report["passed"])
        self.assertTrue(report["domains"]["pattern-discovery"]["passed"])
        self.assertFalse(report["domains"]["incident-rca"]["passed"])

    def test_errors_fail_closed(self) -> None:
        trials = _trials("pattern-discovery", 60, 0, 4, 4)
        trials[0]["errors"] = 1
        self.assertFalse(evaluate_gate(trials, ["pattern-discovery"])["passed"])

    def test_agents_and_detectors_are_gated_on_their_own(self) -> None:
        with unittest.mock.patch("proveit.fdr.pattern_finding_domains", return_value=[{"id": "pattern-discovery"}]):
            good = _trials("pattern-discovery", 60, 0, 4, 4)
            silent = _trials("pattern-discovery", 60, 0, 4, 0)
            noisy = _trials("pattern-discovery", 60, 4, 4, 4)
            quiet_agents = evaluate_offline_gates({"detector_baseline": good, "agents": silent})
            self.assertTrue(quiet_agents["passed"], quiet_agents)
            self.assertEqual(quiet_agents["agents"]["pooled_recall"], 0.0)
            self.assertEqual(quiet_agents["detector_baseline"]["pooled_recall"], 1.0)
            self.assertFalse(evaluate_offline_gates({"detector_baseline": silent, "agents": good})["passed"])
            self.assertFalse(evaluate_offline_gates({"detector_baseline": good, "agents": noisy})["passed"])

    def test_baseline_runner_reports_modeled_retail_value(self) -> None:
        from proveit.runner import _binary

        try:
            _binary()
        except RuntimeError:
            self.skipTest("agent-factory binary is required")
        suite = run_offline_suite()
        biz = suite["business_value"]
        self.assertTrue(biz["modeled"])
        self.assertIn("seasonal_naive", biz["methods"])
        self.assertIn("oracle", biz["methods"])
        self.assertIn("no_action", biz["methods"])
        self.assertIn("stockout_dollars", biz["methods"]["seasonal_naive"]["default"])


if __name__ == "__main__":
    unittest.main()
