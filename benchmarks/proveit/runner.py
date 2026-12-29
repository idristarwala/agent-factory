"""Baseline runner for release sweeps and the offline smoke path."""

from __future__ import annotations

import hashlib
import json
import time
from typing import Any

from .baselines.anomaly import isolation_forest, stl_residuals
from .baselines.applicability import METHODS, is_applicable
from .baselines.forecasting import MissingDependency, ets_forecast, lightgbm_forecast, prophet_forecast, seasonal_naive
from .baselines.single_llm import enforce_live_policy, scripted_single_llm
from .baselines.slice_sql import slice_search
from .catalog import catalog
from .lift import compute_lift
from .metrics import mae, mape, pinball, smape

import sys
from pathlib import Path

_PHASE13 = Path(__file__).resolve().parents[1] / "phase13"
if str(_PHASE13) not in sys.path:
    sys.path.insert(0, str(_PHASE13))
from harness.bizvalue import fixture_payload, load_assumptions, score_report  # noqa: E402


def input_checksum(payload: Any) -> str:
    raw = json.dumps(payload, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()


def run_forecast_baselines(history: list[float], horizon: int, actual: list[float], *, full: bool = False) -> dict[str, Any]:
    methods = {
        "seasonal_naive": lambda: seasonal_naive(history, horizon),
        "ets": lambda: ets_forecast(history, horizon),
        "prophet": lambda: prophet_forecast(history, horizon, require_full=full),
        "lightgbm": lambda: lightgbm_forecast(history, horizon, require_full=full),
    }
    out = {}
    for name, fn in methods.items():
        started = time.perf_counter()
        try:
            pred = fn()
            status = "ok"
            error = None
        except MissingDependency as exc:
            pred = []
            status = "error"
            error = str(exc)
        latency = (time.perf_counter() - started) * 1000
        metrics = {}
        if pred:
            metrics = {"mae": mae(pred, actual), "mape": mape(pred, actual), "smape": smape(pred, actual), "pinball": pinball(pred, actual)}
        out[name] = {"status": status, "error": error, "metrics": metrics, "latency_ms": latency, "predictions": pred}
    return out


def run_anomaly_baselines(values: list[float], *, full: bool = False) -> dict[str, Any]:
    out = {}
    for name, fn in {
        "isolation_forest": lambda: isolation_forest(values, require_full=full),
        "stl_residuals": lambda: stl_residuals(values, require_full=full),
    }.items():
        started = time.perf_counter()
        try:
            flags = fn()
            status = "ok"
            error = None
        except MissingDependency as exc:
            flags = []
            status = "error"
            error = str(exc)
        out[name] = {"status": status, "error": error, "flags": flags, "latency_ms": (time.perf_counter() - started) * 1000}
    return out


def run_offline_suite(agent_scores: dict[str, float] | None = None) -> dict[str, Any]:
    history = [40 + (i % 24) * 0.2 for i in range(72)]
    actual = [40 + (i % 24) * 0.2 for i in range(72, 80)]
    checksum = input_checksum({"history": history, "horizon": 8})
    forecasts = run_forecast_baselines(history, 8, actual, full=False)
    anomalies = run_anomaly_baselines(history + [80.0], full=False)
    records = [{"store_id": "S1", "category": "dairy", "outcome": 1} for _ in range(24)]
    records += [{"store_id": "S2", "category": "grocery", "outcome": 0} for _ in range(24)]
    sql = slice_search(records, ["store_id", "category"])
    llm = scripted_single_llm([{"id": "c1", "scripted_answer": "ok"}])
    lifts = {}
    agent_scores = agent_scores or {"mae": 0.4, "accuracy": 0.9}
    for name, row in forecasts.items():
        if row["status"] != "ok":
            lifts[name] = {"status": "error", "error": row["error"]}
            continue
        base = row["metrics"]["mae"]
        lifts[name] = compute_lift("mae", False, agent_scores["mae"], base, [agent_scores["mae"]], [base])
    applicability = []
    for domain in catalog():
        for method in METHODS:
            applicability.append(
                {
                    "domain_id": domain["id"],
                    "method": method,
                    "status": "applicable" if is_applicable(domain["id"], method) else "not_applicable",
                }
            )
    return {
        "offline": True,
        "input_checksum": checksum,
        "grader": "benchmarks/phase13/harness/grade.py + internal/learning/score.go metrics",
        "forecasts": {k: {kk: vv for kk, vv in v.items() if kk != "predictions"} for k, v in forecasts.items()},
        "anomalies": {k: {kk: vv for kk, vv in v.items() if kk != "flags"} for k, v in anomalies.items()},
        "sql_findings": len(sql),
        "single_llm": llm,
        "lift": lifts,
        "applicability": applicability,
        "live_policy": "spend cap required; expensive models excluded by default",
        "business_value": score_retail_baselines(forecasts, actual),
    }


def score_retail_baselines(forecasts: dict[str, Any], actual: list[float]) -> dict[str, Any]:
    """Attach modeled retail dollars to each forecast baseline and a no-action reference."""
    cfg = load_assumptions(_PHASE13 / "costs" / "m5.json")
    reports = {}
    demand = float(sum(actual) / max(len(actual), 1))
    for name, row in forecasts.items():
        pred = row.get("predictions") or []
        forecast = float(sum(pred) / len(pred)) if pred else demand
        payload = fixture_payload("m5", "agent_factory")
        payload["method"] = name
        payload["periods"] = [{
            "id": "m5-offline",
            "demand": demand,
            "on_hand": max(demand - 2.0, 0.0),
            "available": max(demand - 2.0, 0.0),
            "forecast": forecast,
        }]
        payload["findings"] = [{"id": name, "confirmed": True, "correct": row.get("status") == "ok"}]
        reports[name] = score_report(payload, cfg)
    reports["no_action"] = score_report(fixture_payload("m5", "no_action"), cfg)
    reports["oracle"] = score_report(fixture_payload("m5", "oracle"), cfg)
    return {
        "dataset_id": "m5",
        "modeled": True,
        "label": "modeled results, not measured production savings",
        "methods": reports,
    }


def live_guard(spend_cap_usd: float | None, model: str, include_expensive: bool = False) -> float:
    return enforce_live_policy(spend_cap_usd, model, include_expensive)
