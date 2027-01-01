#!/usr/bin/env python3
"""Unit tests for the live-domain-proof harness."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))

from harness.baselines import predict_baseline  # noqa: E402
from harness.fake_provider import FakeProvider, reply_for, worker_answer  # noqa: E402
from harness.metrics import load_jsonl, score_predictions  # noqa: E402
from harness.models import refuse_model  # noqa: E402
from harness.run import offline_failed  # noqa: E402
from harness.scorecard import render_markdown, write_results  # noqa: E402
from harness.spend_proxy import CapReached, SpendCap  # noqa: E402


class DatasetTests(unittest.TestCase):
    def test_each_domain_has_small_licensed_splits(self) -> None:
        catalog = json.loads((ROOT / "datasets.json").read_text(encoding="utf-8"))
        self.assertGreaterEqual(len(catalog["domains"]), 3)
        self.assertLessEqual(len(catalog["domains"]), 5)
        for domain in catalog["domains"]:
            folder = ROOT / "domains" / domain["id"]
            train = load_jsonl(folder / "train.jsonl")
            hold = load_jsonl(folder / "holdout.jsonl")
            self.assertGreaterEqual(len(train), 30)
            self.assertLessEqual(len(train), 40)
            self.assertGreaterEqual(len(hold), 20)
            self.assertLessEqual(len(hold), 40)
            train_ids = {row["id"] for row in train}
            hold_ids = {row["id"] for row in hold}
            self.assertFalse(train_ids & hold_ids)
            self.assertTrue(domain["license"])
            if domain["id"] == "retail-demand":
                train_skus = {next(item["value"] for item in row["evidence"] if item["name"] == "stock_code") for row in train}
                hold_skus = {next(item["value"] for item in row["evidence"] if item["name"] == "stock_code") for row in hold}
                self.assertGreaterEqual(len(train_skus), 30)
                self.assertGreaterEqual(len(hold_skus), 20)
                self.assertFalse(train_skus & hold_skus)
                hold_weeks = {
                    (
                        next(item["value"] for item in row["evidence"] if item["name"] == "stock_code"),
                        next(item["value"] for item in row["evidence"] if item["name"] == "week_of"),
                    )
                    for row in hold
                }
                for row in train:
                    sku = next(item["value"] for item in row["evidence"] if item["name"] == "stock_code")
                    week = next(item["value"] for item in row["evidence"] if item["name"] == "week_of")
                    self.assertNotIn((sku, week), hold_weeks)
            if domain["id"] == "document-extraction":
                for row in train + hold:
                    text = next(item["value"] for item in row["evidence"] if item["name"] == "label_text")
                    self.assertIn(row["expected"]["brand_name"].lower(), text.lower())
                    self.assertNotIn("form", row["expected"])
            if domain["id"] == "incident-triage":
                def evidence_key(row):
                    return tuple((item["name"], str(item["value"])) for item in row["evidence"])
                train_keys = {evidence_key(row) for row in train}
                for row in hold:
                    self.assertNotIn(evidence_key(row), train_keys)
            self.assertTrue(domain["source_url"])
            self.assertTrue((folder / "PROVENANCE.md").exists())
            self.assertTrue((folder / "goal.txt").exists())


class MetricTests(unittest.TestCase):
    def test_accuracy_and_wape(self) -> None:
        cases = [{"id": "a", "expected": "x"}, {"id": "b", "expected": "y"}]
        scored = score_predictions({"metric": "accuracy"}, cases, ["x", "n"])
        self.assertEqual(scored["accuracy"], 0.5)
        retail = [{"id": "r", "expected": 10.0}]
        wape = score_predictions({"metric": "wape"}, retail, [12.0])
        self.assertAlmostEqual(wape["wape"], 0.2)
        self.assertAlmostEqual(wape["mae"], 2.0)
        missing = score_predictions({"metric": "wape"}, [{"id": "a", "expected": 10.0}, {"id": "b", "expected": 10.0}], [10.0, None])
        self.assertEqual(missing["errors"], 1)
        self.assertAlmostEqual(missing["wape"], 0.5)

    def test_baselines_cover_each_domain(self) -> None:
        incident = load_jsonl(ROOT / "domains" / "incident-triage" / "holdout.jsonl")[0]
        retail = load_jsonl(ROOT / "domains" / "retail-demand" / "holdout.jsonl")[0]
        support = load_jsonl(ROOT / "domains" / "support-routing" / "holdout.jsonl")[0]
        extract = load_jsonl(ROOT / "domains" / "document-extraction" / "holdout.jsonl")[0]
        train = load_jsonl(ROOT / "domains" / "incident-triage" / "train.jsonl")
        self.assertTrue(predict_baseline("incident-triage", incident, train))
        self.assertIsInstance(predict_baseline("retail-demand", retail, []), float)
        self.assertTrue(predict_baseline("support-routing", support, train))
        extracted = predict_baseline("document-extraction", extract, [])
        self.assertIn("route", extracted)
        self.assertIn("brand_name", extracted)
        self.assertNotIn("form", extract["expected"])


class FakeProviderTests(unittest.TestCase):
    def test_steward_and_worker_replies(self) -> None:
        design = json.loads(reply_for('{"messages":[{"content":"You are the steward. {\\"goal\\":\\"Route tickets\\",\\"known_answers\\":[\\"a\\",\\"b\\"]}"}]}'))
        self.assertEqual(design["allowed_answers"], ["a", "b"])
        self.assertGreaterEqual(len(design["agents"]), 2)
        prompt = '{"messages":[{"content":"Synthesize the specialist outputs evidence \\"name\\":\\"impact\\" \\"value\\":\\"1 - High\\" \\"name\\":\\"urgency\\" \\"value\\":\\"1 - High\\""}]}'
        self.assertEqual(worker_answer(prompt), "1 - Critical")

    def test_server_answers_chat_completions(self) -> None:
        fake = FakeProvider().start()
        try:
            import urllib.request

            req = urllib.request.Request(
                fake.url + "/chat/completions",
                data=json.dumps({"messages": [{"role": "user", "content": "You are the steward."}]}).encode(),
                headers={"Content-Type": "application/json"},
            )
            with urllib.request.urlopen(req, timeout=5) as resp:
                payload = json.loads(resp.read().decode())
            content = payload["choices"][0]["message"]["content"]
            self.assertIn("allowed_answers", content)
        finally:
            fake.stop()


class SpendCapTests(unittest.TestCase):
    def test_pre_call_reservation_refuses_when_nothing_is_left(self) -> None:
        cap = SpendCap(0.05, reserve=0.50)
        held = cap.take()
        self.assertGreater(held, 0)
        cap.pay(held, 0.05)
        with self.assertRaises(CapReached):
            cap.take()
        self.assertTrue(cap.snapshot()["refused"])
        self.assertLessEqual(cap.snapshot()["spent"], 0.05)


class PolicyTests(unittest.TestCase):
    def test_refuses_expensive_and_older_models(self) -> None:
        with self.assertRaises(SystemExit):
            refuse_model("google/gemini-2.5-flash")
        with self.assertRaises(SystemExit):
            refuse_model("anthropic/claude-opus-5.6")

    def test_live_requires_key_and_refuses_ci(self) -> None:
        env = os.environ.copy()
        env["CI"] = "1"
        env.pop("OPENROUTER_API_KEY", None)
        proc = subprocess.run(
            [sys.executable, str(ROOT / "harness" / "run.py")],
            cwd=str(REPO),
            env=env,
            text=True,
            capture_output=True,
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("CI", proc.stderr + proc.stdout)


class ScorecardTests(unittest.TestCase):
    def test_writes_json_and_markdown(self) -> None:
        report = {
            "mode": "offline",
            "commit": "abc",
            "spend_cap_usd": 5,
            "spent_usd": 0.01,
            "stopped_early": False,
            "worker_model": "fake-provider",
            "steward_model": "fake-provider",
            "domains": [
                {
                    "id": "incident-triage",
                    "metric": "accuracy",
                    "team": {"value": 0.5, "cost_usd": 0.0, "errors": 0},
                    "single": {"value": 0.4, "cost_usd": 0.0, "errors": 0},
                    "baseline": {"value": 0.3},
                    "build_cost_usd": 0.01,
                }
            ],
            "summary": "dry-run",
            "limitations": ["small samples"],
        }
        text = render_markdown(report)
        self.assertIn("incident-triage", text)
        self.assertIn("dry-run", text)
        live = dict(report)
        live["mode"] = "live"
        live_text = render_markdown(live)
        self.assertIn("live run", live_text)
        self.assertNotIn("did not execute the live", live_text)
        with tempfile.TemporaryDirectory() as tmp:
            write_results(Path(tmp), report)
            self.assertTrue((Path(tmp) / "results.json").exists())
            self.assertTrue((Path(tmp) / "SCORECARD.md").exists())


class OfflineHarnessTests(unittest.TestCase):
    def test_offline_end_to_end_one_domain(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            proc = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "5",
                    "--out",
                    tmp,
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            self.assertEqual(proc.returncode, 0, proc.stderr + proc.stdout)
            report = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertEqual(report["mode"], "offline")
            self.assertEqual(len(report["domains"]), 4)
            for row in report["domains"]:
                self.assertIsNone(row.get("build_error"), row.get("build_error"))
                self.assertIn("baseline", row)
                self.assertIsNone((row.get("single") or {}).get("run_error"))
                self.assertGreater((row.get("single") or {}).get("scored") or 0, 0)
            self.assertTrue((Path(tmp) / "SCORECARD.md").exists())
            scorecard = (Path(tmp) / "SCORECARD.md").read_text(encoding="utf-8")
            self.assertIn("dry-run with a fake provider", scorecard)
            self.assertNotIn("records a live run", scorecard)

    def test_spend_cap_stops_cleanly(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.02"
            ledger = str(Path(tmp) / "fake-ledger.json")
            env["LIVE_DOMAIN_PROOF_FAKE_LEDGER"] = ledger
            proc = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--domain",
                    "support-routing",
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "0.05",
                    "--out",
                    tmp,
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            report = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertTrue(report["stopped_early"] or report["domains"], proc.stderr + proc.stdout)
            self.assertLessEqual(report["spent_usd"], 0.05 + 1e-9)
            fake_spent = json.loads(Path(ledger).read_text(encoding="utf-8"))
            self.assertLessEqual(fake_spent["usd"], 0.05 + 0.02)
            self.assertTrue((Path(tmp) / "SCORECARD.md").exists())
            if report["domains"]:
                single = report["domains"][0].get("single") or {}
                if single.get("unfinished"):
                    self.assertIsNone(single.get("value"))
                    self.assertTrue(report["stopped_early"])

    def test_offline_failed_when_a_build_fails(self) -> None:
        self.assertTrue(offline_failed([]))
        self.assertTrue(
            offline_failed(
                [
                    {
                        "id": "support-routing",
                        "build_error": "steward did not return a design",
                        "single": {"scored": 0, "run_error": None},
                        "team": {"skipped": True},
                    }
                ]
            )
        )
        self.assertFalse(
            offline_failed(
                [
                    {
                        "id": "support-routing",
                        "build_error": None,
                        "single": {"scored": 24, "run_error": None},
                        "team": {"skipped": True},
                    }
                ]
            )
        )


if __name__ == "__main__":
    unittest.main()
