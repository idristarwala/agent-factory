"""Forecast backends. Real libraries are used only when installed.

A missing optional library never silently becomes statsforecast, LightGBM,
Chronos, or TimesFM. Stdlib fallbacks are labeled python-stdlib-fallback.
"""

from __future__ import annotations

import os
from typing import Any, Sequence


class MissingBackend(RuntimeError):
    pass


def _floats(values: Sequence[Any]) -> list[float]:
    out = []
    for item in values:
        if isinstance(item, dict):
            out.append(float(item.get("value", item.get("y", 0.0))))
        else:
            out.append(float(item))
    return out


def seasonal_naive(history: Sequence[float], horizon: int, period: int) -> list[float]:
    if not history:
        return [0.0] * horizon
    period = max(1, period)
    out = []
    for step in range(horizon):
        idx = len(history) - period + (step % period)
        if idx < 0:
            idx = len(history) - 1
        out.append(float(history[idx]))
    return out


def holt_winters(history: Sequence[float], horizon: int, period: int) -> list[float]:
    values = [float(v) for v in history]
    n = len(values)
    if n == 0:
        return [0.0] * horizon
    if period < 2 or n < period * 2:
        return holt_linear(values, horizon)
    alpha, beta, gamma = 0.3, 0.05, 0.2
    avg = sum(values[:period]) / period
    season = [values[i] - avg for i in range(period)]
    level = avg
    trend = ((sum(values[period : min(n, period * 2)]) / max(1, min(n, period * 2) - period)) - avg) / period
    for i, y in enumerate(values):
        s = season[i % period]
        prev = level
        level = alpha * (y - s) + (1 - alpha) * (level + trend)
        trend = beta * (level - prev) + (1 - beta) * trend
        season[i % period] = gamma * (y - level) + (1 - gamma) * s
    return [level + (h + 1) * trend + season[(n + h) % period] for h in range(horizon)]


def holt_linear(history: Sequence[float], horizon: int) -> list[float]:
    if not history:
        return [0.0] * horizon
    alpha, beta = 0.4, 0.2
    level = float(history[0])
    trend = float(history[1] - history[0]) if len(history) > 1 else 0.0
    for value in history[1:]:
        prev = level
        level = alpha * float(value) + (1 - alpha) * (level + trend)
        trend = beta * (level - prev) + (1 - beta) * trend
    return [level + (step + 1) * trend for step in range(horizon)]


def detect_period(values: Sequence[float]) -> int:
    n = len(values)
    if n < 8:
        return 1
    mean = sum(values) / n
    denom = sum((v - mean) ** 2 for v in values) or 1.0
    best_lag, best = 1, -1.0
    for lag in range(2, min(60, n // 2) + 1):
        num = sum((values[i] - mean) * (values[i - lag] - mean) for i in range(lag, n))
        acf = num / denom
        if acf > best:
            best, best_lag = acf, lag
    return best_lag if best >= 0.2 else 1


def statsforecast_available() -> bool:
    try:
        import statsforecast  # noqa: F401
    except Exception:
        return False
    return True


def lightgbm_available() -> bool:
    try:
        import lightgbm  # noqa: F401
        import numpy  # noqa: F401
    except Exception:
        return False
    return True


def chronos_available() -> bool:
    try:
        import chronos  # noqa: F401
        import torch  # noqa: F401
    except Exception:
        return False
    return True


def _mae(actual: Sequence[float], pred: Sequence[float]) -> float:
    n = min(len(actual), len(pred))
    if n == 0:
        return float("inf")
    return sum(abs(actual[i] - pred[i]) for i in range(n)) / n


def _naive(history: Sequence[float], horizon: int) -> list[float]:
    return seasonal_naive(history, horizon, 1)


def impute_stockouts(sales: Sequence[float], inventory: Sequence[float] | None) -> list[float]:
    """Fill zero-sales, zero-inventory periods from nearby in-stock demand."""
    sales = [float(v) for v in sales]
    if inventory is None or len(inventory) != len(sales):
        return sales
    inventory = [float(v) for v in inventory]
    flags = [sales[i] == 0 and inventory[i] <= 0 for i in range(len(sales))]
    imputed = list(sales)
    in_window = False
    start = 0
    for i, censored in enumerate(flags):
        if censored and not in_window:
            in_window = True
            start = i
        if in_window and (not censored or i == len(sales) - 1):
            end = i if censored and i == len(sales) - 1 else i - 1
            if end >= start:
                fill = _neighbor_demand(sales, flags, start, end)
                for j in range(start, end + 1):
                    imputed[j] = fill
            in_window = False
    return imputed


def _neighbor_demand(sales: Sequence[float], censored: Sequence[bool], start: int, end: int) -> float:
    vals: list[float] = []
    i = start - 1
    while i >= 0 and len(vals) < 4:
        if not censored[i]:
            vals.append(float(sales[i]))
        i -= 1
    i = end + 1
    while i < len(sales) and len(vals) < 8:
        if not censored[i]:
            vals.append(float(sales[i]))
        i += 1
    if not vals:
        return 0.0
    return max(0.0, sum(vals) / len(vals))


def _inventory_arg(args: dict[str, Any], n: int) -> list[float] | None:
    raw = args.get("inventory")
    if raw is None:
        return None
    inventory = _floats(raw)
    if not inventory:
        return None
    # Same length: one reading per period. One extra reading: a level at each
    # end of the period, so period i uses the opening level.
    if len(inventory) == n:
        return inventory
    if len(inventory) == n + 1:
        return inventory[:n]
    raise ValueError(
        f"inventory has {len(inventory)} values and the series has {n}; "
        "expected one stock level per period, or one more stock level than flows"
    )


def _observed_holdout(
    actual: Sequence[float],
    pred: Sequence[float],
    sales: Sequence[float],
    stock: Sequence[float] | None,
    start: int,
) -> tuple[list[float], list[float]]:
    scored_actual: list[float] = []
    scored_pred: list[float] = []
    for i, value in enumerate(actual):
        if stock is not None and sales[start + i] == 0 and stock[start + i] <= 0:
            continue
        scored_actual.append(float(value))
        scored_pred.append(float(pred[i]))
    return scored_actual, scored_pred


def _fold_train(history: Sequence[float], inventory: Sequence[float] | None, end: int) -> list[float]:
    train = [float(v) for v in history[:end]]
    if inventory is None:
        return train
    return impute_stockouts(train, inventory[:end])


def choose_auto_model(
    history: Sequence[float],
    horizon: int,
    period: int,
    inventory: Sequence[float] | None = None,
) -> dict[str, Any]:
    """Pick a stdlib model by rolling-origin MAE on the series itself."""
    history = [float(v) for v in history]
    horizon = max(1, horizon)
    # period <= 0 means the caller omitted it. Detect from each training fold only.
    min_train = max(6, horizon + 2)
    origins = []
    for offset in range(3):
        end = len(history) - horizon - offset * horizon
        if end < min_train or end + horizon > len(history):
            break
        origins.append(end)
    scored = []
    for end in origins:
        actual = history[end : end + horizon]
        kept, _ = _observed_holdout(actual, actual, history, inventory, end)
        if kept:
            scored.append(end)
    if len(scored) < 2:
        return {
            "model": "naive",
            "reason": f"series of {len(history)} points is too short for a reliable backtest at horizon {horizon}; repeating the last value",
            "scores": {},
            "folds": len(scored),
        }
    candidates = {
        "naive": lambda train, h, p: _naive(train, h),
        "seasonal_naive": seasonal_naive,
        "holt_winters": holt_winters,
    }
    weighted = {name: 0.0 for name in candidates}
    weight_sum = 0.0
    for index, end in enumerate(scored):
        weight = float(len(scored) - index)
        weight_sum += weight
        train = _fold_train(history, inventory, end)
        actual = history[end : end + horizon]
        fold_period = period or detect_period(train)
        for name, fn in candidates.items():
            # Score the same unclipped forecasts the stdlib path returns.
            pred = list(fn(train, horizon, fold_period))
            scored_actual, scored_pred = _observed_holdout(actual, pred, history, inventory, end)
            weighted[name] += weight * _mae(scored_actual, scored_pred)
    scores = {name: round(weighted[name] / weight_sum, 6) for name in candidates}
    best = min(candidates, key=lambda name: (scores[name], name != "naive", name))
    return {
        "model": best,
        "reason": (
            f"lowest recency-weighted rolling-origin MAE {scores[best]:.4f} across {len(scored)} folds; "
            f"holt_winters scored {scores['holt_winters']:.4f}"
        ),
        "scores": scores,
        "folds": len(scored),
    }


def forecast_series(args: dict[str, Any]) -> dict[str, Any]:
    observed = _floats(args.get("values") or args.get("history") or [])
    inventory = _inventory_arg(args, len(observed))
    history = impute_stockouts(observed, inventory)
    horizon = int(args.get("horizon") or 8)
    requested_period = int(args.get("period") or 0)
    period = requested_period or detect_period(history)
    backend = str(args.get("backend") or os.environ.get("AGENT_FACTORY_FORECAST_BACKEND") or "auto")
    model = str(args.get("model") or "auto")
    if backend in {"statsforecast", "auto"} and statsforecast_available() and backend != "go-fallback":
        return _statsforecast(observed, history, inventory, horizon, requested_period, model)
    if backend == "statsforecast":
        raise MissingBackend("statsforecast is required; refusing to present a fallback as statsforecast")
    requested = model
    choice = None
    if model in {"", "auto"}:
        choice = choose_auto_model(observed, horizon, requested_period, inventory)
        model = str(choice["model"])
    if model in {"holt_winters", "autoets", "ets"}:
        point = holt_winters(history, horizon, period)
        label = "holt_winters"
    elif model == "naive":
        point = _naive(history, horizon)
        label = "naive"
    else:
        point = seasonal_naive(history, horizon, period)
        label = "seasonal_naive"
    result = {
        "engine": "python-stdlib-fallback",
        "model": "python-stdlib-fallback-" + label,
        "fallback": True,
        "fallback_note": "statsforecast is not installed; this is not AutoETS/AutoARIMA/Theta/MSTL",
        "point": point,
        "period": period,
        "horizon": horizon,
        "selected": label,
    }
    if choice is not None:
        result["requested_model"] = "auto" if requested in {"", "auto"} else requested
        result["selection_reason"] = choice["reason"]
        result["scores"] = choice["scores"]
        result["selection_folds"] = choice["folds"]
    return result


def _statsforecast_model(model: str, period: int):
    from statsforecast.models import AutoARIMA, AutoETS, AutoTheta, MSTL

    if model in {"autoets", "holt_winters", "ets"}:
        return AutoETS(season_length=max(1, period))
    if model in {"autoarima", "arima"}:
        return AutoARIMA(season_length=max(1, period))
    if model in {"theta", "autotheta"}:
        return AutoTheta(season_length=max(1, period))
    if model == "mstl":
        return MSTL(season_length=[max(2, period)])
    return AutoETS(season_length=max(1, period))


def _statsforecast_point(history: list[float], horizon: int, period: int, model: str) -> tuple[list[float], str]:
    import pandas as pd
    from statsforecast import StatsForecast

    frame = pd.DataFrame({"unique_id": ["s"] * len(history), "ds": list(range(len(history))), "y": history})
    sf = StatsForecast(models=[_statsforecast_model(model, period)], freq=1, n_jobs=1)
    pred = sf.forecast(df=frame, h=horizon, level=[80, 90])
    col = [c for c in pred.columns if c not in {"unique_id", "ds"}][0]
    return [float(v) for v in pred[col].tolist()], col


def _choose_statsforecast_model(
    history: list[float],
    horizon: int,
    period: int,
    inventory: Sequence[float] | None = None,
) -> dict[str, Any]:
    candidates = ["naive", "autoets", "autoarima", "theta", "mstl"]
    horizon = max(1, horizon)
    min_train = max(8, horizon + 2)
    origins = []
    for offset in range(3):
        end = len(history) - horizon - offset * horizon
        if end < min_train or end + horizon > len(history):
            break
        origins.append(end)
    scored = []
    for end in origins:
        actual = history[end : end + horizon]
        kept, _ = _observed_holdout(actual, actual, history, inventory, end)
        if kept:
            scored.append(end)
    if len(scored) < 2:
        return {
            "model": "naive",
            "reason": f"series of {len(history)} points is too short for a reliable backtest at horizon {horizon}; repeating the last value",
            "scores": {},
            "folds": len(scored),
        }
    weighted = {name: 0.0 for name in candidates}
    failed = set()
    weight_sum = 0.0
    for index, end in enumerate(scored):
        weight = float(len(scored) - index)
        weight_sum += weight
        train = _fold_train(history, inventory, end)
        actual = history[end : end + horizon]
        fold_period = period or detect_period(train)
        for name in candidates:
            if name in failed:
                continue
            try:
                if name == "naive":
                    pred = _naive(train, horizon)
                else:
                    pred, _ = _statsforecast_point(train, horizon, fold_period, name)
                scored_actual, scored_pred = _observed_holdout(actual, pred, history, inventory, end)
                weighted[name] += weight * _mae(scored_actual, scored_pred)
            except Exception:
                failed.add(name)
    scores = {name: round(weighted[name] / weight_sum, 6) for name in candidates if name not in failed}
    if not scores:
        return {"model": "naive", "reason": "statsforecast backtest failed; repeating the last value", "scores": {}, "folds": 0}
    best = min(scores, key=scores.get)
    return {
        "model": best,
        "reason": (
            f"lowest recency-weighted rolling-origin MAE {scores[best]:.4f} across {len(scored)} folds"
        ),
        "scores": scores,
        "folds": len(scored),
    }


def _statsforecast(
    observed: list[float],
    history: list[float],
    inventory: list[float] | None,
    horizon: int,
    requested_period: int,
    model: str,
) -> dict[str, Any]:
    requested = model
    choice = None
    if model in {"", "auto"}:
        choice = _choose_statsforecast_model(observed, horizon, requested_period, inventory)
        model = str(choice["model"])
    period = requested_period or detect_period(history)
    if model == "naive":
        result = {
            "engine": "python-stdlib-fallback",
            "model": "python-stdlib-fallback-naive",
            "fallback": True,
            "fallback_note": (
                "series is too short for a statsforecast backtest; repeating the last value"
                if choice is None or int(choice.get("folds") or 0) < 2
                else "naive won the backtest; repeating the last value"
            ),
            "point": _naive(history, horizon),
            "period": period,
            "horizon": horizon,
            "selected": "naive",
        }
    else:
        point, col = _statsforecast_point(history, horizon, period, model)
        result = {
            "engine": "statsforecast",
            "model": col,
            "fallback": False,
            "point": point,
            "period": period,
            "horizon": horizon,
            "library_version": __import__("statsforecast").__version__,
            "selected": model,
        }
    if choice is not None:
        result["requested_model"] = "auto" if requested in {"", "auto"} else requested
        result["selection_reason"] = choice["reason"]
        result["scores"] = choice["scores"]
        result["selection_folds"] = choice["folds"]
    return result


def forecast_tsfm(args: dict[str, Any]) -> dict[str, Any]:
    history = _floats(args.get("values") or args.get("history") or [])
    horizon = int(args.get("horizon") or 8)
    model = str(args.get("model") or os.environ.get("AGENT_FACTORY_TSFM_MODEL") or "chronos-bolt")
    weights = os.environ.get("AGENT_FACTORY_TSFM_MODEL_DIR", "").strip()
    http_url = os.environ.get("AGENT_FACTORY_TSFM_HTTP_URL", "").strip()
    if http_url:
        return _tsfm_http(http_url, history, horizon, model, args.get("covariates") or {})
    if not weights or not os.path.isdir(weights):
        raise MissingBackend("tsfm weights missing: set AGENT_FACTORY_TSFM_MODEL_DIR or AGENT_FACTORY_TSFM_HTTP_URL")
    if not chronos_available() and "timesfm" not in model:
        raise MissingBackend("chronos/torch is not installed; refusing to substitute a statistical fallback")
    return _chronos_local(weights, history, horizon, model, args.get("covariates") or {})


def _tsfm_http(url: str, history: list[float], horizon: int, model: str, covariates: Any) -> dict[str, Any]:
    import json
    import urllib.request

    payload = json.dumps({"history": history, "horizon": horizon, "model": model, "covariates": covariates}).encode("utf-8")
    req = urllib.request.Request(url, data=payload, headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=30) as resp:
        body = json.loads(resp.read().decode("utf-8"))
    if not body.get("point"):
        raise MissingBackend("tsfm http adapter returned no point forecast")
    body.setdefault("engine", "http-adapter")
    body.setdefault("model", model)
    body["fallback"] = False
    return body


def _chronos_local(weights: str, history: list[float], horizon: int, model: str, covariates: Any) -> dict[str, Any]:
    import time

    started = time.perf_counter()
    try:
        from chronos import BaseChronosPipeline
        import torch
    except Exception as exc:
        raise MissingBackend("chronos runtime missing") from exc
    pipeline = BaseChronosPipeline.from_pretrained(weights, device_map="cpu", torch_dtype=torch.float32)
    context = torch.tensor(history, dtype=torch.float32)
    quantiles, mean = pipeline.predict_quantiles(context=context, prediction_length=horizon, quantile_levels=[0.1, 0.5, 0.9])
    point = [float(v) for v in mean[0].tolist()]
    latency_ms = (time.perf_counter() - started) * 1000
    return {
        "engine": "chronos",
        "model": model,
        "fallback": False,
        "point": point,
        "quantiles": {
            "0.10": [float(v) for v in quantiles[0, :, 0].tolist()],
            "0.50": [float(v) for v in quantiles[0, :, 1].tolist()],
            "0.90": [float(v) for v in quantiles[0, :, 2].tolist()],
        },
        "covariates_supported": bool(covariates),
        "latency_ms": latency_ms,
        "weights": weights,
    }


def forecast_global_panel(args: dict[str, Any]) -> dict[str, Any]:
    backend = str(args.get("backend") or "auto")
    if backend in {"lightgbm", "auto"} and lightgbm_available() and backend != "go-fallback":
        return _lightgbm_panel(args)
    if backend == "lightgbm":
        raise MissingBackend("lightgbm is required; refusing to present a fallback as LightGBM")
    rows = args.get("rows") or []
    return {
        "engine": "python-stdlib-fallback",
        "model": "python-stdlib-fallback-panel",
        "fallback": True,
        "fallback_note": "lightgbm is not installed",
        "n": len(rows),
    }


def _planned_rows(rows: list[dict[str, Any]], origin: int) -> dict[tuple[str, int], dict[str, float]]:
    """Plans by series and time. An outcome or a past period is refused."""
    planned: dict[tuple[str, int], dict[str, float]] = {}
    for row in rows:
        if any(row.get(name) is not None for name in ("y", "value", "sales", "demand")):
            raise ValueError("a future row holds an outcome; give only plans, such as price, promo, and holiday")
        when = int(row.get("t", row.get("time", row.get("day"))))
        if when <= origin:
            raise ValueError(f"future row at time {when} is not after the forecast origin {origin}")
        key = (str(row.get("series_id") or row.get("sku") or ""), when)
        planned[key] = {name: float(row[name]) for name in ("price", "promo", "holiday") if row.get(name) is not None}
    return planned


def _lightgbm_panel(args: dict[str, Any]) -> dict[str, Any]:
    import lightgbm as lgb
    import numpy as np

    rows = list(args.get("rows") or [])
    horizon = int(args.get("horizon") or 8)
    cutoff = int(args.get("cutoff_time") or 0)
    train = [r for r in rows if not cutoff or int(r.get("t", r.get("time", 0))) <= cutoff]
    if len(train) < 16:
        raise MissingBackend("not enough panel rows")
    if args.get("series") or any(row.get("features") for row in rows):
        raise MissingBackend("the LightGBM panel does not read series attributes or further features; use backend go-fallback")
    origin = cutoff or max(int(r.get("t", r.get("time", 0))) for r in train)
    planned = _planned_rows(args.get("future") or [], origin)
    by: dict[str, list[dict[str, Any]]] = {}
    for row in train:
        by.setdefault(str(row.get("series_id") or row.get("sku") or "s"), []).append(row)
    xs, ys = [], []
    for series in by.values():
        series = sorted(series, key=lambda r: int(r.get("t", r.get("time", 0))))
        ys_s = [float(r.get("y", r.get("value", 0))) for r in series]
        for i in range(7, len(series)):
            xs.append(
                [
                    ys_s[i - 1],
                    ys_s[i - 7],
                    sum(ys_s[i - 7 : i]) / 7,
                    int(series[i].get("t", i)) % 7,
                    float(series[i].get("price") or 0),
                    float(series[i].get("promo") or 0),
                    float(series[i].get("holiday") or 0),
                ]
            )
            ys.append(ys_s[i])
    model = lgb.LGBMRegressor(objective="tweedie", n_estimators=40, random_state=13, verbosity=-1)
    model.fit(np.array(xs), np.array(ys))
    point = {}
    for sid, series in by.items():
        series = sorted(series, key=lambda r: int(r.get("t", r.get("time", 0))))
        hist = [float(r.get("y", r.get("value", 0))) for r in series]
        last = series[-1]
        fc = []
        for h in range(horizon):
            when = int(last.get("t", len(hist))) + h + 1
            plan = {**planned.get(("", when), {}), **planned.get((sid, when), {})}
            feat = [
                hist[-1],
                hist[-7] if len(hist) >= 7 else hist[-1],
                sum(hist[-7:]) / min(7, len(hist)),
                when % 7,
                float(plan.get("price", last.get("price") or 0)),
                float(plan.get("promo", 0)),
                float(plan.get("holiday", 0)),
            ]
            pred = max(0.0, float(model.predict(np.array([feat]))[0]))
            fc.append(pred)
            hist.append(pred)
        point[sid] = fc
    importance = model.feature_importances_.tolist()
    names = ["lag1", "lag7", "roll7", "dow", "price", "promo", "holiday"]
    drivers = sorted(
        [{"feature": n, "weight": float(w)} for n, w in zip(names, importance)],
        key=lambda row: abs(row["weight"]),
        reverse=True,
    )
    return {
        "engine": "lightgbm",
        "model": "lightgbm-tweedie",
        "fallback": False,
        "point": point,
        "drivers": drivers,
        "library_version": lgb.__version__,
    }


HANDLERS = {
    "forecast_series": forecast_series,
    "forecast_tsfm": forecast_tsfm,
    "forecast_global_panel": forecast_global_panel,
}


def handle(name: str, args: dict[str, Any]) -> dict[str, Any]:
    fn = HANDLERS.get(name)
    if fn is None:
        # Remaining tools stay on the labeled Go fallback via agent-factory forecast.
        raise MissingBackend(f"sidecar tool {name} is served by the Go fallback unless a real backend is requested")
    return fn(args or {})
