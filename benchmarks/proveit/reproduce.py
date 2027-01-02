#!/usr/bin/env python3
"""Reproduce the Prove It scorecard.

Modes:
  --offline   fast deterministic reproduction from in-tree fixtures
  --from-csv  regenerate Markdown from published CSVs
  --live      cost-capped live sweep (manual; never used in CI)
  --verify    fail if the published scorecard is missing or inconsistent
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import platform
import subprocess
import sys
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT.parent))
sys.path.insert(0, str(REPO / "benchmarks" / "phase13"))

from proveit.catalog import catalog, holdout_manifest, missing_holdouts  # noqa: E402
from proveit.fdr import NULL_SEEDS, PLANTED_SEEDS, evaluate_offline_gates, run_sealed_trials  # noqa: E402
from proveit.holdouts import coverage_errors  # noqa: E402
from proveit.runner import forecast_cases, run_offline_suite  # noqa: E402
from proveit.scorecard import (  # noqa: E402
    DEFAULT_DIR,
    LATEST_MARKDOWN,
    SCORECARD_VERSION,
    default_manifest,
    regenerate_from_csv,
    verify_publication,
    write_artifacts,
)


def _binary() -> str:
    env = os.environ.get("AGENT_FACTORY_BIN")
    candidates = []
    if env:
        candidates.extend([env, env + ".exe"])
    candidates.extend([str(REPO / "agent-factory"), str(REPO / "agent-factory.exe")])
    try:
        import shutil

        which = shutil.which("agent-factory") or shutil.which("agent-factory.exe")
        if which:
            candidates.append(which)
    except Exception:
        pass
    for candidate in candidates:
        if candidate and Path(candidate).exists():
            return candidate
    raise SystemExit("agent-factory binary is required; build with CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory")


def _git_commit() -> str:
    proc = subprocess.run(["git", "rev-parse", "HEAD"], cwd=str(REPO), capture_output=True, text=True)
    if proc.returncode == 0:
        return proc.stdout.strip()
    return "unknown"


def _hash_tree(path: Path) -> str:
    digest = hashlib.sha256()
    if not path.exists():
        return ""
    files = [path] if path.is_file() else sorted(p for p in path.rglob("*") if p.is_file())
    for file in files:
        rel = file.relative_to(path if path.is_dir() else path.parent).as_posix()
        digest.update(rel.encode("utf-8"))
        digest.update(file.read_bytes())
    return digest.hexdigest()


def _run_json(cmd: list[str], env: dict[str, str] | None = None) -> dict[str, Any]:
    proc = subprocess.run(cmd, cwd=str(REPO), capture_output=True, text=True, env=env)
    if proc.returncode != 0:
        raise SystemExit(f"{' '.join(cmd)} failed: {proc.stderr or proc.stdout}")
    text = proc.stdout.strip()
    start = text.find("{")
    if start < 0:
        raise SystemExit(f"{' '.join(cmd)} produced no JSON")
    return json.loads(text[start:])


def _sanitize_generality(summary: dict[str, Any]) -> dict[str, Any]:
    packs = []
    for pack in summary.get("packs") or []:
        packs.append(
            {
                "pack": pack.get("pack"),
                "field": pack.get("field"),
                "retail": bool(pack.get("retail")),
                "runnable": bool(pack.get("runnable")),
                "score": pack.get("score", 0.0),
                "baseline": pack.get("baseline", 0.0),
                "relative": pack.get("relative", 0.0),
                "fdr": pack.get("fdr", 0.0),
                "failed_fdr": bool(pack.get("failed_fdr")),
            }
        )
    packs.sort(key=lambda row: str(row.get("pack") or ""))
    return {
        "formula": summary.get("formula"),
        "generality_index": summary.get("generality_index"),
        "worst_domain": summary.get("worst_domain"),
        "mean_relative": summary.get("mean_relative"),
        "runnable": summary.get("runnable"),
        "n_non_retail": summary.get("n_non_retail"),
        "fdr_limit": summary.get("fdr_limit"),
        "offline": True,
        "packs": packs,
    }


def _sanitize_curve(run: dict[str, Any]) -> dict[str, Any]:
    summary = run.get("summary") or {}
    monthly = []
    for point in run.get("monthly") or summary.get("learning_curve") or []:
        monthly.append(
            {
                "month": point.get("month"),
                "learning": {"mae": ((point.get("learning") or {}).get("mae") if isinstance(point.get("learning"), dict) else point.get("learning_mae"))},
                "frozen": {"mae": ((point.get("frozen") or {}).get("mae") if isinstance(point.get("frozen"), dict) else point.get("frozen_mae"))},
                "baseline": {"mae": ((point.get("baseline") or {}).get("mae") if isinstance(point.get("baseline"), dict) else point.get("baseline_mae"))},
            }
        )
    return {
        "dataset": run.get("dataset"),
        "scenario": run.get("scenario"),
        "months": run.get("months"),
        "seed": run.get("seed"),
        "status": run.get("status"),
        "approval_policy": run.get("approval_policy"),
        "monthly": monthly,
        "summary": {
            "mae_delta": summary.get("mae_delta"),
            "baseline_mae_delta": summary.get("baseline_mae_delta"),
            "learning": summary.get("learning"),
            "frozen": summary.get("frozen"),
            "baseline": summary.get("baseline"),
            "release_test": summary.get("release_test"),
            "period": summary.get("period"),
        },
        "future_mutation_ok": bool(run.get("future_mutation_ok")),
    }


def collect_offline(binary: str) -> dict[str, Any]:
    os.environ.setdefault("AGENT_FACTORY_BIN", binary)
    errors = coverage_errors()
    missing = missing_holdouts()
    suite = run_offline_suite()
    trials, trials_audit = run_sealed_trials()
    gates = evaluate_offline_gates(trials)
    gate = gates["detector_baseline"]
    env = os.environ.copy()
    env["AGENT_FACTORY_BIN"] = binary
    env["AGENT_FACTORY_DB"] = str(REPO / ".agent-factory" / "scorecard-offline.db")
    Path(env["AGENT_FACTORY_DB"]).parent.mkdir(parents=True, exist_ok=True)
    generality = _run_json([sys.executable, str(REPO / "benchmarks" / "phase13" / "harness" / "generality.py")], env=env)
    # generality.py prints only the index; read the written report.
    generality_path = REPO / "eval-results" / "generality.json"
    if generality_path.exists():
        generality = json.loads(generality_path.read_text(encoding="utf-8"))
    curves = []
    for dataset, scenario in (("online-retail", "stable"), ("household-power", "regime")):
        curves.append(
            _sanitize_curve(
                _run_json(
                    [binary, "learning-curve", "--dataset", dataset, "--scenario", scenario, "--months", "6", "--seed", "13"],
                    env=env,
                )
            )
        )
    datasets = []
    lifts = []
    agent_mae = float((suite.get("agent_scores") or {}).get("mae"))
    if not suite.get("agent_factory_invoked"):
        raise SystemExit("offline scorecard refused: agent-factory was not invoked")
    for method, row in sorted((suite.get("forecasts") or {}).items()):
        metrics = row.get("metrics") or {}
        baseline = metrics.get("mae")
        lift = (suite.get("lift") or {}).get(method) or {}
        datasets.append(
            {
                "dataset_id": "offline-forecast-series",
                "domain_id": "forecast-regime",
                "split": "development",
                "mode": "offline",
                "metric": "mae",
                "agent_factory": agent_mae,
                "best_baseline": baseline,
                "best_baseline_method": method,
                "higher_is_better": False,
                "comparison": "",
                "notes": "60 independent seeded hourly series forecast by agent-factory forecast; lower MAE is better",
            }
        )
        lifts.append(
            {
                "dataset_id": "offline-forecast-series",
                "method": method,
                "metric": "mae",
                "higher_is_better": False,
                "agent_factory": lift.get("agent_factory", agent_mae),
                "baseline": lift.get("baseline", baseline),
                "lift": lift.get("lift"),
                "relative_lift": lift.get("relative_lift"),
                "ci_low": lift.get("ci_low"),
                "ci_high": lift.get("ci_high"),
                "status": row.get("status") or lift.get("status") or "ok",
            }
        )
    # Keep one per-dataset row against the best (lowest) MAE baseline.
    best = None
    for row in datasets:
        if row["best_baseline"] is None:
            continue
        if best is None or float(row["best_baseline"]) < float(best["best_baseline"]):
            best = row
    dataset_rows = [best] if best else datasets[:1]
    if dataset_rows:
        from proveit.scorecard import classify_comparison

        dataset_rows[0]["comparison"] = classify_comparison(
            float(dataset_rows[0]["agent_factory"]),
            float(dataset_rows[0]["best_baseline"]),
            False,
        )
    pack_hashes = {}
    domains_dir = REPO / "benchmarks" / "phase13" / "domains"
    if domains_dir.exists():
        for pack in sorted(p for p in domains_dir.iterdir() if p.is_dir()):
            pack_hashes[pack.name] = _hash_tree(pack)
    checksums = {}
    versions = {}
    for row in catalog():
        versions[row["id"]] = "v1.3.0-offline-fixture"
        checksums[row["id"]] = hashlib.sha256(json.dumps(row, sort_keys=True).encode("utf-8")).hexdigest()
    missing_datasets = list(missing)
    if errors:
        missing_datasets.extend(errors)
    return {
        "mode": "offline",
        "holdouts_complete": not missing and not coverage_errors(),
        "missing_datasets": missing_datasets,
        "holdouts": [{"domain_id": row["domain_id"], "commitment": row.get("commitment"), "split": row.get("split")} for row in holdout_manifest()],
        "baselines": {
            "offline": True,
            "input_checksum": suite.get("input_checksum"),
            "forecasts": {
                name: {k: v for k, v in (row or {}).items() if k != "latency_ms"}
                for name, row in sorted((suite.get("forecasts") or {}).items())
            },
            "sql_findings": suite.get("sql_findings"),
            "single_llm": {"offline": True, "n": len(suite.get("single_llm") or [])},
        },
        "datasets": dataset_rows,
        "baseline_lift": lifts,
        "fdr_gate": gate,
        "generality": _sanitize_generality(generality),
        "business_value": suite.get("business_value") or {},
        "learning_curves": curves,
        "integrity": {"false_discoveries": trials_audit, "forecast": suite["integrity"], "generality": generality.get("integrity")},
        "dataset_versions": versions,
        "dataset_checksums": checksums,
        "domain_pack_hashes": pack_hashes,
        "models": {"provider": "offline", "single_llm": "scripted", "agent_factory": "offline", "binary_invoked": True},
        "configuration": {"provider": "offline", "null_seeds": list(NULL_SEEDS), "planted_seeds": list(PLANTED_SEEDS), "forecast_seeds": [case["seed"] for case in forecast_cases()], "months": 6},
        "public_seeds": [7, 13, 21, 99],
        "retired_seeds": [],
        "spend_cap_usd": None,
        "dependency_versions": {"python": platform.python_version(), "platform": "posix" if os.name != "nt" else "windows"},
        "thresholds": {"fdr_max": 0.05, "min_null_trials": 60, "min_planted_recall": 0.5},
        "live": {
            "status": "not_run",
            "notes": "Live sweeps are manual, require PHASE13_SPEND_CAP_USD, and are excluded from pull-request CI.",
        },
        "prior_releases": [
            {
                "version": "0.9.0",
                "protocol": "historical_live",
                "headline": "phases 1-5 and 7-12: 4851/5360 = 90.5%; phase 6 tau-bench Retail: 78/80 = 97.5%",
            },
            {
                "version": "1.1.0",
                "protocol": "offline_fixture",
                "headline": "in-tree fixture exact-match 1.000 on four starter packs",
            },
        ],
    }


def run_live(spend_cap: float | None) -> dict[str, Any]:
    cap = spend_cap
    if cap is None:
        env_cap = os.environ.get("PHASE13_SPEND_CAP_USD")
        cap = float(env_cap) if env_cap else None
    if cap is None or cap <= 0:
        raise SystemExit("live sweep requires --spend-cap-usd or PHASE13_SPEND_CAP_USD")
    if os.environ.get("CI") or os.environ.get("GITHUB_ACTIONS"):
        raise SystemExit("live sweep is refused in CI")
    from proveit.live import run_live_sweep

    return run_live_sweep(cap)


def latest_page(version: str, mode: str) -> str:
    """Return the page that links the newest scorecard and says what its results came from."""
    if mode == "offline_plus_live":
        source = "It compares Agent Factory with independent baselines. Offline fixture results and live results are reported separately."
    else:
        source = "It compares Agent Factory with independent baselines on offline fixtures. Live results were not run for this scorecard."
    return (
        "# Release scorecard\n\n"
        f"The latest scorecard is [v{version}](proveit/scorecards/v{version}/SCORECARD.md). {source}\n\n"
        f"The JSON, CSV files, and run manifest are in [`scorecards/v{version}`](proveit/scorecards/v{version}). "
        "[Methodology](proveit/METHODOLOGY.md) defines each metric.\n"
    )


def main() -> int:
    parser = argparse.ArgumentParser(description="Reproduce the Prove It scorecard")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--offline", action="store_true")
    mode.add_argument("--from-csv", metavar="DIR")
    mode.add_argument("--live", action="store_true")
    mode.add_argument("--verify", metavar="DIR", nargs="?", const=str(DEFAULT_DIR))
    parser.add_argument("--out", default="")
    parser.add_argument("--version", default=SCORECARD_VERSION)
    parser.add_argument("--commit", default="")
    parser.add_argument("--spend-cap-usd", type=float, default=None)
    parser.add_argument("--publish-latest", action="store_true")
    parser.add_argument(
        "--released",
        action="store_true",
        help="Verify a published scorecard's integrity without requiring the current tree to match the release inputs.",
    )
    args = parser.parse_args()

    if args.verify:
        errors = verify_publication(
            Path(args.verify),
            expected_commit=args.commit or None,
            require_gates=True,
            require_matching_inputs=not args.released,
        )
        if errors:
            print("scorecard verification failed:", file=sys.stderr)
            for err in errors:
                print(" -", err, file=sys.stderr)
            return 1
        print(json.dumps({"ok": True, "dir": args.verify}))
        return 0

    if args.from_csv:
        src = Path(args.from_csv)
        dest = Path(args.out) if args.out else src
        markdown = regenerate_from_csv(src, dest)
        if args.publish_latest:
            LATEST_MARKDOWN.write_text(markdown, encoding="utf-8", newline="\n")
        print(json.dumps({"ok": True, "mode": "from-csv", "out": str(dest)}))
        return 0

    binary = _binary()
    recorded = collect_offline(binary)
    if args.live:
        recorded["live"] = run_live(args.spend_cap_usd)
        recorded["mode"] = "offline_plus_live"
        recorded["spend_cap_usd"] = args.spend_cap_usd or float(os.environ["PHASE13_SPEND_CAP_USD"])
    out = Path(args.out) if args.out else DEFAULT_DIR
    commit = args.commit or _git_commit()
    manifest = default_manifest(args.version, commit, recorded)
    write_artifacts(out, recorded, manifest, latest_copy=None)
    if args.publish_latest or out.resolve() == DEFAULT_DIR.resolve():
        latest = latest_page(args.version, recorded["mode"])
        LATEST_MARKDOWN.write_text(latest, encoding="utf-8", newline="\n")
    errors = verify_publication(out, expected_commit=commit, require_gates=True, allow_ancestor_commit=False)
    if errors:
        print("generated scorecard failed verification:", file=sys.stderr)
        for err in errors:
            print(" -", err, file=sys.stderr)
        return 1
    print(json.dumps({"ok": True, "mode": recorded["mode"], "out": out.as_posix(), "fdr": recorded["fdr_gate"].get("pooled_fdr")}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
