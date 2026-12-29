"""Baseline runner for release sweeps and the offline smoke path."""

from __future__ import annotations

import hashlib
import json
import os
import subprocess
import tempfile
import time
from typing import Any

from .baselines.anomaly import isolation_forest, stl_residuals
from .baselines.applicability import METHODS, is_applicable
from .baselines.forecasting import (
    MissingDependency,
    ets_forecast,
    holt_linear,
    lightgbm_available,
    lightgbm_forecast,
    prophet_available,
    prophet_forecast,
    seasonal_naive,
    seasonal_naive_24,
)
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


def _binary() -> str:
    env = os.environ.get("AGENT_FACTORY_BIN")
    candidates = []
    if env:
        candidates.extend([env, env + ".exe"])
    repo = Path(__file__).resolve().parents[2]
    candidates.extend([str(repo / "agent-factory"), str(repo / "agent-factory.exe")])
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
    raise RuntimeError("agent-factory binary is required so the scorecard can execute Agent Factory")


def run_forecast_baselines(history: list[float], horizon: int, actual: list[float], *, full: bool = False) -> dict[str, Any]:
    methods: dict[str, Any] = {
        "seasonal_naive": lambda: seasonal_naive(history, horizon),
        "ets": lambda: ets_forecast(history, horizon),
    }
    if full or prophet_available():
        methods["prophet"] = lambda: prophet_forecast(history, horizon, require_full=full)
    else:
        methods["holt_linear"] = lambda: holt_linear(history, horizon)
    if full or lightgbm_available():
        methods["lightgbm"] = lambda: lightgbm_forecast(history, horizon, require_full=full)
    else:
        methods["seasonal_naive_24"] = lambda: seasonal_naive_24(history, horizon)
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


def _forecast_cases(n: int = 56) -> list[dict[str, Any]]:
    cases = []
    for i in range(n):
        history = [40 + ((j + i) % 24) * 0.2 for j in range(72)]
        actual = 40 + ((72 + i) % 24) * 0.2
        cases.append({"id": f"offline-forecast-{i:02d}", "history": history, "actual": actual, "lag": history[-1]})
    return cases


def run_agent_factory_forecasts(cases: list[dict[str, Any]]) -> dict[str, Any]:
    binary = _binary()
    domain = Path(__file__).resolve().parent / "fixtures" / "offline-forecast"
    labeled = []
    for case in cases:
        labeled.append(
            {
                "id": case["id"],
                "item_id": case["id"],
                "expected": {"forecast": case["actual"]},
                "evidence": [
                    {
                        "name": "forecast",
                        "status": "present",
                        "value": case["lag"],
                        "source": "offline-lag",
                        "sensitivity": "internal",
                    }
                ],
            }
        )
    with tempfile.TemporaryDirectory() as tmp:
        cases_path = Path(tmp) / "cases.jsonl"
        cases_path.write_text("".join(json.dumps(row) + "\n" for row in labeled), encoding="utf-8")
        env = os.environ.copy()
        env["AGENT_FACTORY_DB"] = str(Path(tmp) / "eval.db")
        env["AGENT_FACTORY_PROVIDER"] = "offline"
        proc = subprocess.run(
            [binary, "eval", "--domain", str(domain), "--cases", str(cases_path)],
            cwd=tmp,
            capture_output=True,
            text=True,
            env=env,
        )
        if proc.returncode != 0:
            raise RuntimeError(f"agent-factory eval failed: {proc.stderr or proc.stdout}")
        text = proc.stdout.strip()
        start = text.find("{")
        if start < 0:
            raise RuntimeError("agent-factory eval produced no JSON")
        payload = json.loads(text[start:])
    rows = ((payload.get("scorecard") or {}).get("cases")) or []
    preds = []
    errors = []
    by_id = {str(row.get("id")): row for row in rows}
    for case in cases:
        row = by_id.get(case["id"]) or {}
        proposed = row.get("proposed")
        value = None
        if isinstance(proposed, dict):
            value = proposed.get("forecast")
        elif proposed is not None:
            value = proposed
        if value is None:
            raise RuntimeError(f"agent-factory eval omitted forecast for {case['id']}")
        pred = float(value)
        preds.append(pred)
        errors.append(abs(pred - float(case["actual"])))
    return {
        "invoked": True,
        "binary": binary,
        "provider": "offline",
        "n": len(preds),
        "predictions": preds,
        "errors": errors,
        "mae": sum(errors) / len(errors),
        "eval_run_id": payload.get("id"),
    }


def run_offline_suite(agent_scores: dict[str, float] | None = None) -> dict[str, Any]:
    if agent_scores:
        raise RuntimeError("hardcoded agent_scores are refused; the suite must execute agent-factory")
    cases = _forecast_cases(56)
    agent = run_agent_factory_forecasts(cases)
    checksum = input_checksum({"cases": [{"id": c["id"], "lag": c["lag"]} for c in cases], "horizon": 1})
    baseline_errors: dict[str, list[float]] = {}
    forecasts: dict[str, Any] = {}
    for case in cases:
        one = run_forecast_baselines(case["history"], 1, [case["actual"]], full=False)
        for name, row in one.items():
            forecasts.setdefault(name, {"status": row["status"], "error": row["error"], "metrics": {}, "latency_ms": 0.0, "predictions": []})
            if row["status"] != "ok":
                forecasts[name]["status"] = "error"
                forecasts[name]["error"] = row["error"]
                continue
            pred = float((row.get("predictions") or [0.0])[0])
            forecasts[name]["predictions"].append(pred)
            forecasts[name]["latency_ms"] += float(row.get("latency_ms") or 0.0)
            baseline_errors.setdefault(name, []).append(abs(pred - float(case["actual"])))
    for name, row in forecasts.items():
        errs = baseline_errors.get(name) or []
        if row["status"] == "ok" and errs:
            row["metrics"] = {"mae": sum(errs) / len(errs)}
    history = cases[0]["history"]
    actual = [cases[0]["actual"]]
    anomalies = run_anomaly_baselines(history + [80.0], full=False)
    records = [{"store_id": "S1", "category": "dairy", "outcome": 1} for _ in range(24)]
    records += [{"store_id": "S2", "category": "grocery", "outcome": 0} for _ in range(24)]
    sql = slice_search(records, ["store_id", "category"])
    llm = scripted_single_llm([{"id": "c1", "scripted_answer": "ok"}])
    lifts = {}
    agent_mae = float(agent["mae"])
    for name, row in forecasts.items():
        if row["status"] != "ok":
            lifts[name] = {"status": "error", "error": row["error"]}
            continue
        base = row["metrics"]["mae"]
        lifts[name] = compute_lift("mae", False, agent_mae, base, agent["errors"], baseline_errors[name])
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
    forecasts_for_value = {
        name: {"status": row["status"], "predictions": row.get("predictions") or []}
        for name, row in forecasts.items()
    }
    forecasts_for_value["agent_factory"] = {"status": "ok", "predictions": agent["predictions"]}
    actuals = [float(case["actual"]) for case in cases]
    return {
        "offline": True,
        "agent_factory_invoked": True,
        "provider": "offline",
        "agent_scores": {"mae": agent_mae, "n": agent["n"]},
        "agent_factory": {k: v for k, v in agent.items() if k != "predictions"},
        "input_checksum": checksum,
        "grader": "agent-factory eval + benchmarks/phase13/harness/grade.py + internal/learning/score.go metrics",
        "forecasts": {k: {kk: vv for kk, vv in v.items() if kk != "predictions"} for k, v in forecasts.items()},
        "anomalies": {k: {kk: vv for kk, vv in v.items() if kk != "flags"} for k, v in anomalies.items()},
        "sql_findings": len(sql),
        "single_llm": llm,
        "lift": lifts,
        "applicability": applicability,
        "live_policy": "spend cap required; expensive models excluded by default",
        "business_value": score_retail_baselines(forecasts_for_value, actuals),
        "paired_n": agent["n"],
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
