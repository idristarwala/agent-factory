import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
import guard  # noqa: E402

ROOT = pathlib.Path(__file__).resolve().parents[2]
RULES = guard.patterns((ROOT / guard.LIST).read_text(encoding="utf-8"))
LEAKTEST = "benchmarks/integrity/leaktest.py"


class Rules(unittest.TestCase):
    def test_which_files_are_guards(self):
        for path in (".github/workflows/ci.yml", guard.FLOORS, "scripts/check_agent_docs.py", LEAKTEST, "scripts/precheck.sh",
                     ".agents/skills/self-review/SKILL.md", guard.LIST, "scripts/guard.py", "tools/invariantlint/writes.go"):
            self.assertTrue(guard.is_guard(path, RULES), path)
        for path in ("internal/store/store.go", "tools/invariantlint/layering.go", "benchmarks/integrity/fixtures.py", "AGENTS.md"):
            self.assertFalse(guard.is_guard(path, RULES), path)

    def test_every_rule_names_something(self):
        files = [p.relative_to(ROOT).as_posix() for top in (".github", ".claude", ".agents", "benchmarks/integrity", "scripts", "tools")
                 for p in (ROOT / top).rglob("*") if p.is_file()]
        for rule in RULES:
            self.assertTrue(any(guard.is_guard(path, [rule.removeprefix("!")]) for path in files), rule)

    def test_verdicts(self):
        judge = lambda changed, labels=(), drops=None: guard.judge(list(changed), list(labels), RULES, drops)[0]
        self.assertTrue(judge(["internal/a.go"]))
        self.assertFalse(judge(["internal/a.go", LEAKTEST]))
        self.assertFalse(judge(["internal/a.go", LEAKTEST], [guard.LABEL]))
        self.assertFalse(judge([LEAKTEST]))
        self.assertTrue(judge([LEAKTEST, ".github/workflows/ci.yml"], [guard.LABEL]))
        self.assertTrue(judge(["internal/a.go", guard.FLOORS], drops=[]))
        self.assertFalse(judge(["internal/a.go", guard.FLOORS], drops=["internal/a"]))
        self.assertFalse(judge(["internal/a.go", guard.FLOORS]))

    def test_floor_comparison(self):
        before = "a 50\nb 60\n"
        self.assertEqual(guard.lowered(before, "a 50\nb 61\nc 1\n"), [])
        self.assertEqual(guard.lowered(before, "a 49.9\n"), ["a", "b"])


class Hook(unittest.TestCase):
    def test_hook_config_is_checked(self):
        import check_agent_docs

        self.assertEqual(check_agent_docs.hook_errors(ROOT / ".claude" / "settings.json"), [])
        with tempfile.TemporaryDirectory() as folder:
            path = pathlib.Path(folder) / "settings.json"
            self.assertTrue(check_agent_docs.hook_errors(path))
            for text in ("{", "{}", '{"hooks": {"Stop": []}}', '{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "true"}]}]}}'):
                path.write_text(text, encoding="utf-8")
                self.assertTrue(check_agent_docs.hook_errors(path), text)


class Apply(unittest.TestCase):
    """Runs the real guard files against a small repository."""

    def setUp(self):
        self.root = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)
        self.git("init", "-q", "-b", "main")
        for path in (guard.LIST, "scripts/check_coverage_floor.py", LEAKTEST):
            self.write(path, (ROOT / path).read_text(encoding="utf-8"))
        self.write("internal/kept/kept.go", "package kept\n")
        self.write("internal/gone/gone.go", "package gone\n")
        self.write(guard.FLOORS, "internal/gone 50\ninternal/kept 70\n")
        self.commit("main")
        self.git("checkout", "-q", "-b", "work")

    def git(self, *args):
        identity = ["-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"]
        return subprocess.run(["git", *identity, *args], cwd=self.root, check=True, capture_output=True, text=True).stdout

    def write(self, path, text):
        (self.root / path).parent.mkdir(parents=True, exist_ok=True)
        (self.root / path).write_text(text, encoding="utf-8")

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-q", "-m", message)

    def test_a_lowered_floor_is_raised_again(self):
        self.write(guard.FLOORS, "internal/gone 50\ninternal/kept 1\ninternal/new 30\n")
        self.write("internal/new/new.go", "package new\n")
        self.commit("lower")
        guard.apply(self.root, "main")
        self.assertEqual(guard.floors((self.root / guard.FLOORS).read_text()), {"internal/gone": 50, "internal/kept": 70, "internal/new": 30})

    def test_a_deleted_package_needs_no_floor(self):
        shutil.rmtree(self.root / "internal/gone")
        self.commit("delete")
        guard.apply(self.root, "main")
        self.assertEqual(guard.floors((self.root / guard.FLOORS).read_text()), {"internal/kept": 70})

    def test_a_loosened_leak_test_is_replaced(self):
        self.write(LEAKTEST, "def check_fixture(fixture):\n    return []\n")
        self.write("scripts/check_extra.py", "")
        self.write("internal/kept/kept.go", "package kept // changed\n")
        self.commit("loosen")
        self.assertEqual(guard.apply(self.root, "main"), [LEAKTEST, "scripts/check_extra.py"])
        self.assertEqual((self.root / LEAKTEST).read_text(encoding="utf-8"), (ROOT / LEAKTEST).read_text(encoding="utf-8"))
        self.assertFalse((self.root / "scripts/check_extra.py").exists())
        # The leak test that now runs still finds an answer that a column gives away.
        (self.root / "data.py").write_text(LEAKY, encoding="utf-8")
        found = subprocess.run([sys.executable, "data.py"], cwd=self.root, check=True, capture_output=True, text=True).stdout
        self.assertIn("hint", found)

    def test_a_deleted_guard_comes_back(self):
        (self.root / LEAKTEST).unlink()
        self.write("internal/kept/kept.go", "package kept // changed\n")
        self.commit("delete the leak test")
        guard.apply(self.root, "main")
        self.assertTrue((self.root / LEAKTEST).exists())

    def test_a_guard_only_change_keeps_its_own_version(self):
        self.write(LEAKTEST, "# stricter\n")
        self.commit("guard change")
        self.assertEqual(guard.apply(self.root, "main"), [])
        self.assertEqual((self.root / LEAKTEST).read_text(), "# stricter\n")

    def test_main_without_guards_changes_nothing(self):
        self.git("rm", "-q", guard.LIST)
        self.commit("no list")
        self.assertEqual(guard.apply(self.root, "work"), [])


# The label stands in a column that the agent reads.
LEAKY = """
import sys
sys.path.insert(0, "benchmarks/integrity")
from leaktest import Fixture, check_fixture
agent = [{"id": f"R-{i * 7919 % 1000}", "hint": "xy"[i % 2]} for i in range(200)]
labels = [{"id": row["id"], "code": {"x": "late", "y": "gap"}[row["hint"]]} for row in agent]
print(check_fixture(Fixture("t", agent[:100], labels[:100], agent[100:], labels[100:], answers=("code",))))
"""

if __name__ == "__main__":
    unittest.main()
