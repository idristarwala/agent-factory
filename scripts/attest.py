#!/usr/bin/env python3
"""Record, post, and check precheck summaries.

    python3 scripts/attest.py write RESULTS     # scripts/precheck.sh calls this
    python3 scripts/attest.py post --pr 123     # comment the summary of HEAD
    python3 scripts/attest.py show              # print it instead
    python3 scripts/attest.py verify --pr 123   # the precheck-attested check
    python3 scripts/attest.py stop-hook         # the Claude Code Stop hook

A summary names one commit, so a new commit needs a new one. Its digest shows
that the text was cut off or changed by accident. Who made it is the account
that posted it, which must have write access to the repository.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import pathlib
import re
import subprocess
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import check_precheck  # noqa: E402

ROOT = pathlib.Path(__file__).resolve().parents[1]
FOLDER = ".precheck"
MARK = "<!-- precheck-summary -->"
SUMMARY = re.compile(re.escape(MARK) + r".*?```json\s*\n(.*?)\n\s*```", re.S)
READY = re.compile(r"^\s*(?:[*_`]*)Ready for review:?[*_`]*:?\s*`?([0-9a-f]{40})\b", re.M | re.I)
TRUSTED = {"OWNER", "MEMBER", "COLLABORATOR"}
# CI always runs these. A builder without PostgreSQL or Docker may leave them to CI.
MAY_SKIP = ("postgres/", "binary/a case reaches an OpenTelemetry Collector")
STEP = re.compile(r'^\s*(?:run_step "([^"]+)"|record "PASS  ([^"]+)")')


def run(*args: str, cwd: pathlib.Path = ROOT) -> str:
    return subprocess.run(args, cwd=cwd, check=True, capture_output=True, text=True).stdout.strip()


def digest(summary: dict) -> str:
    body = {key: value for key, value in summary.items() if key != "digest"}
    return hashlib.sha256(json.dumps(body, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def steps_by_name(precheck: str) -> dict[str, list[str]]:
    """Which CI steps each precheck step stands for, from the ci-step markers."""
    out: dict[str, list[str]] = {}
    waiting: list[str] = []
    for line in precheck.splitlines():
        if marker := check_precheck.MARKER.match(line):
            waiting.append(marker.group(1))
        elif step := STEP.match(line):
            out.setdefault(step.group(1) or step.group(2), []).extend(waiting)
            waiting = []
    return out


def build(results: list[tuple[str, str]], precheck: str, commit: str, go: str, clean: bool) -> dict:
    """results holds (PASS, FAIL or WARN, step name) in the order they ran."""
    seen = {name: result for result, name in results}
    steps = {
        key: {"PASS": "pass", "FAIL": "fail"}.get(seen.get(name, ""), "skip")
        for name, keys in steps_by_name(precheck).items()
        for key in keys
    }
    summary = {"commit": commit, "go": go, "clean": clean, "steps": dict(sorted(steps.items()))}
    failed = any(result == "FAIL" for result, _ in results)
    missing = any(state == "skip" and not key.startswith(MAY_SKIP) for key, state in steps.items())
    summary["passed"] = clean and bool(steps) and not failed and not missing
    summary["digest"] = digest(summary)
    return summary


def render(summary: dict) -> str:
    states = list(summary["steps"].values())
    word = "passed" if summary["passed"] else "did not pass"
    skipped = [key for key, state in summary["steps"].items() if state == "skip"]
    lines = [
        MARK,
        f"Precheck {word} at {summary['commit']} with {summary['go']}: {states.count('pass')} of {len(states)} CI steps passed.",
    ]
    if skipped:
        lines.append(("Left to CI: " if summary["passed"] else "Not run: ") + ", ".join(skipped) + ".")
    lines += ["", "```json", json.dumps(summary, indent=1, sort_keys=True), "```"]
    return "\n".join(lines)


def problems(summary: dict, commit: str, needed: list[str]) -> list[str]:
    """Why this summary does not show that commit passed the needed CI steps."""
    if summary.get("commit") != commit:
        return [f"it is for commit {summary.get('commit')}"]
    if summary.get("digest") != digest(summary):
        return ["its digest does not match its text, so paste it again unchanged"]
    if summary.get("clean") is not True:
        return ["it ran with uncommitted changes"]
    steps = summary.get("steps")
    if not isinstance(steps, dict):
        return ["it lists no steps"]
    out = []
    for key in sorted(set(needed) - set(steps)):
        out.append(f"it does not cover the CI step {key}")
    for key in sorted(set(steps) - set(needed)):
        out.append(f"it lists {key}, which is not a required CI step")
    for key, state in sorted(steps.items()):
        if state == "skip" and key.startswith(MAY_SKIP):
            continue
        if state != "pass":
            out.append(f"{key}: {state}")
    if not out and summary.get("passed") is not True:
        out.append("it did not pass")
    return out


def summaries(text: str) -> list[dict]:
    found = []
    for raw in SUMMARY.findall(text or ""):
        try:
            value = json.loads(raw)
        except json.JSONDecodeError:
            continue
        if isinstance(value, dict):
            found.append(value)
    return found


def judge(head: str, body: str, comments: list[dict], workflow: str) -> tuple[bool, str]:
    """The verdict of precheck-attested for the latest commit of a pull request."""
    trusted = [c.get("body") or "" for c in comments if c.get("author_association") in TRUSTED]
    if not any(sha.lower() == head for text in trusted for sha in READY.findall(text)):
        return True, "Review was not requested for this commit yet"
    needed = check_precheck.required_run_steps(check_precheck.parse_workflow(workflow))
    reasons: list[str] = []
    for summary in reversed([s for text in [body, *trusted] for s in summaries(text)]):
        found = problems(summary, head, needed)
        if not found:
            return True, "Precheck passed for this commit"
        if summary.get("commit") == head and not reasons:
            reasons = found
    if reasons:
        return False, "Precheck summary: " + "; ".join(reasons)
    return False, "Ready for review, but no precheck summary for this commit. Run make precheck and post it"


def api(path: str, *args: str) -> object:
    return json.loads(run("gh", "api", path, *args) or "null")


def paged(path: str) -> list[dict]:
    out: list[dict] = []
    page = 1
    while True:
        batch = api(f"{path}?per_page=100&page={page}")
        out += batch
        if len(batch) < 100:
            return out
        page += 1


def file_at(repo: str, path: str, ref: str) -> str | None:
    try:
        found = api(f"repos/{repo}/contents/{path}?ref={ref}")
    except subprocess.CalledProcessError as err:
        if "404" in (err.stderr or ""):
            return None
        raise
    return base64.b64decode(found["content"]).decode("utf-8")


def set_status(repo: str, sha: str, name: str, ok: bool, text: str) -> None:
    short = text if len(text) <= 140 else text[:137] + "..."
    api(f"repos/{repo}/statuses/{sha}", "-f", f"context={name}", "-f", f"state={'success' if ok else 'failure'}", "-f", f"description={short}")


def repo_name() -> str:
    url = run("git", "remote", "get-url", "origin")
    return "/".join(re.split(r"[/:]", url.removesuffix(".git"))[-2:])


def summary_path(commit: str) -> pathlib.Path:
    return ROOT / FOLDER / f"{commit}.json"


def cmd_write(results: pathlib.Path) -> int:
    rows = [tuple(line.split("\t", 1)) for line in results.read_text(encoding="utf-8").splitlines() if "\t" in line]
    clean = not run("git", "status", "--porcelain")
    summary = build(rows, (ROOT / "scripts" / "precheck.sh").read_text(encoding="utf-8"), run("git", "rev-parse", "HEAD"), run("go", "env", "GOVERSION"), clean)
    path = summary_path(summary["commit"])
    path.parent.mkdir(exist_ok=True)
    path.write_text(json.dumps(summary, indent=1, sort_keys=True) + "\n", encoding="utf-8")
    print(f"\nsummary written to {path.relative_to(ROOT)}")
    if not clean:
        print("It does not count for review, because there are uncommitted changes. Commit and run precheck again.")
    print("Post it with: python3 scripts/attest.py post --pr <number>")
    return 0


def cmd_post(repo: str, pr: int | None) -> int:
    path = summary_path(run("git", "rev-parse", "HEAD"))
    if not path.exists():
        print("no precheck summary for HEAD; run make precheck first", file=sys.stderr)
        return 1
    text = render(json.loads(path.read_text(encoding="utf-8")))
    print(api(f"repos/{repo}/issues/{pr}/comments", "-f", "body=" + text)["html_url"] if pr else text)
    return 0


def cmd_verify(repo: str, pr: int, status: bool) -> int:
    pull = api(f"repos/{repo}/pulls/{pr}")
    head = pull["head"]["sha"]
    workflow = file_at(pull["head"]["repo"]["full_name"], ".github/workflows/ci.yml", head) or ""
    body = pull["body"] if pull["author_association"] in TRUSTED else ""
    ok, text = judge(head, body or "", paged(f"repos/{repo}/issues/{pr}/comments"), workflow)
    print(f"precheck-attested: {'ok' if ok else 'failed'}: {text}")
    if status:
        set_status(repo, head, "precheck-attested", ok, text)
    return 0 if ok or status else 1


def stop_reason(commit: str, changed: bool, clean: bool, summary: dict | None, asked: bool) -> str:
    """Why the agent may not stop yet, or nothing. It asks once for each commit."""
    if asked or not changed:
        return ""
    if clean and summary and summary.get("commit") == commit and summary.get("passed"):
        return ""
    return (
        "This branch has changes that no passing precheck covers. If the work is finished, commit it, run "
        "`make precheck`, and post the summary with `python3 scripts/attest.py post --pr <number>`. If it is not "
        "finished, or you are only waiting for something, say so and stop again: you are asked once for each commit."
    )


def cmd_stop_hook() -> int:
    try:
        event = json.load(sys.stdin)
    except json.JSONDecodeError:
        event = {}
    try:
        commit = run("git", "rev-parse", "HEAD")
        status = run("git", "status", "--porcelain")
        changed = bool(status) or bool(run("git", "diff", "--name-only", "origin/main...HEAD"))
    except subprocess.CalledProcessError:
        return 0  # not a full clone, so there is nothing to compare
    path, asked = summary_path(commit), ROOT / FOLDER / f"{commit}.asked"
    summary = json.loads(path.read_text(encoding="utf-8")) if path.exists() else None
    reason = stop_reason(commit, changed, not status, summary, asked.exists() or bool(event.get("stop_hook_active")))
    if not reason:
        return 0
    asked.parent.mkdir(exist_ok=True)
    asked.touch()
    print(reason, file=sys.stderr)
    return 2


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("write").add_argument("results", type=pathlib.Path)
    commands.add_parser("stop-hook")
    commands.add_parser("show")
    for name in ("post", "verify"):
        one = commands.add_parser(name)
        one.add_argument("--pr", type=int, required=True)
        one.add_argument("--repo", default="")
        if name == "verify":
            one.add_argument("--status", action="store_true", help="report the result as a commit status")
    args = parser.parse_args()
    if args.command == "write":
        return cmd_write(args.results)
    if args.command == "stop-hook":
        return cmd_stop_hook()
    if args.command == "show":
        return cmd_post("", None)
    repo = args.repo or repo_name()
    return cmd_post(repo, args.pr) if args.command == "post" else cmd_verify(repo, args.pr, args.status)


if __name__ == "__main__":
    sys.exit(main())
