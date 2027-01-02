#!/usr/bin/env python3
"""Published results come only from sealed runs with a clean audit."""

from __future__ import annotations

import copy
import json
import os
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from unittest import mock

REPO = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(REPO / "benchmarks"))
sys.path.insert(0, str(REPO / "benchmarks" / "phase13"))
sys.path.insert(0, str(REPO / "benchmarks" / "exception-sensing" / "eval"))

import run as exception_eval  # noqa: E402
from integrity import seal as sealing  # noqa: E402
from integrity.cases import answer_cases, read_cases, run_packs, score  # noqa: E402
from proveit.fdr import _binary, confirm_with_agent_factory, sealed_engine  # noqa: E402
from proveit.scorecard import INVALID_RESULTS_VERSIONS, build_scorecard, integrity_errors, render_markdown  # noqa: E402

PACK = REPO / "examples" / "support-requests"
GOOD = {"isolated": True, "passed": True, "publishable": True, "runs": 3, "findings": []}
ROWS = [{"ts": f"2026-03-01T{hour:02d}:00:00Z", "zone_id": "Z1", "series_id": "load", "load": 100.0 + hour % 3} for hour in range(24)]


def recorded(**changes) -> dict:
    return {
        "integrity": {"false_discoveries": GOOD, "forecast": GOOD, "generality": GOOD},
        "learning_curves": [{"dataset": "a", "scenario": "b", "future_mutation_ok": True}],
        **changes,
    }


class SealedRunTests(unittest.TestCase):
    def setUp(self) -> None:
        self.binary = _binary()
        self.assertTrue(self.binary, "build agent-factory first")

    def test_answers_are_scored_outside_the_run(self) -> None:
        cases = read_cases(PACK / "eval-cases.jsonl")
        run = answer_cases(self.binary, PACK, cases)
        self.assertTrue(run["integrity"]["passed"], run["integrity"])
        self.assertEqual(set(run["predictions"]), {case["id"] for case in cases})
        self.assertEqual(score(cases, run["predictions"])["cases"], len(cases))
        self.assertEqual(score(cases, {})["correct"], 0)

    def test_an_answer_left_in_the_evidence_is_caught(self) -> None:
        cases = read_cases(PACK / "eval-cases.jsonl")
        with mock.patch("integrity.cases._strip", side_effect=lambda record: {**record, "note": {"expected": "billing:normal"}}):
            with self.assertRaises(sealing.LeakError):
                answer_cases(self.binary, PACK, cases)

    def test_discovery_refuses_rows_with_labels(self) -> None:
        with sealed_engine([{"mechanism": "level_shift"}]) as seal:
            with self.assertRaises(sealing.LeakError):
                confirm_with_agent_factory("energy-load", [{**row, "ground_truth": "level_shift"} for row in ROWS], ROWS, seal)
            self.assertFalse(seal.audit()["passed"])

    @unittest.skipUnless(sealing.isolation(), "this system has no private namespaces")
    def test_a_live_run_reaches_only_the_model_and_is_audited(self) -> None:
        seen = []

        class Model(BaseHTTPRequestHandler):
            def log_message(self, *args) -> None:
                return

            def do_POST(self) -> None:  # noqa: N802
                seen.append((self.headers.get("Authorization"), self.rfile.read(int(self.headers["Content-Length"])).decode("utf-8")))
                answer = json.dumps({"answer": "billing:normal", "reasons": ["bill"], "evidence_used": [], "confidence": 0.9})
                body = json.dumps({"id": "x", "choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": answer}}], "usage": {"prompt_tokens": 1, "completion_tokens": 1, "cost": 0.001}}).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        server = HTTPServer(("127.0.0.1", 0), Model)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        with mock.patch.dict(os.environ, {"OPENAI_COMPATIBLE_BASE_URL": f"http://127.0.0.1:{server.server_port}", "OPENAI_COMPATIBLE_API_KEY": "outside"}):
            result = run_packs(self.binary, [PACK], model="test-model", spend_cap_usd=1.0)
        self.assertTrue(result["integrity"]["publishable"], result)
        self.assertEqual(result["packs"][0]["correct"], 1, result)
        self.assertGreater(result["spent_usd"], 0)
        self.assertTrue(seen)
        for key, request in seen:
            self.assertEqual(key, "Bearer outside")
            self.assertNotIn("eval-bill", request)


class PublicationTests(unittest.TestCase):
    def test_only_sealed_and_audited_runs_are_published(self) -> None:
        self.assertEqual(integrity_errors(recorded(), "2.0.0"), [])
        self.assertTrue(integrity_errors(recorded(integrity={}), "2.0.0"))
        for part in ("false_discoveries", "forecast", "generality"):
            for bad in (None, {**GOOD, "passed": False}, {**GOOD, "isolated": False}, {**GOOD, "runs": 0}):
                data = copy.deepcopy(recorded())
                data["integrity"][part] = bad
                self.assertTrue(any(part in error for error in integrity_errors(data, "2.0.0")), (part, bad))

    def test_live_results_need_their_own_audit(self) -> None:
        self.assertTrue(integrity_errors(recorded(live={"status": "recorded"}), "2.0.0"))
        self.assertEqual(integrity_errors(recorded(live={"status": "recorded", "integrity": GOOD}), "2.0.0"), [])

    def test_a_learning_curve_that_saw_the_future_is_refused(self) -> None:
        self.assertTrue(integrity_errors(recorded(learning_curves=[{"dataset": "a", "future_mutation_ok": False}]), "2.0.0"))

    def test_old_scorecards_say_their_results_are_invalid(self) -> None:
        for version in INVALID_RESULTS_VERSIONS:
            self.assertEqual(integrity_errors({}, version), [])
            page = (REPO / "benchmarks" / "proveit" / "scorecards" / f"v{version}" / "SCORECARD.md").read_text(encoding="utf-8")
            self.assertIn("**Invalid results:**", page, version)
        card, tables = build_scorecard(recorded(), {"version": "1.9.0"})
        page = render_markdown(card, tables)
        self.assertNotIn("**Invalid results:**", page)
        self.assertIn("| generality | 3 | true | true |", page)

    def test_recorded_exception_answers_need_the_seal_record(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            for name in exception_eval.PREDICTION_FILES:
                (folder / f"{name}.json").write_text("{}", encoding="utf-8")
            self.assertFalse(exception_eval.build_scorecard(folder)["publishable"])
            (folder / "integrity.json").write_text(json.dumps(GOOD), encoding="utf-8")
            self.assertTrue(exception_eval.build_scorecard(folder)["publishable"])
            (folder / "integrity.json").write_text(json.dumps({**GOOD, "passed": False}), encoding="utf-8")
            self.assertFalse(exception_eval.build_scorecard(folder)["publishable"])


if __name__ == "__main__":
    unittest.main()
