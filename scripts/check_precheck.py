#!/usr/bin/env python3
"""Fail if a required CI run step has no equivalent in scripts/precheck.sh.

Also fail if a required check could report success without running: GitHub
counts a skipped job as a pass.
"""

from __future__ import annotations

import argparse
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
WORKFLOW = ROOT / ".github" / "workflows" / "ci.yml"
PRECHECK = ROOT / "scripts" / "precheck.sh"

# Required merge checks. The jobs they wait for are required too.
REQUIRED_JOB_NAMES = (
    "go",
    "postgres",
    "web",
    "binary-quickstart",
    "agent-docs",
)
RUN_UNLESS_STOPPED = "${{ !cancelled() }}"

MARKER = re.compile(r"^\s*# ci-step:\s+(.+?)\s*$")


def parse_workflow(text: str) -> dict[str, dict]:
    """Parse the subset of GitHub Actions YAML used by ci.yml."""
    jobs: dict[str, dict] = {}
    in_jobs = False
    job_id: str | None = None
    job: dict | None = None
    in_steps = False
    step: dict | None = None
    run_indent: int | None = None
    run_lines: list[str] = []
    needs_list = False

    def finish_run() -> None:
        nonlocal run_indent, run_lines
        if step is not None and run_indent is not None:
            step["run"] = "\n".join(run_lines).rstrip() + ("\n" if run_lines else "")
        run_indent = None
        run_lines = []

    def finish_step() -> None:
        nonlocal step
        finish_run()
        if job is not None and step is not None:
            job["steps"].append(step)
        step = None

    def finish_job() -> None:
        nonlocal job_id, job, in_steps, needs_list
        finish_step()
        if job_id is not None and job is not None:
            jobs[job_id] = job
        job_id = None
        job = None
        in_steps = False
        needs_list = False

    for raw in text.splitlines():
        if run_indent is not None:
            if raw.strip() == "":
                run_lines.append("")
                continue
            indent = len(raw) - len(raw.lstrip(" "))
            if indent >= run_indent:
                run_lines.append(raw[run_indent:])
                continue
            finish_run()

        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        indent = len(raw) - len(raw.lstrip(" "))
        stripped = raw.strip()

        if indent == 0:
            finish_job()
            in_jobs = stripped == "jobs:"
            continue
        if not in_jobs:
            continue
        if indent == 2 and stripped.endswith(":"):
            finish_job()
            job_id = stripped[:-1]
            job = {"id": job_id, "name": job_id, "needs": [], "steps": []}
            continue
        if job is None:
            continue
        if indent == 4:
            finish_step()
            in_steps = False
            needs_list = False
            if stripped.startswith("name:"):
                job["name"] = _scalar(stripped[5:])
            elif stripped.startswith(("if:", "continue-on-error:")):
                key, value = stripped.split(":", 1)
                job[key] = _scalar(value)
            elif stripped == "needs:":
                needs_list = True
            elif stripped.startswith("needs:"):
                job["needs"] = _needs(stripped[6:])
            elif stripped == "steps:":
                in_steps = True
            continue
        if needs_list and indent == 6 and stripped.startswith("- "):
            job["needs"].append(stripped[2:].strip())
            continue
        if not in_steps:
            continue
        if indent == 6 and stripped.startswith("- "):
            finish_step()
            step = {}
            rest = stripped[2:]
            if rest:
                _assign_step(step, rest)
            continue
        if step is not None and indent >= 8:
            if stripped.startswith("run: |") or stripped.startswith("run: >"):
                finish_run()
                run_indent = indent + 2
                run_lines = []
            else:
                _assign_step(step, stripped)
    finish_job()
    return jobs


def _scalar(value: str) -> str:
    value = value.strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in {'"', "'"}:
        return value[1:-1]
    return value


def _needs(value: str) -> list[str]:
    value = value.strip()
    if value.startswith("[") and value.endswith("]"):
        inner = value[1:-1].strip()
        if not inner:
            return []
        return [part.strip() for part in inner.split(",") if part.strip()]
    if value:
        return [value]
    return []


def _assign_step(step: dict, line: str) -> None:
    if ":" not in line:
        return
    key, value = line.split(":", 1)
    key = key.strip()
    value = value.strip()
    if key in {"name", "uses", "run", "if", "continue-on-error"}:
        step[key] = _scalar(value) if key != "run" or not value.startswith("|") else value


def required_jobs(jobs: dict[str, dict]) -> list[str]:
    by_name = {job["name"]: job_id for job_id, job in jobs.items()}
    missing = [name for name in REQUIRED_JOB_NAMES if name not in by_name]
    if missing:
        raise SystemExit("ci.yml is missing required jobs: " + ", ".join(missing))
    wanted: set[str] = set()

    def add(job_id: str) -> None:
        if job_id in wanted:
            return
        job = jobs.get(job_id)
        if job is None:
            raise SystemExit(f"ci.yml job {job_id} is needed but missing")
        wanted.add(job_id)
        for dep in job.get("needs") or []:
            add(dep)

    for name in REQUIRED_JOB_NAMES:
        add(by_name[name])
    return sorted(wanted)


def step_key(job_id: str, step: dict, index: int) -> str:
    if step.get("name"):
        return f"{job_id}/{step['name']}"
    run = (step.get("run") or "").strip().splitlines()
    first = run[0].strip() if run else f"step-{index}"
    first = re.sub(r"\s+", " ", first)
    return f"{job_id}/{first}"


def required_run_steps(jobs: dict[str, dict]) -> list[str]:
    keys: list[str] = []
    for job_id in required_jobs(jobs):
        for index, step in enumerate(jobs[job_id]["steps"], start=1):
            if "run" not in step:
                continue
            keys.append(step_key(job_id, step, index))
    return keys


def skip_errors(workflow_text: str) -> list[str]:
    """Report every way a required check could pass without doing its work."""
    errors: list[str] = []
    triggers = workflow_text.split("\njobs:", 1)[0]
    if re.search(r"^\s+[\"']?(paths|paths-ignore|branches-ignore|types)[\"']?:", _pull_request_trigger(triggers), re.M):
        errors.append("ci.yml must run on every pull request: remove the filter under pull_request")
    jobs = parse_workflow(workflow_text)
    for job_id in required_jobs(jobs):
        job = jobs[job_id]
        where = f"required job {job_id}"
        condition = job.get("if")
        needs = job.get("needs") or []
        if needs and condition != RUN_UNLESS_STOPPED:
            errors.append(f"{where} waits for other jobs, so it needs 'if: {RUN_UNLESS_STOPPED}' or a failed job would skip it")
        if not needs and condition is not None:
            errors.append(f"{where} has an 'if', and a skipped job counts as a pass")
        steps = job["steps"]
        script = "\n".join(step.get("run") or "" for step in steps if "if" not in step)
        for dep in needs:
            line = f'test "${{{{ needs.{dep}.result }}}}" = success'
            if line not in [item.strip() for item in script.splitlines()]:
                errors.append(f"{where} does not check that {dep} succeeded")
        if "continue-on-error" in job or any("continue-on-error" in step for step in steps):
            errors.append(f"{where} uses continue-on-error, which hides a failure")
        for index, step in enumerate(steps, start=1):
            if step.get("if") not in (None, RUN_UNLESS_STOPPED):
                errors.append(f"{where} can skip step {step.get('name') or index}")
    return errors


def _pull_request_trigger(text: str) -> str:
    """Return the indented lines under pull_request: in the on: block."""
    lines: list[str] = []
    inside = False
    for raw in text.splitlines():
        indent = len(raw) - len(raw.lstrip(" "))
        if inside and raw.strip() and indent <= 2:
            break
        if inside:
            lines.append(raw)
        elif indent == 2 and raw.strip().startswith("pull_request:"):
            inside = True
    return "\n".join(lines)


def precheck_markers(text: str) -> list[str]:
    found: list[str] = []
    for line in text.splitlines():
        match = MARKER.match(line)
        if match:
            found.append(match.group(1))
    return found


def coverage_errors(workflow_text: str, precheck_text: str) -> list[str]:
    jobs = parse_workflow(workflow_text)
    needed = required_run_steps(jobs)
    markers = precheck_markers(precheck_text)
    errors: list[str] = []
    marker_set = set(markers)
    for key in needed:
        if key not in marker_set:
            errors.append(f"required CI step has no precheck equivalent: {key}")
    needed_set = set(needed)
    for key in markers:
        if key not in needed_set:
            errors.append(f"precheck marker does not match a required CI step: {key}")
    if len(markers) != len(marker_set):
        errors.append("scripts/precheck.sh repeats a ci-step marker")
    return errors


def self_test() -> list[str]:
    """Prove the checker fails when a required CI step has no precheck marker."""
    workflow = WORKFLOW.read_text(encoding="utf-8")
    precheck = PRECHECK.read_text(encoding="utf-8")
    errors = coverage_errors(workflow, precheck)
    if errors:
        return ["self-test expected the current files to pass:"] + errors
    needle = "      - run: python3 scripts/check_agent_docs.py\n"
    if needle not in workflow:
        return ["self-test could not find the agent-docs check_agent_docs step"]
    drifted = workflow.replace(
        needle,
        needle + "      - name: invented required step\n        run: echo drifted\n",
        1,
    )
    drifted_errors = coverage_errors(drifted, precheck)
    if not any("invented required step" in item for item in drifted_errors):
        return ["self-test failed: a new required CI step was not reported"]
    stripped = "\n".join(
        line for line in precheck.splitlines() if "ci-step: go-packages/gofmt" not in line
    )
    missing_errors = coverage_errors(workflow, stripped + "\n")
    if not any("go-packages/gofmt" in item for item in missing_errors):
        return ["self-test failed: a missing precheck marker was not reported"]
    return skip_self_test(workflow)


def skip_self_test(workflow: str) -> list[str]:
    """Prove that each way of skipping a required check is reported."""
    if skip_errors(workflow):
        return ["self-test expected ci.yml to run every required check:"] + skip_errors(workflow)
    cases = (
        ("a path filter", "  pull_request:\n", '  pull_request:\n    paths: ["**.go"]\n'),
        ("a job condition", "    name: postgres\n", "    name: postgres\n    if: ${{ false }}\n"),
        ("a gate without its condition", "    if: ${{ !cancelled() }}\n    needs:", "    needs:"),
        ("an unchecked job", '          test "${{ needs.go-engine.result }}" = success\n', ""),
        ("continue-on-error", "    name: agent-docs\n", "    name: agent-docs\n    continue-on-error: true\n"),
        ("a skipped step", "      - name: vet\n", "      - name: vet\n        if: ${{ false }}\n"),
    )
    errors = []
    for label, old, new in cases:
        if old not in workflow:
            errors.append(f"self-test could not build the case for {label}")
        elif not skip_errors(workflow.replace(old, new, 1)):
            errors.append(f"self-test failed: {label} was not reported")
    return errors


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--self-test", action="store_true")
    parser.add_argument("--workflow", type=pathlib.Path, default=WORKFLOW)
    parser.add_argument("--precheck", type=pathlib.Path, default=PRECHECK)
    args = parser.parse_args()
    if args.self_test:
        errors = self_test()
    else:
        errors = coverage_errors(
            args.workflow.read_text(encoding="utf-8"),
            args.precheck.read_text(encoding="utf-8"),
        )
        errors.extend(skip_errors(args.workflow.read_text(encoding="utf-8")))
        errors.extend(self_test())
        errors.extend(isolation_errors(args.precheck.read_text(encoding="utf-8")))
    if errors:
        print("\n".join(errors))
        return 1
    print("precheck covers required CI steps")
    return 0


def isolation_errors(precheck_text: str) -> list[str]:
    errors: list[str] = []
    if "CREATE DATABASE ${PRECHECK_PG_ENGINE}" not in precheck_text:
        errors.append("precheck --postgres must create a temporary engine database")
    if "CREATE DATABASE ${PRECHECK_PG_STORE}" not in precheck_text:
        errors.append("precheck --postgres must create a temporary store database")
    if "precheck_engine_$$" not in precheck_text or "precheck_store_$$" not in precheck_text:
        errors.append("precheck must not drop the database named in DATABASE_URL")
    if "--no-workers" not in precheck_text:
        errors.append("serve smoke must pass --no-workers")
    if 'AGENT_FACTORY_DB="$db"' not in precheck_text:
        errors.append("serve smoke must use a temporary AGENT_FACTORY_DB")
    if "quickstart.db" in precheck_text and "PRECHECK_TMP/quickstart" not in precheck_text:
        errors.append("quickstart must run in a temporary directory")
    if "PRECHECK_TMP/quickstart" not in precheck_text:
        errors.append("quickstart must run in a temporary directory")
    return errors


if __name__ == "__main__":
    sys.exit(main())
