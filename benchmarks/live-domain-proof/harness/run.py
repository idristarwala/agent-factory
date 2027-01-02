#!/usr/bin/env python3
"""Run the live-domain proof: goal plus data builds a working team."""

from __future__ import annotations

import argparse
import json
import os
import signal
import sqlite3
import subprocess
import sys
import threading
import time
from datetime import date, datetime, timezone
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))

from harness.baselines import predict_baseline  # noqa: E402
from harness.fake_provider import FakeProvider  # noqa: E402
from harness.spend_proxy import CALLER_SECONDS, DEFAULT_RESERVE_USD, SpendCap, SpendProxy  # noqa: E402
from harness.metrics import budget_refusal, load_jsonl, predictions_from_eval, score_predictions  # noqa: E402
from harness.models import (  # noqa: E402
    ARBITER_MODEL,
    JUDGE_MODEL,
    OPENROUTER_BASE,
    STEWARD_MODEL,
    WORKER_MODEL,
    conservative_token_cost_usd,
    refuse_model,
    refuse_shared_roles,
    token_cost_usd,
)
from harness.scorecard import write_results  # noqa: E402
from harness.seal import audit_transcripts, new_canary, seal_holdout  # noqa: E402

DOMAINS = [
    {
        "id": "incident-triage",
        "metric": "accuracy",
        "goal_file": "goal.txt",
    },
    {
        "id": "retail-demand",
        "metric": "wape",
        "goal_file": "goal.txt",
    },
    {
        "id": "support-routing",
        "metric": "accuracy",
        "goal_file": "goal.txt",
    },
    {
        "id": "document-extraction",
        "metric": "field_accuracy",
        "goal_file": "goal.txt",
    },
]

LIMITATIONS = [
    "Each domain uses tens of training cases and 24 held-out cases, so scores are noisy.",
    "The held-out files are never given to BuildSwarm. BuildSwarm still holds back about a third of the training cases for its own final test.",
    "Hand-written baselines are a field-majority rule, Holt smoothing, TF-IDF logistic regression, and a label regex. They are not production systems.",
    "A dry-run uses a fake provider. Those numbers only show that the harness runs.",
    "Live cost is measured from build records, factory spending, and eval token counts at catalog prices. Gateway invoices can differ.",
    "Incident cases omit impact and urgency, because those two fields determine priority in this extract. The baseline is the training majority among cases that share the most remaining fields.",
    "The retail sample keeps distinct training answers and a zero week. Held-out item 20668 accounts for 1,656 of the 2,671 units in the WAPE denominator.",
]


OFFLINE_LIMITATION = "This pull request did not execute the live OpenRouter run."


class SpendCapReached(Exception):
    pass


def binary() -> str:
    env = os.environ.get("AGENT_FACTORY_BIN")
    candidates = [env, str(REPO / "agent-factory"), str(REPO / "agent-factory.exe")]
    for candidate in candidates:
        if candidate and Path(candidate).exists():
            return candidate
    built = REPO / "agent-factory"
    subprocess.run(["go", "build", "-o", str(built), "./cmd/agent-factory"], cwd=str(REPO), check=True)
    return str(built)


def git_commit() -> str:
    try:
        return subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=str(REPO), text=True).strip()
    except (subprocess.CalledProcessError, FileNotFoundError):
        return "unknown"


def run_cli(bin_path: str, args: list[str], env: dict[str, str], timeout: int | None = None, cwd: Path | None = None) -> subprocess.CompletedProcess[str]:
    """Run the factory. A timeout asks the process to stop so it can save, then kills it."""
    if timeout is not None and timeout <= 0:
        timeout = None
    proc = subprocess.Popen(
        [bin_path, *args],
        cwd=str(cwd or REPO),
        env=env,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    try:
        stdout, stderr = proc.communicate(timeout=timeout)
        return subprocess.CompletedProcess(proc.args, proc.returncode, stdout, stderr)
    except subprocess.TimeoutExpired:
        proc.send_signal(signal.SIGINT)
        try:
            stdout, stderr = proc.communicate(timeout=30)
        except subprocess.TimeoutExpired:
            proc.kill()
            stdout, stderr = proc.communicate()
        stderr = ((stderr or "") + "\ntimeout").strip()
        return subprocess.CompletedProcess(proc.args, proc.returncode or 1, stdout or "", stderr)


def saved_build(db: Path) -> dict[str, Any] | None:
    if not db.exists():
        return None
    try:
        con = sqlite3.connect(f"file:{db}?mode=ro", uri=True)
        try:
            rows = con.execute("SELECT body FROM records WHERE kind = 'swarm_build'").fetchall()
        finally:
            con.close()
    except sqlite3.Error:
        return None
    builds = []
    for (body,) in rows:
        try:
            builds.append(json.loads(body))
        except (TypeError, json.JSONDecodeError):
            continue
    if not builds:
        return None
    builds.sort(key=lambda item: str(item.get("updated_at") or item.get("created_at") or ""), reverse=True)
    return builds[0]


def build_cost_usd(recorded: float | None, factory: float | None, proxy_delta: float | None) -> float:
    costs = [value for value in (recorded, factory, proxy_delta) if value is not None]
    if not costs:
        return 0.0
    return max(costs)


def parse_json(text: str) -> dict[str, Any]:
    start = text.find("{")
    if start < 0:
        raise ValueError(text[:500] or "empty output")
    return json.loads(text[start:])


def parse_json_or_none(text: str) -> dict[str, Any] | None:
    try:
        return parse_json(text)
    except (ValueError, json.JSONDecodeError):
        return None


def factory_spent(bin_path: str, domain_id: str, env: dict[str, str]) -> float | None:
    proc = run_cli(bin_path, ["spending", "--domain", domain_id, "--json"], env)
    if proc.returncode != 0:
        return None
    payload = parse_json_or_none(proc.stdout)
    if not payload:
        return None
    try:
        return float(payload.get("spent_usd") or 0.0)
    except (TypeError, ValueError):
        return None


EVAL_HEADROOM_USD = 5.0


def build_spending_limit(remaining: float, headroom: float = EVAL_HEADROOM_USD) -> float:
    # The proxy is the hard cap. A tight factory limit refuses the team's final
    # test while money is still left, and BuildSwarm then looks as if one agent won.
    return float(remaining) + float(headroom)


def score_budget_errors(score: Any) -> list[str]:
    if not isinstance(score, dict):
        return []
    found = []
    for miss in score.get("misses") or []:
        error = str((miss or {}).get("error") or "")
        if budget_refusal(error):
            found.append(error)
    return found


def build_finished(build: dict[str, Any] | None) -> bool:
    if not build or str(build.get("status") or "") != "ready":
        return False
    single = build.get("single") if isinstance(build.get("single"), dict) else {}
    if not single.get("total"):
        return False
    if score_budget_errors(single) or score_budget_errors(build.get("team")):
        return False
    reason = str(build.get("reason") or "")
    if budget_refusal(reason) or "gave no answer" in reason.lower():
        return False
    return True


def resume_unusable(proc: subprocess.CompletedProcess[str], build: dict[str, Any] | None) -> bool:
    """True when a saved build cannot be continued and the domain should start again."""
    text = " ".join(
        part for part in (proc.stderr or "", proc.stdout or "", str((build or {}).get("reason") or "")) if part
    ).lower()
    if "still running" in text or "higher than" in text or "spend cap" in text:
        return False
    if proc.returncode == 0 and build_finished(build):
        return False
    markers = (
        "no saved progress",
        "unknown build",
        "flag provided but not defined",
        "does not take",
        "needs a new --spending-limit",
    )
    return any(marker in text for marker in markers) or (proc.returncode != 0 and not build)


def build_incomplete(build: dict[str, Any] | None, proxy_refused: bool) -> str | None:
    if build_finished(build):
        return None
    if proxy_refused:
        return "spend cap reached during the build"
    if not build:
        return "build produced no record"
    reason = str(build.get("reason") or "")
    status = str(build.get("status") or "")
    if status and status != "ready":
        return reason or status
    if budget_refusal(reason) or "gave no answer" in reason.lower():
        return reason
    for key in ("single", "team"):
        errors = score_budget_errors(build.get(key))
        if errors:
            return errors[0]
    return None


def unfinished_score(metric: str, reason: str, cases: int) -> dict[str, Any]:
    return {
        "metric": metric,
        "unfinished": True,
        "reason": reason,
        "value": None,
        "scored": 0,
        "errors": cases,
        "cost_usd": 0.0,
        "run_error": reason,
    }


def eval_domain_limit(already_spent: float, remaining: float, spent: float, headroom: float = EVAL_HEADROOM_USD) -> float | None:
    leftover = remaining - spent
    if leftover <= 0:
        return None
    # Domain limits are cumulative, so the build's spend still counts. The
    # factory also reserves a worst-case amount before each eval call. Give it
    # the money already spent, the remaining cap, and extra headroom. The proxy
    # is still the hard stop on real spending.
    return float(already_spent) + float(remaining) + float(headroom)


def set_domain_limit(bin_path: str, domain_id: str, env: dict[str, str], limit: float) -> None:
    if limit <= 0:
        return
    run_cli(bin_path, ["spending", "--domain", domain_id, "--limit", f"{limit:.6f}"], env)


def live_env(base: dict[str, str], api_key: str, base_url: str, steward: str = STEWARD_MODEL, judge: str = JUDGE_MODEL, arbiter: str = ARBITER_MODEL) -> dict[str, str]:
    env = base.copy()
    env["AGENT_FACTORY_PROVIDER"] = "openai-compatible"
    env["AGENT_FACTORY_HTTP_TIMEOUT"] = f"{CALLER_SECONDS}s"
    env["OPENAI_COMPATIBLE_BASE_URL"] = base_url
    env["OPENAI_COMPATIBLE_API_KEY"] = api_key
    env["OPENAI_COMPATIBLE_MODEL"] = WORKER_MODEL
    env["AGENT_FACTORY_WORKER_MODEL"] = WORKER_MODEL
    env["AGENT_FACTORY_STEWARD_MODEL"] = steward
    env["AGENT_FACTORY_JUDGE_MODEL"] = judge
    env["AGENT_FACTORY_ARBITER_MODEL"] = arbiter
    env["AGENT_FACTORY_WORKER_PROVIDER"] = "openai-compatible"
    env["AGENT_FACTORY_STEWARD_PROVIDER"] = "openai-compatible"
    env["AGENT_FACTORY_JUDGE_PROVIDER"] = "openai-compatible"
    env["AGENT_FACTORY_ARBITER_PROVIDER"] = "openai-compatible"
    env["AGENT_FACTORY_WORKER_BASE_URL"] = base_url
    env["AGENT_FACTORY_STEWARD_BASE_URL"] = base_url
    env["AGENT_FACTORY_JUDGE_BASE_URL"] = base_url
    env["AGENT_FACTORY_ARBITER_BASE_URL"] = base_url
    env["AGENT_FACTORY_WORKER_API_KEY"] = api_key
    env["AGENT_FACTORY_STEWARD_API_KEY"] = api_key
    env["AGENT_FACTORY_JUDGE_API_KEY"] = api_key
    env["AGENT_FACTORY_ARBITER_API_KEY"] = api_key
    return env


def eval_cost(scorecard: dict[str, Any], model: str) -> float:
    usage = scorecard.get("token_usage") or {}
    return token_cost_usd(model, int(usage.get("prompt_tokens") or 0), int(usage.get("completion_tokens") or 0))


def recorded_eval_cost(scorecard: dict[str, Any], model: str) -> float:
    fake_cost = os.environ.get("LIVE_DOMAIN_PROOF_FAKE_COST")
    usage = scorecard.get("token_usage") or {}
    if fake_cost:
        return float(fake_cost) * int(usage.get("calls") or 0)
    return conservative_token_cost_usd(int(usage.get("prompt_tokens") or 0), int(usage.get("completion_tokens") or 0))


def summarize(rows: list[dict[str, Any]], mode: str) -> str:
    if mode != "live":
        return (
            "This is a dry-run with a fake provider. It proves the harness can build, score, "
            "compare, and write a scorecard. It does not prove that a live goal-plus-data build works."
        )
    notes = []
    for row in rows:
        metric = row.get("metric")
        team = (row.get("team") or {}).get("value")
        single = (row.get("single") or {}).get("value")
        baseline = (row.get("baseline") or {}).get("value")
        if row.get("unfinished") or row.get("build_error") or (team is None and single is None):
            notes.append(f"{row['id']}: the build or eval did not finish.")
            continue
        better_high = metric != "wape"
        built = team if team is not None else single
        if built is None or baseline is None:
            notes.append(f"{row['id']}: missing a comparable score.")
            continue
        if better_high:
            vs_base = "ahead of" if built > baseline else "behind" if built < baseline else "tied with"
            vs_single = ""
            if team is not None and single is not None:
                vs_single = " The team beat one agent." if team > single else " The team did not beat one agent."
        else:
            vs_base = "ahead of" if built < baseline else "behind" if built > baseline else "tied with"
            vs_single = ""
            if team is not None and single is not None:
                vs_single = " The team beat one agent." if team < single else " The team did not beat one agent."
        errors = ((row.get("team") or {}).get("errors") or 0) + ((row.get("single") or {}).get("errors") or 0)
        notes.append(
            f"{row['id']}: the built agent is {vs_base} the hand-written baseline.{vs_single} Run errors: {errors}."
        )
    return " ".join(notes) if notes else "No domain finished."


def score_run(
    domain: dict[str, Any],
    cases: list[dict[str, Any]],
    proc: subprocess.CompletedProcess[str],
    spent_before: float | None,
    spent_after: float | None,
) -> dict[str, Any]:
    """Score predictions from `agent-factory run`. The cases file has no answers."""
    rows = []
    for line in (proc.stdout or "").splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            rows.append(json.loads(line))
        except json.JSONDecodeError:
            continue
    predictions: list[Any] = []
    case_errors: list[str] = []
    for index, case in enumerate(cases):
        row = rows[index] if index < len(rows) else None
        if not row or row.get("error"):
            predictions.append(None)
            case_errors.append(str((row or {}).get("error") or (proc.stderr or "missing run row")[:300]))
        else:
            predictions.append(row.get("answer"))
            case_errors.append("")
    started_error = None
    if proc.returncode != 0 and not rows:
        started_error = (proc.stderr or proc.stdout or "run failed")[:1000]
        case_errors = [started_error] * len(cases)
        predictions = [None] * len(cases)
    budget_errors = [err for err in case_errors if budget_refusal(err)]
    cost = 0.0
    if spent_before is not None and spent_after is not None:
        cost = max(0.0, float(spent_after) - float(spent_before))
    if budget_errors:
        return {
            "metric": domain["metric"],
            "n": len(cases),
            "scored": 0,
            "errors": len(cases),
            "value": None,
            "unfinished": True,
            "reason": "held-out cases were refused for spending",
            "cost_usd": cost,
            "run_error": budget_errors[0],
        }
    scored = score_predictions(domain, cases, predictions)
    scored["cost_usd"] = cost
    scored["run_error"] = started_error
    scored["predictions"] = [
        {"id": case.get("id"), "answer": pred}
        for case, pred in zip(cases, predictions)
    ]
    return scored


def score_eval(domain: dict[str, Any], cases: list[dict[str, Any]], proc: subprocess.CompletedProcess[str], model: str) -> dict[str, Any]:
    started_error = None
    scorecard: dict[str, Any] = {}
    if proc.returncode != 0:
        started_error = (proc.stderr or proc.stdout or "eval failed")[:1000]
        predictions = [None] * len(cases)
    else:
        payload = parse_json_or_none(proc.stdout)
        if payload is None:
            started_error = "eval output was not JSON"
            predictions = [None] * len(cases)
            case_errors = ["missing eval row"] * len(cases)
        else:
            scorecard = payload.get("scorecard") or payload
            predictions, case_errors = predictions_from_eval(scorecard, cases)
    if proc.returncode != 0:
        case_errors = [started_error or "eval failed"] * len(cases)
    budget_errors = [err for err in case_errors if budget_refusal(err)]
    if budget_errors:
        return {
            "metric": domain["metric"],
            "n": len(cases),
            "scored": 0,
            "errors": len(cases),
            "value": None,
            "unfinished": True,
            "reason": "held-out cases were refused for spending",
            "cost_usd": recorded_eval_cost(scorecard, model) if scorecard else 0.0,
            "run_error": budget_errors[0],
            "latency_seconds": scorecard.get("latency_seconds"),
            "token_usage": scorecard.get("token_usage"),
        }
    scored = score_predictions(domain, cases, predictions)
    scored["latency_seconds"] = scorecard.get("latency_seconds")
    scored["mean_latency_seconds"] = scorecard.get("mean_latency_seconds")
    scored["token_usage"] = scorecard.get("token_usage")
    scored["cost_usd"] = recorded_eval_cost(scorecard, model) if scorecard else 0.0
    scored["run_error"] = started_error
    return scored


def domain_finished(row: dict[str, Any] | None) -> bool:
    if not row or row.get("unfinished") or row.get("build_error"):
        return False
    single = row.get("single") or {}
    if single.get("unfinished") or single.get("run_error") or (single.get("scored") or 0) <= 0:
        return False
    team = row.get("team") or {}
    if team.get("skipped"):
        return True
    return not team.get("unfinished") and not team.get("run_error") and (team.get("scored") or 0) > 0


def load_resume(results_dir: Path) -> tuple[dict[str, Any], dict[str, Any]]:
    results_path = results_dir / "results.json"
    ledger_path = results_dir / "spend.json"
    if not results_path.exists():
        raise SystemExit(f"resume needs {results_path}")
    report = json.loads(results_path.read_text(encoding="utf-8"))
    ledger = {}
    if ledger_path.exists():
        ledger = json.loads(ledger_path.read_text(encoding="utf-8"))
    return report, ledger


def prior_spend(report: dict[str, Any], ledger: dict[str, Any]) -> float:
    values = [float(report.get("spent_usd") or 0.0), float(ledger.get("spent_usd") or 0.0)]
    held = float(ledger.get("held_usd") or 0.0)
    # A crash during a call leaves the reservation held. Count it, so resume
    # cannot spend that money twice.
    return max(values) + held


def refuse_resume_cap(new_cap: float, spent: float) -> None:
    if new_cap <= spent:
        raise SystemExit(f"resume cap {new_cap} must be higher than spend already recorded ({spent})")


def write_ledger(path: Path, spent: float, held: float, cap: float, attempts: list[dict[str, Any]], selected_domains: list[str] | None = None) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    payload = {"spent_usd": spent, "held_usd": held, "cap_usd": cap, "attempts": attempts, "selected_domains": selected_domains or []}
    tmp = path.with_name(f"{path.name}.{threading.get_ident()}.tmp")
    tmp.write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8")
    tmp.replace(path)


def run_domain(
    bin_path: str,
    domain: dict[str, Any],
    env: dict[str, str],
    remaining: float,
    rounds: int,
    work: Path,
    cap: SpendCap | None = None,
    prior_row: dict[str, Any] | None = None,
    checkpoint: Any = None,
    build_timeout: int | None = None,
    proxy: SpendProxy | None = None,
    canary: str = "",
    sealed_root: Path | None = None,
) -> tuple[dict[str, Any], float]:
    domain_dir = ROOT / "domains" / domain["id"]
    train = load_jsonl(domain_dir / "train.jsonl")
    holdout = load_jsonl(domain_dir / "holdout.jsonl")
    goal = (domain_dir / domain["goal_file"]).read_text(encoding="utf-8").strip()
    agent_dir = work / domain["id"] / "agent"
    agent_dir.mkdir(parents=True, exist_ok=True)
    sealed_dir = (sealed_root or work / "sealed") / domain["id"]
    holdout_path, holdout = seal_holdout(domain_dir, sealed_dir, agent_dir, canary)
    train_path = agent_dir / "train.jsonl"
    db = work / f"{domain['id']}.db"
    local = env.copy()
    local["AGENT_FACTORY_DB"] = str(db)
    if proxy is not None:
        proxy.set_phase("build")
    if remaining <= 0:
        raise SpendCapReached("spend cap reached")
    prior_build = (prior_row or {}).get("build") if isinstance((prior_row or {}).get("build"), dict) else None
    saved = saved_build(db)
    if not prior_build and saved:
        prior_build = saved
    finished_build = bool(db.exists() and (build_finished(prior_build) or build_finished(saved)) and not (prior_row or {}).get("build_error"))
    resume_build = bool(prior_row and finished_build)
    continue_build = bool(db.exists() and not finished_build and (saved or {}).get("id"))
    if db.exists() and not resume_build and not continue_build:
        db.unlink()
    build_limit = build_spending_limit(remaining)
    proxy_before = float(cap.snapshot()["spent"]) if cap else None
    started = time.time()
    if resume_build:
        build = prior_build if build_finished(prior_build) else saved
        build_proc = subprocess.CompletedProcess(["build"], 0, "", "")
        build_seconds = float((prior_row or {}).get("build_seconds") or 0.0)
    else:
        if continue_build:
            build_args = [
                "build",
                "--resume",
                str((saved or {}).get("id")),
                "--spending-limit",
                f"{build_limit:.6f}",
                "--json",
            ]
        else:
            build_args = [
                "build",
                "--goal",
                goal,
                "--cases",
                str(train_path),
                "--domain",
                domain["id"],
                "--spending-limit",
                f"{build_limit:.6f}",
                "--rounds",
                str(rounds),
                "--json",
            ]
        build_proc = run_cli(bin_path, build_args, local, timeout=build_timeout, cwd=agent_dir)
        build_seconds = time.time() - started
        build = parse_json_or_none(build_proc.stdout) or parse_json_or_none(build_proc.stderr) or saved_build(db)
        if continue_build and not build_finished(build) and resume_unusable(build_proc, build):
            # The saved build cannot be continued. Start that domain again.
            # Money already spent stays on the harness ledger.
            if db.exists():
                db.unlink()
            build_args = [
                "build",
                "--goal",
                goal,
                "--cases",
                str(train_path),
                "--domain",
                domain["id"],
                "--spending-limit",
                f"{build_limit:.6f}",
                "--rounds",
                str(rounds),
                "--json",
            ]
            started = time.time()
            build_proc = run_cli(bin_path, build_args, local, timeout=build_timeout, cwd=agent_dir)
            build_seconds = time.time() - started
            build = parse_json_or_none(build_proc.stdout) or parse_json_or_none(build_proc.stderr) or saved_build(db)
    row: dict[str, Any] = {
        "id": domain["id"],
        "metric": domain["metric"],
        "goal": goal,
        "train_cases": len(train),
        "holdout_cases": len(holdout),
        "build_seconds": build_seconds,
        "build_error": None,
        "team_kept": False,
    }
    recorded_cost = None
    if build and build.get("cost_usd") is not None:
        try:
            recorded_cost = float(build.get("cost_usd") or 0.0)
        except (TypeError, ValueError):
            recorded_cost = None
    factory_cost = factory_spent(bin_path, domain["id"], local)
    proxy_delta = None
    if cap is not None and proxy_before is not None:
        proxy_delta = max(0.0, float(cap.snapshot()["spent"]) - proxy_before)
    build_cost = build_cost_usd(recorded_cost, factory_cost, proxy_delta)
    proxy_refused = bool(cap and cap.snapshot().get("refused"))
    incomplete = None if resume_build else build_incomplete(build, proxy_refused)
    if incomplete or ((build_proc.returncode != 0 or not build) and not build_finished(build)):
        reason = incomplete or str((build or {}).get("reason") or build_proc.stderr or build_proc.stdout or "build failed")
        row["build_error"] = str(reason)[:1500]
        row["build_cost_usd"] = build_cost
        row["unfinished"] = True
        if build:
            row["build"] = {
                "id": build.get("id"),
                "status": build.get("status"),
                "cost_usd": build_cost,
                "reason": build.get("reason"),
                "team_kept": build.get("team_kept"),
                "single": build.get("single"),
                "team": build.get("team"),
            }
        row["team"] = unfinished_score(domain["metric"], str(reason), len(holdout))
        row["single"] = unfinished_score(domain["metric"], str(reason), len(holdout))
        baseline_preds = [predict_baseline(domain["id"], case, train) for case in holdout]
        row["baseline"] = score_predictions(domain, holdout, baseline_preds)
        if checkpoint:
            checkpoint(row)
        return row, build_cost
    row["build"] = {
        "id": build.get("id"),
        "status": build.get("status"),
        "goal_met": build.get("goal_met"),
        "team_kept": build.get("team_kept"),
        "reason": build.get("reason"),
        "cost_usd": build_cost,
        "practice_cases": build.get("practice_cases"),
        "held_out_cases": build.get("held_out_cases"),
        "single": build.get("single"),
        "team": build.get("team"),
    }
    row["build_cost_usd"] = build_cost
    row["team_kept"] = bool(build.get("team_kept"))
    spent = build_cost
    if checkpoint:
        checkpoint(row)

    def allow_eval() -> bool:
        already = factory_spent(bin_path, domain["id"], local)
        limit = eval_domain_limit(already if already is not None else spent, remaining, spent)
        if limit is None:
            return False
        set_domain_limit(bin_path, domain["id"], local, limit)
        return True

    def note_eval_cost(before: float | None, scored: dict[str, Any]) -> float:
        return float(scored.get("cost_usd") or 0.0)

    prior_team = (prior_row or {}).get("team") if resume_build else None
    prior_single = (prior_row or {}).get("single") if resume_build else None
    team_done = bool(prior_team and not prior_team.get("unfinished") and not prior_team.get("run_error") and ((prior_team.get("skipped") and not row["team_kept"]) or (prior_team.get("scored") or 0) > 0))
    single_done = bool(prior_single and not prior_single.get("unfinished") and not prior_single.get("run_error") and (prior_single.get("scored") or 0) > 0)
    if row["team_kept"]:
        if team_done:
            row["team"] = prior_team
            spent += float((prior_team or {}).get("cost_usd") or 0.0)
        elif not allow_eval():
            row["team"] = {
                "metric": domain["metric"],
                "unfinished": True,
                "reason": "spend cap reached before the team eval",
                "value": None,
                "errors": len(holdout),
                "cost_usd": 0.0,
                "run_error": "spend cap reached",
            }
        else:
            before = factory_spent(bin_path, domain["id"], local)
            if proxy is not None:
                proxy.set_phase("team")
            team_proc = run_cli(bin_path, ["run", "--domain", domain["id"], "--cases", str(holdout_path)], local, cwd=agent_dir)
            row["team"] = score_run(domain, holdout, team_proc, before, factory_spent(bin_path, domain["id"], local))
            spent += note_eval_cost(before, row["team"])
            if cap and cap.snapshot().get("refused") and ((row["team"].get("scored") or 0) < len(holdout) or row["team"].get("run_error")):
                row["team"] = unfinished_score(domain["metric"], "spend cap reached during the team eval", len(holdout))
            team_finished = not row["team"].get("unfinished") and not row["team"].get("run_error") and (row["team"].get("scored") or 0) > 0
            if team_finished and checkpoint:
                checkpoint(row)
            if team_finished:
                disable = run_cli(bin_path, ["disable-specialists", "--domain", domain["id"]], local)
                if disable.returncode != 0:
                    row["team"]["run_error"] = ((row["team"].get("run_error") or "") + " disable-specialists: " + (disable.stderr or ""))[:1500]
        if checkpoint:
            checkpoint(row)
    else:
        row["team"] = {
            "metric": domain["metric"],
            "skipped": True,
            "reason": "BuildSwarm kept a single agent, so there is no team to score on the external holdout.",
            "value": None,
            "errors": 0,
            "cost_usd": 0.0,
        }

    team_ready = (not row["team_kept"]) or (
        not (row.get("team") or {}).get("unfinished")
        and not (row.get("team") or {}).get("run_error")
        and ((row.get("team") or {}).get("scored") or 0) > 0
    )
    if single_done:
        row["single"] = prior_single
        spent += float((prior_single or {}).get("cost_usd") or 0.0)
    elif not team_ready:
        row["single"] = unfinished_score(domain["metric"], "team eval did not finish", len(holdout))
    elif not allow_eval():
        row["single"] = {
            "metric": domain["metric"],
            "unfinished": True,
            "reason": "spend cap reached before the single-agent eval",
            "value": None,
            "errors": len(holdout),
            "cost_usd": 0.0,
            "run_error": "spend cap reached",
        }
    else:
        if row["team_kept"] and team_done:
            disable = run_cli(bin_path, ["disable-specialists", "--domain", domain["id"]], local)
            if disable.returncode != 0:
                row["team"]["run_error"] = ((row["team"].get("run_error") or "") + " disable-specialists: " + (disable.stderr or ""))[:1500]
        before = factory_spent(bin_path, domain["id"], local)
        if proxy is not None:
            proxy.set_phase("single")
        single_proc = run_cli(bin_path, ["run", "--domain", domain["id"], "--cases", str(holdout_path)], local, cwd=agent_dir)
        row["single"] = score_run(domain, holdout, single_proc, before, factory_spent(bin_path, domain["id"], local))
        spent += note_eval_cost(before, row["single"])
        if cap and cap.snapshot().get("refused") and ((row["single"].get("scored") or 0) < len(holdout) or row["single"].get("run_error")):
            row["single"] = unfinished_score(domain["metric"], "spend cap reached during the single-agent eval", len(holdout))
    baseline_preds = [predict_baseline(domain["id"], case, train) for case in holdout]
    row["baseline"] = score_predictions(domain, holdout, baseline_preds)
    row["baseline"]["cost_usd"] = 0.0
    if (row.get("team") or {}).get("unfinished") or (row.get("single") or {}).get("unfinished"):
        row["unfinished"] = True
    if checkpoint:
        checkpoint(row)
    return row, spent


def main() -> int:
    parser = argparse.ArgumentParser(description="Live-domain proof harness")
    parser.add_argument("--offline", "--dry-run", dest="offline", action="store_true", help="use the fake provider")
    parser.add_argument("--spend-cap-usd", type=float, default=5.0)
    parser.add_argument("--rounds", type=int, default=0, help="BuildSwarm rounds; default 1 offline and 3 live")
    parser.add_argument("--out", default="", help="results directory")
    parser.add_argument("--domain", action="append", default=[], help="limit to one domain id; repeatable")
    parser.add_argument("--resume", default="", help="results directory from a stopped run")
    parser.add_argument("--build-timeout-seconds", type=int, default=0, help="stop a build after this many seconds; 0 means no timeout")
    parser.add_argument("--steward-model", default=STEWARD_MODEL)
    parser.add_argument("--judge-model", default=JUDGE_MODEL)
    parser.add_argument("--arbiter-model", default=ARBITER_MODEL)
    args = parser.parse_args()

    if args.spend_cap_usd <= 0:
        raise SystemExit("spend cap must be greater than zero")
    refuse_model(WORKER_MODEL, "worker")
    refuse_model(args.steward_model, "steward")
    refuse_model(args.judge_model, "judge")
    refuse_model(args.arbiter_model, "arbiter")
    refuse_shared_roles(args.steward_model, args.judge_model, args.arbiter_model)

    resume_dir = Path(args.resume) if args.resume else None
    prior_report: dict[str, Any] = {}
    prior_ledger: dict[str, Any] = {}
    already_spent = 0.0
    attempts: list[dict[str, Any]] = []
    if resume_dir is not None:
        prior_report, prior_ledger = load_resume(resume_dir)
        already_spent = prior_spend(prior_report, prior_ledger)
        refuse_resume_cap(args.spend_cap_usd, already_spent)
        if prior_report.get("mode") == "offline":
            args.offline = True
        elif prior_report.get("mode") == "live" and args.offline:
            raise SystemExit("resume mode does not match the saved run")
        attempts = list(prior_report.get("attempts") or prior_ledger.get("attempts") or [])

    fake = None
    proxy = None
    reserve = float(os.environ.get("LIVE_DOMAIN_PROOF_CALL_RESERVE_USD") or DEFAULT_RESERVE_USD)
    cap = SpendCap(args.spend_cap_usd, reserve, spent=already_spent)
    mode = "offline" if args.offline else "live"
    rounds = args.rounds or (1 if args.offline else 3)
    base_env = os.environ.copy()
    if args.offline:
        fake_cost = float(os.environ.get("LIVE_DOMAIN_PROOF_FAKE_COST") or 0.0002)
        fake = FakeProvider(cost=fake_cost).start()
        proxy = SpendProxy(fake.url, "offline-fake-key", cap).start()
        env = live_env(base_env, "offline-fake-key", proxy.url, args.steward_model, args.judge_model, args.arbiter_model)
    else:
        if os.environ.get("CI") or os.environ.get("GITHUB_ACTIONS"):
            raise SystemExit("live run is refused in CI")
        key = os.environ.get("OPENROUTER_API_KEY") or os.environ.get("OPENAI_COMPATIBLE_API_KEY")
        if not key:
            raise SystemExit("live run needs OPENROUTER_API_KEY")
        upstream = os.environ.get("OPENAI_COMPATIBLE_BASE_URL") or OPENROUTER_BASE
        proxy = SpendProxy(upstream, key, cap).start()
        env = live_env(base_env, key, proxy.url, args.steward_model, args.judge_model, args.arbiter_model)

    stamp = date.today().isoformat()
    if resume_dir is not None:
        out = resume_dir
    else:
        out = Path(args.out) if args.out else ROOT / "results" / (f"{stamp}-offline" if args.offline else stamp)
    out.mkdir(parents=True, exist_ok=True)
    bin_path = binary()
    selected = [item for item in DOMAINS if not args.domain or item["id"] in args.domain]
    if resume_dir is not None and not args.domain:
        saved_ids = list(prior_report.get("selected_domains") or prior_ledger.get("selected_domains") or [])
        if not saved_ids:
            saved_ids = [item["id"] for item in DOMAINS]
        selected = [item for item in DOMAINS if item["id"] in saved_ids] or selected
    spent = already_spent
    prior_rows = {row.get("id"): row for row in prior_report.get("domains") or []}
    rows: list[dict[str, Any]] = []
    stopped = False
    stop_reason = ""
    work = out / "work"
    work.mkdir(parents=True, exist_ok=True)
    sealed_root = out / "sealed"
    sealed_root.mkdir(parents=True, exist_ok=True)
    canary = str(prior_report.get("canary") or "") or new_canary()
    prior_transcripts: list[dict[str, Any]] = []
    prior_models = list(prior_report.get("models_seen") or [])
    prior_audit_failed = bool(resume_dir is not None and not (prior_report.get("audit") or {}).get("passed", True))
    if resume_dir is not None and (resume_dir / "transcripts.jsonl").exists():
        prior_transcripts = load_transcripts(resume_dir / "transcripts.jsonl")
    elif prior_rows:
        # Its calls cannot be audited, so its scores cannot pass.
        prior_audit_failed = True
    write_transcripts(out / "transcripts.jsonl", prior_transcripts)
    proxy.save_transcripts_to(out / "transcripts.jsonl")
    attempt = {
        "cap_usd": args.spend_cap_usd,
        "spent_before_usd": already_spent,
        "spent_after_usd": already_spent,
        "started_at": datetime.now(timezone.utc).isoformat(),
        "resume": bool(resume_dir),
    }
    attempts.append(attempt)
    saved_rows: list[dict[str, Any]] = [prior_rows[item["id"]] for item in selected if item["id"] in prior_rows] if resume_dir is not None else []
    persist_lock = threading.Lock()

    def persist(current_rows: list[dict[str, Any]], stopped_now: bool, reason: str) -> None:
        nonlocal saved_rows
        with persist_lock:
            saved_rows = list(current_rows)
            snap = cap.snapshot()
            spent_now = float(snap["spent"])
            held_now = float(snap["held"])
            attempt["spent_after_usd"] = spent_now + held_now
            write_ledger(out / "spend.json", spent_now, held_now, args.spend_cap_usd, attempts, [item["id"] for item in selected])
            report = make_report(mode, args.spend_cap_usd, spent_now, stopped_now, reason, current_rows, args.offline, attempts, [item["id"] for item in selected], args.steward_model, args.judge_model, args.arbiter_model, sorted(set(prior_models) | set(proxy.models_seen())))
            # A killed run resumes from this file, so it keeps what the audit needs.
            report["canary"] = canary
            report["sealed"] = True
            if prior_audit_failed:
                report["audit"] = {"passed": False, "findings": [PRIOR_AUDIT_FAILED]}
            write_results(out, report)

    cap.on_change = lambda _snap: persist(saved_rows, stopped, stop_reason)
    persist(saved_rows, False, "")
    models_seen: list[str] = []
    try:
        for domain in selected:
            prior = prior_rows.get(domain["id"])
            if domain_finished(prior):
                rows.append(prior)
                persist(rows, stopped, stop_reason)
                continue
            remaining = args.spend_cap_usd - float(cap.snapshot()["spent"])
            if remaining <= 0:
                stopped = True
                stop_reason = "spend cap reached"
                break
            try:
                def checkpoint(partial: dict[str, Any], domain_id: str = domain["id"]) -> None:
                    kept = [row for row in rows if row.get("id") != domain_id]
                    persist(kept + [partial], False, "")

                row, domain_spent = run_domain(bin_path, domain, env, remaining, rounds, work, cap, prior, checkpoint, args.build_timeout_seconds, proxy, canary, sealed_root)
            except SpendCapReached as exc:
                stopped = True
                stop_reason = str(exc)
                break
            rows.append(row)
            spent = float(cap.snapshot()["spent"])
            if row.get("unfinished") or row.get("build_error") or (row.get("single") or {}).get("unfinished") or (row.get("team") or {}).get("unfinished"):
                stopped = True
                stop_reason = "spend cap reached" if cap.snapshot().get("refused") or budget_refusal(str(row.get("build_error") or "")) else (stop_reason or "run did not finish")
            persist(rows, stopped, stop_reason)
            if spent >= args.spend_cap_usd or stopped:
                stopped = True
                stop_reason = stop_reason or "spend cap reached"
                break
            reason = str((row.get("build") or {}).get("reason") or row.get("build_error") or "")
            if "spending" in reason.lower() and spent >= args.spend_cap_usd * 0.99:
                stopped = True
                stop_reason = "spend cap reached"
                break
    finally:
        transcripts: list[dict[str, Any]] = []
        sampling: dict[str, Any] = {}
        audit: dict[str, Any] = {"passed": False, "findings": ["audit did not run"]}
        if proxy is not None:
            spent = max(spent, float(proxy.spend_cap.snapshot()["spent"]))
            if proxy.spend_cap.snapshot()["refused"]:
                stopped = True
                stop_reason = stop_reason or "spend cap reached"
            models_seen = sorted(set(prior_models) | set(proxy.models_seen()))
            transcripts = prior_transcripts + proxy.transcripts()
            sampling = proxy.sampling()
            proxy.stop()
        else:
            models_seen = prior_models
            transcripts = prior_transcripts
        holdout_all = []
        train_all = []
        for domain in selected:
            folder = ROOT / "domains" / domain["id"]
            holdout_all.extend(load_jsonl(folder / "holdout.jsonl"))
            train_all.extend(load_jsonl(folder / "train.jsonl"))
        audit = audit_transcripts(transcripts, canary=canary, sealed_dir=sealed_root, holdout=holdout_all, train=train_all)
        write_transcripts(out / "transcripts.jsonl", transcripts)
        if prior_audit_failed:
            audit["passed"] = False
            audit["findings"] = [PRIOR_AUDIT_FAILED] + list(audit.get("findings") or [])
        if not audit["passed"]:
            stopped = True
            stop_reason = "transcript audit failed"
        if fake is not None:
            fake.stop()

    attempt["spent_after_usd"] = spent
    attempt["finished_at"] = datetime.now(timezone.utc).isoformat()
    missing = [item["id"] for item in selected if item["id"] not in {row.get("id") for row in rows}]
    if missing:
        stopped = True
        stop_reason = stop_reason or "run did not finish"
    report = make_report(mode, args.spend_cap_usd, spent, stopped, stop_reason, rows, args.offline, attempts, [item["id"] for item in selected], args.steward_model, args.judge_model, args.arbiter_model, models_seen)
    report["canary"] = canary
    report["sealed"] = True
    report["audit"] = audit
    report["sampling"] = sampling
    write_ledger(out / "spend.json", spent, 0.0, args.spend_cap_usd, attempts, [item["id"] for item in selected])
    write_results(out, report)
    print(json.dumps({"out": str(out), "spent_usd": spent, "stopped_early": stopped, "domains": [row["id"] for row in rows]}))
    if not audit.get("passed"):
        return 1
    if args.offline and offline_failed(rows):
        return 1
    if not rows and not stopped:
        return 1
    return 0


PRIOR_AUDIT_FAILED = "a previous attempt failed the transcript audit, or its transcripts are missing"


def write_transcripts(path: Path, rows: list[dict[str, Any]]) -> None:
    path.write_text("".join(json.dumps(row, ensure_ascii=False) + "\n" for row in rows), encoding="utf-8")


def load_transcripts(path: Path) -> list[dict[str, Any]]:
    """Read saved model calls. A killed run can leave its last line cut off."""
    lines = [line for line in path.read_text(encoding="utf-8").split("\n") if line.strip()]
    rows = []
    for index, line in enumerate(lines):
        try:
            rows.append(json.loads(line))
        except json.JSONDecodeError:
            if index != len(lines) - 1:
                raise
    return rows


def make_report(
    mode: str,
    cap: float,
    spent: float,
    stopped: bool,
    stop_reason: str,
    rows: list[dict[str, Any]],
    offline: bool,
    attempts: list[dict[str, Any]] | None = None,
    selected_domains: list[str] | None = None,
    steward: str = STEWARD_MODEL,
    judge: str = JUDGE_MODEL,
    arbiter: str = ARBITER_MODEL,
    models_seen: list[str] | None = None,
) -> dict[str, Any]:
    limitations = list(LIMITATIONS)
    if offline:
        limitations.append(OFFLINE_LIMITATION)
    return {
        "mode": mode,
        "commit": git_commit(),
        "spend_cap_usd": cap,
        "spent_usd": spent,
        "stopped_early": stopped,
        "stop_reason": stop_reason,
        "attempts": attempts or [],
        "selected_domains": selected_domains or [row.get("id") for row in rows],
        "worker_model": WORKER_MODEL if not offline else "fake-provider",
        "steward_model": steward if not offline else "fake-provider",
        "judge_model": judge if not offline else "fake-provider",
        "arbiter_model": arbiter if not offline else "fake-provider",
        "models_seen": models_seen or [],
        "domains": rows,
        "limitations": limitations,
        "summary": summarize(rows, mode),
    }


def offline_failed(rows: list[dict[str, Any]]) -> bool:
    if not rows:
        return True
    for row in rows:
        if row.get("build_error") or row.get("unfinished"):
            return True
        single = row.get("single") or {}
        if single.get("unfinished") or single.get("run_error") or (single.get("scored") or 0) <= 0:
            return True
        team = row.get("team") or {}
        if team.get("unfinished") or (not team.get("skipped") and (team.get("run_error") or (team.get("scored") or 0) <= 0)):
            return True
    return False


if __name__ == "__main__":
    raise SystemExit(main())
