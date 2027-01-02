"""Baseline runner for release sweeps and the offline smoke path."""

from __future__ import annotations

import hashlib
import json
import math
import os
import random
import time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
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
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from integrity.seal import Seal  # noqa: E402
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


FORECAST_HORIZON = 6
FORECAST_HISTORY = 24 * 8
FORECAST_CASES_PER_SHAPE = 10
FORECAST_SHAPES = ("daily_cycle", "rising_cycle", "level_shift", "drift", "steady", "intermittent")


def _hourly_series(shape: str, rng: random.Random, length: int) -> list[float]:
    """One hourly series. Level, size, phase, and noise are drawn for each series."""
    level = rng.uniform(30, 120)
    size = level * rng.uniform(0.15, 0.4)
    phase = rng.uniform(0, 24)
    noise = level * rng.uniform(0.02, 0.06)
    slope = level * rng.uniform(0.0015, 0.004) * rng.choice((-0.5, 1))
    jump = level * rng.uniform(0.2, 0.5) * rng.choice((-1, 1))
    jump_at = rng.randrange(length // 3, 3 * length // 4)
    demand_rate = rng.uniform(0.15, 0.4)
    walk = level
    out = []
    for hour in range(length):
        cycle = size * math.sin(2 * math.pi * (hour + phase) / 24)
        walk += rng.gauss(0, noise)
        value = {
            "daily_cycle": level + cycle,
            "rising_cycle": level + cycle + slope * hour,
            "level_shift": level + (jump if hour >= jump_at else 0.0),
            "drift": walk,
            "steady": level,
            "intermittent": rng.uniform(2, 9) if rng.random() < demand_rate else 0.0,
        }[shape]
        if shape not in ("drift", "intermittent"):
            value += rng.gauss(0, noise)
        out.append(round(max(0.0, value), 4))
    return out


def forecast_cases() -> list[dict[str, Any]]:
    """Independent series. Each has its own seed, so paired intervals resample real variety."""
    cases = []
    for index, shape in enumerate(FORECAST_SHAPES):
        for offset in range(FORECAST_CASES_PER_SHAPE):
            seed = 3000 + index * 100 + offset
            series = _hourly_series(shape, random.Random(seed), FORECAST_HISTORY + FORECAST_HORIZON)
            cases.append({"id": f"{shape}-{seed}", "shape": shape, "seed": seed, "history": series[:FORECAST_HISTORY], "actual": series[FORECAST_HISTORY:]})
    return cases


def run_agent_factory_forecasts(cases: list[dict[str, Any]]) -> dict[str, Any]:
    """Forecast each history with the engine's own forecasting tool. The actual values never leave this process."""
    binary = _binary()

    def one(case: dict[str, Any]) -> tuple[list[float], str]:
        proc = seal.run(
            ["forecast", "--tool", "forecast_series", "--input", "{input.json}"],
            {"input.json": {"values": case["history"], "horizon": len(case["actual"]), "model": "auto"}},
        )
        if proc.returncode != 0:
            raise RuntimeError(f"agent-factory forecast failed for {case['id']}: {proc.stderr or proc.stdout}")
        payload = json.loads(proc.stdout)
        point = [float(value) for value in payload.get("point") or []]
        if len(point) != len(case["actual"]):
            raise RuntimeError(f"agent-factory forecast omitted values for {case['id']}")
        return point, str(payload.get("selected") or "")

    with Seal(binary) as seal:
        # The values that came next, as they would look in a file. A run of equal values, such as zeros, identifies nothing.
        seal.hold({case["id"]: case["actual"] for case in cases}, values=[json.dumps(case["actual"])[1:-1] for case in cases if len(set(case["actual"])) > 1])
        with ThreadPoolExecutor(max_workers=os.cpu_count() or 1) as pool:
            results = list(pool.map(one, cases))
        integrity = seal.audit()
    preds = [point for point, _ in results]
    errors = [mae(point, case["actual"]) for point, case in zip(preds, cases)]
    return {
        "invoked": True,
        "binary": binary,
        "provider": "forecast_series",
        "n": len(preds),
        "integrity": integrity,
        "predictions": preds,
        "models": dict(sorted(Counter(model for _, model in results).items())),
        "errors": errors,
        "mae": sum(errors) / len(errors),
    }


def run_offline_suite(agent_scores: dict[str, float] | None = None) -> dict[str, Any]:
    if agent_scores:
        raise RuntimeError("hardcoded agent_scores are refused; the suite must execute agent-factory")
    cases = forecast_cases()
    agent = run_agent_factory_forecasts(cases)
    checksum = input_checksum({"cases": [{"id": c["id"], "history": c["history"], "actual": c["actual"]} for c in cases], "horizon": FORECAST_HORIZON})
    baseline_errors: dict[str, list[float]] = {}
    forecasts: dict[str, Any] = {}
    for case in cases:
        one = run_forecast_baselines(case["history"], FORECAST_HORIZON, case["actual"], full=False)
        for name, row in one.items():
            forecasts.setdefault(name, {"status": row["status"], "error": row["error"], "metrics": {}, "latency_ms": 0.0, "predictions": []})
            if row["status"] != "ok":
                forecasts[name]["status"] = "error"
                forecasts[name]["error"] = row["error"]
                continue
            forecasts[name]["predictions"].append(row["predictions"])
            forecasts[name]["latency_ms"] += float(row.get("latency_ms") or 0.0)
            baseline_errors.setdefault(name, []).append(row["metrics"]["mae"])
    for name, row in forecasts.items():
        errs = baseline_errors.get(name) or []
        if row["status"] == "ok" and errs:
            row["metrics"] = {"mae": sum(errs) / len(errs)}
    history = cases[0]["history"]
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
    for row in forecasts_for_value.values():
        row["predictions"] = [point[0] for point in row["predictions"]]
    actuals = [float(case["actual"][0]) for case in cases]
    return {
        "offline": True,
        "agent_factory_invoked": True,
        "provider": agent["provider"],
        "agent_scores": {"mae": agent_mae, "n": agent["n"]},
        "agent_factory": {k: v for k, v in agent.items() if k != "predictions"},
        "input_checksum": checksum,
        "grader": "agent-factory forecast + benchmarks/phase13/harness/grade.py + internal/learning/score.go metrics",
        "forecasts": {k: {kk: vv for kk, vv in v.items() if kk != "predictions"} for k, v in forecasts.items()},
        "anomalies": {k: {kk: vv for kk, vv in v.items() if kk != "flags"} for k, v in anomalies.items()},
        "sql_findings": len(sql),
        "single_llm": llm,
        "lift": lifts,
        "applicability": applicability,
        "live_policy": "spend cap required; expensive models excluded by default",
        "business_value": score_retail_baselines(forecasts_for_value, actuals),
        "paired_n": agent["n"],
        "integrity": agent["integrity"],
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
