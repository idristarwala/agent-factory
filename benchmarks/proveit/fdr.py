"""Release-blocking false-discovery gate. Confirmation uses the Agent Factory path."""

from __future__ import annotations

import json
import math
import os
import shutil
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

from .catalog import missing_null_controls, pattern_finding_domains

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from integrity.seal import Seal  # noqa: E402

MAX_FDR = 0.05
MIN_TRIALS = 60
MIN_RECALL = 0.5
# Results are reported on seeds that were not used while the detector was built.
NULL_SEEDS = tuple(range(1000, 1060))
PLANTED_SEEDS = tuple(range(2000, 2012))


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


def sealed_engine(answers: Any) -> Seal:
    """A sealed workspace with the binary and every pack, for many runs. The answers stay outside it."""
    binary = _binary()
    if not binary:
        raise RuntimeError("agent-factory binary is required to evaluate the discovery path")
    seal = Seal(binary, give=[PHASE13 / "domains"])
    seal.hold(answers)
    return seal


def confirm_with_agent_factory(domain_id: str, discovery: list[dict[str, Any]], holdout: list[dict[str, Any]], seal: Seal | None = None) -> dict[str, Any]:
    """Propose patterns from the discovery rows and confirm them on the held-out rows."""
    if not holdout:
        raise ValueError("held-out rows are required: nothing is confirmed without them")
    if seal is None:
        with sealed_engine(None) as own:
            return confirm_with_agent_factory(domain_id, discovery, holdout, own)
    proc = seal.run(
        ["proveit", "discover", "--domain", domain_id, "--records", "{discovery.json}", "--holdout", "{confirm.json}"],
        {"discovery.json": discovery, "confirm.json": holdout},
    )
    if proc.returncode != 0:
        raise RuntimeError(f"proveit discover failed for {domain_id}: {(proc.stderr or proc.stdout)[-500:]}")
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


def _mean(values: list[float]) -> float:
    return sum(values) / len(values) if values else 0.0


def _false_share(trial: dict[str, Any]) -> float:
    confirmed = int(trial.get("confirmed") or 0)
    return 0.0 if confirmed <= 0 else int(trial.get("false_discoveries") or 0) / confirmed


def evaluate_gate(trials: list[dict[str, Any]], required: list[str] | None = None, min_recall: float = MIN_RECALL, judge_planted: bool = True) -> dict[str, Any]:
    required = required or [row["id"] for row in pattern_finding_domains()]
    missing_null = missing_null_controls()
    domains: dict[str, Any] = {}
    errors: list[str] = []
    missing: list[str] = []
    pooled_null: list[float] = []
    pooled_planted: list[float] = []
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
        cand = conf = hyp = 0
        null_fdps = [_false_share(row) for row in nulls]
        planted_fdps = [_false_share(row) for row in planted]
        for row in rows:
            cand += int(row.get("candidates") or 0)
            conf += int(row.get("confirmed") or 0)
            hyp += int(row.get("hypotheses_tried") or 0)
            general.append(int(row.get("false_discoveries") or 0) / max(1, int(row.get("confirmed") or 0)))
        pooled_null.extend(null_fdps)
        pooled_planted.extend(planted_fdps)
        fdr = _mean(null_fdps + planted_fdps)
        null_fdr = _mean(null_fdps)
        planted_fdr = _mean(planted_fdps)
        false_trials = sum(1 for row in rows if int(row.get("false_discoveries") or 0) > 0)
        ci_low, ci_high = clopper_pearson_interval(false_trials, len(rows))
        score.update(
            {
                "fdr": fdr,
                "null_fdr": null_fdr,
                "planted_fdr": planted_fdr,
                "general_fdr": _mean(general[-len(rows):]),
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
        if null_fdr > MAX_FDR:
            score["reason"] = f"FDR {null_fdr:.4f} on null trials exceeds {MAX_FDR:.2f}"
        elif judge_planted and planted_fdr > MAX_FDR:
            score["reason"] = f"FDR {planted_fdr:.4f} on planted trials exceeds {MAX_FDR:.2f}"
        elif not planted:
            score["reason"] = "missing planted recall trials"
            missing.append(domain_id + ":recall")
        elif recall < min_recall:
            score["reason"] = f"planted recall {recall:.4f} below {min_recall:.2f}"
        else:
            score["passed"] = True
        domains[domain_id] = score
    pooled_fdr = _mean(pooled_null + pooled_planted)
    pooled_null_fdr = _mean(pooled_null)
    pooled_planted_fdr = _mean(pooled_planted)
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
    elif max(pooled_null_fdr, pooled_planted_fdr if judge_planted else 0.0) > MAX_FDR:
        passed = False
        reason = f"pooled FDR {max(pooled_null_fdr, pooled_planted_fdr if judge_planted else 0.0):.4f} exceeds {MAX_FDR:.2f}"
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
        "pooled_null_fdr": pooled_null_fdr,
        "pooled_planted_fdr": pooled_planted_fdr,
        "pooled_general_fdr": _mean(general),
        "pooled_recall": pooled_recall,
        "domains": domains,
        "missing": missing,
        "errors": errors,
        "reason": reason,
    }


def evaluate_offline_gates(trials: dict[str, list[dict[str, Any]]]) -> dict[str, Any]:
    """Gate the pack detectors and the agents on their own.

    The detectors must keep their recall. Offline the agents have no model behind
    them. They can point at a planted slice and cannot name what happened in it, which
    the grader counts as false. So their numbers on planted data are reported as they
    are, and only a finding in healthy data blocks a release.
    """
    gate = evaluate_gate(trials["detector_baseline"])
    agents = evaluate_gate(trials["agents"], min_recall=0.0, judge_planted=False)
    if not agents["passed"]:
        agents["reason"] = f"agents: {agents['reason']}"
    return {"detector_baseline": gate, "agents": agents, "passed": gate["passed"] and agents["passed"]}


def offline_scenarios(null_seeds: list[int], planted_seeds: list[int]) -> list[dict[str, Any]]:
    """Each domain's own scenarios. No two domains share rows, even for one seed."""
    import sys

    sys.path.insert(0, str(PHASE13))
    from harness.domain_scenarios import generate_domain_scenario

    out = []
    for domain in pattern_finding_domains():
        out.extend(generate_domain_scenario(domain["id"], seed, null_control=True) for seed in null_seeds)
        out.extend(generate_domain_scenario(domain["id"], seed) for seed in planted_seeds)
    return out



def run_sealed_trials(null_seeds: list[int] | None = None, planted_seeds: list[int] | None = None) -> tuple[dict[str, list[dict[str, Any]]], dict[str, Any]]:
    """Run every trial out of reach of the labels. Returns the trials of the agents and of the pack detectors, and the audit."""
    scenarios = offline_scenarios(list(null_seeds or NULL_SEEDS), list(planted_seeds or PLANTED_SEEDS))
    with sealed_engine([{"domain": s["domain_id"], "seed": s["seed"], "labels": s["labels"]} for s in scenarios]) as seal:
        return _run_trials(scenarios, seal), seal.audit()


def run_offline_trials(null_seeds: list[int] | None = None, planted_seeds: list[int] | None = None) -> dict[str, list[dict[str, Any]]]:
    return run_sealed_trials(null_seeds, planted_seeds)[0]


def _run_trials(scenarios: list[dict[str, Any]], seal: Seal) -> dict[str, list[dict[str, Any]]]:

    def run(scenario: dict[str, Any]) -> tuple[dict[str, Any], dict[str, Any]]:
        domain_id, seed = scenario["domain_id"], scenario["seed"]
        result = confirm_with_agent_factory(domain_id, tables_to_records(scenario["visible"]), tables_to_records(scenario["heldout"]), seal)

        def grade(part: dict[str, Any]) -> dict[str, Any]:
            return trial_from_grade(
                domain_id,
                seed,
                scenario["kind"],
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
        graded = list(pool.map(run, scenarios))
    return {"agents": [row[0] for row in graded], "detector_baseline": [row[1] for row in graded]}
