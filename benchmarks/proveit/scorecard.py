#!/usr/bin/env python3
"""Deterministic Prove It scorecard generation, verification, and redaction."""

from __future__ import annotations

import csv
import hashlib
import io
import json
import math
import os
import re
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parents[1]
SCORECARD_VERSION = "1.3.1"
LATEST_MARKDOWN = REPO / "benchmarks" / "PROVEIT_SCORECARD.md"
DEFAULT_DIR = ROOT / "scorecards" / f"v{SCORECARD_VERSION}"

CSV_FILES = (
    "datasets.csv",
    "baseline_lift.csv",
    "false_discoveries.csv",
    "generality.csv",
    "business_value.csv",
    "learning_curves.csv",
)
REQUIRED_FILES = ("manifest.json", "scorecard.json", "SCORECARD.md", "recorded.json", *CSV_FILES)

DATASET_COLUMNS = (
    "dataset_id",
    "domain_id",
    "split",
    "mode",
    "metric",
    "agent_factory",
    "best_baseline",
    "best_baseline_method",
    "higher_is_better",
    "comparison",
    "notes",
)
LIFT_COLUMNS = (
    "dataset_id",
    "method",
    "metric",
    "higher_is_better",
    "agent_factory",
    "baseline",
    "lift",
    "relative_lift",
    "ci_low",
    "ci_high",
    "comparison",
    "status",
)
FDR_COLUMNS = (
    "domain_id",
    "trials",
    "fdr",
    "ci_low",
    "ci_high",
    "recall",
    "planted_trials",
    "passed",
)
GENERALITY_COLUMNS = (
    "pack",
    "field",
    "retail",
    "runnable",
    "score",
    "best_baseline",
    "relative",
    "fdr",
    "failed_fdr",
)
BUSINESS_COLUMNS = (
    "dataset_id",
    "method",
    "scenario",
    "stockout_dollars",
    "overstock_carrying_cost",
    "analyst_hours_saved",
    "cost_per_correct_finding",
    "net_value",
    "modeled",
)
CURVE_COLUMNS = (
    "dataset",
    "scenario",
    "month",
    "learning_mae",
    "frozen_mae",
    "baseline_mae",
    "delta_vs_frozen",
)

SECRET_RE = re.compile(
    r"(?i)(api[_-]?key|secret|token|password|authorization:\s*bearer\s+[a-z0-9._\-]+|"
    r"sk-[a-z0-9]{8,}|or-[a-z0-9]{8,}|BEGIN (RSA |OPENSSH )?PRIVATE KEY)"
)
ABS_PATH_RE = re.compile(r"(?i)(?:^|[\s\"'`])(?:/home/|/Users/|/agent/|/tmp/|/var/|/opt/|[A-Za-z]:\\)")
SEALED_RE = re.compile(
    r"(?i)(sealed[_-]?label|private[_-]?seed|release_test_labels|holdout_labels|"
    r"labels/ground_truth\.json|\"split\"\s*:\s*\"(?:holdout|release_test)\".*\"rows\")"
)
RESTRICTED_RE = re.compile(r"(?i)(freshretailnet-50k/.+\.csv|m5-forecasting/.+\.csv|restricted dataset payload)")

EPSILON = 1e-9
TIE_EPS = 1e-6


def format_number(value: Any) -> str:
    if value is None or value == "":
        return ""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, int) and not isinstance(value, bool):
        return str(value)
    try:
        number = float(value)
    except (TypeError, ValueError):
        return str(value)
    if math.isnan(number) or math.isinf(number):
        raise ValueError("non-finite number in scorecard")
    return f"{number:.6f}"


def format_cell(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return format_number(value)
    return str(value)


def canonical_json(payload: Any) -> str:
    return json.dumps(payload, indent=2, sort_keys=True, ensure_ascii=True) + "\n"


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    digest.update(path.read_bytes())
    return digest.hexdigest()


def sha256_text(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def classify_comparison(
    agent: float | None,
    baseline: float | None,
    higher_is_better: bool,
    ci_low: float | None = None,
    ci_high: float | None = None,
    status: str = "ok",
) -> str:
    if status not in {"ok", "applicable", ""}:
        return "inconclusive"
    if agent is None or baseline is None:
        return "inconclusive"
    lift = (agent - baseline) if higher_is_better else (baseline - agent)
    if ci_low is not None and ci_high is not None and not (ci_low == 0.0 and ci_high == 0.0):
        if ci_low <= 0.0 <= ci_high:
            return "inconclusive"
    if abs(lift) <= TIE_EPS:
        return "tie"
    return "win" if lift > 0 else "loss"


def write_csv(path: Path, columns: tuple[str, ...], rows: list[dict[str, Any]]) -> str:
    buf = io.StringIO()
    writer = csv.writer(buf, lineterminator="\n")
    writer.writerow(columns)
    for row in rows:
        writer.writerow([format_cell(row.get(col)) for col in columns])
    text = buf.getvalue()
    path.write_text(text, encoding="utf-8", newline="\n")
    return text


def read_csv(path: Path) -> list[dict[str, str]]:
    with path.open(encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def redact_text(text: str) -> str:
    redacted = SECRET_RE.sub("[redacted]", text)
    redacted = ABS_PATH_RE.sub(" [relative-path]", redacted)
    return redacted


def scan_publication(root: Path) -> list[str]:
    errors: list[str] = []
    for path in sorted(root.rglob("*")):
        if not path.is_file():
            continue
        text = path.read_text(encoding="utf-8", errors="replace")
        rel = path.relative_to(root).as_posix()
        if SECRET_RE.search(text):
            errors.append(f"{rel} contains a secret-like value")
        if ABS_PATH_RE.search(text):
            errors.append(f"{rel} contains an absolute path")
        if SEALED_RE.search(text):
            errors.append(f"{rel} contains sealed-holdout data")
        if RESTRICTED_RE.search(text):
            errors.append(f"{rel} contains a restricted dataset payload")
        if "\\" in text and path.suffix in {".json", ".csv", ".md"}:
            errors.append(f"{rel} contains a Windows path separator")
    return errors


def _as_float(value: Any) -> float | None:
    if value is None or value == "":
        return None
    try:
        number = float(value)
    except (TypeError, ValueError):
        return None
    if math.isnan(number) or math.isinf(number):
        return None
    return number


def _sorted_rows(rows: list[dict[str, Any]], keys: tuple[str, ...]) -> list[dict[str, Any]]:
    return sorted(rows, key=lambda row: tuple(str(row.get(key, "")) for key in keys))


def collect_tables(recorded: dict[str, Any]) -> dict[str, list[dict[str, Any]]]:
    datasets: list[dict[str, Any]] = []
    lifts: list[dict[str, Any]] = []
    fdr_rows: list[dict[str, Any]] = []
    generality_rows: list[dict[str, Any]] = []
    business_rows: list[dict[str, Any]] = []
    curve_rows: list[dict[str, Any]] = []

    for row in recorded.get("datasets") or []:
        datasets.append(dict(row))
    for row in recorded.get("baseline_lift") or []:
        item = dict(row)
        item["comparison"] = classify_comparison(
            _as_float(item.get("agent_factory")),
            _as_float(item.get("baseline")),
            bool(item.get("higher_is_better")),
            _as_float(item.get("ci_low")),
            _as_float(item.get("ci_high")),
            str(item.get("status") or "ok"),
        )
        lifts.append(item)
    gate = recorded.get("fdr_gate") or {}
    domains = gate.get("domains") or {}
    for domain_id in sorted(domains):
        score = domains[domain_id] or {}
        fdr_rows.append(
            {
                "domain_id": domain_id,
                "trials": score.get("trials", 0),
                "fdr": score.get("fdr", 0.0),
                "ci_low": score.get("ci_low", 0.0),
                "ci_high": score.get("ci_high", 0.0),
                "recall": score.get("recall", 0.0),
                "planted_trials": score.get("planted_trials", 0),
                "passed": bool(score.get("passed")),
            }
        )
    generality = recorded.get("generality") or {}
    for pack in generality.get("packs") or []:
        generality_rows.append(
            {
                "pack": pack.get("pack") or pack.get("id"),
                "field": pack.get("field") or "",
                "retail": bool(pack.get("retail")),
                "runnable": bool(pack.get("runnable")),
                "score": pack.get("score", 0.0),
                "best_baseline": pack.get("baseline", pack.get("best_baseline", 0.0)),
                "relative": pack.get("relative", 0.0),
                "fdr": pack.get("fdr", 0.0),
                "failed_fdr": bool(pack.get("failed_fdr")),
            }
        )
    business = recorded.get("business_value") or {}
    methods = business.get("methods") or {}
    for method in sorted(methods):
        report = methods[method] or {}
        default = report.get("default") or report
        sensitivity = report.get("sensitivity") or {}
        scenarios = [("default", default)]
        for name in ("low", "high"):
            if name in sensitivity:
                scenarios.append((name, sensitivity[name]))
        for scenario, measures in scenarios:
            business_rows.append(
                {
                    "dataset_id": report.get("dataset_id") or business.get("dataset_id") or "m5",
                    "method": method,
                    "scenario": scenario,
                    "stockout_dollars": measures.get("stockout_dollars", 0.0),
                    "overstock_carrying_cost": measures.get("overstock_carrying_cost", 0.0),
                    "analyst_hours_saved": measures.get("analyst_hours_saved", 0.0),
                    "cost_per_correct_finding": measures.get("cost_per_correct_finding"),
                    "net_value": measures.get("net_value", 0.0),
                    "modeled": True,
                }
            )
    for curve in recorded.get("learning_curves") or []:
        monthly = curve.get("monthly") or (curve.get("summary") or {}).get("learning_curve") or []
        for point in monthly:
            learning_mae = _as_float((point.get("learning") or {}).get("mae") if isinstance(point.get("learning"), dict) else point.get("learning_mae"))
            frozen_mae = _as_float((point.get("frozen") or {}).get("mae") if isinstance(point.get("frozen"), dict) else point.get("frozen_mae"))
            baseline_mae = _as_float((point.get("baseline") or {}).get("mae") if isinstance(point.get("baseline"), dict) else point.get("baseline_mae"))
            delta = None if learning_mae is None or frozen_mae is None else learning_mae - frozen_mae
            curve_rows.append(
                {
                    "dataset": curve.get("dataset"),
                    "scenario": curve.get("scenario"),
                    "month": point.get("month"),
                    "learning_mae": learning_mae,
                    "frozen_mae": frozen_mae,
                    "baseline_mae": baseline_mae,
                    "delta_vs_frozen": delta,
                }
            )
    return {
        "datasets.csv": _sorted_rows(datasets, ("dataset_id", "domain_id", "metric")),
        "baseline_lift.csv": _sorted_rows(lifts, ("dataset_id", "method", "metric")),
        "false_discoveries.csv": _sorted_rows(fdr_rows, ("domain_id",)),
        "generality.csv": _sorted_rows(generality_rows, ("pack",)),
        "business_value.csv": _sorted_rows(business_rows, ("dataset_id", "method", "scenario")),
        "learning_curves.csv": _sorted_rows(curve_rows, ("dataset", "scenario", "month")),
    }


def tally(comparisons: list[str]) -> dict[str, int]:
    out = {"win": 0, "tie": 0, "loss": 0, "inconclusive": 0}
    for item in comparisons:
        key = item if item in out else "inconclusive"
        out[key] += 1
    return out


def render_markdown(scorecard: dict[str, Any], tables: dict[str, list[dict[str, Any]]]) -> str:
    summary = scorecard.get("summary") or {}
    offline = summary.get("offline_comparisons") or {}
    lines = [
        f"# Prove It scorecard v{scorecard.get('version', SCORECARD_VERSION)}",
        "",
        "This scorecard is generated from recorded run output. Offline fixture results and live results stay in separate sections. Modeled retail dollars are estimates, not measured production savings.",
        "",
        f"- Mode: `{scorecard.get('mode', 'offline')}`",
        f"- Release: `{scorecard.get('version', SCORECARD_VERSION)}`",
        "- Latest stable link: `benchmarks/PROVEIT_SCORECARD.md`",
        "- Methodology: `benchmarks/proveit/METHODOLOGY.md`",
        f"- FDR gate passed: `{str(bool((scorecard.get('gates') or {}).get('fdr_passed'))).lower()}`",
        f"- Publication complete: `{str(bool(scorecard.get('complete'))).lower()}`",
        "",
        "## Offline comparisons against baselines",
        "",
        "| Result | Count |",
        "| --- | --- |",
        f"| Wins | {offline.get('win', 0)} |",
        f"| Ties | {offline.get('tie', 0)} |",
        f"| Losses | {offline.get('loss', 0)} |",
        f"| Inconclusive | {offline.get('inconclusive', 0)} |",
        "",
        "## Per-dataset results",
        "",
        "| Dataset | Metric | Agent Factory | Best baseline | Comparison |",
        "| --- | --- | --- | --- | --- |",
    ]
    for row in tables["datasets.csv"]:
        lines.append(
            "| {dataset_id} | {metric} | {agent} | {baseline} ({method}) | {comparison} |".format(
                dataset_id=row.get("dataset_id", ""),
                metric=row.get("metric", ""),
                agent=format_cell(row.get("agent_factory")),
                baseline=format_cell(row.get("best_baseline")),
                method=row.get("best_baseline_method", ""),
                comparison=row.get("comparison", ""),
            )
        )
    lines += [
        "",
        "## Baseline lift",
        "",
        "| Dataset | Method | Metric | Lift | Comparison |",
        "| --- | --- | --- | --- | --- |",
    ]
    for row in tables["baseline_lift.csv"]:
        lines.append(
            "| {dataset_id} | {method} | {metric} | {lift} | {comparison} |".format(
                dataset_id=row.get("dataset_id", ""),
                method=row.get("method", ""),
                metric=row.get("metric", ""),
                lift=format_cell(row.get("lift")),
                comparison=row.get("comparison", ""),
            )
        )
    lines += [
        "",
        "## False discoveries",
        "",
        "| Domain | Trials | FDR | Recall | Passed |",
        "| --- | --- | --- | --- | --- |",
    ]
    for row in tables["false_discoveries.csv"]:
        lines.append(
            "| {domain_id} | {trials} | {fdr} | {recall} | {passed} |".format(
                domain_id=row.get("domain_id", ""),
                trials=format_cell(row.get("trials")),
                fdr=format_cell(row.get("fdr")),
                recall=format_cell(row.get("recall")),
                passed=format_cell(row.get("passed")),
            )
        )
    gen = scorecard.get("generality") or {}
    lines += [
        "",
        "## Cross-field generality",
        "",
        f"- Index: `{format_cell(gen.get('generality_index'))}`",
        f"- Worst domain: `{format_cell(gen.get('worst_domain'))}`",
        f"- Runnable non-retail packs: `{gen.get('runnable', 0)}/{gen.get('n_non_retail', 0)}`",
        "",
        "| Pack | Field | Runnable | Score | Relative | FDR |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    for row in tables["generality.csv"]:
        lines.append(
            "| {pack} | {field} | {runnable} | {score} | {relative} | {fdr} |".format(
                pack=row.get("pack", ""),
                field=row.get("field", ""),
                runnable=format_cell(row.get("runnable")),
                score=format_cell(row.get("score")),
                relative=format_cell(row.get("relative")),
                fdr=format_cell(row.get("fdr")),
            )
        )
    lines += [
        "",
        "## Retail business value",
        "",
        "Figures below are modeled from versioned cost files.",
        "",
        "| Method | Scenario | Stockout dollars | Overstock cost | Net value |",
        "| --- | --- | --- | --- | --- |",
    ]
    for row in tables["business_value.csv"]:
        if row.get("scenario") != "default":
            continue
        lines.append(
            "| {method} | {scenario} | {stockout} | {overstock} | {net} |".format(
                method=row.get("method", ""),
                scenario=row.get("scenario", ""),
                stockout=format_cell(row.get("stockout_dollars")),
                overstock=format_cell(row.get("overstock_carrying_cost")),
                net=format_cell(row.get("net_value")),
            )
        )
    lines += [
        "",
        "## Learning curves",
        "",
        "| Dataset | Scenario | Month | Learning MAE | Frozen MAE | Delta vs frozen |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    for row in tables["learning_curves.csv"]:
        lines.append(
            "| {dataset} | {scenario} | {month} | {learning} | {frozen} | {delta} |".format(
                dataset=row.get("dataset", ""),
                scenario=row.get("scenario", ""),
                month=format_cell(row.get("month")),
                learning=format_cell(row.get("learning_mae")),
                frozen=format_cell(row.get("frozen_mae")),
                delta=format_cell(row.get("delta_vs_frozen")),
            )
        )
    lines += [
        "",
        "## Prior releases",
        "",
        "Prior published scorecards used different protocols. They are historical references, not paired offline comparisons.",
        "",
        "| Release | Protocol | Headline |",
        "| --- | --- | --- |",
    ]
    for row in scorecard.get("prior_releases") or []:
        lines.append(f"| {row.get('version')} | {row.get('protocol')} | {row.get('headline')} |")
    live = scorecard.get("live") or {}
    lines += [
        "",
        "## Live results",
        "",
        f"- Status: `{live.get('status', 'not_run')}`",
        f"- Notes: {live.get('notes', 'Live sweeps are manual, cost-capped, and excluded from pull-request CI.')}",
        "",
        "## Limitations",
        "",
        "- Offline fixtures show the mechanism. They do not prove production savings.",
        "- Sealed holdout rows, labels, and private seeds stay outside this artifact.",
        "- Restricted datasets are referenced by license and checksum only.",
        "- Where Agent Factory loses, ties, or the interval is inconclusive, this scorecard says so.",
        "",
    ]
    return "\n".join(lines)


def build_scorecard(recorded: dict[str, Any], manifest: dict[str, Any]) -> tuple[dict[str, Any], dict[str, list[dict[str, Any]]]]:
    tables = collect_tables(recorded)
    comparisons = [str(row.get("comparison") or "inconclusive") for row in tables["baseline_lift.csv"]]
    fdr_passed = bool((recorded.get("fdr_gate") or {}).get("passed"))
    missing = list(recorded.get("missing_datasets") or [])
    scorecard = {
        "schema": "proveit-scorecard-v1",
        "version": manifest.get("version") or SCORECARD_VERSION,
        "mode": recorded.get("mode") or "offline",
        "complete": not missing and bool(tables["datasets.csv"]) and bool(tables["false_discoveries.csv"]),
        "summary": {
            "offline_comparisons": tally(comparisons),
            "n_datasets": len(tables["datasets.csv"]),
            "n_lift_rows": len(tables["baseline_lift.csv"]),
            "pooled_fdr": (recorded.get("fdr_gate") or {}).get("pooled_fdr"),
            "pooled_recall": (recorded.get("fdr_gate") or {}).get("pooled_recall"),
        },
        "gates": {
            "fdr_passed": fdr_passed,
            "fdr_max": 0.05,
            "holdouts_complete": bool(recorded.get("holdouts_complete", True)),
            "missing_datasets": missing,
        },
        "generality": {
            "generality_index": (recorded.get("generality") or {}).get("generality_index"),
            "worst_domain": (recorded.get("generality") or {}).get("worst_domain"),
            "runnable": (recorded.get("generality") or {}).get("runnable"),
            "n_non_retail": (recorded.get("generality") or {}).get("n_non_retail"),
            "formula": (recorded.get("generality") or {}).get("formula"),
        },
        "prior_releases": recorded.get("prior_releases")
        or [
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
        "live": recorded.get("live")
        or {
            "status": "not_run",
            "notes": "Live sweeps are manual, require PHASE13_SPEND_CAP_USD, and are excluded from pull-request CI.",
        },
        "csv_totals": {name: len(rows) for name, rows in tables.items()},
        "limitations": [
            "offline fixtures are not production measurements",
            "sealed labels are omitted",
            "restricted datasets are not redistributed",
        ],
    }
    return scorecard, tables


def write_artifacts(out_dir: Path, recorded: dict[str, Any], manifest: dict[str, Any], latest_copy: Path | None = None) -> dict[str, Any]:
    out_dir.mkdir(parents=True, exist_ok=True)
    scorecard, tables = build_scorecard(recorded, manifest)
    csv_text = {}
    columns = {
        "datasets.csv": DATASET_COLUMNS,
        "baseline_lift.csv": LIFT_COLUMNS,
        "false_discoveries.csv": FDR_COLUMNS,
        "generality.csv": GENERALITY_COLUMNS,
        "business_value.csv": BUSINESS_COLUMNS,
        "learning_curves.csv": CURVE_COLUMNS,
    }
    for name, rows in tables.items():
        csv_text[name] = write_csv(out_dir / name, columns[name], rows)
    markdown = render_markdown(scorecard, tables)
    (out_dir / "SCORECARD.md").write_text(markdown, encoding="utf-8", newline="\n")
    (out_dir / "scorecard.json").write_text(canonical_json(scorecard), encoding="utf-8", newline="\n")
    (out_dir / "recorded.json").write_text(canonical_json(recorded), encoding="utf-8", newline="\n")
    manifest = dict(manifest)
    manifest["csv_sha256"] = {name: sha256_text(text) for name, text in csv_text.items()}
    manifest["scorecard_sha256"] = sha256_text(canonical_json(scorecard))
    manifest["markdown_sha256"] = sha256_text(markdown)
    (out_dir / "manifest.json").write_text(canonical_json(manifest), encoding="utf-8", newline="\n")
    if latest_copy is not None:
        latest_copy.write_text(markdown, encoding="utf-8", newline="\n")
    return {"scorecard": scorecard, "tables": tables, "markdown": markdown, "manifest": manifest}


def tables_from_published_csv(scorecard_dir: Path) -> dict[str, list[dict[str, Any]]]:
    tables: dict[str, list[dict[str, Any]]] = {}
    for name in CSV_FILES:
        rows = []
        for raw in read_csv(scorecard_dir / name):
            row: dict[str, Any] = {}
            for key, value in raw.items():
                if value in {"true", "false"}:
                    row[key] = value == "true"
                elif value != "" and re.fullmatch(r"-?\d+", value or ""):
                    row[key] = int(value)
                elif value != "" and re.fullmatch(r"-?\d+\.\d+", value or ""):
                    row[key] = float(value)
                else:
                    row[key] = value
            rows.append(row)
        tables[name] = rows
    return tables


def regenerate_from_csv(scorecard_dir: Path, out_dir: Path | None = None) -> str:
    scorecard = json.loads((scorecard_dir / "scorecard.json").read_text(encoding="utf-8"))
    tables = tables_from_published_csv(scorecard_dir)
    markdown = render_markdown(scorecard, tables)
    dest = out_dir or scorecard_dir
    dest.mkdir(parents=True, exist_ok=True)
    (dest / "SCORECARD.md").write_text(markdown, encoding="utf-8", newline="\n")
    return markdown


def verify_publication(
    scorecard_dir: Path,
    *,
    expected_commit: str | None = None,
    require_gates: bool = True,
    allow_ancestor_commit: bool = True,
) -> list[str]:
    errors: list[str] = []
    if not scorecard_dir.exists():
        return [f"missing scorecard directory {scorecard_dir.as_posix()}"]
    for name in REQUIRED_FILES:
        if not (scorecard_dir / name).exists():
            errors.append(f"missing {name}")
    if errors:
        return errors
    manifest = json.loads((scorecard_dir / "manifest.json").read_text(encoding="utf-8"))
    scorecard = json.loads((scorecard_dir / "scorecard.json").read_text(encoding="utf-8"))
    recorded = json.loads((scorecard_dir / "recorded.json").read_text(encoding="utf-8"))
    rebuilt, tables = build_scorecard(recorded, manifest)
    if not scorecard.get("complete"):
        errors.append("scorecard is incomplete")
    missing = list((scorecard.get("gates") or {}).get("missing_datasets") or recorded.get("missing_datasets") or [])
    if missing:
        errors.append("missing datasets: " + ", ".join(missing))
    if require_gates and not (scorecard.get("gates") or {}).get("fdr_passed"):
        errors.append("blocking FDR gate failed")
    if require_gates and not (scorecard.get("gates") or {}).get("holdouts_complete", True):
        errors.append("sealed holdout results are incomplete")
    for name, rows in tables.items():
        published = read_csv(scorecard_dir / name)
        if len(published) != len(rows):
            errors.append(f"{name} row count {len(published)} != recorded {len(rows)}")
        expected_total = (scorecard.get("csv_totals") or {}).get(name)
        if expected_total is not None and int(expected_total) != len(published):
            errors.append(f"{name} totals are inconsistent with scorecard.json")
        digest = sha256_file(scorecard_dir / name)
        recorded_digest = (manifest.get("csv_sha256") or {}).get(name)
        if recorded_digest and recorded_digest != digest:
            errors.append(f"{name} checksum does not match manifest")
    markdown = (scorecard_dir / "SCORECARD.md").read_text(encoding="utf-8")
    expected_md = render_markdown(rebuilt, tables)
    if markdown != expected_md:
        errors.append("SCORECARD.md is inconsistent with recorded results")
    if expected_commit:
        got = str(manifest.get("commit") or "")
        if got != expected_commit:
            if not (allow_ancestor_commit and _is_ancestor(got, expected_commit)):
                errors.append(f"manifest commit {got} does not match {expected_commit}")
    errors.extend(scan_publication(scorecard_dir))
    return errors


def _is_ancestor(maybe_ancestor: str, head: str) -> bool:
    if not maybe_ancestor or not head:
        return False
    import subprocess

    proc = subprocess.run(
        ["git", "merge-base", "--is-ancestor", maybe_ancestor, head],
        cwd=str(REPO),
        capture_output=True,
        text=True,
    )
    return proc.returncode == 0


def default_manifest(version: str, commit: str, recorded: dict[str, Any]) -> dict[str, Any]:
    return {
        "schema": "proveit-manifest-v1",
        "version": version,
        "commit": commit,
        "mode": recorded.get("mode") or "offline",
        "dataset_versions": recorded.get("dataset_versions") or {},
        "dataset_checksums": recorded.get("dataset_checksums") or {},
        "domain_pack_hashes": recorded.get("domain_pack_hashes") or {},
        "models": recorded.get("models") or {"provider": "offline", "single_llm": "scripted"},
        "configuration": recorded.get("configuration") or {"provider": "offline", "seeds": [7, 13]},
        "public_seeds": recorded.get("public_seeds") or [7, 13, 21, 99],
        "retired_seeds": recorded.get("retired_seeds") or [],
        "spend_cap_usd": recorded.get("spend_cap_usd"),
        "dependency_versions": recorded.get("dependency_versions") or {},
        "thresholds": recorded.get("thresholds")
        or {"fdr_max": 0.05, "min_null_trials": 8, "min_planted_recall": 0.5},
    }
