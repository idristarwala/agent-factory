import json
import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
import attest  # noqa: E402
import check_precheck  # noqa: E402

SHA, OTHER = "a" * 40, "b" * 40
WORKFLOW = (attest.ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")
PRECHECK = (attest.ROOT / "scripts/precheck.sh").read_text(encoding="utf-8")
POSTGRES = "postgres"


def results(**changes):
    rows = {name: "PASS" for name in attest.steps_by_name(PRECHECK)}
    rows.update(changes)
    return [(result, name) for name, result in rows.items() if result]


def summary(rows=None, commit=SHA, clean=True):
    return attest.build(rows or results(), PRECHECK, commit, "go1.26.12", clean)


def comment(text, association="OWNER"):
    return {"body": text, "author_association": association}


READY = comment(f"Ready for review: {SHA}\n\nGrok, please review.")


class Attest(unittest.TestCase):
    def verdict(self, *comments, body="", workflow=WORKFLOW):
        return attest.judge(SHA, body, list(comments), workflow)

    def test_summary_covers_exactly_the_required_steps(self):
        needed = check_precheck.required_run_steps(check_precheck.parse_workflow(WORKFLOW))
        self.assertEqual(sorted(needed), sorted(summary()["steps"]))

    def test_passes_with_a_summary_in_a_comment_or_the_description(self):
        text = attest.render(summary())
        self.assertTrue(self.verdict(READY, comment(text))[0])
        self.assertTrue(self.verdict(READY, body=text)[0])
        windows = text.replace("\n", "\r\n")
        self.assertTrue(self.verdict(READY, comment(windows))[0])

    def test_nothing_is_needed_before_review_is_requested(self):
        self.assertTrue(self.verdict()[0])
        self.assertTrue(self.verdict(comment(f"Ready for review: {OTHER}"))[0])
        self.assertTrue(self.verdict(comment(READY["body"], "NONE"))[0])

    def test_ready_without_a_summary_fails(self):
        for text in ("", "precheck: PASS", attest.render(summary(commit=OTHER))):
            ok, why = self.verdict(READY, comment(text))
            self.assertFalse(ok)
            self.assertIn("no precheck summary", why)

    def test_the_docker_step_may_be_left_to_ci(self):
        rows = results(**{"trace smoke": "", "trace smoke (Docker is not running)": "SKIP"})
        skipped = summary(rows)
        self.assertTrue(skipped["passed"])
        self.assertIn("skip", skipped["steps"].values())
        self.assertTrue(self.verdict(READY, comment(attest.render(skipped)))[0])

    def test_a_stranger_cannot_attest(self):
        self.assertFalse(self.verdict(READY, comment(attest.render(summary()), "CONTRIBUTOR"))[0])

    def test_a_failed_or_stopped_run_fails(self):
        failed = summary(results(gofmt="FAIL"))
        self.assertFalse(failed["passed"])
        ok, why = self.verdict(READY, comment(attest.render(failed)))
        self.assertFalse(ok)
        self.assertIn("go-packages/gofmt: fail", why)
        self.assertFalse(self.verdict(READY, comment(attest.render(summary(results(web="")))))[0])
        self.assertFalse(self.verdict(READY, comment(attest.render(summary(clean=False))))[0])

    def test_only_postgres_may_be_left_to_ci(self):
        skipped = summary(results(postgres=""))
        self.assertTrue(skipped["passed"])
        self.assertIn("Left to CI: postgres/", attest.render(skipped))
        self.assertTrue(self.verdict(READY, comment(attest.render(skipped)))[0])
        self.assertFalse(self.verdict(READY, comment(attest.render(summary(results(postgres="FAIL")))))[0])

    def test_an_edited_summary_fails(self):
        bad = summary(results(gofmt="FAIL"))
        bad["steps"]["go-packages/gofmt"], bad["passed"] = "pass", True
        ok, why = self.verdict(READY, comment(attest.render(bad)))
        self.assertFalse(ok)
        self.assertIn("digest", why)

    def test_a_new_ci_step_needs_a_new_precheck(self):
        needle = "      - run: python3 scripts/check_agent_docs.py\n"
        self.assertIn(needle, WORKFLOW)
        more = WORKFLOW.replace(needle, needle + "      - name: invented\n        run: echo\n", 1)
        ok, why = self.verdict(READY, comment(attest.render(summary())), workflow=more)
        self.assertFalse(ok)
        self.assertIn("docs/invented", why)

    def test_a_later_passing_run_replaces_a_failed_one(self):
        failed = comment(attest.render(summary(results(gofmt="FAIL"))))
        self.assertTrue(self.verdict(READY, failed, comment(attest.render(summary())))[0])

    def test_ready_comment_forms(self):
        for text in (f"Ready for review: {SHA}", f"**Ready for review:** `{SHA}`", f"Hi\n\nReady for review: `{SHA}`"):
            self.assertEqual(attest.READY.findall(text), [SHA], text)
        self.assertEqual(attest.READY.findall(f"Not yet. I'll write Ready for review: {SHA} later"), [])

    def test_stop_hook_asks_once_for_unchecked_work(self):
        good = summary()
        self.assertTrue(attest.stop_reason(SHA, True, True, None, False))
        self.assertTrue(attest.stop_reason(SHA, True, False, good, False))
        self.assertTrue(attest.stop_reason(SHA, True, True, summary(results(gofmt="FAIL")), False))
        self.assertFalse(attest.stop_reason(SHA, True, True, good, False))
        self.assertFalse(attest.stop_reason(SHA, False, True, None, False))
        self.assertFalse(attest.stop_reason(SHA, True, True, None, True))

    def test_json_survives_the_comment(self):
        self.assertEqual(attest.summaries(attest.render(summary())), [json.loads(json.dumps(summary()))])


if __name__ == "__main__":
    unittest.main()
