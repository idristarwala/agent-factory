"""Release-blocking false-discovery gate. Confirmation uses the Agent Factory path."""

from __future__ import annotations

import json
import math
import os
import shutil
import subprocess
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

from .catalog import missing_null_controls, pattern_finding_domains

MAX_FDR = 0.05
MIN_TRIALS = 60
MIN_RECALL = 0.5


def _binom_cdf(k: int, n: int, p: float) -> float:
    if p <= 0.0:
        return 1.0
    if p >= 1.0:
        return 1.0 if k >= n else 0.0
    total = 0.0
    log_term = n * math.log(1.0 - p)
    total = math.exp(log_term) if k >= 0 else 0.0
    for i in range(1, k + 1):
        log_term += math.log(n - i + 1) - math.log(i) + math.log(p) - math.log(1.0 - p)
        total += math.exp(log_term)
    return min(1.0, total)


def clopper_pearson_interval(k: int, n: int, alpha: float = 0.05) -> tuple[float, float]:
    if n <= 0:
        return 0.0, 1.0
    k = max(0, min(int(k), int(n)))
    if k == 0:
        low = 0.0
    else:
        target = alpha / 2.0
        lo, hi = 0.0, 1.0
        for _ in range(80):
            mid = (lo + hi) / 2.0
            # P(X >= k) = 1 - CDF(k-1)
            if 1.0 - _binom_cdf(k - 1, n, mid) > target:
                hi = mid
            else:
                lo = mid
        low = (lo + hi) / 2.0
    if k == n:
        high = 1.0
    else:
        target = alpha / 2.0
        lo, hi = 0.0, 1.0
        for _ in range(80):
            mid = (lo + hi) / 2.0
            if _binom_cdf(k, n, mid) > target:
                lo = mid
            else:
                hi = mid
        high = (lo + hi) / 2.0
    return low, high
REPO = Path(__file__).resolve().parents[2]
PHASE13 = REPO / "benchmarks" / "phase13"


def _binary() -> str | None:
    env = os.environ.get("AGENT_FACTORY_BIN")
    candidates = []
    if env:
        candidates.extend([env, env + ".exe"])
    candidates.extend([str(REPO / "agent-factory"), str(REPO / "agent-factory.exe")])
    which = shutil.which("agent-factory") or shutil.which("agent-factory.exe")
    if which:
        candidates.append(which)
    for candidate in candidates:
        if candidate and Path(candidate).exists():
            return candidate
    return None


def tables_to_records(tables: dict[str, list[dict[str, Any]]]) -> list[dict[str, Any]]:
    rows = []
    for table, items in tables.items():
        for item in items:
            row = dict(item)
            row["table"] = table
            rows.append(row)
    return rows


def confirm_with_agent_factory(domain_id: str, discovery: list[dict[str, Any]], holdout: list[dict[str, Any]]) -> dict[str, Any]:
    binary = _binary()
    if not binary:
        raise RuntimeError("agent-factory binary is required to evaluate the discovery path")
    with tempfile.TemporaryDirectory() as tmp:
        disc_path = Path(tmp) / "discovery.json"
        hold_path = Path(tmp) / "holdout.json"
        disc_path.write_text(json.dumps(discovery), encoding="utf-8")
        hold_path.write_text(json.dumps(holdout), encoding="utf-8")
        env = os.environ.copy()
        env["AGENT_FACTORY_DB"] = str(Path(tmp) / "proveit.db")
        proc = subprocess.run(
            [binary, "proveit", "discover", "--domain", domain_id, "--records", str(disc_path), "--holdout", str(hold_path)],
            check=True,
            capture_output=True,
            text=True,
            env=env,
            cwd=tmp,
        )
        return json.loads(proc.stdout)


def trial_from_grade(domain_id: str, seed: int, kind: str, labels: dict[str, Any], confirmed: list[dict[str, Any]], candidates: int, hypotheses: int) -> dict[str, Any]:
    import sys

    sys.path.insert(0, str(PHASE13))
    from harness.grade import grade_predictions

    report = grade_predictions(labels, confirmed)
    planted = int(report.get("n_gold") or 0)
    hits = int(report.get("joint_hits") or 0)
    n_confirmed = int(report.get("n_confirmed_predictions") or 0)
    false = int(report.get("false_discoveries") or 0)
    fdp = 0.0 if n_confirmed <= 0 else false / n_confirmed
    return {
        "domain_id": domain_id,
        "seed": seed,
        "kind": kind,
        "candidates": candidates,
        "confirmed": n_confirmed,
        "false_discoveries": false,
        "true_hits": hits,
        "planted": planted,
        "abstentions": int(report.get("abstentions") or 0),
        "duplicates": int(report.get("duplicates_ignored") or 0),
        "timestamp_only": int(report.get("timestamp_only") or 0),
        "errors": int(report.get("errors") or 0),
        "hypotheses_tried": hypotheses,
        "false_discovery_proportion": fdp,
    }


def evaluate_gate(trials: list[dict[str, Any]], required: list[str] | None = None, min_recall: float = MIN_RECALL) -> dict[str, Any]:
    required = required or [row["id"] for row in pattern_finding_domains()]
    missing_null = missing_null_controls()
    domains: dict[str, Any] = {}
    errors: list[str] = []
    missing: list[str] = []
    pooled: list[float] = []
    general: list[float] = []
    planted_hits = planted_total = 0
    by_domain: dict[str, list[dict[str, Any]]] = {}
    for trial in trials:
        if int(trial.get("errors") or 0) > 0:
            errors.append(f"{trial.get('domain_id')} seed {trial.get('seed')} recorded errors")
        by_domain.setdefault(str(trial.get("domain_id")), []).append(trial)
    for domain_id in required:
        rows = by_domain.get(domain_id) or []
        nulls = [row for row in rows if row.get("kind") != "planted"]
        planted = [row for row in rows if row.get("kind") == "planted"]
        score: dict[str, Any] = {"trials": len(nulls), "planted_trials": len(planted), "passed": False}
        if len(nulls) < MIN_TRIALS:
            score["reason"] = f"need {MIN_TRIALS} null trials, got {len(nulls)}"
            missing.append(domain_id)
            domains[domain_id] = score
            continue
        fdps = []
        gens = []
        cand = conf = hyp = 0
        for row in nulls:
            confirmed = int(row.get("confirmed") or 0)
            false = int(row.get("false_discoveries") or 0)
            fdp = 0.0 if confirmed <= 0 else false / confirmed
            fdps.append(fdp)
            gens.append(false / max(1, confirmed))
            cand += int(row.get("candidates") or 0)
            conf += confirmed
            hyp += int(row.get("hypotheses_tried") or 0)
            pooled.append(fdp)
            general.append(false / max(1, confirmed))
        fdr = sum(fdps) / len(fdps)
        false_trials = sum(1 for row in nulls if int(row.get("false_discoveries") or 0) > 0)
        ci_low, ci_high = clopper_pearson_interval(false_trials, len(nulls))
        score.update(
            {
                "fdr": fdr,
                "general_fdr": sum(gens) / len(gens),
                "candidates": cand,
                "confirmed": conf,
                "hypotheses_tried": hyp,
                "ci_low": ci_low,
                "ci_high": ci_high,
                "false_discovery_trials": false_trials,
            }
        )
        hits = sum(int(row.get("true_hits") or 0) for row in planted)
        total = sum(int(row.get("planted") or 0) for row in planted)
        planted_hits += hits
        planted_total += total
        recall = (hits / total) if total else 0.0
        score["recall"] = recall
        if fdr > MAX_FDR:
            score["reason"] = f"FDR {fdr:.4f} exceeds {MAX_FDR:.2f}"
        elif not planted:
            score["reason"] = "missing planted recall trials"
            missing.append(domain_id + ":recall")
        elif recall < min_recall:
            score["reason"] = f"planted recall {recall:.4f} below {min_recall:.2f}"
        else:
            score["passed"] = True
        domains[domain_id] = score
    pooled_fdr = sum(pooled) / len(pooled) if pooled else 0.0
    pooled_recall = (planted_hits / planted_total) if planted_total else 0.0
    passed = True
    reason = "every domain and the pooled FDR are within 5% and planted recall holds"
    if missing_null:
        passed = False
        reason = "pattern-finding pack missing null controls: " + ", ".join(missing_null)
    elif errors:
        passed = False
        reason = "provider or detector errors fail closed"
    elif missing:
        passed = False
        reason = "missing domain results fail closed"
    elif pooled_fdr > MAX_FDR:
        passed = False
        reason = f"pooled FDR {pooled_fdr:.4f} exceeds {MAX_FDR:.2f}"
    else:
        for domain_id in required:
            if not domains[domain_id].get("passed"):
                passed = False
                reason = domains[domain_id].get("reason") or f"{domain_id} failed"
                break
        if passed and pooled_recall < min_recall:
            passed = False
            reason = "pooled planted recall below the minimum"
    return {
        "passed": passed,
        "max_fdr": MAX_FDR,
        "min_trials": MIN_TRIALS,
        "min_recall": min_recall,
        "pooled_fdr": pooled_fdr,
        "pooled_general_fdr": (sum(general) / len(general) if general else 0.0),
        "pooled_recall": pooled_recall,
        "domains": domains,
        "missing": missing,
        "errors": errors,
        "reason": reason,
    }


def evaluate_offline_gates(trials: dict[str, list[dict[str, Any]]]) -> dict[str, Any]:
    """Gate the pack detectors and the agents on their own.

    The detectors must keep their recall. Offline the agents have no model behind
    them, so their recall is reported as it is and only their false discoveries
    block a release.
    """
    gate = evaluate_gate(trials["detector_baseline"])
    agents = evaluate_gate(trials["agents"], min_recall=0.0)
    if not agents["passed"]:
        agents["reason"] = f"agents: {agents['reason']}"
    return {"detector_baseline": gate, "agents": agents, "passed": gate["passed"] and agents["passed"]}


def run_offline_trials(null_seeds: list[int], planted_seeds: list[int]) -> dict[str, list[dict[str, Any]]]:
    import sys

    sys.path.insert(0, str(PHASE13))
    from harness.generate import generate_domain_null, generate_scenario

    jobs = []
    for domain in pattern_finding_domains():
        domain_id = domain["id"]
        for seed in null_seeds:
            structured = seed % 2 == 0
            scenario = generate_domain_null(domain_id, seed, structured=structured)
            jobs.append((domain_id, seed, "structured_null" if structured else "null", scenario))
        for seed in planted_seeds:
            jobs.append((domain_id, seed, "planted", generate_scenario(seed, variety=True)))

    def run(job: tuple[str, int, str, dict[str, Any]]) -> tuple[dict[str, Any], dict[str, Any]]:
        domain_id, seed, kind, scenario = job
        result = confirm_with_agent_factory(domain_id, tables_to_records(scenario["visible"]), tables_to_records(scenario["heldout"]))

        def grade(part: dict[str, Any]) -> dict[str, Any]:
            return trial_from_grade(
                domain_id,
                seed,
                kind,
                scenario["labels"],
                list(part.get("confirmed") or []),
                len(part.get("candidates") or []),
                int(part.get("hypotheses_tried") or 0),
            )

        baseline = result.get("detector_baseline")
        if not baseline or baseline.get("error"):
            raise RuntimeError(f"{domain_id} seed {seed}: no detector baseline: {baseline}")
        return grade(result), grade(baseline)

    # Each trial is its own process with its own database. map keeps the order,
    # so the report does not depend on which trial finishes first.
    with ThreadPoolExecutor(max_workers=os.cpu_count() or 1) as pool:
        graded = list(pool.map(run, jobs))
    return {"agents": [row[0] for row in graded], "detector_baseline": [row[1] for row in graded]}
