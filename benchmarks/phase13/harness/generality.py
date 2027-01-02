#!/usr/bin/env python3
"""Cross-field generality index and per-pack offline evaluation.

Formula, published before scoring:

    runnable = non-retail packs that load, pass their domain test, reach the
               minimum score, and stay within the false-discovery limit
    relative_i = min(1, score_i / max(best_baseline_i, epsilon))
    generality = (runnable / n_non_retail) * mean(relative_i)

The worst-domain relative score is reported separately. A pack whose
false-discovery rate exceeds 0.05 on null or on planted scenarios fails.

Each pack is scored on scenarios in its own fields. The unmodified engine gets
the pack's public vocabulary and the visible rows, and it confirms on held-out
rows. Labels stay in this process. `score_i` is F1 over exact slice and
mechanism. Baselines read the same visible rows and are scored against the same
labels on the slice alone, because they cannot name a mechanism.
"""

from __future__ import annotations

import json
import math
import os
import subprocess
import sys
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(REPO / "benchmarks"))

from harness.domain_scenarios import generate_domain_scenario  # noqa: E402
from harness.grade import grade_predictions  # noqa: E402
from harness.schema import load_pack_vocab  # noqa: E402
from proveit.baselines.slice_sql import slice_search  # noqa: E402
from integrity.seal import Seal, merge  # noqa: E402
from proveit.fdr import confirm_with_agent_factory, sealed_engine  # noqa: E402
from proveit.runner import run_anomaly_baselines  # noqa: E402

FDR_LIMIT = 0.05
EPSILON = 1e-9
MIN_SCORE = 0.8
# Seeds that were not used while the detector was built, and that the release gate does not use.
PLANTED_SEEDS = tuple(range(4000, 4006))
NULL_SEEDS = tuple(range(5000, 5020))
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


def visible_rows(scenario: dict[str, Any], part: str) -> list[dict[str, Any]]:
    """Rows as the engine receives them. Labels live beside the tables and stay here."""
    rows = []
    for table, items in scenario[part].items():
        for item in items:
            rows.append({**item, "table": table})
    return rows


def _share(report: dict[str, Any]) -> float:
    confirmed = int(report.get("n_confirmed_predictions") or 0)
    return int(report.get("false_discoveries") or 0) / confirmed if confirmed else 0.0


def _mean(values: list[float]) -> float:
    return sum(values) / len(values) if values else 0.0


def _f1(hits: int, predicted: int, planted: int) -> float:
    return 2 * hits / (predicted + planted) if predicted + planted else 0.0


def slice_f1(labels: dict[str, Any], slices: list[dict[str, Any]]) -> float:
    """Score a baseline on where it points. Baselines cannot name a mechanism, so they are not asked to."""
    gold = {tuple(sorted((str(k), str(v)) for k, v in p["slice"].items())) for p in labels.get("patterns") or []}
    found = {tuple(sorted((str(k), str(v)) for k, v in item.items())) for item in slices}
    return _f1(len(gold & found), len(found), len(gold))


def _readings(rows: list[dict[str, Any]], vocab: dict[str, Any]) -> list[tuple[str, list[dict[str, Any]], list[list[str]]]]:
    """Each declared metric in the data, with its rows and the slice columns to group by."""
    metrics = [str(d.get("metric") or "") for d in vocab.get("detectors") or []]
    metrics.append(str((vocab.get("data_mappings") or {}).get("value") or ""))
    out = []
    for metric in dict.fromkeys(name for name in metrics if name):
        having = [row for row in rows if isinstance(row.get(metric), (int, float))]
        keys = [key for key in vocab.get("slice_keys") or [] if having and key in having[0]]
        if not keys:
            continue
        out.append((metric, having, [[key] for key in keys] + ([keys] if len(keys) > 1 else [])))
    return out


def sql_baseline(rows: list[dict[str, Any]], vocab: dict[str, Any]) -> list[dict[str, Any]]:
    """GROUP BY search for slices where unusual readings of a metric are more common."""
    found = []
    for metric, having, groupings in _readings(rows, vocab):
        values = [float(row[metric]) for row in having]
        mean = _mean(values)
        spread = math.sqrt(_mean([(value - mean) ** 2 for value in values]))
        marked = [{**row, "outcome": int(abs(float(row[metric]) - mean) > spread)} for row in having]
        for grouping in groupings:
            found.extend(row["slice"] for row in slice_search(marked, grouping))
    return found


def anomaly_baselines(rows: list[dict[str, Any]], vocab: dict[str, Any]) -> dict[str, list[dict[str, Any]]]:
    """Point the anomaly detectors at a metric and report the slices that hold most of the flags."""
    found: dict[str, list[dict[str, Any]]] = {}
    for metric, having, groupings in _readings(rows, vocab):
        for name, result in run_anomaly_baselines([float(row[metric]) for row in having], full=False).items():
            slices = found.setdefault(name, [])
            flagged = [row for row, flag in zip(having, result.get("flags") or []) if flag]
            if result.get("status") != "ok" or len(flagged) < 3:
                continue
            for grouping in groupings:
                counts = Counter(tuple(str(row[key]) for key in grouping) for row in flagged)
                levels = {tuple(str(row[key]) for key in grouping) for row in having}
                top, hits = counts.most_common(1)[0]
                if len(levels) > 1 and hits * 2 > len(flagged):
                    slices.append(dict(zip(grouping, top)))
    return found


def best_baseline(labels: dict[str, Any], rows: list[dict[str, Any]], vocab: dict[str, Any]) -> float:
    scores = [slice_f1(labels, sql_baseline(rows, vocab))]
    scores.extend(slice_f1(labels, slices) for slices in anomaly_baselines(rows, vocab).values())
    return max(scores)


def discover(pack_id: str, scenario: dict[str, Any], seal: Seal | None = None) -> dict[str, Any]:
    """Run the pack's own checks on the visible rows and confirm on the held-out rows.

    The engine reports them apart from what its agents find. Offline the agents have
    no model behind them, so the pack's checks are what this index can score.
    """
    result = confirm_with_agent_factory(pack_id, visible_rows(scenario, "visible"), visible_rows(scenario, "heldout"), seal)
    checks = result.get("detector_baseline")
    if not checks:
        return result
    if checks.get("error"):
        raise RuntimeError(f"{pack_id}: the pack's checks failed: {checks['error']}")
    return {**result, "candidates": checks.get("candidates") or [], "confirmed": checks.get("confirmed") or []}


def future_stays_hidden(pack_id: str, scenario: dict[str, Any], before: dict[str, Any], seal: Seal | None = None) -> bool:
    """Change every held-out number. What the engine proposes from the visible rows must not move."""
    changed = {
        name: [{k: v + 999 if isinstance(v, (int, float)) else v for k, v in row.items()} for row in rows]
        for name, rows in scenario["heldout"].items()
    }
    after = discover(pack_id, {**scenario, "heldout": changed}, seal)
    keep = ("mechanism", "slice", "raw_p", "onset")
    return [[c.get(k) for k in keep] for c in before.get("candidates") or []] == [[c.get(k) for k in keep] for c in after.get("candidates") or []]


def evaluate_pack(pack: Path, binary: str | None = None) -> dict[str, Any]:
    vocab = load_pack_vocab(pack)
    result: dict[str, Any] = {
        "pack": pack.name,
        "field": str(vocab.get("field") or pack.name),
        "retail": bool(vocab.get("retail")),
        "tasks": list(vocab.get("tasks") or []),
        "detector": "agent-factory proveit discover, pack checks",
        "runnable": False,
        "score": 0.0,
        "baseline": 0.0,
        "relative": 0.0,
        "fdr": 0.0,
        "failed_fdr": False,
    }
    if not binary:
        result["error"] = "agent-factory binary is required"
        return result
    cmd = [binary, "domain", "test", str(pack), "--require-eval", "--min-exact-match", "0.8", "--min-check-pass", "0.8"]
    proc = subprocess.run(cmd, cwd=str(REPO), capture_output=True, text=True)
    result["domain_test"] = {"ok": proc.returncode == 0, "stdout": proc.stdout[-2000:], "stderr": proc.stderr[-2000:]}
    if proc.returncode != 0:
        result["error"] = "domain test failed"
        return result
    try:
        planted = [generate_domain_scenario(pack.name, seed) for seed in PLANTED_SEEDS]
        nulls = [generate_domain_scenario(pack.name, seed, null_control=True) for seed in NULL_SEEDS]
        with sealed_engine([scenario["labels"] for scenario in planted + nulls]) as seal:
            runs = [discover(pack.name, scenario, seal) for scenario in planted + nulls]
            hidden = future_stays_hidden(pack.name, planted[0], runs[0], seal)
            result["integrity"] = seal.audit()
    except (ValueError, RuntimeError) as exc:
        result["error"] = f"discovery failed: {exc}"[:500]
        return result
    # Only what the engine confirmed on held-out rows is scored. Nothing confirmed scores zero.
    reports = [grade_predictions(s["labels"], list(run.get("confirmed") or []), vocab) for s, run in zip(planted + nulls, runs)]
    found, quiet = reports[: len(planted)], reports[len(planted):]
    hits = sum(row["joint_hits"] for row in found)
    predicted = sum(row["n_confirmed_predictions"] for row in found)
    total = sum(row["n_gold"] for row in found)
    score = _f1(hits, predicted, total)
    baseline = _mean([best_baseline(s["labels"], visible_rows(s, "visible"), vocab) for s in planted])
    null_fdr, planted_fdr = _mean([_share(row) for row in quiet]), _mean([_share(row) for row in found])
    failed = max(null_fdr, planted_fdr) > FDR_LIMIT
    result.update(
        {
            "score": round(score, 6),
            "baseline": round(baseline, 6),
            "relative": 0.0 if failed else round(min(1.0, score / max(baseline, EPSILON)), 6),
            "planted": {"scenarios": len(found), "patterns": total, "joint_hits": hits, "confirmed": predicted, "fdr": round(planted_fdr, 6)},
            "null": {"scenarios": len(quiet), "confirmed": sum(row["n_confirmed_predictions"] for row in quiet), "fdr": round(null_fdr, 6)},
            "fdr": round(max(null_fdr, planted_fdr), 6),
            "failed_fdr": failed,
            "holdout": {"future_mutation_stable": hidden},
            "runnable": score >= MIN_SCORE and not failed and hidden,
        }
    )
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
    with ThreadPoolExecutor(max_workers=os.cpu_count() or 1) as pool:
        results = list(pool.map(lambda pack: evaluate_pack(pack, binary=binary), packs))
    summary = generality_index(results)
    summary["packs"] = results
    summary["integrity"] = merge(*(row["integrity"] for row in results if "integrity" in row))
    summary["retail"] = [row for row in results if row.get("retail")]
    summary["non_retail"] = [row for row in results if not row.get("retail")]
    dest = out_dir or (REPO / "eval-results")
    dest.mkdir(exist_ok=True)
    (dest / "generality.json").write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return summary


def main() -> int:
    binary = os.environ.get("AGENT_FACTORY_BIN") or str(REPO / "agent-factory")
    if not Path(binary).exists():
        _fail("agent-factory binary is required; build it or set AGENT_FACTORY_BIN")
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
