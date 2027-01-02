"""The seal must keep answers out of reach, and the audit must catch one that gets in."""

from __future__ import annotations

import json
import os
import re
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from unittest import mock

REPO = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(REPO / "benchmarks"))

from integrity.seal import ANSWER_FIELDS, LeakError, ModelRecorder, Seal, isolation, merge, publishable  # noqa: E402

SECRET = {"mechanism": "late_truck", "site": "S-4471"}


def program(folder: str, source: str) -> Path:
    """A stand-in for the product that tries something."""
    path = Path(folder) / "tool"
    path.write_text("#!/usr/bin/env python3\n" + source, encoding="utf-8")
    path.chmod(0o755)
    return path


class SealTests(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = tmp.name

    def seal(self, source: str, **kwargs) -> Seal:
        seal = Seal(program(self.tmp, source), **kwargs)
        self.addCleanup(seal.close)
        seal.hold(SECRET, ids=["EX-900001"], values=["S-4471"])
        return seal

    def test_a_clean_run_passes(self) -> None:
        seal = self.seal("import sys; print(open(sys.argv[1]).read())")
        proc = seal.run(["{rows.json}"], {"rows.json": [{"id": "a", "value": 3}]})
        self.assertEqual(json.loads(proc.stdout), [{"id": "a", "value": 3}])
        audit = seal.audit()
        self.assertTrue(audit["passed"], audit)
        self.assertEqual(audit["runs"], 1)

    def test_an_input_with_an_answer_stops_the_run(self) -> None:
        for rows in (
            [{"id": "a", "expected": "x"}],
            [{"id": "a", "meta": json.dumps({"Ground-Truth": 1})}],
            [{"id": "EX-900001"}],
            [{"id": "a", "note": "see S-4471"}],
        ):
            seal = self.seal("print('ran')")
            with self.assertRaises(LeakError):
                seal.run(["{rows.json}"], {"rows.json": rows})
            audit = seal.audit()
            self.assertFalse(audit["passed"])
            self.assertNotIn("S-4471", json.dumps(audit))

    def test_a_leaked_answer_file_is_caught(self) -> None:
        # The answers are put where the run can read them, which is the leak.
        seal = self.seal("import sys; print(open(sys.argv[1]).read())")
        copy = seal.workspace / "notes.txt"
        copy.write_text((seal.answers / "answers.jsonl").read_text(encoding="utf-8"), encoding="utf-8")
        seal.run([str(copy)])
        audit = seal.audit()
        self.assertFalse(audit["passed"])
        self.assertIn("canary", " ".join(audit["findings"]))
        self.assertIn("leak", publishable(audit))

    def test_packs_arrive_without_their_answer_files(self) -> None:
        seal = self.seal("", give=[REPO / "benchmarks" / "phase13" / "domains"])
        names = {path.name for path in seal.root.rglob("*")}
        self.assertIn("domain.yaml", names)
        self.assertNotIn("eval-cases.jsonl", names)
        self.assertFalse([path for path in seal.workspace.rglob(".git")])

    def test_the_outside_environment_stays_outside(self) -> None:
        os.environ["OPENROUTER_API_KEY"] = "not-a-real-key"
        self.addCleanup(os.environ.pop, "OPENROUTER_API_KEY", None)
        proc = self.seal("import os; print(sorted(os.environ))").run([])
        self.assertNotIn("OPENROUTER_API_KEY", proc.stdout)
        self.assertIn("AGENT_FACTORY_DB", proc.stdout)

    @unittest.skipUnless(isolation(), "this system has no private namespaces")
    def test_repository_answers_and_network_are_out_of_reach(self) -> None:
        source = """
import os, socket, sys
print(len(os.listdir(sys.argv[1])), len(os.listdir(sys.argv[2])))
try:
    socket.create_connection(("1.1.1.1", 443), 2); print("online")
except OSError: print("offline")
"""
        seal = self.seal(source)
        # The paths are split so that the audit does not count them as a leak.
        proc = seal.run([str(REPO), str(seal.answers)])
        self.assertEqual(proc.stdout.split(), ["0", "0", "offline"], proc.stderr)
        self.assertTrue(seal.audit()["isolated"])

    @unittest.skipUnless(isolation(), "this system has no private namespaces")
    def test_settings_arrive_when_the_start_command_drops_them(self) -> None:
        # sudo clears the environment. Without its settings the product would run with no pack.
        start = ["env", "-i", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", *isolation()]
        with mock.patch("integrity.seal.isolation", return_value=start):
            seal = self.seal("import os; print(os.environ.get('AGENT_FACTORY_REPO_ROOT'), os.environ.get('EXTRA'), os.getuid())")
            proc = seal.run([], env={"EXTRA": "a b"})
        self.assertEqual(proc.stdout.strip(), f"{seal.root} a b {os.getuid() if start[3] == 'sudo' else 0}", proc.stderr)

    @unittest.skipUnless(isolation(), "this system has no private namespaces")
    def test_model_calls_are_recorded_and_capped(self) -> None:
        class Model(BaseHTTPRequestHandler):
            def log_message(self, *args) -> None:
                return

            def do_POST(self) -> None:  # noqa: N802
                self.rfile.read(int(self.headers["Content-Length"]))
                body = json.dumps({"key": self.headers.get("Authorization"), "usage": {"cost": 0.6}}).encode()
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        server = HTTPServer(("127.0.0.1", 0), Model)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        source = """
import sys, urllib.request, urllib.error
for body in sys.argv[1:]:
    try: print(urllib.request.urlopen("http://127.0.0.1:18080/v1/chat", body.encode()).status)
    except urllib.error.HTTPError as exc: print(exc.code)
"""
        seal = self.seal(source)
        path = seal.workspace / "model.sock"
        recorder = ModelRecorder(f"http://127.0.0.1:{server.server_port}", "k", 1.0, path)
        self.addCleanup(recorder.close)
        proc = seal.run(['{"a":1}', '{"a":2}', '{"a":3}'], recorder=recorder, recorder_path=path)
        self.assertEqual(proc.stdout.split(), ["200", "200", "402"], proc.stderr)
        self.assertEqual(len(recorder.calls), 2)
        self.assertIn("Bearer k", recorder.calls[0]["response"])
        self.assertTrue(seal.audit()["passed"])
        # A model call with an answer in it fails the audit, whoever wrote it.
        recorder.calls.append({"request": '{"messages":[{"content":"{\\"expected\\": 4}"}]}', "response": ""})
        seal.transcript[-1]["calls"] = recorder.calls
        self.assertFalse(seal.audit()["passed"])

    def test_only_an_isolated_clean_run_may_be_published(self) -> None:
        good = {"isolated": True, "passed": True, "publishable": True, "runs": 2, "findings": []}
        self.assertEqual(publishable(good), "")
        for change in ({"isolated": False}, {"passed": False}, {"runs": 0}, {"findings": ["x"]}):
            self.assertNotEqual(publishable({**good, **change}), "", change)
        self.assertNotEqual(publishable(None), "")
        self.assertFalse(merge(good, {**good, "isolated": False, "publishable": False})["publishable"])
        self.assertFalse(merge()["publishable"])

    def test_nothing_recorded_or_sealed_is_not_a_pass(self) -> None:
        seal = Seal(program(self.tmp, ""))
        self.addCleanup(seal.close)
        self.assertFalse(seal.audit()["passed"])
        seal.run([])
        self.assertFalse(seal.audit()["passed"])

    def test_answer_fields_match_the_engine(self) -> None:
        source = (REPO / "internal" / "answerkey" / "answerkey.go").read_text(encoding="utf-8")
        block = source[source.index("var keys") : source.index("// Key reports")]
        self.assertEqual(set(re.findall(r'"(\w+)": true', block)), set(ANSWER_FIELDS))


if __name__ == "__main__":
    unittest.main()
