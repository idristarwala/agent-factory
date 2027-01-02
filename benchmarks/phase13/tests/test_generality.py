"""The generality harness runs the real engine and never shows it an answer."""

from __future__ import annotations

import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(ROOT.parent))

from harness import generality  # noqa: E402
from harness.domain_scenarios import BUILDERS, PACK_OF, generate_domain_scenario  # noqa: E402
from harness.schema import FORBIDDEN_AGENT_FIELDS, load_pack_vocab  # noqa: E402
from proveit import fdr  # noqa: E402

PACK = ROOT / "domains" / "energy-load"


def _engine() -> str | None:
    return fdr._binary()


class ScenarioTests(unittest.TestCase):
    def test_every_pack_has_its_own_scenarios(self) -> None:
        packs = {path.name for path in generality.discover_packs()}
        self.assertEqual(packs, set(BUILDERS))

    def test_domains_share_no_rows_or_patterns(self) -> None:
        domains = list(BUILDERS) + list(PACK_OF)
        rows = {d: json.dumps(generate_domain_scenario(d, 7)["visible"], sort_keys=True) for d in domains}
        self.assertEqual(len(set(rows.values())), len(domains))
        mechanisms = {
            d: {p["mechanism"] for seed in range(4) for p in generate_domain_scenario(d, seed)["labels"]["patterns"]}
            for d in ("energy-load", "finance-anomaly", "healthcare-ops", "incident-rca")
        }
        self.assertEqual(
            mechanisms,
            {
                "energy-load": {"zone_load_spike"},
                "finance-anomaly": {"desk_anomaly"},
                "healthcare-ops": {"ward_delay_cluster"},
                "incident-rca": {"root_cause_service"},
            },
        )

    def test_planted_patterns_use_the_pack_vocabulary(self) -> None:
        for name in BUILDERS:
            vocab = load_pack_vocab(ROOT / "domains" / name)
            declared = {d["mechanism"] for d in vocab["detectors"]}
            for pattern in generate_domain_scenario(name, 3)["labels"]["patterns"]:
                self.assertIn(pattern["mechanism"], declared, name)

    def test_same_seed_is_repeatable_and_null_has_no_patterns(self) -> None:
        for name in BUILDERS:
            self.assertEqual(generate_domain_scenario(name, 5), generate_domain_scenario(name, 5))
            null = generate_domain_scenario(name, 5, null_control=True)
            self.assertEqual(null["labels"]["patterns"], [])
            self.assertTrue(all(null["heldout"].values()))


class LeakTests(unittest.TestCase):
    def test_the_engine_never_receives_a_label(self) -> None:
        sent: list[tuple] = []

        def record(domain_id, discovery, holdout, seal):
            sent.append((domain_id, discovery, holdout))
            return {"candidates": [], "confirmed": []}

        with mock.patch.object(generality, "confirm_with_agent_factory", side_effect=record), mock.patch.object(
            generality.subprocess, "run", return_value=mock.Mock(returncode=0, stdout="", stderr="")
        ), mock.patch.object(generality, "best_baseline", return_value=0.5):
            generality.evaluate_pack(PACK, binary="agent-factory")
        self.assertTrue(sent)
        answers = {p["mechanism"] for s in range(4000, 4006) for p in generate_domain_scenario("energy-load", s)["labels"]["patterns"]}
        for _, discovery, holdout in sent:
            for row in discovery + holdout:
                self.assertFalse(set(row) & (set(FORBIDDEN_AGENT_FIELDS) | {"labels", "patterns"}))
                self.assertFalse(answers & {str(value) for value in row.values()})
        self.assertTrue(all(len(call) == 3 for call in sent), "only an id and two sets of rows go to the engine")

    def test_labels_cannot_change_what_the_engine_is_asked(self) -> None:
        scenario = generate_domain_scenario("energy-load", 4000)
        renamed = {**scenario, "labels": {"patterns": [{"mechanism": "invented", "slice": {"leaked_key": "x"}}]}}
        calls = []
        with mock.patch.object(generality, "confirm_with_agent_factory", side_effect=lambda *a: calls.append(a) or {}):
            generality.discover("energy-load", scenario)
            generality.discover("energy-load", renamed)
        self.assertEqual(calls[0], calls[1])


class FailClosedTests(unittest.TestCase):
    def _evaluate(self, result: dict) -> dict:
        with mock.patch.object(generality, "confirm_with_agent_factory", return_value=result), mock.patch.object(
            generality.subprocess, "run", return_value=mock.Mock(returncode=0, stdout="", stderr="")
        ), mock.patch.object(generality, "best_baseline", return_value=0.5):
            return generality.evaluate_pack(PACK, binary="agent-factory")

    def test_candidates_without_holdout_confirmation_score_nothing(self) -> None:
        scenario = generate_domain_scenario("energy-load", 4000)
        named = [{"mechanism": p["mechanism"], "slice": p["slice"], "confirmed": False} for p in scenario["labels"]["patterns"]]
        result = self._evaluate({"candidates": named, "confirmed": []})
        self.assertEqual(result["score"], 0.0)
        self.assertFalse(result["runnable"])

    def test_false_finds_beside_planted_patterns_fail_the_pack(self) -> None:
        wrong = {"mechanism": "zone_load_spike", "slice": {"zone_id": "Z99"}, "confirmed": True}
        result = self._evaluate({"candidates": [wrong], "confirmed": [wrong]})
        self.assertTrue(result["failed_fdr"])
        self.assertEqual(result["relative"], 0.0)

    def test_no_binary_is_a_failure(self) -> None:
        result = generality.evaluate_pack(PACK, binary=None)
        self.assertFalse(result["runnable"])
        self.assertIn("binary is required", result["error"])

    def test_empty_holdout_is_refused(self) -> None:
        with self.assertRaises(ValueError):
            fdr.confirm_with_agent_factory("energy-load", [{"ts": "2026-03-01T00:00:00Z", "load": 1}], [])


class BaselineTests(unittest.TestCase):
    def test_anomaly_baselines_are_graded_against_labels(self) -> None:
        vocab = load_pack_vocab(PACK)
        scenario = generate_domain_scenario("energy-load", 4000)
        rows = generality.visible_rows(scenario, "visible")
        right = {"patterns": [{"slice": dict(scenario["labels"]["patterns"][0]["slice"])}]}
        wrong = {"patterns": [{"slice": {"zone_id": "Z99"}}]}
        for name, slices in generality.anomaly_baselines(rows, vocab).items():
            self.assertEqual(generality.slice_f1(wrong, slices), 0.0, name)
            self.assertNotEqual(generality.slice_f1(right, slices), 0.5, name)
        self.assertEqual(generality.slice_f1(right, [right["patterns"][0]["slice"]]), 1.0)


@unittest.skipUnless(_engine(), "agent-factory binary is required")
class EngineTests(unittest.TestCase):
    def test_the_engine_finds_a_planted_pattern_in_a_field_outside_retail(self) -> None:
        scenario = generate_domain_scenario("energy-load", 4000)
        run = generality.discover("energy-load", scenario)
        report = generality.grade_predictions(scenario["labels"], run["confirmed"], load_pack_vocab(PACK))
        self.assertEqual((report["joint_hits"], report["false_discoveries"]), (1, 0))
        self.assertTrue(generality.future_stays_hidden("energy-load", scenario, run))

    def test_the_pack_is_found_from_any_directory(self) -> None:
        scenario = generate_domain_scenario("energy-load", 4001)
        here = os.getcwd()
        with tempfile.TemporaryDirectory() as tmp:
            os.chdir(tmp)
            try:
                run = generality.discover("energy-load", scenario)
            finally:
                os.chdir(here)
        self.assertIn("zone_load_spike", {row["mechanism"] for row in run["confirmed"]})


if __name__ == "__main__":
    unittest.main()
