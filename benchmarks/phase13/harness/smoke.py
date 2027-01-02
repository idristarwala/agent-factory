#!/usr/bin/env python3
"""Offline Phase 13 smoke test: planted recovery, null control, fixture graders."""

from __future__ import annotations

import json
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))

from harness.adapters import (  # noqa: E402
    align_modalities,
    cancellation_stats,
    cutoff_filter,
    grade_forecast,
    grade_inventory,
    grade_rca,
    itsm_patterns,
    leakage_guard,
    read_csv,
)
from harness.generate import generate_scenario, generate_v170_scenario, write_scenario  # noqa: E402
from harness.grade import grade_predictions, load_labels, null_control_fdr  # noqa: E402
from harness.leakcheck import scan_agent_tree  # noqa: E402
from harness.lock import build_lock  # noqa: E402
from harness.oracle import detect_patterns, detect_v170_patterns, write_predictions  # noqa: E402
from harness.path_metrics import report as path_report  # noqa: E402
from harness.suite_v170 import run_suite  # noqa: E402
from harness.bizvalue import RETAIL_IDS, fixture_payload, load_assumptions, score_report, to_csv, validate_manifest  # noqa: E402
from harness.public import local_status_record, run_tau_mock, vus_roc  # noqa: E402

FIXTURES = ROOT / "fixtures"


def _fail(message: str) -> None:
    raise SystemExit(message)


def run_planted(seed: int, n_patterns: int, work: Path) -> dict:
    scenario = generate_scenario(seed, n_patterns=n_patterns)
    write_scenario(scenario, work)
    leaks = scan_agent_tree(work / "agent")
    if leaks:
        _fail("ground-truth leak: " + "; ".join(leaks))
    preds = detect_patterns(work / "agent")
    report = grade_predictions(scenario["labels"], preds)
    if not report["passed"]:
        _fail(f"oracle failed planted seed={seed}: {json.dumps(report)}")
    return report


def run_null(seed: int, work: Path) -> dict:
    scenario = generate_scenario(seed, null_control=True)
    write_scenario(scenario, work)
    preds = detect_patterns(work / "agent")
    report = grade_predictions(scenario["labels"], preds)
    if preds or not report["passed"] or report["false_discoveries"]:
        _fail(f"null control seed={seed} produced patterns: {preds} {report}")
    return report


def run_committed_fixture() -> dict:
    planted = FIXTURES / "planted-seed-13"
    null = FIXTURES / "null-seed-13"
    if not (planted / "agent" / "sales.csv").exists():
        _fail("missing committed planted fixture")
    labels = load_labels(planted / "labels" / "ground_truth.json")
    preds = detect_patterns(planted / "agent")
    planted_report = grade_predictions(labels, preds)
    if not planted_report["passed"]:
        _fail(f"committed planted fixture failed: {planted_report}")
    leaks = scan_agent_tree(planted / "agent")
    if leaks:
        _fail("committed fixture leak: " + "; ".join(leaks))
    null_labels = load_labels(null / "labels" / "ground_truth.json")
    null_preds = detect_patterns(null / "agent")
    null_report = grade_predictions(null_labels, null_preds)
    if null_preds or not null_report["passed"]:
        _fail(f"committed null fixture failed: {null_preds} {null_report}")
    return {"planted": planted_report, "null": null_report}


def run_dataset_fixtures() -> dict:
    reports = {}
    rca_dir = FIXTURES / "ticketing"
    logs = read_csv(rca_dir / "anomod" / "agent" / "logs.csv")
    metrics = read_csv(rca_dir / "anomod" / "agent" / "metrics.csv")
    traces = read_csv(rca_dir / "anomod" / "agent" / "traces.csv")
    aligned = align_modalities(logs, metrics, traces)
    if not aligned:
        _fail("AnoMod fixture alignment produced no rows")
    labels = json.loads((rca_dir / "anomod" / "labels" / "ground_truth.json").read_text(encoding="utf-8"))
    cutoff = labels["evaluation_cutoff"]
    visible_logs = cutoff_filter(logs, cutoff)
    if len(visible_logs) >= len(logs) and any(True for _ in logs):
        # cutoff must hide at least the post-cutoff rows when they exist
        if any((row.get("ts") or "") > cutoff for row in logs):
            _fail("AnoMod cutoff leaked future logs")
    oracle_pred = labels.get("oracle_predictions") or []
    reports["anomod"] = grade_rca(labels, oracle_pred)
    if reports["anomod"]["joint_hits"] < 1:
        _fail("AnoMod oracle RCA missed the root-cause service")

    itsm = read_csv(rca_dir / "itsm" / "agent" / "events.csv")
    itsm_labels = json.loads((rca_dir / "itsm" / "labels" / "ground_truth.json").read_text(encoding="utf-8"))
    found = itsm_patterns(itsm)
    if not found["ping_pong"] or not found["sla_breaches"] or not found["recurring"]:
        _fail(f"ITSM fixture missed process patterns: {found}")
    reports["itsm"] = grade_rca(itsm_labels, itsm_labels.get("oracle_predictions") or [])

    dup_labels = json.loads((rca_dir / "duplicates" / "labels" / "ground_truth.json").read_text(encoding="utf-8"))
    reports["duplicates"] = grade_rca(dup_labels, dup_labels.get("oracle_predictions") or [])
    if reports["duplicates"]["duplicate_recall"] < 1:
        _fail("duplicate fixture recall < 1 for oracle clusters")

    inv = FIXTURES / "inventory"
    fr_labels = json.loads((inv / "freshretail" / "labels" / "ground_truth.json").read_text(encoding="utf-8"))
    reports["freshretail"] = grade_inventory(fr_labels, fr_labels.get("oracle_predictions") or [])
    retail_rows = read_csv(inv / "online-retail" / "agent" / "invoices.csv")
    stats = cancellation_stats(retail_rows)
    if not stats["cancellations"] or not stats["anomalous_orders"]:
        _fail(f"Online Retail fixture missed cancellations/anomalies: {stats}")
    seasonal = [r for r in retail_rows if r.get("seasonal_return") == "1"]
    if seasonal and any(r.get("InvoiceNo", "").startswith("C") is False and float(r.get("Quantity") or 0) > 0 for r in seasonal):
        pass
    reports["online_retail"] = stats

    fc = FIXTURES / "forecasting"
    m5_labels = json.loads((fc / "m5" / "labels" / "ground_truth.json").read_text(encoding="utf-8"))
    reports["m5"] = grade_forecast(m5_labels, m5_labels.get("oracle_predictions") or [])
    history = read_csv(fc / "gefcom" / "agent" / "load.csv")
    future = read_csv(fc / "gefcom" / "heldout" / "load.csv")
    origin = json.loads((fc / "gefcom" / "labels" / "ground_truth.json").read_text(encoding="utf-8"))["forecast_origin"]
    visible = leakage_guard(history, future, origin)
    if any(row["ts"] > origin for row in visible):
        _fail("GEFCom leakage guard exposed future targets")
    mutated_future = [dict(row, load=str(float(row["load"]) + 999)) for row in future]
    visible_after = leakage_guard(history, mutated_future, origin)
    if visible_after != visible:
        _fail("future mutation changed earlier agent inputs")
    reports["gefcom_leakage"] = {"visible_rows": len(visible), "origin": origin}
    return reports


def main() -> int:
    with tempfile.TemporaryDirectory() as tmp:
        tmp_path = Path(tmp)
        planted = run_planted(13, 5, tmp_path / "planted")
        overlap = run_planted(21, 4, tmp_path / "overlap")
        three = run_planted(7, 3, tmp_path / "three")
        null_a = run_null(13, tmp_path / "null-a")
        null_b = run_null(99, tmp_path / "null-b")
        committed = run_committed_fixture()
        datasets = run_dataset_fixtures()
        # Determinism: same seed reproduces checksums.
        a = generate_scenario(13)
        b = generate_scenario(13)
        if a["baseline_checksum"] != b["baseline_checksum"] or a["labels"] != b["labels"]:
            _fail("generator is not deterministic")
        write_predictions(FIXTURES / "planted-seed-13" / "agent", tmp_path / "oracle.jsonl")
        validate_manifest(REPO)
        reports = []
        for dataset_id in RETAIL_IDS:
            cfg_path = {
                "freshretailnet-50k": ROOT / "costs" / "freshretailnet-50k.json",
                "sapibench": ROOT / "costs" / "sapibench.json",
                "dataco": ROOT / "costs" / "dataco.json",
                "online-retail-ii": ROOT / "costs" / "online-retail-ii.json",
                "m5": ROOT / "costs" / "m5.json",
                "planted": ROOT / "costs" / "planted.json",
                "null": ROOT / "costs" / "null.json",
                "phase1-retail": ROOT / "costs" / "phase1-retail.json",
                "phase3-freshretail": ROOT / "costs" / "phase3-freshretail.json",
                "phase6-tau-retail": ROOT / "costs" / "phase6-tau-retail.json",
                "phase10-lia": ROOT / "costs" / "phase10-lia.json",
            }[dataset_id]
            cfg = load_assumptions(cfg_path)
            for method in ("agent_factory", "baseline", "oracle", "no_action"):
                reports.append(score_report(fixture_payload(dataset_id, method), cfg))
        csv_text = to_csv(reports)
        if csv_text != to_csv(reports):
            _fail("business-value CSV is not deterministic")
        tau = run_tau_mock(2)
        if tau["pass_hat_k"] < 1:
            _fail(f"tau mock failed: {tau}")
        vus = vus_roc([0.1, 0.9, 0.2], [0, 1, 0], 1)
        if vus <= 0:
            _fail("VUS-ROC fixture failed")
        public_status = [local_status_record(name, True) for name in ("tsb-ad", "m5-style", "tau-bench")]
        v170 = generate_v170_scenario(13, n_patterns=5)
        write_scenario(v170, tmp_path / "v170")
        leaks = scan_agent_tree(tmp_path / "v170" / "agent")
        if leaks:
            _fail("v1.7.0 ground-truth leak: " + "; ".join(leaks))
        if (tmp_path / "v170" / "agent" / "manifest.json").exists():
            _fail("ground-truth manifest leaked into agent tree")
        required = {"phantom_inventory", "supplier_lead_time_creep", "ticket_burst_pos_version", "seasonality_break"}
        got = {p["mechanism"] for p in v170["labels"]["patterns"]}
        if not required <= got:
            _fail(f"v1.7.0 scenario missing required modes: {got}")
        v170_preds = detect_v170_patterns(tmp_path / "v170" / "agent")
        v170_report = grade_predictions(v170["labels"], v170_preds)
        if v170_report["joint_hits"] < 4:
            _fail(f"v1.7.0 oracle missed required patterns: {v170_report}")
        v170_null = generate_v170_scenario(21, null_control=True)
        write_scenario(v170_null, tmp_path / "v170-null")
        null_preds = detect_v170_patterns(tmp_path / "v170-null" / "agent")
        structured = generate_v170_scenario(8, null_control=True, structured_null=True)
        write_scenario(structured, tmp_path / "v170-structured")
        structured_preds = detect_v170_patterns(tmp_path / "v170-structured" / "agent")
        fdr = null_control_fdr(
            [
                grade_predictions(v170_null["labels"], null_preds),
                grade_predictions(structured["labels"], structured_preds),
            ]
        )
        if not fdr["passed"] or null_preds or structured_preds:
            _fail(f"v1.7.0 null FDR gate failed: {fdr} {null_preds} {structured_preds}")
        again = generate_v170_scenario(13, n_patterns=5)
        if again["baseline_checksum"] != v170["baseline_checksum"] or again["labels"] != v170["labels"]:
            _fail("v1.7.0 generator is not deterministic")
        restricted = generate_v170_scenario(13, baseline_id="primaforja")
        if not restricted["labels"].get("skipped"):
            _fail("restricted baseline must skip cache miss and stay uncommitted")
        evaluator_hash = build_lock()["hash"]
        domain_suite = run_suite(tmp_path / "domains")
        paths = path_report()
        if paths.get("engine_ran") and not paths.get("detector_baseline_ran"):
            _fail("offline path metrics have no detector baseline to compare with")
        if paths.get("engine_ran") and (paths.get("null") or {}).get("confirmed"):
            _fail(f"offline path metrics confirmed a null pattern: {paths['null']}")
    summary = {
        "phase": 13,
        "offline": True,
        "llm_calls": 0,
        "network": False,
        "planted_seed_13": planted,
        "overlap_seed_21": overlap,
        "three_seed_7": three,
        "null_seed_13": null_a,
        "null_seed_99": null_b,
        "committed_fixture": committed,
        "dataset_fixtures": {k: (v if isinstance(v, dict) else {"ok": True}) for k, v in datasets.items()},
        "business_value_rows": len(reports),
        "tau_mock": tau,
        "public_status": public_status,
        "passed": True,
        "v170_joint_hits": v170_report["joint_hits"],
        "v170_fdr": fdr,
        "evaluator_hash": evaluator_hash,
        "path_metrics": paths.get("by_path"),
        "finding_sources": paths.get("by_source"),
        "domain_suite": {
            "domain13_joint_hits": domain_suite["domain13"]["planted"]["joint_hits"],
            "domain14_eoq": domain_suite["domain14"]["eoq"]["passed"],
            "domain15_mase": domain_suite["domain15"]["mase_seasonal_naive"],
        },
    }
    out = REPO / "eval-results"
    out.mkdir(exist_ok=True)
    (out / "phase13-smoke.json").write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print("phase13 offline smoke passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
