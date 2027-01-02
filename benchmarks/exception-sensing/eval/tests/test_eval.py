#!/usr/bin/env python3
"""Offline tests for the exception-sensing eval harness."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parents[1]
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import run  # noqa: E402


def write_predictions(directory: Path, name: str, rows: dict) -> None:
    (directory / f"{name}.json").write_text(json.dumps(rows), encoding="utf-8")


class EvalHarnessTests(unittest.TestCase):
    def test_offline_scorecard_has_three_steps_and_baselines(self) -> None:
        scorecard = run.build_scorecard(None)
        self.assertTrue(scorecard["offline"])
        self.assertFalse(scorecard["paid_calls"])
        self.assertEqual(scorecard["leaks"], [])
        self.assertFalse(scorecard["live_domain_proof"]["included"])
        for name in ("heizen", "dataco", "inventory", "perpetual"):
            report = scorecard["datasets"][name]
            for step in ("detection", "dedup", "attribution", "routing"):
                self.assertIn(step, report)
        heizen = scorecard["datasets"]["heizen"]["routing"]["severity"]
        self.assertEqual(heizen["heldout_text_majority"]["predictor"], "train_text_majority")
        self.assertEqual(heizen["oracle_code_majority"]["predictor"], "oracle_code_majority")
        self.assertIn("heldout_majority_baseline", scorecard["datasets"]["dataco"]["detection"])
        self.assertIn("heldout_majority_baseline", scorecard["datasets"]["inventory"]["attribution"])
        self.assertIsNone(scorecard["governance"]["autonomous"]["routing_accuracy"])
        self.assertFalse(scorecard["governance"]["autonomous"]["scored"])
        self.assertEqual(scorecard["governance"]["autonomous"]["held_for_person"], 0)
        self.assertGreater(scorecard["governance"]["hybrid"]["held_for_person"], 0)
        self.assertEqual(
            scorecard["governance"]["hybrid"]["held_for_person"],
            scorecard["governance"]["human_governed"]["held_for_person"],
        )
        self.assertEqual(scorecard["live_domain_proof"], {"included": False})

    def test_recorded_answers_beat_wrong_answers(self) -> None:
        heizen_labels = run.read_jsonl(ROOT / "heizen" / "sample" / "heldout" / "labels.jsonl")
        perfect = {
            row["id"]: {
                "code": row["code"],
                "duplicate_of": row.get("duplicate_of") or "",
                "severity": row["severity"],
                "owner_role": row["owner_role"],
                "resolution_kind": row["resolution_kind"],
            }
            for row in heizen_labels
        }
        wrong = {
            row_id: {**pred, "severity": "1" if pred["severity"] != "1" else "2", "duplicate_of": ""}
            for row_id, pred in perfect.items()
        }
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            write_predictions(directory, "heizen", perfect)
            good = run.build_scorecard(directory)
            write_predictions(directory, "heizen", wrong)
            bad = run.build_scorecard(directory)
        self.assertEqual(good["datasets"]["heizen"]["recorded"]["severity"]["accuracy"], 1.0)
        self.assertLess(
            bad["datasets"]["heizen"]["recorded"]["severity"]["accuracy"],
            good["datasets"]["heizen"]["recorded"]["severity"]["accuracy"],
        )
        self.assertGreater(good["datasets"]["heizen"]["recorded"]["dedup"]["recall"], 0.0)
        self.assertEqual(bad["datasets"]["heizen"]["recorded"]["dedup"]["recall"], 0.0)

    def test_heizen_dedup_scores_the_pair_not_the_direction(self) -> None:
        agent = run.read_jsonl(ROOT / "heizen" / "sample" / "heldout" / "agent.jsonl")
        labels = run.read_jsonl(ROOT / "heizen" / "sample" / "heldout" / "labels.jsonl")
        reversed_links = {}
        for row in labels:
            if row.get("duplicate_of"):
                reversed_links[row["duplicate_of"]] = {"duplicate_of": row["id"]}
        report = run.heizen_pair_score(agent, labels, reversed_links)
        self.assertEqual(report["scored_as"], "unordered_pair")
        self.assertEqual(report["recall"], 1.0)

    def test_empty_governance_answers_are_wrong(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            write_predictions(directory, "governance", {})
            scorecard = run.build_scorecard(directory)
        self.assertEqual(scorecard["governance"]["autonomous"]["routing_accuracy"], 0.0)
        self.assertEqual(scorecard["governance"]["autonomous"]["missing"], 8)
        self.assertIn("heizen", scorecard["missing_predictions"])

    def test_missing_prediction_folder_is_an_error(self) -> None:
        with self.assertRaises(SystemExit):
            run.build_scorecard(Path("/tmp/exception-sensing-missing-predictions"))
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(SystemExit):
                run.build_scorecard(Path(tmp))

    def test_cli_writes_scorecard(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "scorecard.json"
            sys.argv = ["run.py", "--offline", "--out", str(out)]
            self.assertEqual(run.main(), 0)
            payload = json.loads(out.read_text(encoding="utf-8"))
            self.assertIn("heizen", payload["datasets"])


if __name__ == "__main__":
    unittest.main()
