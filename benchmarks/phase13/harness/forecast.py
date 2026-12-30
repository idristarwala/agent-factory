"""Deterministic forecast baselines and accuracy metrics for domain 15."""

from __future__ import annotations

from typing import Any


def seasonal_naive(history: list[float], horizon: int, period: int = 7) -> list[float]:
    if horizon <= 0:
        return []
    if not history:
        return [0.0] * horizon
    period = max(1, int(period))
    out = []
    for step in range(horizon):
        idx = len(history) - period + (step % period)
        if idx < 0:
            idx = len(history) - 1
        out.append(float(history[idx]))
    return out


def croston(history: list[float], horizon: int, alpha: float = 0.1) -> list[float]:
    """Croston/SBA forecast with parameters taken only from training history."""
    if horizon <= 0:
        return []
    demand = 0.0
    interval = 1.0
    gap = 0
    seen = False
    for value in history:
        gap += 1
        if value > 0:
            if not seen:
                demand = float(value)
                interval = float(gap)
                seen = True
            else:
                demand = demand + alpha * (float(value) - demand)
                interval = interval + alpha * (float(gap) - interval)
            gap = 0
    if not seen or interval <= 0:
        level = 0.0
    else:
        level = (1.0 - alpha / 2.0) * (demand / interval)
    return [round(level, 6)] * horizon


def ets_seasonal(history: list[float], horizon: int, period: int = 7, alpha: float = 0.3) -> list[float]:
    if not history:
        return [0.0] * max(0, horizon)
    period = max(1, int(period))
    level = float(history[0])
    season = [0.0] * period
    for i, value in enumerate(history):
        season[i % period] += float(value)
    counts = [0] * period
    for i in range(len(history)):
        counts[i % period] += 1
    season = [season[i] / counts[i] - (sum(history) / len(history)) for i in range(period)]
    for value in history:
        level = alpha * float(value) + (1.0 - alpha) * level
    out = []
    for step in range(horizon):
        out.append(round(level + season[(len(history) + step) % period], 6))
    return out


def baseline_forecast(history: list[float], horizon: int, strategy: str = "seasonal_naive", period: int = 7) -> dict[str, Any]:
    strategy = str(strategy or "seasonal_naive")
    if strategy == "croston":
        values = croston(history, horizon)
    elif strategy in {"ets", "seasonal_ets"}:
        values = ets_seasonal(history, horizon, period=period)
    else:
        strategy = "seasonal_naive"
        values = seasonal_naive(history, horizon, period=period)
    return {"strategy": strategy, "horizon": horizon, "forecast": values, "period": period}


def mase(actual: list[float], forecast: list[float], history: list[float], period: int = 1) -> float:
    if not actual or len(actual) != len(forecast):
        return float("inf")
    period = max(1, int(period))
    if len(history) <= period:
        scale = 1.0
    else:
        diffs = [abs(history[i] - history[i - period]) for i in range(period, len(history))]
        scale = sum(diffs) / len(diffs) if diffs else 1.0
    if scale == 0:
        scale = 1.0
    err = sum(abs(a - f) for a, f in zip(actual, forecast)) / len(actual)
    return round(err / scale, 6)


def wrmsse(levels: list[dict[str, Any]]) -> float:
    """Simplified WRMSSE: weighted RMSE scaled by in-sample naive error."""
    if not levels:
        return float("inf")
    total_w = 0.0
    acc = 0.0
    for row in levels:
        weight = float(row.get("weight") or 1.0)
        actual = [float(x) for x in row.get("actual") or []]
        forecast = [float(x) for x in row.get("forecast") or []]
        history = [float(x) for x in row.get("history") or []]
        if not actual or len(actual) != len(forecast):
            continue
        mse = sum((a - f) ** 2 for a, f in zip(actual, forecast)) / len(actual)
        if len(history) >= 2:
            naive = sum((history[i] - history[i - 1]) ** 2 for i in range(1, len(history))) / (len(history) - 1)
        else:
            naive = 1.0
        if naive <= 0:
            naive = 1.0
        acc += weight * ((mse / naive) ** 0.5)
        total_w += weight
    if total_w <= 0:
        return float("inf")
    return round(acc / total_w, 6)


def choose_strategy(history: list[float]) -> str:
    if not history:
        return "seasonal_naive"
    zeros = sum(1 for v in history if float(v) == 0)
    if zeros / len(history) >= 0.4:
        return "croston"
    return "seasonal_naive"
