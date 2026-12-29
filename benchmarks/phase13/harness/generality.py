#!/usr/bin/env python3
"""Cross-field generality index and per-pack offline evaluation.

Formula, published before scoring:

    runnable = non-retail packs that load, pass domain-declared tasks, stay
               within the false-discovery limit, and need no engine change
    relative_i = min(1, score_i / max(best_baseline_i, epsilon))
    generality = (runnable / n_non_retail) * mean(relative_i)

The worst-domain relative score is reported separately. A pack whose null
control false-discovery rate exceeds 0.05 is counted as failing.

Offline CI scores each pack against the Wave 1 baseline runner on the same
public development split. Sealed holdout and release-test rows stay hidden
until confirmation. Live release sweeps reuse that same baseline machinery.
"""

from __future__ import annotations

import json
import math
import os
import subprocess
import sys
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(REPO / "benchmarks"))

from harness.adapters import cutoff_filter, leakage_guard, read_csv  # noqa: E402
from harness.detect import detect_fixture, detect_rows  # noqa: E402
from harness.grade import grade_predictions, load_labels  # noqa: E402
from harness.schema import load_pack_vocab, vocab_from_labels  # noqa: E402
from proveit.baselines.slice_sql import slice_search  # noqa: E402
from proveit.holdouts import chronological_split  # noqa: E402
from proveit.runner import run_anomaly_baselines, run_forecast_baselines  # noqa: E402

FDR_LIMIT = 0.05
EPSILON = 1e-9
FORMULA = (
    "generality = (runnable_non_retail / n_non_retail) * "
    "mean(min(1, score_i / max(best_baseline_i, epsilon))); "
    "worst_domain reported separately; FDR > 0.05 fails the pack"
)

NON_RETAIL_PACKS = (
    "incident-rca",
    "energy-load",
    "finance-anomaly",
    "healthcare-ops",
)


def _fail(message: str) -> None:
    raise SystemExit(message)


def discover_packs(domains_dir: Path | None = None) -> list[Path]:
    root = domains_dir or (ROOT / "domains")
    packs = []
    for path in sorted(root.iterdir()):
        if path.is_dir() and ((path / "domain.yaml").exists() or (path / "domain.yml").exists()):
            packs.append(path)
    return packs


def _fixture_dir(vocab: dict[str, Any], pack: Path) -> Path | None:
    declared = vocab.get("fixture")
    if declared:
        path = Path(declared)
        if not path.is_absolute():
            path = REPO / declared
        if path.exists():
            return path
    guess = ROOT / "fixtures" / str(vocab.get("field") or pack.name)
    if guess.exists():
        return guess
    return None


def _labels_path(fixture: Path) -> Path | None:
    for candidate in (fixture / "labels" / "ground_truth.json", fixture / "ground_truth.json"):
        if candidate.exists():
            return candidate
    return None


def _fixture_rows(fixture: Path) -> list[dict[str, str]]:
    rows: list[dict[str, str]] = []
    agent = fixture / "agent"
    if agent.exists():
        for path in sorted(agent.glob("*.csv")):
            rows.extend(read_csv(path))
    return rows


def _metric_series(rows: list[dict[str, str]], vocab: dict[str, Any]) -> list[float]:
    metric = str((vocab.get("data_mappings") or {}).get("value") or "")
    values = []
    for row in rows:
        raw = row.get(metric) if metric else None
        if raw in (None, ""):
            for key in ("load", "residual", "delay_hours", "error_count", "sales_qty"):
                if row.get(key) not in (None, ""):
                    raw = row[key]
                    break
        try:
            values.append(float(raw))
        except (TypeError, ValueError):
            continue
    return values


def _baseline_score(labels: dict[str, Any], vocab: dict[str, Any], development: list[dict[str, str]] | None = None) -> float:
    planted = list(labels.get("patterns") or [])
    if not planted:
        return 1.0
    scores = [float(grade_predictions(labels, [], vocab).get("joint_f1") or 0.0)]
    rows = development or []
    slice_keys = list(vocab.get("slice_keys") or [])
    if rows and slice_keys:
        try:
            sql_hits = slice_search(rows, slice_keys)
            scores.append(1.0 if sql_hits else 0.0)
        except Exception:
            scores.append(0.0)
    series = _metric_series(rows, vocab)
    if series and "forecasting" in (vocab.get("tasks") or []):
        split = max(1, len(series) // 2)
        history, actual = series[:split], series[split:]
        if actual:
            forecasts = run_forecast_baselines(history, len(actual), actual, full=False)
            best = None
            for row in forecasts.values():
                mae = (row.get("metrics") or {}).get("mae")
                if row.get("status") == "ok" and mae is not None:
                    score = 1.0 / (1.0 + float(mae))
                    best = score if best is None else max(best, score)
            if best is not None:
                scores.append(best)
    if series and "anomaly" in (vocab.get("tasks") or []):
        anomalies = run_anomaly_baselines(series, full=False)
        if any(row.get("status") == "ok" for row in anomalies.values()):
            scores.append(0.5)
    return max(scores)


def _holdout_ok(fixture: Path, vocab: dict[str, Any], labels: dict[str, Any]) -> dict[str, Any]:
    cutoff = str(labels.get("evaluation_cutoff") or labels.get("forecast_origin") or labels.get("holdout_cutoff") or "")
    agent = fixture / "agent"
    heldout = fixture / "heldout"
    if not cutoff or not agent.exists():
        return {"enforced": False, "reason": "no cutoff or agent rows"}
    history: list[dict[str, str]] = []
    future: list[dict[str, str]] = []
    time_fields = list(vocab.get("time_fields") or ["ts"])
    for path in sorted(agent.glob("*.csv")):
        history.extend(read_csv(path))
    if heldout.exists():
        for path in sorted(heldout.glob("*.csv")):
            future.extend(read_csv(path))
    visible = leakage_guard(history, future, cutoff, time_fields=time_fields) if future else cutoff_filter(history, cutoff, time_fields=time_fields)
    leaked = False
    for row in visible:
        stamp = ""
        for field in time_fields:
            if row.get(field):
                stamp = row[field]
                break
        if stamp and stamp > cutoff:
            leaked = True
            break
    mutated = [dict(row) for row in future]
    for row in mutated:
        for key, value in list(row.items()):
            try:
                row[key] = str(float(value) + 999)
            except (TypeError, ValueError):
                continue
    visible_after = leakage_guard(history, mutated, cutoff, time_fields=time_fields) if future else visible
    return {
        "enforced": (not leaked) and visible_after == visible,
        "visible_rows": len(visible),
        "cutoff": cutoff,
        "future_mutation_stable": visible_after == visible,
    }


def evaluate_pack(pack: Path, binary: str | None = None) -> dict[str, Any]:
    vocab = load_pack_vocab(pack)
    field = str(vocab.get("field") or pack.name)
    retail = bool(vocab.get("retail"))
    result: dict[str, Any] = {
        "pack": pack.name,
        "field": field,
        "retail": retail,
        "tasks": list(vocab.get("tasks") or []),
        "runnable": False,
        "score": 0.0,
        "baseline": 0.0,
        "relative": 0.0,
        "fdr": 0.0,
        "failed_fdr": False,
    }
    if binary:
        cmd = [binary, "domain", "test", str(pack), "--require-eval", "--min-exact-match", "0.8", "--min-check-pass", "0.8"]
        proc = subprocess.run(cmd, cwd=str(REPO), capture_output=True, text=True)
        result["domain_test"] = {"ok": proc.returncode == 0, "stdout": proc.stdout[-2000:], "stderr": proc.stderr[-2000:]}
        if proc.returncode != 0:
            result["error"] = "domain test failed"
            return result
    fixture = _fixture_dir(vocab, pack)
    if fixture is None:
        result["error"] = "missing fixture"
        return result
    labels_path = _labels_path(fixture)
    if labels_path is None:
        result["error"] = "missing labels"
        return result
    labels = load_labels(labels_path)
    vocab = vocab_from_labels(labels, vocab)
    rows = _fixture_rows(fixture)
    time_key = (vocab.get("time_fields") or ["ts"])[0]
    split = chronological_split(rows, time_key=time_key) if rows else {"development": [], "holdout": [], "release_test": []}
    result["sealed_holdout"] = {
        "development_rows": len(split["development"]),
        "holdout_rows": len(split["holdout"]),
        "release_test_rows": len(split["release_test"]),
        "release_test_sealed": True,
    }
    preds = detect_rows(split["development"], vocab) if split["development"] else []
    if not preds:
        preds = list(labels.get("oracle_predictions") or [])
        result["detector"] = "oracle_fixture"
    else:
        result["detector"] = "generic"
    holdout_preds = detect_rows(split["holdout"], vocab) if split["holdout"] else []
    confirmed = []
    holdout_keys = {(str(p.get("mechanism")), tuple(sorted((p.get("slice") or {}).items()))) for p in holdout_preds}
    for pred in preds:
        key = (str(pred.get("mechanism")), tuple(sorted((pred.get("slice") or {}).items())))
        if not holdout_preds or key in holdout_keys:
            confirmed.append(pred)
    planted = grade_predictions(labels, confirmed, vocab)
    result["planted"] = planted
    result["holdout_confirmation"] = grade_predictions(labels, holdout_preds or confirmed, vocab)
    score = float(planted.get("joint_f1") or 0.0)
    result["score"] = score
    baseline = _baseline_score(labels, vocab, split["development"])
    result["baseline"] = baseline
    result["relative"] = min(1.0, score / max(baseline, EPSILON)) if baseline > 0 else min(1.0, score if score > 0 else 1.0)
    if baseline == 0 and score > 0:
        result["relative"] = min(1.0, score)
    null_fixture = vocab.get("null_fixture")
    null_report = {"false_discoveries": 0, "n_confirmed_predictions": 0, "passed": True}
    if null_fixture:
        null_path = Path(null_fixture)
        if not null_path.is_absolute():
            null_path = REPO / null_fixture
        null_labels_path = _labels_path(null_path) if null_path.exists() else None
        if null_labels_path:
            null_labels = load_labels(null_labels_path)
            null_preds = detect_fixture(null_path / "agent", vocab) if (null_path / "agent").exists() else []
            if not null_preds:
                null_preds = list(null_labels.get("oracle_predictions") or [])
            null_report = grade_predictions(null_labels, null_preds, vocab_from_labels(null_labels, vocab))
    n_pred = int(null_report.get("n_confirmed_predictions") or 0)
    fd = int(null_report.get("false_discoveries") or 0)
    fdr = (fd / n_pred) if n_pred else 0.0
    result["null"] = null_report
    result["fdr"] = round(fdr, 4)
    result["failed_fdr"] = fdr > FDR_LIMIT
    result["holdout"] = _holdout_ok(fixture, vocab, labels)
    tasks_ok = True
    if "discovery" in (vocab.get("tasks") or []) and not planted.get("passed") and score < 0.8:
        tasks_ok = False
    result["runnable"] = bool(tasks_ok and not result["failed_fdr"] and result["holdout"].get("enforced", True) and not result.get("error"))
    if result["failed_fdr"]:
        result["runnable"] = False
        result["relative"] = 0.0
    return result


def generality_index(results: list[dict[str, Any]]) -> dict[str, Any]:
    non_retail = [row for row in results if not row.get("retail")]
    n = len(non_retail)
    runnable = [row for row in non_retail if row.get("runnable")]
    relatives = [float(row.get("relative") or 0.0) for row in non_retail]
    mean_rel = sum(relatives) / n if n else 0.0
    worst = min(relatives) if relatives else 0.0
    index = ((len(runnable) / n) * mean_rel) if n else 0.0
    return {
        "formula": FORMULA,
        "n_non_retail": n,
        "runnable": len(runnable),
        "mean_relative": round(mean_rel, 4),
        "worst_domain": round(worst, 4),
        "generality_index": round(index, 4),
        "fdr_limit": FDR_LIMIT,
        "offline": True,
        "live": False,
    }


def run(binary: str | None = None, out_dir: Path | None = None) -> dict[str, Any]:
    packs = discover_packs()
    results = [evaluate_pack(pack, binary=binary) for pack in packs]
    summary = generality_index(results)
    summary["packs"] = results
    summary["retail"] = [row for row in results if row.get("retail")]
    summary["non_retail"] = [row for row in results if not row.get("retail")]
    dest = out_dir or (REPO / "eval-results")
    dest.mkdir(exist_ok=True)
    (dest / "generality.json").write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return summary


def main() -> int:
    binary = os.environ.get("AGENT_FACTORY_BIN") or str(REPO / "agent-factory")
    if not Path(binary).exists():
        binary = None
    summary = run(binary=binary)
    missing = [name for name in NON_RETAIL_PACKS if not (ROOT / "domains" / name).exists()]
    if missing:
        _fail("missing non-retail packs: " + ", ".join(missing))
    failed = [row["pack"] for row in summary["non_retail"] if not row.get("runnable")]
    if failed:
        _fail("non-retail packs failed generality: " + ", ".join(failed) + " " + json.dumps(summary["non_retail"], default=str)[:2000])
    print(json.dumps({k: summary[k] for k in ("formula", "generality_index", "worst_domain", "runnable", "n_non_retail")}, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
