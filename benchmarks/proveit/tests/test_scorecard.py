#!/usr/bin/env python3
"""Scorecard golden files, determinism, publication gates, and redaction."""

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
sys.path.insert(0, str(ROOT.parent))

from proveit.scorecard import (  # noqa: E402
    default_manifest,
    format_number,
    regenerate_from_csv,
    scan_publication,
    scorecard_inputs_sha256,
    verify_publication,
    write_artifacts,
)

TESTDATA = ROOT / "testdata"
GOLDEN = TESTDATA / "golden"


def _recorded() -> dict:
    return json.loads((TESTDATA / "recorded.json").read_text(encoding="utf-8"))


class FormatTests(unittest.TestCase):
    def test_numeric_format_is_fixed(self) -> None:
        self.assertEqual(format_number(0.4), "0.400000")
        self.assertEqual(format_number(1), "1")
        self.assertEqual(format_number(True), "true")

    def test_windows_and_linux_ordering(self) -> None:
        recorded = _recorded()
        manifest = default_manifest("1.3.0", "abc1234", recorded)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            lift = (Path(tmp) / "baseline_lift.csv").read_text(encoding="utf-8")
        self.assertTrue(lift.startswith("dataset_id,method,metric,"))
        methods = [line.split(",")[1] for line in lift.splitlines()[1:] if line]
        self.assertEqual(methods, sorted(methods))
        self.assertNotIn("\\", lift)
        self.assertIn("0.400000", lift)


class GoldenTests(unittest.TestCase):
    def test_golden_markdown_and_csv(self) -> None:
        recorded = _recorded()
        manifest = default_manifest("1.3.0", "testdata", recorded)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            if not GOLDEN.exists():
                self.fail("golden fixtures are missing")
            for name in (
                "SCORECARD.md",
                "datasets.csv",
                "baseline_lift.csv",
                "false_discoveries.csv",
                "generality.csv",
                "business_value.csv",
                "learning_curves.csv",
            ):
                got = (Path(tmp) / name).read_text(encoding="utf-8")
                want = (GOLDEN / name).read_text(encoding="utf-8")
                self.assertEqual(got, want, name)

    def test_from_csv_matches_markdown(self) -> None:
        recorded = _recorded()
        manifest = default_manifest("1.3.0", "testdata", recorded)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            original = (Path(tmp) / "SCORECARD.md").read_text(encoding="utf-8")
            regenerated = regenerate_from_csv(Path(tmp))
            self.assertEqual(original, regenerated)


class PublicationTests(unittest.TestCase):
    def test_missing_dataset_blocks(self) -> None:
        recorded = _recorded()
        recorded["missing_datasets"] = ["phase-1-retail-catalog"]
        manifest = default_manifest("1.3.0", "testdata", recorded)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            errors = verify_publication(Path(tmp), require_gates=True)
        self.assertTrue(any("missing datasets" in err or "incomplete" in err for err in errors))

    def test_failed_gate_blocks(self) -> None:
        recorded = _recorded()
        recorded["fdr_gate"]["passed"] = False
        manifest = default_manifest("1.3.0", "testdata", recorded)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            errors = verify_publication(Path(tmp), require_gates=True)
        self.assertTrue(any("FDR gate failed" in err for err in errors))

    def test_missing_directory_blocks(self) -> None:
        errors = verify_publication(Path("/tmp/proveit-scorecard-does-not-exist"), require_gates=True)
        self.assertTrue(any("missing scorecard directory" in err for err in errors))

    def test_commit_mismatch_blocks(self) -> None:
        recorded = _recorded()
        manifest = default_manifest("1.3.0", "aaa1111", recorded)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            errors = verify_publication(Path(tmp), expected_commit="bbb2222", allow_ancestor_commit=False)
        self.assertTrue(any("does not match" in err for err in errors))

    def test_inconsistent_csv_totals_block(self) -> None:
        recorded = _recorded()
        manifest = default_manifest("1.3.0", "testdata", recorded)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            path = Path(tmp) / "scorecard.json"
            payload = json.loads(path.read_text(encoding="utf-8"))
            payload["csv_totals"]["datasets.csv"] = 99
            path.write_text(json.dumps(payload, indent=2, sort_keys=True) + "\n", encoding="utf-8")
            errors = verify_publication(Path(tmp), require_gates=True)
        self.assertTrue(any("inconsistent" in err or "row count" in err for err in errors))

    def test_redacts_secrets_and_sealed_labels(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "SCORECARD.md").write_text("OPENROUTER_API_KEY=sk-secretvalue\n", encoding="utf-8")
            (root / "recorded.json").write_text('{"path":"/home/ubuntu/secret","labels":"labels/ground_truth.json"}\n', encoding="utf-8")
            errors = scan_publication(root)
        self.assertTrue(any("secret" in err for err in errors))
        self.assertTrue(any("absolute path" in err for err in errors))
        self.assertTrue(any("sealed-holdout" in err for err in errors))


class CrossPlatformTests(unittest.TestCase):
    def test_binary_lookup_accepts_windows_exe(self) -> None:
        from proveit.baselines.slice_sql import _binary

        with tempfile.TemporaryDirectory() as tmp:
            exe = Path(tmp) / "agent-factory.exe"
            exe.write_text("", encoding="utf-8")
            old = os.environ.get("AGENT_FACTORY_BIN")
            os.environ["AGENT_FACTORY_BIN"] = str(exe)
            try:
                self.assertEqual(_binary(), str(exe))
            finally:
                if old is None:
                    os.environ.pop("AGENT_FACTORY_BIN", None)
                else:
                    os.environ["AGENT_FACTORY_BIN"] = old

    def test_verify_hashes_normalize_crlf(self) -> None:
        from proveit.scorecard import sha256_file, sha256_text

        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "rows.csv"
            path.write_bytes(b"a,b\r\n1,2\r\n")
            self.assertEqual(sha256_file(path), sha256_text("a,b\n1,2\n"))

    def test_default_manifest_records_supplied_commit(self) -> None:
        manifest = default_manifest("1.3.3", "abc123", {})
        self.assertEqual(manifest["commit"], "abc123")


def _git(repo: Path, *args: str) -> str:
    env = os.environ.copy()
    env.update(
        {
            "GIT_AUTHOR_NAME": "proveit",
            "GIT_AUTHOR_EMAIL": "proveit@example.invalid",
            "GIT_COMMITTER_NAME": "proveit",
            "GIT_COMMITTER_EMAIL": "proveit@example.invalid",
        }
    )
    proc = subprocess.run(
        ["git", *args],
        cwd=str(repo),
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise AssertionError(proc.stderr or proc.stdout or "git failed")
    return proc.stdout.strip()


class SquashMergeScorecardTests(unittest.TestCase):
    def test_squash_merge_accepts_equivalent_inputs_and_rejects_changes(self) -> None:
        recorded = _recorded()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "repo"
            published = root / "published"
            repo.mkdir()
            _git(repo, "init")
            _git(repo, "config", "user.name", "proveit")
            _git(repo, "config", "user.email", "proveit@example.invalid")
            (repo / "engine.go").write_text("package engine\n", encoding="utf-8")
            _git(repo, "add", "engine.go")
            _git(repo, "commit", "-m", "base")
            base = _git(repo, "rev-parse", "HEAD")
            _git(repo, "checkout", "-b", "release")
            (repo / "engine.go").write_text("package engine\n// evaluated\n", encoding="utf-8")
            _git(repo, "add", "engine.go")
            _git(repo, "commit", "-m", "evaluate candidate")
            evaluated = _git(repo, "rev-parse", "HEAD")
            manifest = default_manifest("1.7.1", evaluated, recorded, repo=repo)
            self.assertEqual(manifest["inputs_sha256"], scorecard_inputs_sha256(evaluated, repo))
            write_artifacts(published, recorded, manifest)

            # Squash rewrite: same evaluated tree, parent is the pre-branch base.
            _git(repo, "checkout", "--detach", base)
            (repo / "engine.go").write_text("package engine\n// evaluated\n", encoding="utf-8")
            scorecard_dir = repo / "benchmarks" / "proveit" / "scorecards" / "v1.7.1"
            scorecard_dir.mkdir(parents=True)
            (scorecard_dir / "manifest.json").write_text("{}\n", encoding="utf-8")
            (repo / "benchmarks" / "PROVEIT_SCORECARD.md").write_text("published\n", encoding="utf-8")
            _git(repo, "add", "engine.go", "benchmarks")
            _git(repo, "commit", "-m", "squash merge")
            squash = _git(repo, "rev-parse", "HEAD")
            ancestor = subprocess.run(
                ["git", "merge-base", "--is-ancestor", evaluated, squash],
                cwd=str(repo),
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(ancestor.returncode, 0)
            errors = verify_publication(published, expected_commit=squash, repo=repo)
            self.assertEqual(errors, [])

            (repo / "engine.go").write_text("package engine\n// changed after evaluation\n", encoding="utf-8")
            _git(repo, "add", "engine.go")
            _git(repo, "commit", "-m", "unrelated code change")
            changed = _git(repo, "rev-parse", "HEAD")
            changed_errors = verify_publication(published, expected_commit=changed, repo=repo)
            self.assertTrue(any("inputs changed" in err for err in changed_errors))

    def _released_repo(self, root: Path) -> tuple[Path, Path, str]:
        repo = root / "repo"
        published = root / "published"
        repo.mkdir()
        _git(repo, "init")
        _git(repo, "config", "user.name", "proveit")
        _git(repo, "config", "user.email", "proveit@example.invalid")
        (repo / "engine.go").write_text("package engine\n", encoding="utf-8")
        (repo / ".github" / "workflows").mkdir(parents=True)
        (repo / ".github" / "workflows" / "ci.yml").write_text("name: ci\n", encoding="utf-8")
        (repo / "README.md").write_text("docs\n", encoding="utf-8")
        (repo / "benchmarks").mkdir()
        (repo / "benchmarks" / "RESULTS.md").write_text("baseline\n", encoding="utf-8")
        _git(repo, "add", ".")
        _git(repo, "commit", "-m", "release candidate")
        evaluated = _git(repo, "rev-parse", "HEAD")
        recorded = _recorded()
        manifest = default_manifest("1.7.1", evaluated, recorded, repo=repo)
        write_artifacts(published, recorded, manifest)
        return repo, published, evaluated

    def test_post_release_changes_keep_integrity_checks(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            repo, published, _evaluated = self._released_repo(Path(tmp))
            changes = {
                ".github/workflows/ci.yml": "name: ci\n# dependency bump\n",
                "README.md": "docs updated after release\n",
                "benchmarks/RESULTS.md": "published benchmark results\n",
            }
            for path, text in changes.items():
                (repo / path).write_text(text, encoding="utf-8")
                _git(repo, "add", path)
                _git(repo, "commit", "-m", f"post-release {path}")
                head = _git(repo, "rev-parse", "HEAD")
                strict = verify_publication(published, expected_commit=head, repo=repo)
                self.assertTrue(any("inputs changed" in err for err in strict), path)
                relaxed = verify_publication(
                    published,
                    expected_commit=head,
                    repo=repo,
                    require_matching_inputs=False,
                )
                self.assertEqual(relaxed, [], path)

            (published / "SCORECARD.md").write_text("tampered\n", encoding="utf-8")
            tampered = verify_publication(
                published,
                expected_commit=_git(repo, "rev-parse", "HEAD"),
                repo=repo,
                require_matching_inputs=False,
            )
            self.assertTrue(any("SCORECARD.md" in err for err in tampered))

    def test_missing_digest_still_rejects_non_ancestor_commit(self) -> None:
        recorded = _recorded()
        manifest = default_manifest("1.3.0", "aaa1111", recorded)
        manifest.pop("inputs_sha256", None)
        with tempfile.TemporaryDirectory() as tmp:
            write_artifacts(Path(tmp), recorded, manifest)
            errors = verify_publication(Path(tmp), expected_commit="bbb2222")
        self.assertTrue(any("does not match" in err for err in errors))


class LiveGuardTests(unittest.TestCase):
    def test_live_refused_without_cap_and_in_ci(self) -> None:
        from proveit.reproduce import run_live

        with self.assertRaises(SystemExit):
            run_live(None)
        old = os.environ.get("CI")
        os.environ["CI"] = "1"
        os.environ["PHASE13_SPEND_CAP_USD"] = "1"
        try:
            with self.assertRaises(SystemExit):
                run_live(1.0)
        finally:
            if old is None:
                os.environ.pop("CI", None)
            else:
                os.environ["CI"] = old
            os.environ.pop("PHASE13_SPEND_CAP_USD", None)

    def test_live_refuses_without_api_key(self) -> None:
        from proveit.live import refuse_live

        old_ci = os.environ.pop("CI", None)
        old_gha = os.environ.pop("GITHUB_ACTIONS", None)
        old_key = os.environ.pop("OPENAI_COMPATIBLE_API_KEY", None)
        old_or = os.environ.pop("OPENROUTER_API_KEY", None)
        try:
            with self.assertRaises(SystemExit):
                refuse_live(1.0, "google/gemini-3.8-flash")
        finally:
            if old_ci is not None:
                os.environ["CI"] = old_ci
            if old_gha is not None:
                os.environ["GITHUB_ACTIONS"] = old_gha
            if old_key is not None:
                os.environ["OPENAI_COMPATIBLE_API_KEY"] = old_key
            if old_or is not None:
                os.environ["OPENROUTER_API_KEY"] = old_or


if __name__ == "__main__":
    unittest.main()
