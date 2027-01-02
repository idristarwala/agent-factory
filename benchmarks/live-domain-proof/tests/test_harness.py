#!/usr/bin/env python3
"""Unit tests for the live-domain-proof harness."""

from __future__ import annotations

import json
import os
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))

from harness.baselines import predict_baseline, support_baseline  # noqa: E402
from harness.fake_provider import FakeProvider, reply_for, worker_answer  # noqa: E402
from harness.metrics import load_jsonl, score_predictions  # noqa: E402
from harness.seal import audit_transcripts, id_reveals_answer, strip_case  # noqa: E402
from harness.models import refuse_model, refuse_shared_roles, token_cost_usd  # noqa: E402
from harness.run import build_cost_usd, build_incomplete, eval_domain_limit, live_env, load_transcripts, offline_failed, refuse_resume_cap, saved_build  # noqa: E402
from harness.scorecard import render_markdown, write_results  # noqa: E402
from harness.spend_proxy import UPSTREAM_SECONDS, CapReached, SpendCap, limit_price  # noqa: E402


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
                train_weeks = {next(item["value"] for item in row["evidence"] if item["name"] == "week_of") for row in train}
                hold_weeks_only = {next(item["value"] for item in row["evidence"] if item["name"] == "week_of") for row in hold}
                self.assertEqual(train_weeks, {"2011-11-21"})
                self.assertEqual(hold_weeks_only, {"2011-11-28"})
                self.assertTrue(any(float(row["expected"]) == 0.0 for row in train + hold))
                self.assertGreaterEqual(len({float(row["expected"]) for row in train}), 19)
            if domain["id"] == "document-extraction":
                for row in train + hold:
                    text = next(item["value"] for item in row["evidence"] if item["name"] == "label_text")
                    self.assertIn(row["expected"]["brand_name"].lower(), text.lower())
                    self.assertNotIn("form", row["expected"])
            if domain["id"] == "incident-triage":
                for row in train + hold:
                    names = {item["name"] for item in row["evidence"]}
                    self.assertNotIn("impact", names)
                    self.assertNotIn("urgency", names)
                baseline_hits = sum(
                    1
                    for row in hold
                    if predict_baseline("incident-triage", row, train) == row["expected"]
                )
                self.assertLess(baseline_hits, len(hold))

                def evidence_key(row: dict) -> tuple:
                    return tuple((item["name"], str(item["value"])) for item in row["evidence"])

                train_keys = {evidence_key(row) for row in train}
                for row in hold:
                    self.assertNotIn(evidence_key(row), train_keys)
            for row in train + hold:
                self.assertFalse(id_reveals_answer(row), row.get("id"))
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
        zero = score_predictions({"metric": "wape"}, [{"id": "z", "expected": 0.0}], [3.0])
        self.assertIsNone(zero["wape"])
        perfect_zero = score_predictions({"metric": "wape"}, [{"id": "z", "expected": 0.0}], [0.0])
        self.assertEqual(perfect_zero["wape"], 0.0)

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

    def test_stripped_cases_and_canary_audit(self) -> None:
        case = {"id": "hold-1", "expected": "secret-label", "evidence": [{"name": "text", "value": "hello"}]}
        visible = strip_case(case)
        self.assertEqual(visible, {"text": "hello"})
        self.assertNotIn("expected", visible)
        self.assertNotIn("id", visible)
        self.assertTrue(id_reveals_answer({"id": "activate_my_card-8", "expected": "activate_my_card"}))
        empty = audit_transcripts([], canary="CANARY-LDP-test", sealed_dir=ROOT / "sealed-missing", holdout=[case], train=[])
        self.assertFalse(empty["passed"])
        clean = audit_transcripts(
            [{"phase": "build", "messages": [{"content": "train only"}], "response": {}}],
            canary="CANARY-LDP-test",
            sealed_dir=ROOT / "sealed-missing",
            holdout=[case],
            train=[{"id": "train-1", "expected": "other"}],
        )
        self.assertTrue(clean["passed"])
        leaked = audit_transcripts(
            [{"phase": "run", "messages": [{"content": "CANARY-LDP-test"}], "response": {}}],
            canary="CANARY-LDP-test",
            sealed_dir=ROOT / "sealed-missing",
            holdout=[case],
            train=[],
        )
        self.assertFalse(leaked["passed"])


class FakeProviderTests(unittest.TestCase):
    def test_steward_and_worker_replies(self) -> None:
        design = json.loads(reply_for('{"messages":[{"content":"You are the steward. {\\"goal\\":\\"Route tickets\\",\\"known_answers\\":[\\"a\\",\\"b\\"]}"}]}'))
        self.assertEqual(design["allowed_answers"], ["a", "b"])
        self.assertGreaterEqual(len(design["agents"]), 2)
        prompt = '{"messages":[{"content":"Synthesize the specialist outputs evidence \\"name\\":\\"category\\" \\"value\\":\\"Category 1\\" \\"name\\":\\"symptom\\" \\"value\\":\\"Symptom 1\\""}]}'
        self.assertEqual(worker_answer(prompt), "3 - Moderate")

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
        cap = SpendCap(0.05, reserve=0.02)
        held = cap.take()
        self.assertEqual(held, 0.02)
        cap.pay(held, 0.02)
        held = cap.take()
        cap.pay(held, 0.02)
        with self.assertRaises(CapReached):
            cap.take()
        self.assertTrue(cap.snapshot()["refused"])
        self.assertLessEqual(cap.snapshot()["spent"], 0.05)
        self.assertLess(cap.snapshot()["limit"] - cap.snapshot()["spent"], 0.02)

    def test_waiting_call_proceeds_after_held_reservation_settles(self) -> None:
        cap = SpendCap(0.15, reserve=0.10)
        first = cap.take()
        started = threading.Event()
        finished = threading.Event()
        result: dict[str, float] = {}

        def waiter() -> None:
            started.set()
            result["held"] = cap.take()
            finished.set()

        thread = threading.Thread(target=waiter)
        thread.start()
        self.assertTrue(started.wait(1))
        self.assertFalse(finished.wait(0.2))
        cap.pay(first, 0.01)
        self.assertTrue(finished.wait(1))
        self.assertEqual(result["held"], 0.10)
        cap.pay(result["held"], 0.01)
        thread.join(1)

    def test_dropped_connection_charges_the_reservation(self) -> None:
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
        from harness.spend_proxy import SpendProxy

        class DropHandler(BaseHTTPRequestHandler):
            def log_message(self, format: str, *args: object) -> None:  # noqa: A003
                return

            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                self.rfile.read(length)
                self.connection.close()

        upstream = ThreadingHTTPServer(("127.0.0.1", 0), DropHandler)
        thread = threading.Thread(target=upstream.serve_forever, daemon=True)
        thread.start()
        cap = SpendCap(0.10, reserve=0.02)
        proxy = SpendProxy(f"http://127.0.0.1:{upstream.server_address[1]}", "k", cap).start()
        try:
            reached = 0
            for _ in range(20):
                req = urllib.request.Request(
                    proxy.url + "/chat/completions",
                    data=b'{"model":"google/gemini-3.8-flash","messages":[],"max_tokens":10000}',
                    headers={"Content-Type": "application/json"},
                )
                try:
                    urllib.request.urlopen(req, timeout=5)
                except Exception:
                    pass
                reached += 1
                if cap.snapshot()["refused"]:
                    break
            self.assertLess(reached, 20)
            self.assertGreater(cap.snapshot()["spent"], 0)
            self.assertLessEqual(cap.snapshot()["spent"], 0.10 + 1e-9)
        finally:
            proxy.stop()
            upstream.shutdown()
            upstream.server_close()

    def test_unreadable_reply_charges_the_reservation(self) -> None:
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
        from harness.spend_proxy import SpendProxy

        class BadHandler(BaseHTTPRequestHandler):
            def log_message(self, format: str, *args: object) -> None:  # noqa: A003
                return

            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                self.rfile.read(length)
                body = b"not-json"
                self.send_response(200)
                self.send_header("Content-Type", "text/plain")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        upstream = ThreadingHTTPServer(("127.0.0.1", 0), BadHandler)
        thread = threading.Thread(target=upstream.serve_forever, daemon=True)
        thread.start()
        cap = SpendCap(0.10, reserve=0.02)
        proxy = SpendProxy(f"http://127.0.0.1:{upstream.server_address[1]}", "k", cap).start()
        try:
            refused = False
            for _ in range(5):
                req = urllib.request.Request(
                    proxy.url + "/chat/completions",
                    data=b'{"model":"google/gemini-3.8-flash","messages":[],"max_tokens":10000}',
                    headers={"Content-Type": "application/json"},
                )
                try:
                    with urllib.request.urlopen(req, timeout=5) as resp:
                        self.assertEqual(resp.status, 200)
                except urllib.error.HTTPError as exc:
                    self.assertEqual(exc.code, 402)
                    refused = True
                    break
            self.assertTrue(refused)
            self.assertGreater(cap.snapshot()["spent"], 0)
            self.assertLessEqual(cap.snapshot()["spent"], 0.10 + 1e-9)
        finally:
            proxy.stop()
            upstream.shutdown()
            upstream.server_close()

    def test_arbiter_call_near_the_cap_is_refused_before_it_is_sent(self) -> None:
        from harness.spend_proxy import prepare_request

        raw, reserve, model = prepare_request(
            b'{"model":"openai/gpt-6.3-astra","messages":[{"role":"user","content":"decide"}],"max_tokens":10000}'
        )
        self.assertEqual(model, "openai/gpt-6.3-astra")
        self.assertGreater(reserve, 0.40)
        self.assertIn(b"10000", raw)
        cap = SpendCap(0.20, reserve=0.02)
        with self.assertRaises(CapReached):
            cap.take(reserve)
        self.assertTrue(cap.snapshot()["refused"])
        self.assertEqual(cap.snapshot()["spent"], 0.0)

    def test_eval_limit_keeps_headroom_for_the_factory_reservation(self) -> None:
        self.assertEqual(eval_domain_limit(1.6, 2.6, 1.6), 1.6 + 2.6 + 5.0)
        self.assertGreater(eval_domain_limit(1.6, 2.6, 1.6) - 1.6, 2.0)
        self.assertIsNone(eval_domain_limit(5.0, 5.0, 5.0))
        self.assertIsNone(eval_domain_limit(2.5, 2.0, 2.5))

    def test_budget_short_build_is_incomplete(self) -> None:
        build = {
            "status": "ready",
            "team_kept": False,
            "reason": "one agent runs",
            "single": {"total": 12, "correct": 0, "misses": []},
            "team": {
                "total": 12,
                "correct": 0,
                "misses": [{"case_id": "a", "error": "committed spending would exceed the domain limit"}],
            },
        }
        self.assertIn("spending", build_incomplete(build, False) or "")
        self.assertIsNone(
            build_incomplete(
                {
                    "status": "ready",
                    "team_kept": False,
                    "reason": "one agent runs",
                    "single": {"total": 12, "correct": 8, "misses": []},
                    "team": {"total": 12, "correct": 7, "misses": []},
                },
                False,
            )
        )

    def test_resume_cap_must_exceed_recorded_spend(self) -> None:
        with self.assertRaises(SystemExit):
            refuse_resume_cap(3.77, 3.77)
        with self.assertRaises(SystemExit):
            refuse_resume_cap(3.0, 3.77)
        refuse_resume_cap(10.0, 3.77)

    def test_missing_build_record_does_not_charge_the_remaining_cap(self) -> None:
        self.assertEqual(build_cost_usd(None, None, None), 0.0)
        self.assertEqual(build_cost_usd(1.7058, None, 2.1240), 2.1240)
        self.assertEqual(build_cost_usd(1.7058, 1.71, None), 1.71)

    def test_saved_build_reads_the_work_database(self) -> None:
        import sqlite3

        with tempfile.TemporaryDirectory() as tmp:
            db = Path(tmp) / "incident-triage.db"
            con = sqlite3.connect(db)
            con.execute("CREATE TABLE records (kind TEXT, id TEXT, body TEXT, tenant_id TEXT)")
            con.execute(
                "INSERT INTO records VALUES ('swarm_build', 'build_1', ?, '')",
                (json.dumps({"id": "build_1", "status": "building", "cost_usd": 1.7058, "updated_at": "2027-01-01T18:00:00Z"}),),
            )
            con.commit()
            con.close()
            found = saved_build(db)
            self.assertIsNotNone(found)
            self.assertEqual(found["id"], "build_1")
            self.assertEqual(found["cost_usd"], 1.7058)


class PolicyTests(unittest.TestCase):
    def test_refuses_expensive_and_older_models(self) -> None:
        with self.assertRaises(SystemExit):
            refuse_model("google/gemini-2.5-flash")
        with self.assertRaises(SystemExit):
            refuse_model("anthropic/claude-opus-5.6")
        refuse_model("openai/gpt-6.3-astra", "arbiter")
        with self.assertRaises(SystemExit):
            refuse_model("openai/gpt-6.3-astra", "worker")

    def test_the_factory_waits_longer_than_the_proxy(self) -> None:
        # Otherwise a slow reply is paid for, thrown away, and asked for again.
        env = live_env({}, "key", "http://127.0.0.1:1")
        self.assertGreater(int(env["AGENT_FACTORY_HTTP_TIMEOUT"].rstrip("s")), UPSTREAM_SECONDS)

    def test_a_call_cannot_cost_more_than_its_reservation(self) -> None:
        # The hosts of one open model charge different prices.
        body = json.loads(limit_price(b'{"model":"moonshotai/kimi-k3.1-pro"}', "moonshotai/kimi-k3.1-pro"))
        self.assertEqual(body["provider"]["max_price"], {"prompt": 2.0, "completion": 10.0})
        self.assertEqual(limit_price(b"{}", "someone/else"), b"{}")

    def test_steward_judge_and_arbiter_must_differ(self) -> None:
        refuse_shared_roles("moonshotai/kimi-k3.1-pro", "mistralai/mistral-large-4-0", "deepseek/deepseek-v4-pro-0813")
        with self.assertRaises(SystemExit):
            refuse_shared_roles("moonshotai/kimi-k3.1-pro", "moonshotai/kimi-k3.1-pro", "deepseek/deepseek-v4-pro-0813")

    def test_each_role_is_priced_at_its_own_catalog_rate(self) -> None:
        self.assertAlmostEqual(token_cost_usd("deepseek/deepseek-v4.1-flash-1214", 1_000_000, 1_000_000), 1.5)
        self.assertAlmostEqual(token_cost_usd("mistralai/mistral-large-4-0", 1_000_000, 1_000_000), 2.8)
        self.assertAlmostEqual(token_cost_usd("deepseek/deepseek-v4-pro-0813", 1_000_000, 1_000_000), 5.28)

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

    def test_shared_role_models_are_refused_before_a_live_run(self) -> None:
        proc = subprocess.run(
            [
                sys.executable,
                str(ROOT / "harness" / "run.py"),
                "--steward-model",
                "moonshotai/kimi-k3.1-pro",
                "--judge-model",
                "moonshotai/kimi-k3.1-pro",
                "--arbiter-model",
                "deepseek/deepseek-v4-pro-0813",
            ],
            cwd=str(REPO),
            env={k: v for k, v in os.environ.items() if k not in {"CI", "GITHUB_ACTIONS"}},
            text=True,
            capture_output=True,
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("different models", proc.stderr + proc.stdout)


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
        live["steward_model"] = "moonshotai/kimi-k3.1-pro"
        live["judge_model"] = "mistralai/mistral-large-4-0"
        live["arbiter_model"] = "deepseek/deepseek-v4-pro-0813"
        live_text = render_markdown(live)
        self.assertIn("Steward: `moonshotai/kimi-k3.1-pro`", live_text)
        self.assertIn("Judge: `mistralai/mistral-large-4-0`", live_text)
        self.assertIn("Arbiter: `deepseek/deepseek-v4-pro-0813`", live_text)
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
            self.assertTrue(report.get("audit", {}).get("passed"), report.get("audit"))
            visible = load_jsonl(Path(tmp) / "work" / "support-routing" / "agent" / "holdout-cases.jsonl")
            self.assertTrue(visible)
            self.assertEqual(set(visible[0]), {"text"})
            transcripts = (Path(tmp) / "transcripts.jsonl").read_text(encoding="utf-8")
            self.assertTrue(transcripts.strip())
            for row in load_jsonl(ROOT / "domains" / "support-routing" / "holdout.jsonl"):
                self.assertNotIn(row["id"], transcripts)
                self.assertNotIn(str(row["expected"]), row["id"])

    def test_spend_cap_stops_cleanly(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.005"  # below the cheapest reservation, as a real price is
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
                    "0.25",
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
            self.assertLessEqual(report["spent_usd"], 0.25 + 1e-9)
            fake_spent = json.loads(Path(ledger).read_text(encoding="utf-8"))
            self.assertLessEqual(fake_spent["usd"], 0.25 + 1e-9)
            self.assertTrue((Path(tmp) / "SCORECARD.md").exists())
            if report["domains"]:
                single = report["domains"][0].get("single") or {}
                if single.get("unfinished"):
                    self.assertIsNone(single.get("value"))
                    self.assertTrue(report["stopped_early"])

    def test_two_domains_keep_team_scores_when_the_cap_covers_them(self) -> None:
        # At $0.01 per fake call, two domains cost about $7. A $10 cap covers
        # that real cost. The old tight factory limit still refused the team eval.
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.01"
            proc = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--domain",
                    "incident-triage",
                    "--domain",
                    "support-routing",
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "10",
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
            self.assertEqual([row["id"] for row in report["domains"]], ["incident-triage", "support-routing"])
            self.assertFalse(report["stopped_early"])
            self.assertLessEqual(report["spent_usd"], 10.0 + 1e-9)
            kept = 0
            for row in report["domains"]:
                self.assertIsNone(row.get("build_error"), row.get("build_error"))
                self.assertGreater((row.get("single") or {}).get("scored") or 0, 0)
                self.assertFalse((row.get("single") or {}).get("unfinished"))
                if row.get("team_kept"):
                    kept += 1
                    team = row.get("team") or {}
                    self.assertFalse(team.get("unfinished"), team)
                    self.assertIsNone(team.get("run_error"), team.get("run_error"))
                    self.assertGreater(team.get("scored") or 0, 0)
            self.assertEqual(kept, 2)

    def test_second_domain_budget_stop_is_unfinished_not_single_agent(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.01"
            proc = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--domain",
                    "incident-triage",
                    "--domain",
                    "support-routing",
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "4.20",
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
            self.assertTrue(report["stopped_early"], proc.stderr + proc.stdout)
            self.assertLessEqual(report["spent_usd"], 4.20 + 1e-9)
            self.assertGreaterEqual(len(report["domains"]), 2, report)
            second = report["domains"][1]
            self.assertEqual(second["id"], "support-routing")
            self.assertTrue(second.get("unfinished") or second.get("build_error"), second)
            team = second.get("team") or {}
            self.assertFalse(team.get("skipped"), team)
            self.assertNotIn("kept a single agent", str(team.get("reason") or ""))
            self.assertIsNone(team.get("value"))
            self.assertIsNone((second.get("single") or {}).get("value"))
            scorecard = (Path(tmp) / "SCORECARD.md").read_text(encoding="utf-8")
            self.assertIn("Stopped early: `True`", scorecard)
            self.assertNotIn("kept a single agent", scorecard)

    def test_resume_keeps_finished_domains_and_counts_prior_spend(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.01"
            first = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--domain",
                    "incident-triage",
                    "--domain",
                    "support-routing",
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "4.20",
                    "--out",
                    tmp,
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            self.assertNotEqual(first.returncode, 0, first.stderr + first.stdout)
            before = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertTrue(before["stopped_early"])
            self.assertTrue((Path(tmp) / "spend.json").exists())
            finished = before["domains"][0]
            self.assertEqual(finished["id"], "incident-triage")
            self.assertFalse(finished.get("unfinished"))
            unfinished = before["domains"][1]
            self.assertEqual(unfinished["id"], "support-routing")
            self.assertTrue(unfinished.get("unfinished") or unfinished.get("build_error"))
            spent_before = float(before["spent_usd"])
            refused = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--resume",
                    tmp,
                    "--spend-cap-usd",
                    str(spent_before),
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=60,
            )
            self.assertNotEqual(refused.returncode, 0)
            self.assertIn("higher than spend", refused.stderr + refused.stdout)
            resumed = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--resume",
                    tmp,
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "10",
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            self.assertEqual(resumed.returncode, 0, resumed.stderr + resumed.stdout)
            after = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertFalse(after["stopped_early"])
            self.assertEqual(after["domains"][0]["build"]["id"], finished["build"]["id"])
            self.assertEqual(after["domains"][0]["single"]["value"], finished["single"]["value"])
            second = after["domains"][1]
            self.assertFalse(second.get("unfinished"))
            self.assertIsNone(second.get("build_error"))
            self.assertGreater((second.get("single") or {}).get("scored") or 0, 0)
            self.assertGreaterEqual(after["spent_usd"], spent_before)
            self.assertLessEqual(after["spent_usd"], 10.0 + 1e-9)
            self.assertEqual(len(after["attempts"]), 2)
            self.assertEqual(after["attempts"][0]["cap_usd"], 4.2)
            self.assertEqual(after["attempts"][1]["cap_usd"], 10)
            self.assertAlmostEqual(after["attempts"][1]["spent_before_usd"], spent_before)
            scorecard = (Path(tmp) / "SCORECARD.md").read_text(encoding="utf-8")
            self.assertIn("Attempt 1: cap `4.2`", scorecard)
            self.assertIn("Attempt 2: cap `10.0`", scorecard)

    def test_a_killed_run_keeps_its_model_calls_for_the_audit(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            command = [sys.executable, str(ROOT / "harness" / "run.py"), "--offline", "--rounds", "1", "--spend-cap-usd", "20"]
            saved = Path(tmp) / "transcripts.jsonl"
            first = subprocess.Popen(
                command + ["--domain", "support-routing", "--out", tmp],
                cwd=str(REPO),
                env=env,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                start_new_session=True,
            )
            try:
                deadline = time.monotonic() + 120
                # The build is done and its cases are being scored.
                while time.monotonic() < deadline and not (saved.exists() and '"phase": "single"' in saved.read_text(encoding="utf-8")):
                    time.sleep(0.01)
            finally:
                os.killpg(first.pid, signal.SIGKILL)
                first.wait()
            before = load_transcripts(saved)
            self.assertTrue(before)
            stopped = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertIn("Transcript audit: `not run yet`", (Path(tmp) / "SCORECARD.md").read_text(encoding="utf-8"))
            resumed = subprocess.run(command + ["--resume", tmp], cwd=str(REPO), env=env, text=True, capture_output=True, timeout=300)
            self.assertEqual(resumed.returncode, 0, resumed.stderr + resumed.stdout)
            after = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertEqual(after["canary"], stopped["canary"])
            self.assertTrue(after["audit"]["passed"], after["audit"])
            self.assertEqual(load_transcripts(saved)[: len(before)], before)

            saved.unlink()
            lost = subprocess.run(command + ["--resume", tmp], cwd=str(REPO), env=env, text=True, capture_output=True, timeout=300)
            self.assertNotEqual(lost.returncode, 0)
            self.assertFalse(json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))["audit"]["passed"])

    def test_a_cut_off_last_call_does_not_block_a_resume(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "transcripts.jsonl"
            path.write_text('{"a": 1}\n{"b": ', encoding="utf-8")
            self.assertEqual(load_transcripts(path), [{"a": 1}])
            path.write_text('{"a": \n{"b": 2}\n', encoding="utf-8")
            with self.assertRaises(json.JSONDecodeError):
                load_transcripts(path)

    def test_resume_runs_domains_the_first_attempt_never_reached(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.01"
            first = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "2.50",
                    "--out",
                    tmp,
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            self.assertNotEqual(first.returncode, 0, first.stderr + first.stdout)
            before = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertEqual(before["selected_domains"], ["incident-triage", "retail-demand", "support-routing", "document-extraction"])
            self.assertEqual(before["domains"][0]["id"], "incident-triage")
            self.assertTrue(before["domains"][0].get("unfinished") or before["stopped_early"])
            self.assertLess(len(before["domains"]), 4)
            resumed = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--resume",
                    tmp,
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "20",
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            self.assertEqual(resumed.returncode, 0, resumed.stderr + resumed.stdout)
            after = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            self.assertEqual([row["id"] for row in after["domains"]], before["selected_domains"])
            self.assertFalse(after["stopped_early"])
            for row in after["domains"]:
                self.assertFalse(row.get("unfinished"), row.get("id"))
                self.assertGreater((row.get("single") or {}).get("scored") or 0, 0)
            self.assertLessEqual(after["spent_usd"], 20.0 + 1e-9)

    def test_resume_after_a_cut_team_eval_keeps_the_team_score(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        with tempfile.TemporaryDirectory() as tmp:
            env = os.environ.copy()
            env["AGENT_FACTORY_BIN"] = str(binary)
            env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.01"
            first = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--domain",
                    "support-routing",
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "2.70",
                    "--out",
                    tmp,
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            self.assertNotEqual(first.returncode, 0, first.stderr + first.stdout)
            before = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            row = before["domains"][0]
            self.assertTrue(row.get("team_kept"), row.get("build"))
            self.assertTrue((row.get("team") or {}).get("unfinished"), row.get("team"))
            resumed = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "harness" / "run.py"),
                    "--offline",
                    "--resume",
                    tmp,
                    "--rounds",
                    "1",
                    "--spend-cap-usd",
                    "12",
                ],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )
            self.assertEqual(resumed.returncode, 0, resumed.stderr + resumed.stdout)
            after = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
            team = after["domains"][0].get("team") or {}
            single = after["domains"][0].get("single") or {}
            self.assertFalse(team.get("unfinished"), team)
            # The fake team answers with the keyword rule, and the fake single agent always says card_arrival.
            holdout = load_jsonl(ROOT / "domains" / "support-routing" / "holdout.jsonl")
            by_rule = [support_baseline(case, "card_arrival") == case["expected"] for case in holdout]
            by_habit = [case["expected"] == "card_arrival" for case in holdout]
            self.assertAlmostEqual(team.get("value"), sum(by_rule) / len(holdout))
            self.assertAlmostEqual(single.get("value"), sum(by_habit) / len(holdout))
            self.assertGreater(team.get("value"), single.get("value"))

    def test_resume_from_each_stop_matches_an_uninterrupted_run(self) -> None:
        binary = REPO / "agent-factory"
        if not binary.exists():
            subprocess.run(["go", "build", "-o", str(binary), "./cmd/agent-factory"], cwd=str(REPO), check=True)
        env = os.environ.copy()
        env["AGENT_FACTORY_BIN"] = str(binary)
        env["LIVE_DOMAIN_PROOF_FAKE_COST"] = "0.01"

        def run(args: list[str], out: str) -> subprocess.CompletedProcess[str]:
            return subprocess.run(
                [sys.executable, str(ROOT / "harness" / "run.py"), "--offline", "--rounds", "1", "--out", out, *args],
                cwd=str(REPO),
                env=env,
                text=True,
                capture_output=True,
                timeout=300,
            )

        with tempfile.TemporaryDirectory() as baseline_dir:
            baseline_proc = run(["--domain", "incident-triage", "--domain", "support-routing", "--spend-cap-usd", "20"], baseline_dir)
            self.assertEqual(baseline_proc.returncode, 0, baseline_proc.stderr + baseline_proc.stdout)
            baseline = json.loads((Path(baseline_dir) / "results.json").read_text(encoding="utf-8"))

        # Two stops keep CI short: one during the first domain, and one after it
        # finishes with the second domain not yet done. The other resume tests
        # cover a cut team eval and domains the first run never reached.
        for cap in ("2.50", "4.20"):
            with self.subTest(cap=cap):
                with tempfile.TemporaryDirectory() as tmp:
                    first = run(["--domain", "incident-triage", "--domain", "support-routing", "--spend-cap-usd", cap], tmp)
                    self.assertNotEqual(first.returncode, 0, first.stderr + first.stdout)
                    before = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
                    self.assertTrue(before["stopped_early"] or not before["domains"], before)
                    finished_ids = {
                        row["id"]: row["build"]["id"]
                        for row in before["domains"]
                        if row.get("build") and not row.get("unfinished") and not row.get("build_error")
                    }
                    resumed = run(["--resume", tmp, "--spend-cap-usd", "20"], tmp)
                    self.assertEqual(resumed.returncode, 0, resumed.stderr + resumed.stdout)
                    after = json.loads((Path(tmp) / "results.json").read_text(encoding="utf-8"))
                    self.assertFalse(after["stopped_early"], after.get("stop_reason"))
                    self.assertEqual([row["id"] for row in after["domains"]], ["incident-triage", "support-routing"])
                    for got, want in zip(after["domains"], baseline["domains"]):
                        self.assertEqual(got.get("team_kept"), want.get("team_kept"), got["id"])
                        self.assertEqual((got.get("team") or {}).get("value"), (want.get("team") or {}).get("value"), got["id"])
                        self.assertEqual((got.get("single") or {}).get("value"), (want.get("single") or {}).get("value"), got["id"])
                        if got["id"] in finished_ids:
                            self.assertEqual(got["build"]["id"], finished_ids[got["id"]])
                    self.assertLessEqual(after["spent_usd"], 20.0 + 1e-9)
                    stopped_spend = float(before["spent_usd"])
                    baseline_spend = float(baseline["spent_usd"])
                    if stopped_spend > 0.05:
                        # A finished domain must not be paid for twice.
                        self.assertLess(after["spent_usd"], stopped_spend + baseline_spend - 0.05)
                    else:
                        self.assertLessEqual(after["spent_usd"], baseline_spend + 0.05)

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
        self.assertTrue(
            offline_failed(
                [
                    {
                        "id": "support-routing",
                        "unfinished": True,
                        "build_error": "spend cap reached during the build",
                        "single": {"scored": 0, "unfinished": True, "value": None},
                        "team": {"unfinished": True, "skipped": False, "value": None},
                    }
                ]
            )
        )


if __name__ == "__main__":
    unittest.main()
