"""Run Agent Factory where the answers are out of reach, and check what it saw.

`Seal` copies the binary and the files a run needs into an empty workspace that
has no git history. Answers stay in a second directory with a canary string in
every file. On Linux the run happens in its own mount and network namespace: the
repository and the answers are covered by an empty file system, and the network
is off. A live run reaches one address only, a recorder that forwards model
calls and keeps the provider key outside the sandbox.

Every command line, input file, model call, and output is then audited. A run is
publishable only when it was isolated and the audit found nothing.
"""

from __future__ import annotations

import http.server
import json
import os
import re
import secrets
import shutil
import socket
import socketserver
import subprocess
import tempfile
import threading
import urllib.error
import urllib.request
from functools import lru_cache
from pathlib import Path
from typing import Any, Iterable

REPO = Path(__file__).resolve().parents[2]

# Field names that only the scorer may read. Keep equal to internal/answerkey.
ANSWER_FIELDS = frozenset(
    {
        "truth", "ground_truth", "label", "labels", "latent_demand", "expected", "expected_answer",
        "answer_key", "gold", "gold_answer", "oracle", "confirmed_answer", "correct", "is_correct",
    }
)
# File names that hold answers somewhere in this repository.
ANSWER_FILES = ("answers.jsonl", "labels.jsonl", "ground_truth.json", "eval-cases.jsonl", "holdout.jsonl")
MODEL_PORT = 18080
# What a run may read from the outside environment.
PASSED_ENV = ("PATH", "LANG", "LC_ALL", "TZ", "SSL_CERT_FILE", "SSL_CERT_DIR")


class LeakError(RuntimeError):
    """An input still holds an answer, so the run must not start."""


def is_answer_field(name: str) -> bool:
    return re.sub(r"[- ]", "_", str(name).strip().lower()) in ANSWER_FIELDS


def answer_fields(value: Any) -> set[str]:
    """Names of answer fields at any depth, also in JSON that is stored as text."""
    found: set[str] = set()
    if isinstance(value, dict):
        for key, item in value.items():
            if is_answer_field(key):
                found.add(str(key))
            found |= answer_fields(item)
    elif isinstance(value, (list, tuple)):
        for item in value:
            found |= answer_fields(item)
    elif isinstance(value, str) and value.lstrip()[:1] in ("{", "["):
        try:
            found |= answer_fields(json.loads(value))
        except ValueError:
            pass
    return found


def documents(text: str) -> list[Any]:
    """The JSON in a file: one document, or one on each line."""
    try:
        return [json.loads(text)]
    except ValueError:
        pass
    out = []
    for line in text.splitlines():
        try:
            out.append(json.loads(line))
        except ValueError:
            continue
    return out


@lru_cache(maxsize=1)
def isolation() -> list[str]:
    """The command that opens private mount and network namespaces, or [] when this system has none."""
    probe = ["sh", "-c", 'mount -t tmpfs none "$1" && test -z "$(ls -A "$1")"', "sh"]
    with tempfile.TemporaryDirectory() as tmp:
        Path(tmp, "file").write_text("x", encoding="utf-8")
        for start in (["unshare", "-rmn"], ["sudo", "-n", "unshare", "-mn"]):
            try:
                if subprocess.run(start + probe + [tmp], capture_output=True, timeout=20).returncode == 0:
                    return start
            except (OSError, subprocess.TimeoutExpired):
                continue
    return []


# Covers the hidden directories and then becomes the command. Under sudo it also
# gives up root first.
ENTER = """
n=$1; shift
while [ "$n" -gt 0 ]; do mount -t tmpfs -o size=4k none "$1" || exit 97; shift; n=$((n-1)); done
if [ -n "$SEAL_UID" ] && [ "$(id -u)" != "$SEAL_UID" ] && [ "$SEAL_DROP" = 1 ]; then
  exec setpriv --reuid="$SEAL_UID" --regid="$SEAL_GID" --clear-groups "$@"
fi
exec "$@"
"""

# Runs inside the sandbox: turns on loopback and passes model calls to the
# recorder's socket, which is the only way out.
RELAY = r"""
import fcntl, os, socket, struct, subprocess, sys, threading
path, port, cmd = sys.argv[1], int(sys.argv[2]), sys.argv[3:]
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
fcntl.ioctl(s, 0x8914, struct.pack("16sh", b"lo", 0x1 | 0x40))
if os.environ.get("SEAL_DROP") == "1":
    os.setgroups([]); os.setgid(int(os.environ["SEAL_GID"])); os.setuid(int(os.environ["SEAL_UID"]))
server = socket.create_server(("127.0.0.1", port))
def pump(a, b):
    try:
        while True:
            data = a.recv(65536)
            if not data: break
            b.sendall(data)
    except OSError: pass
    try: b.shutdown(socket.SHUT_WR)
    except OSError: pass
def serve():
    while True:
        conn, _ = server.accept()
        out = socket.socket(socket.AF_UNIX); out.connect(path)
        threading.Thread(target=pump, args=(conn, out), daemon=True).start()
        threading.Thread(target=pump, args=(out, conn), daemon=True).start()
threading.Thread(target=serve, daemon=True).start()
sys.exit(subprocess.run(cmd).returncode)
"""


class ModelRecorder:
    """Forwards model calls to one provider, keeps them, and stops at a spending cap."""

    def __init__(self, upstream: str, api_key: str, cap_usd: float, socket_path: Path) -> None:
        self.calls: list[dict[str, str]] = []
        self.spent = 0.0
        self.refused = ""
        self._lock = threading.Lock()
        recorder = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args: Any) -> None:
                return

            def address_string(self) -> str:
                return "sandbox"

            def _reply(self, status: int, body: bytes, kind: str = "application/json") -> None:
                self.send_response(status)
                self.send_header("Content-Type", kind)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_POST(self) -> None:  # noqa: N802
                raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                with recorder._lock:
                    if recorder.spent >= cap_usd:
                        recorder.refused = "spend cap reached"
                if recorder.refused:
                    self._reply(402, json.dumps({"error": {"message": recorder.refused}}).encode("utf-8"))
                    return
                request = urllib.request.Request(upstream.rstrip("/") + self.path, data=raw, method="POST")
                request.add_header("Content-Type", "application/json")
                if api_key:
                    request.add_header("Authorization", "Bearer " + api_key)
                try:
                    with urllib.request.urlopen(request, timeout=300) as response:
                        status, body = response.status, response.read()
                        kind = response.headers.get("Content-Type") or "application/json"
                except urllib.error.HTTPError as exc:
                    status, body, kind = exc.code, exc.read(), "application/json"
                except OSError as exc:
                    status, kind = 502, "application/json"
                    body = json.dumps({"error": {"message": str(exc)}}).encode("utf-8")
                recorder._record(raw, body, status)
                self._reply(status, body, kind)

        class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
            daemon_threads = True

        self._server = Server(str(socket_path), Handler)
        threading.Thread(target=self._server.serve_forever, daemon=True).start()

    def _record(self, request: bytes, response: bytes, status: int) -> None:
        cost = re.findall(rb'"cost"\s*:\s*([0-9.eE+-]+)', response)
        with self._lock:
            self.calls.append({"request": request.decode("utf-8", "replace"), "response": response.decode("utf-8", "replace")})
            if cost:
                self.spent += float(cost[-1])
            elif status == 200:
                # Without a price the cap cannot hold, so nothing more is sent.
                self.refused = "the provider did not report a cost"

    def close(self) -> None:
        self._server.shutdown()
        self._server.server_close()


class Seal:
    """One sealed benchmark run, which may start the binary many times."""

    def __init__(self, binary: str | Path, give: Iterable[str | Path] = ()) -> None:
        self.workspace = Path(tempfile.mkdtemp(prefix="af-run-"))
        self.answers = Path(tempfile.mkdtemp(prefix="af-answers-"))
        self.canary = "CANARY-" + secrets.token_hex(12)
        self.binary = self.workspace / "bin" / "agent-factory"
        self.binary.parent.mkdir()
        try:
            os.link(Path(binary).resolve(), self.binary)
        except OSError:
            shutil.copy2(binary, self.binary)
        self.root = self.workspace / "root"
        self.root.mkdir()
        self.transcript: list[dict[str, Any]] = []
        self.secret_ids: set[str] = set()
        self.secret_values: set[str] = set()
        self._lock = threading.Lock()
        for path in give:
            self._give(Path(path))

    def __enter__(self) -> "Seal":
        return self

    def __exit__(self, *_: Any) -> None:
        self.close()

    def close(self) -> None:
        shutil.rmtree(self.workspace, ignore_errors=True)
        shutil.rmtree(self.answers, ignore_errors=True)

    def _give(self, path: Path) -> None:
        """Copy repository files the product needs, such as packs, without their answer files."""
        target = self.root / path.resolve().relative_to(REPO)
        target.parent.mkdir(parents=True, exist_ok=True)
        if path.is_dir():
            shutil.copytree(path, target, ignore=shutil.ignore_patterns(*ANSWER_FILES, ".git", "labels"))
        elif path.name in ANSWER_FILES:
            raise LeakError(f"{path.name} holds answers")
        else:
            shutil.copy2(path, target)

    def hold(self, answers: Any, ids: Iterable[str] = (), values: Iterable[str] = ()) -> None:
        """Keep answers outside the workspace. No run may contain the ids or the values."""
        with self._lock:
            with (self.answers / "answers.jsonl").open("a", encoding="utf-8") as handle:
                handle.write(json.dumps({"answer_key": answers, "canary": self.canary}, ensure_ascii=False) + "\n")
            self.secret_ids |= {str(item) for item in ids if str(item)}
            self.secret_values |= {str(item) for item in values if len(str(item)) >= 4}

    def run(
        self,
        args: list[str],
        inputs: dict[str, Any] | None = None,
        env: dict[str, str] | None = None,
        recorder: ModelRecorder | None = None,
        recorder_path: Path | None = None,
        timeout: float | None = None,
        cwd: Path | None = None,
    ) -> subprocess.CompletedProcess[str]:
        """Start the binary. `{name}` in args becomes the path of that input file."""
        own = cwd is None
        work = Path(tempfile.mkdtemp(prefix="call-", dir=self.workspace)) if cwd is None else cwd
        try:
            files: dict[str, str] = {}
            for name, value in (inputs or {}).items():
                text = value if isinstance(value, str) else json.dumps(value, ensure_ascii=False)
                files[name] = text
                (work / name).write_text(text, encoding="utf-8")
            entry = {"args": list(args), "files": files, "calls": [], "output": ""}
            if recorder is not None and not isolation():
                raise RuntimeError("a live sealed run needs Linux mount and network namespaces")
            leaks = self._input_findings(entry)
            if leaks:
                with self._lock:
                    self.transcript.append(entry)
                raise LeakError("; ".join(leaks))
            command = [str(self.binary)] + [str(work / arg[1:-1]) if arg[:1] == "{" and arg[1:-1] in files else arg for arg in args]
            clean = {name: os.environ[name] for name in PASSED_ENV if os.environ.get(name)}
            clean.update({"HOME": str(work), "TMPDIR": str(work), "AGENT_FACTORY_REPO_ROOT": str(self.root), "AGENT_FACTORY_DB": str(work / "run.db")})
            clean.update(env or {})
            before = len(recorder.calls) if recorder else 0
            proc = subprocess.run(self._command(command, clean, recorder_path), cwd=work, env=clean, capture_output=True, text=True, timeout=timeout)
            entry["output"] = proc.stdout + proc.stderr
            if recorder:
                entry["calls"] = recorder.calls[before:]
            with self._lock:
                self.transcript.append(entry)
            return proc
        finally:
            if own:
                shutil.rmtree(work, ignore_errors=True)

    def _command(self, command: list[str], env: dict[str, str], recorder_path: Path | None) -> list[str]:
        start = isolation()
        if not start:
            return command
        env.update({"SEAL_UID": str(os.getuid()), "SEAL_GID": str(os.getgid()), "SEAL_DROP": "1" if "sudo" in start else "0"})
        hidden = [str(REPO), str(self.answers)]
        if recorder_path is not None:
            python = shutil.which("python3", path="/usr/bin:/usr/local/bin") or "python3"
            command = [python, "-I", "-c", RELAY, str(recorder_path), str(MODEL_PORT)] + command
        enter = ENTER if recorder_path is None else ENTER.replace('[ "$SEAL_DROP" = 1 ]', "false")
        # sudo drops the environment, so the command carries its own. It holds no secrets.
        own = ["env", "-i"] + [f"{name}={value}" for name, value in env.items()]
        return start + own + ["sh", "-c", enter, "sh", str(len(hidden))] + hidden + command

    def _input_findings(self, entry: dict[str, Any]) -> list[str]:
        found = []
        sent = [("command line", " ".join(map(str, entry["args"])))]
        sent += [(f"input file {name}", text) for name, text in entry["files"].items()]
        sent += [("model call", call["request"]) for call in entry["calls"]]
        for where, text in sent:
            fields = set().union(*(answer_fields(doc) for doc in documents(text))) if text else set()
            if fields:
                found.append(f"{where} has the answer field {sorted(fields)[0]!r}")
            for kind, words in (("held-out id", self.secret_ids), ("answer value", self.secret_values)):
                hit = next((word for word in sorted(words) if re.search(rf"(?<!\w){re.escape(word)}(?!\w)", text)), None)
                if hit is not None:
                    found.append(f"{where} has a {kind}")
        return found

    def audit(self) -> dict[str, Any]:
        """Check everything the runs got and gave back. Findings never repeat an answer."""
        found = []
        for number, entry in enumerate(self.transcript, 1):
            problems = self._input_findings(entry)
            everything = json.dumps(entry, ensure_ascii=False)
            if self.canary in everything:
                problems.append("the canary from the answer files appeared")
            if str(self.answers) in everything or any(name in everything for name in ANSWER_FILES):
                problems.append("an answer file path appeared")
            found += [f"run {number}: {problem}" for problem in problems]
        if not self.transcript:
            found.append("no run was recorded")
        if not any(self.answers.iterdir()):
            found.append("no answers were sealed, so the audit had nothing to look for")
        isolated = bool(isolation())
        return {
            "isolated": isolated,
            "passed": not found,
            "publishable": isolated and not found,
            "runs": len(self.transcript),
            "findings": found[:20],
        }


def publishable(audit: Any) -> str:
    """Why a result may not be published, or an empty string."""
    if not isinstance(audit, dict):
        return "the result has no seal and audit record"
    if audit.get("isolated") is not True:
        return "the run was not isolated from the answers and the network"
    if audit.get("passed") is not True or audit.get("findings"):
        return "the audit found a leak: " + "; ".join(map(str, audit.get("findings") or ["unknown"]))
    if not audit.get("runs"):
        return "the audit saw no runs"
    return ""


def merge(*audits: dict[str, Any]) -> dict[str, Any]:
    """One record for several sealed parts. It passes only when all of them do."""
    return {
        "isolated": bool(audits) and all(audit["isolated"] for audit in audits),
        "passed": bool(audits) and all(audit["passed"] for audit in audits),
        "publishable": bool(audits) and all(audit["publishable"] for audit in audits),
        "runs": sum(audit["runs"] for audit in audits),
        "findings": [item for audit in audits for item in audit["findings"]][:20],
    }
