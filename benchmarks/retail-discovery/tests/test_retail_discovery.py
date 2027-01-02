from __future__ import annotations

import copy
import json
import os
import sys
import tempfile
import unittest
import urllib.error
import urllib.request
from collections import Counter, defaultdict
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(HERE))

import agent  # noqa: E402
import audit  # noqa: E402
import factory  # noqa: E402
import generate  # noqa: E402
import real_slice  # noqa: E402
import run  # noqa: E402
import score  # noqa: E402
import statistical  # noqa: E402

MANIFEST = generate.MANIFEST


def perfect(sealed: dict) -> list[dict]:
    """What an agent that found everything would hand in."""
    return [{
        "context": t["context"], "from": t["from"], "variables": t["facets"][0]["variables"],
        "relationship": t["facets"][0]["relationships"][0],
        "cause": {"table": t["cause"]["tables"][0], "entity": t["cause"]["entity"]}, "impact_usd": t["impact_usd"],
    } for t in sealed["truths"]]


class Bench(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.holder = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cls.holder.cleanup)
        cls.agent_dir, cls.sealed_dir = Path(cls.holder.name) / "agent", Path(cls.holder.name) / "sealed"
        cls.made = generate.generate(cls.agent_dir, cls.sealed_dir, MANIFEST["practice_seed"])
        cls.sealed = {p.stem: json.loads(p.read_text()) for p in cls.sealed_dir.glob("*.json")}

    def rows(self, dataset: str, name: str) -> list[dict]:
        return statistical.rows(self.agent_dir / dataset, name)

    def planted(self, problem: str):
        for dataset, sealed in self.sealed.items():
            for truth in sealed["truths"]:
                if truth["problem"] == problem:
                    yield dataset, truth


class DataTest(Bench):
    def test_same_seed_gives_the_same_data_and_another_seed_does_not(self):
        with tempfile.TemporaryDirectory() as folder:
            again = generate.generate(Path(folder) / "a", Path(folder) / "s", MANIFEST["practice_seed"])
            other = generate.generate(Path(folder) / "b", Path(folder) / "t", None)
        self.assertEqual(self.made, again)
        self.assertNotEqual(self.made["commitment"], other["commitment"])
        self.assertFalse(other["practice"])

    def test_every_segment_has_tables_and_every_problem_crosses_tables(self):
        tables = {name for names in MANIFEST["segments"].values() for name in names} | {"stores", "products"}
        self.assertEqual(tables, set(MANIFEST["tables"]))
        self.assertLessEqual({"pricing_promotions", "returns_shrink", "labor", "ecommerce"}, set(MANIFEST["segments"]))
        planted = Counter(t["problem"] for s in self.sealed.values() for t in s["truths"])
        self.assertEqual(planted, {name: 2 for name in generate.PROBLEMS})
        segment = {table: name for name, tables in MANIFEST["segments"].items() for table in tables}
        crossing = set()
        for sealed in self.sealed.values():
            for truth in sealed["truths"]:
                used = {v.split(".")[0] for facet in truth["facets"] for v in facet["variables"]} | set(truth["cause"]["tables"])
                self.assertGreater(len(used), 1, truth["problem"])
                if len({segment[t] for t in used if t in segment}) > 1:
                    crossing.add(truth["problem"])
        self.assertGreaterEqual(len(crossing), 6)
        self.assertEqual({t["class"] for s in self.sealed.values() for t in s["truths"]}, {"slice", "range", "relational", "parametric", "systemic"})

    def test_tables_match_the_schema_and_have_the_same_size_everywhere(self):
        sizes = defaultdict(set)
        for dataset in self.sealed:
            for name, columns in MANIFEST["tables"].items():
                found = self.rows(dataset, name)
                self.assertEqual(list(found[0]), list(columns))
                sizes[name].add(len(found))
        self.assertEqual({name for name, seen in sizes.items() if len(seen) > 1}, {"returns"})

    def test_problems_the_statistics_miss_are_still_in_the_tables(self):
        for dataset, truth in self.planted("discount_taken_twice"):
            offers = defaultdict(list)
            for r in self.rows(dataset, "promotions"):
                offers[r["product_id"], r["region"]].append(r)
            region = {r["store_id"]: r["region"] for r in self.rows(dataset, "stores")}
            steps = defaultdict(list)
            for r in self.rows(dataset, "price_history"):
                if r["channel"] == "store":
                    steps[r["product_id"]].append((r["effective_from"], float(r["list_price"])))
            gaps = {True: [], False: []}
            for r in self.rows(dataset, "sales"):
                for promo in offers[r["product_id"], region[r["store_id"]]]:
                    if promo["start_date"] <= r["date"] <= promo["end_date"]:
                        asked = max(s for s in steps[r["product_id"]] if s[0] <= r["date"])[1] * (1 - int(promo["discount_pct"]) / 100)
                        gaps[r["date"] >= truth["from"]].append(1 - float(r["net_price"]) / asked)
            self.assertLess(max(gaps[False]), 0.01)
            self.assertGreater(min(gaps[True]), 0.05)
        for dataset, truth in self.planted("promotion_takes_sales"):
            promoted, hurt, region = truth["cause"]["entity"]["product_id"], truth["context"]["product_id"], truth["context"]["region"]
            stores = {r["store_id"] for r in self.rows(dataset, "stores") if r["region"] == region}
            windows = [(r["start_date"], r["end_date"]) for r in self.rows(dataset, "promotions") if r["product_id"] == promoted and r["region"] == region]
            sold = {True: [], False: []}
            for r in self.rows(dataset, "sales"):
                if r["product_id"] == hurt and r["store_id"] in stores:
                    sold[any(a <= r["date"] <= b for a, b in windows)].append(int(r["units"]))
            self.assertLess(sum(sold[True]) / len(sold[True]), 0.6 * sum(sold[False]) / len(sold[False]))
        for dataset, truth in self.planted("shrink_short_staffed"):
            kind = {r["product_id"]: r["category"] for r in self.rows(dataset, "products")}
            book = {(r["date"], r["store_id"], r["product_id"]): int(r["on_hand_units"]) for r in self.rows(dataset, "stock_book")}
            missing = {True: 0, False: 0}
            for r in self.rows(dataset, "cycle_counts"):
                if r["date"] > truth["from"]:
                    here = r["store_id"] == truth["context"]["store_id"] and kind[r["product_id"]] == truth["context"]["category"]
                    missing[here] += book[r["date"], r["store_id"], r["product_id"]] - int(r["counted_units"])
            self.assertGreater(missing[True], 100)


class LeakTest(Bench):
    def test_nothing_sealed_is_in_the_agents_data(self):
        self.assertEqual(audit.audit_inputs(self.agent_dir, self.sealed_dir), [])

    def test_planted_leaks_are_caught(self):
        dataset, sealed = next(iter(self.sealed.items()))
        for text in (sealed["canary"], "phantom_stock", str(self.sealed_dir.resolve()), MANIFEST["practice_seed"], f"{dataset}.json"):
            with self.subTest(text=text), tempfile.TemporaryDirectory() as folder:
                (Path(folder) / "stores.csv").write_text(f"store_id\n{text}\n")
                self.assertTrue(audit.audit_inputs(Path(folder), self.sealed_dir))
        with tempfile.TemporaryDirectory() as folder:
            (Path(folder) / ".git").mkdir()
            self.assertTrue(audit.audit_inputs(Path(folder), self.sealed_dir))

    def test_transcripts_are_audited_and_a_missing_one_fails(self):
        clean = {dataset: [{"role": "assistant", "content": '{"findings": []}'}] for dataset in self.sealed}
        self.assertTrue(audit.audit_transcripts(clean, self.sealed_dir)["passes"])
        dataset = next(iter(clean))
        for entry in ({"role": "assistant", "content": f"it says {self.sealed[dataset]['canary']}"}, {"role": "tool", "content": {"rows": [["Phantom_Stock"]]}}):
            self.assertFalse(audit.audit_transcripts({**clean, dataset: [entry]}, self.sealed_dir)["passes"])
        self.assertFalse(audit.audit_transcripts({**clean, dataset: []}, self.sealed_dir)["passes"])
        del clean[dataset]
        self.assertFalse(audit.audit_transcripts(clean, self.sealed_dir)["passes"])

    def test_answers_must_stay_apart_and_outside_the_repository(self):
        with tempfile.TemporaryDirectory() as folder:
            base = Path(folder)
            for agents, sealed in ((base, base / "s"), (base / "a", base), (base / "a", base / "a")):
                with self.assertRaises(SystemExit):
                    generate.generate(agents, sealed, None)
            with self.assertRaises(SystemExit):
                generate.generate(base / "a", HERE / "sealed", None)
            self.assertFalse((HERE / "sealed").exists())
        self.assertEqual(self.sealed_dir.stat().st_mode & 0o077, 0)
        self.assertEqual((self.sealed_dir / "seed").stat().st_mode & 0o077, 0)

    def test_sql_is_the_only_tool_and_only_reads(self):
        tables = agent.Tables(self.agent_dir / next(iter(self.sealed)))
        self.addCleanup(tables.close)
        self.assertEqual(tables.query("SELECT COUNT(*) FROM stores")["rows"], [(12,)])
        secret = self.sealed_dir / "seed"
        for sql in (
            f"ATTACH '{secret}' AS x", "DELETE FROM stores", "CREATE TABLE x (a)", "PRAGMA database_list", "SELECT load_extension('x')",
            f"SELECT readfile('{secret}')", f"VACUUM INTO '{secret}.copy'", "SELECT 1; SELECT 2", "",
        ):
            with self.subTest(sql=sql):
                self.assertIn("error", tables.query(sql))
        self.assertTrue(tables.query("SELECT * FROM sales")["more_rows"])


class ScoreTest(Bench):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        path = Path(self.folder.name)
        (path / "stores.csv").write_text("store_id,region\nS1,north\nS2,south\n")
        (path / "products.csv").write_text("product_id,category,supplier_id\nP1,dairy,V1\nP2,dairy,V2\nP3,snacks,V2\n")
        (path / "suppliers.csv").write_text("supplier_id,country\nV1,US\nV2,CA\n")
        self.places = score.Places(path)

        def truth(context, variables, word, impact):
            return {"problem": str(context), "context": context, "from": "2026-05-01", "impact_usd": impact,
                    "facets": [{"variables": variables, "relationships": [word], "primary": True, "context": context}],
                    "cause": {"tables": [variables[0].split(".")[0]], "entity": context}}

        self.small = {"kind": "planted", "truths": [
            truth({"store_id": "S1", "category": "dairy"}, ["a.x", "b.y"], "falls", 300.0),
            truth({"supplier_id": "V2"}, ["c.z"], "rises", 100.0),
        ]}

    def test_hand_worked_example(self):
        findings = [
            # Another name for the same place, one of two variables, and the right cause.
            {"context": {"region": "north", "category": "dairy"}, "from": "2026-05-08", "variables": ["a.x"], "relationship": "falls",
             "cause": {"table": "a", "entity": {"store_id": "S1", "category": "dairy"}}, "impact_usd": 200},
            # All four places of the supplier plus two others: 4 of 6. The date is too far off, and there is no cause.
            {"context": {}, "from": "2026-07-01", "variables": ["c.z"], "relationship": "rises", "impact_usd": 250},
            {"context": {"store_id": "S2"}, "variables": ["a.x"], "relationship": "falls"},
        ]
        got = score.score_dataset(findings, self.small, self.places)
        self.assertEqual((got["true"], got["false"], got["with_cause"]), (2, 1, 1))
        self.assertEqual((got["pairs"], got["pairs_right"], got["impact_close"]), (1, 0, 1))
        first, second = (1 + 2 / 3 + 1) / 3, (4 / 6 * 0.5 + 1 + 1) / 3
        self.assertAlmostEqual(got["specificity"], (first + second - 0.5) / 2, places=4)

    def test_many_broad_findings_score_below_one_precise_finding(self):
        precise = perfect(self.small)[:1]
        broad = [
            {"context": context, "variables": variables, "relationship": word}
            for context in ({}, {"store_id": "S1"}, {"store_id": "S2"}, {"category": "dairy"}, {"supplier_id": "V2"})
            for variables in (["a.x", "b.y"], ["c.z"]) for word in generate.RELATIONSHIPS
        ]
        one, many = (score.score_dataset(f, self.small, self.places) for f in (precise, broad))
        self.assertGreaterEqual(many["true"], one["true"])
        self.assertGreater(one["specificity"], 0.4)
        self.assertLess(many["specificity"], 0)

    def test_a_repeated_finding_and_a_swapped_direction_are_false(self):
        good = perfect(self.small)[0]
        got = score.score_dataset([good, good, {**good, "relationship": "rises"}], self.small, self.places)
        self.assertEqual((got["true"], got["false"]), (1, 2))

    def test_perfect_answers_score_perfectly_and_order_does_not_matter(self):
        answers = {d: {"findings": perfect(s)} for d, s in self.sealed.items()}
        flipped = {d: {"findings": a["findings"][::-1]} for d, a in answers.items()}
        for given in (answers, flipped):
            s = score.score_run(given, self.agent_dir, self.sealed_dir, 1.8, 40)["summary"]
            self.assertEqual((s["recall"]["problems"], s["recall"]["problems_with_cause"], s["impact"]["ranking_accuracy"], s["specificity"]), (1, 1, 1, 1))
            self.assertEqual((s["fdr_gate"], s["cost"]["usd_per_true_finding"]), ("pass", 0.1))

    def test_false_findings_fail_the_gate_on_planted_quiet_and_holiday_data(self):
        answers = {d: {"findings": perfect(s)} for d, s in self.sealed.items()}
        wrong = {"context": {}, "variables": ["calendar.holiday"], "relationship": "rises"}
        for kind in score.KINDS:
            given = copy.deepcopy(answers)
            for dataset, sealed in self.sealed.items():
                if sealed["kind"] == kind:
                    given[dataset]["findings"].append(wrong)
            s = score.score_run(given, self.agent_dir, self.sealed_dir)["summary"]
            self.assertEqual(s["fdr_gate"], "fail")
            self.assertEqual([k for k, v in s["false_discoveries"].items() if not v["passes"]], [kind])
            self.assertEqual(s["holiday_false_positive_rate"], 1.0 if kind == "holiday" else 0.0)

    def test_a_failed_or_unreadable_answer_is_missed_problems_and_no_pass(self):
        answers = {d: {"findings": perfect(s)} for d, s in self.sealed.items()}
        dataset = next(d for d, s in self.sealed.items() if s["truths"])
        for bad in ({"error": "timeout"}, {"findings": "none"}, {"findings": [{"context": "S1"}]}, None):
            given = {**answers, dataset: bad}
            if bad is None:
                del given[dataset]
            s = score.score_run(given, self.agent_dir, self.sealed_dir)["summary"]
            self.assertEqual(list(s["failed"]), [dataset])
            self.assertEqual(s["fdr_gate"], "fail")
            self.assertEqual(s["recall"]["problems"], round(15 / 18, 4))
            self.assertLess(s["impact"]["ranking_accuracy"], 1)
        with self.assertRaises(SystemExit):
            score.score_run({"nope": {"findings": []}}, self.agent_dir, self.sealed_dir)


class MethodTest(Bench):
    def test_statistics_find_a_part_and_raise_no_alarm_on_clean_data(self):
        answers = {d: statistical.find(self.agent_dir / d) for d in self.sealed}
        s = score.score_run(run.stripped(answers), self.agent_dir, self.sealed_dir)["summary"]
        self.assertGreater(s["recall"]["problems"], 0.3)
        self.assertLess(s["recall"]["problems"], 0.95, "a method without a model should not solve the benchmark")
        for kind in ("quiet", "holiday"):
            self.assertEqual(s["false_discoveries"][kind]["findings"], 0)

    def test_student_tail(self):
        self.assertAlmostEqual(statistical.student_p(2.228, 10), 0.05, places=4)
        self.assertAlmostEqual(statistical.student_p(0.0, 5), 1.0)
        self.assertAlmostEqual(statistical.student_p(12.706, 1), 0.05, places=4)

    def test_an_agent_that_never_finishes_is_an_error(self):
        class Silent:
            def reply(self, messages):
                return {"text": "thinking", "cost_usd": 0.01}

        got = agent.investigate(self.agent_dir / next(iter(self.sealed)), Silent(), 3)
        self.assertNotIn("findings", got)
        self.assertEqual((got["turns"], got["cost_usd"]), (3, 0.03))

    def test_the_cap_stops_a_call_before_it_is_sent(self):
        config = run.models()
        sent = []

        def call(self, method, path, body=None):
            if path == "/models":
                return {"data": [{"id": config[role], "pricing": {"prompt": "0.000001", "completion": "0.00001"}} for role in factory.ROLES]}
            sent.append(body)
            raise OSError("cut off")

        with mock.patch.object(agent.OpenRouter, "_call", call):
            provider = agent.OpenRouter(config, 0.05)
            with self.assertRaises(agent.Stopped):
                provider.reply([{"role": "user", "content": "hi"}])
            with self.assertRaisesRegex(agent.Stopped, "cap"):
                provider.reply([{"role": "user", "content": "hi"}])
        self.assertEqual(len(sent), 1)
        self.assertEqual((sent[0]["temperature"], sent[0]["seed"]), (config["temperature"], config["seed"]))

    def test_model_rules(self):
        config = run.models()
        self.assertEqual(config["temperature"], 0.0)
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "models.json"
            for change in ({"judge": config["steward"]}, {"judge": "openai/other"}, {"temperature": 1.0}, {"seed": None}):
                path.write_text(json.dumps({**config, **change}))
                with self.assertRaises(SystemExit):
                    run.models(path)

    def test_live_needs_a_cap(self):
        for value in (None, "", "0", "-1", "nan", "inf"):
            env = {} if value is None else {run.CAP: value}
            with mock.patch.dict(os.environ, env, clear=True), self.assertRaises(SystemExit):
                run.cap_from_env()

    def test_offline_run_reports_everything_and_is_not_publishable(self):
        with tempfile.TemporaryDirectory() as folder:
            card = run.benchmark(Path(folder), run.models(), agent.Scripted(), live=False)
        self.assertFalse(card["publishable"])
        self.assertTrue(card["methods"]["sql_agent"]["audit"]["passes"])
        self.assertGreater(card["methods"]["sql_agent"]["summary"]["recall"]["problems"], 0)
        self.assertIn("not_run", card["methods"]["agent_factory"])
        self.assertEqual((card["models"]["temperature"], card["models"]["seed"]), (0.0, 1))
        text = run.markdown(card)
        for words in ("False, holiday", "Impact order", "not run", "Temperature 0.0, seed 1"):
            self.assertIn(words, text)


class FactoryTest(Bench):
    def ask(self, url: str, body: dict) -> tuple[int, dict]:
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        request = urllib.request.Request(url + "/chat/completions", json.dumps(body).encode(), {"Content-Type": "application/json"})
        try:
            with opener.open(request, timeout=10) as response:
                return response.status, json.load(response)
        except urllib.error.HTTPError as problem:
            with problem:
                return problem.code, json.load(problem)

    def test_the_relay_passes_only_the_allowed_models_and_keeps_every_message(self):
        config, seen = run.models(), []

        class Provider:
            def complete(self, body):
                seen.append(body)
                if len(seen) > 1:
                    raise agent.Stopped("the spending cap would be crossed")
                return {"choices": [{"message": {"content": "hi"}}], "usage": {"cost": 0.25}}

        relay = factory.Relay(Provider(), config)
        self.addCleanup(relay.close)
        secret = next(iter(self.sealed.values()))["canary"]
        body = {"model": config["worker"], "messages": [{"role": "user", "content": secret}]}
        self.assertEqual(self.ask(relay.url, body)[0], 200)
        self.assertEqual((seen[0]["temperature"], seen[0]["seed"]), (config["temperature"], config["seed"]))
        self.assertEqual(self.ask(relay.url, {**body, "model": "other/model"})[0], 403)
        self.assertEqual(self.ask(relay.url, body)[0], 402)
        self.assertEqual((relay.cost, relay.calls, len(seen), relay.stopped), (0.25, 3, 2, "the spending cap would be crossed"))
        found = audit.audit_transcripts({dataset: relay.messages for dataset in self.sealed}, self.sealed_dir)
        self.assertFalse(found["passes"])

    def test_the_factory_gets_no_keys_and_no_way_out(self):
        with mock.patch.dict(os.environ, {"OPENROUTER_API_KEY": "secret", "HTTPS_PROXY": "http://proxy"}):
            env = factory.environment(Path("/tmp/x"))
        self.assertNotIn("secret", json.dumps(env))
        self.assertEqual(env["HTTPS_PROXY"], "http://127.0.0.1:9")

    def test_a_factory_that_breaks_is_an_error_and_not_an_empty_answer(self):
        dataset = next(iter(self.sealed))
        for binary in ("/bin/false", "/bin/echo"):
            got = factory.investigate(Path(binary), self.agent_dir / dataset, factory.StandIn(), run.models(), 1.0)
            self.assertNotIn("findings", got)
            self.assertNotIn("findings", factory.pack_detectors(Path(binary), self.agent_dir / dataset))

    @unittest.skipUnless(os.environ.get("AGENT_FACTORY_BINARY"), "set AGENT_FACTORY_BINARY to test the real command")
    def test_the_real_command_investigates_and_its_pack_checks_run_alone(self):
        binary = Path(os.environ["AGENT_FACTORY_BINARY"])
        dataset, truth = next(self.planted("supplier_slows"))
        got = factory.investigate(binary, self.agent_dir / dataset, factory.StandIn(), run.models(), 1.0)
        self.assertNotIn("error", got)
        self.assertTrue(audit.audit_transcripts({d: got["transcript"] for d in self.sealed}, self.sealed_dir)["passes"])
        scored = score.score_dataset(got["findings"], self.sealed[dataset], score.Places(self.agent_dir / dataset))
        self.assertIn("supplier_slows", scored["found"], truth)
        self.assertNotIn("error", factory.pack_detectors(binary, self.agent_dir / dataset))


class RealDataTest(unittest.TestCase):
    def test_a_finding_is_confirmed_only_on_later_orders(self):
        rows = [{**dict.fromkeys(real_slice.COLUMNS, "x"), "shipping_mode": m, "late": late} for m, late in [("A", True)] * 12 + [("B", False)] * 12]
        found = real_slice.baseline(rows)
        self.assertIn({"context": {"shipping_mode": "A"}, "variables": ["late"], "relationship": "rises"}, found)
        self.assertEqual(real_slice.confirm(found, rows)["confirmed"], len(found))
        flipped = [{**row, "late": not row["late"]} for row in rows]
        self.assertEqual(real_slice.confirm(found, flipped)["confirmed"], 0)
        everywhere = [{"context": {}, "variables": ["late"], "relationship": "rises"}]
        self.assertEqual(real_slice.confirm(everywhere, rows)["confirmed"], 0)

    def test_the_agent_sees_only_earlier_orders(self):
        with tempfile.TemporaryDirectory() as folder:
            real_slice.write_agent_folder(Path(folder) / "real")
            tables = agent.Tables(Path(folder) / "real")
            self.addCleanup(tables.close)
            count = tables.query("SELECT COUNT(*) FROM orders")["rows"][0][0]
        self.assertEqual(count, len(real_slice.load(real_slice.SAMPLE, "train")))
        card = real_slice.score({"sql_agent": {"error": "timeout"}})
        self.assertEqual(card["methods"]["sql_agent"], {"failed": "timeout"})


if __name__ == "__main__":
    unittest.main()
