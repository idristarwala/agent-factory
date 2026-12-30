#!/usr/bin/env python3
"""Offline domain 13-15 suite over synthetic fixtures and the shared harness."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from .adapters import grade_forecast, grade_inventory, grade_rca, read_csv
from .eoq import eoq, grade_eoq, reorder_point
from .forecast import baseline_forecast, choose_strategy, mase
from .generate import generate_v170_scenario, write_scenario
from .grade import grade_predictions, null_control_fdr
from .leakcheck import scan_agent_tree
from .oracle import detect_v170_patterns

ROOT = Path(__file__).resolve().parents[1]
FIXTURES = ROOT / "fixtures"


def _labels(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def run_domain13(work: Path) -> dict[str, Any]:
    planted = generate_v170_scenario(13, baseline_id="itsm-uci")
    write_scenario(planted, work / "d13")
    leaks = scan_agent_tree(work / "d13" / "agent")
    if leaks:
        raise RuntimeError("domain 13 leak: " + "; ".join(leaks))
    preds = detect_v170_patterns(work / "d13" / "agent")
    planted_report = grade_predictions(planted["labels"], preds)
    rca = _labels(FIXTURES / "ticketing" / "anomod" / "labels" / "ground_truth.json")
    rca_report = grade_rca(rca, rca.get("oracle_predictions") or [])
    dup = _labels(FIXTURES / "ticketing" / "duplicates" / "labels" / "ground_truth.json")
    dup_report = grade_rca(dup, dup.get("oracle_predictions") or [])
    skipped = []
    for dataset_id, reason in (
        ("aiops-2019", "restricted challenge terms; never commit"),
        ("aiops-2020", "non-commercial; never commit"),
        ("itsm-kaggle", "license unverified; login required"),
        ("ubuntu-dialogue", "corpus license unverified"),
        ("github-duplicates", "GitHub ToS; no redistribution grant"),
    ):
        skipped.append({"id": dataset_id, "status": "skipped", "reason": reason})
    return {
        "domain": 13,
        "pack": "incident-rca",
        "planted": planted_report,
        "rca": rca_report,
        "duplicates": dup_report,
        "skipped": skipped,
        "governance_mode": "autonomous",
    }


def run_domain14(work: Path) -> dict[str, Any]:
    planted = generate_v170_scenario(21, baseline_id="freshretailnet-50k")
    write_scenario(planted, work / "d14")
    leaks = scan_agent_tree(work / "d14" / "agent")
    if leaks:
        raise RuntimeError("domain 14 leak: " + "; ".join(leaks))
    inventory = grade_inventory(
        _labels(FIXTURES / "inventory" / "freshretail" / "labels" / "ground_truth.json"),
        _labels(FIXTURES / "inventory" / "freshretail" / "labels" / "ground_truth.json").get("oracle_predictions") or [],
    )
    prima = _labels(FIXTURES / "inventory" / "primaforja" / "labels" / "ground_truth.json")
    prima_report = grade_predictions(prima, prima.get("oracle_predictions") or [])
    qty = eoq(800, 50, 2)
    rop = reorder_point(6, 5, 16)
    eoq_report = grade_eoq(prima, [{"order_qty": qty, "reorder_point": rop, "mechanism": "supplier_lead_time_creep", "slice": {"item_id": "I1", "vendor_id": "V1"}}])
    skipped = [{"id": "primaforja", "status": "skipped", "reason": "CC-BY-NC-4.0 gated; synthetic fixture used"}]
    return {
        "domain": 14,
        "pack": "inventory-anomaly",
        "inventory": inventory,
        "primaforja": prima_report,
        "eoq": eoq_report,
        "eoq_qty": qty,
        "reorder_point": rop,
        "skipped": skipped,
        "agent_rows": len(read_csv(FIXTURES / "inventory" / "primaforja" / "agent" / "inventory.csv")),
    }


def run_domain15(work: Path) -> dict[str, Any]:
    planted = generate_v170_scenario(7, baseline_id="m5")
    write_scenario(planted, work / "d15")
    leaks = scan_agent_tree(work / "d15" / "agent")
    if leaks:
        raise RuntimeError("domain 15 leak: " + "; ".join(leaks))
    history = [10, 12, 11, 13, 12, 14, 10, 11, 12, 11, 13, 12, 14, 11]
    actual = [10, 12, 11]
    seasonal = baseline_forecast(history, 3, "seasonal_naive", period=7)
    croston_fc = baseline_forecast([0, 0, 4, 0, 0, 5, 0], 3, "croston")
    labels = _labels(FIXTURES / "forecasting" / "m5" / "labels" / "ground_truth.json")
    labels = dict(labels)
    labels["history"] = history
    labels["actual"] = actual
    labels["forecast"] = seasonal["forecast"]
    labels["wrmsse_levels"] = [{"weight": 1.0, "history": history, "actual": actual, "forecast": seasonal["forecast"]}]
    forecast_report = grade_forecast(labels, labels.get("oracle_predictions") or [])
    intermittent = choose_strategy([0, 0, 4, 0, 0, 5, 0, 0])
    skipped = [
        {"id": "gefcom2014", "status": "skipped", "reason": "no license grant; never commit"},
        {"id": "m5-uncertainty", "status": "skipped", "reason": "Kaggle login; license unverified"},
        {"id": "timeeval", "status": "skipped", "reason": "non-shareable collections skipped"},
    ]
    return {
        "domain": 15,
        "pack": "forecast-regime",
        "forecast": forecast_report,
        "mase_seasonal_naive": mase(actual, seasonal["forecast"], history, period=7),
        "croston": croston_fc,
        "strategy": intermittent,
        "skipped": skipped,
        "baseline_forecast_repeat": baseline_forecast(history, 3, "seasonal_naive", period=7) == seasonal,
    }


def run_suite(work: Path) -> dict[str, Any]:
    d13 = run_domain13(work)
    d14 = run_domain14(work)
    d15 = run_domain15(work)
    nulls = []
    for seed in (13, 21, 99):
        scenario = generate_v170_scenario(seed, null_control=True)
        write_scenario(scenario, work / f"null-{seed}")
        preds = detect_v170_patterns(work / f"null-{seed}" / "agent")
        nulls.append(grade_predictions(scenario["labels"], preds))
    fdr = null_control_fdr(nulls)
    if not fdr["passed"]:
        raise RuntimeError(f"domain suite FDR failed: {fdr}")
    return {"domain13": d13, "domain14": d14, "domain15": d15, "fdr": fdr, "offline": True, "llm_calls": 0}
