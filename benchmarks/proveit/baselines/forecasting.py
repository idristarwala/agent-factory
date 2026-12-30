"""Forecasting baselines. Full libraries are optional; smoke uses stdlib equivalents."""

from __future__ import annotations

from typing import Sequence


class MissingDependency(RuntimeError):
    pass


def seasonal_naive(history: Sequence[float], horizon: int, season: int = 24) -> list[float]:
    if not history:
        return [0.0] * horizon
    season = max(1, season)
    out = []
    for step in range(horizon):
        idx = len(history) - season + (step % season)
        if idx < 0:
            idx = len(history) - 1
        out.append(float(history[idx]))
    return out


def ets_forecast(history: Sequence[float], horizon: int, alpha: float = 0.4, beta: float = 0.2) -> list[float]:
    if not history:
        return [0.0] * horizon
    try:
        from statsmodels.tsa.holtwinters import ExponentialSmoothing  # type: ignore

        model = ExponentialSmoothing(list(history), trend="add", seasonal=None).fit(optimized=True)
        return [float(v) for v in model.forecast(horizon)]
    except Exception:
        level = float(history[0])
        trend = 0.0
        for value in history[1:]:
            prev = level
            level = alpha * float(value) + (1 - alpha) * (level + trend)
            trend = beta * (level - prev) + (1 - beta) * trend
        return [level + (step + 1) * trend for step in range(horizon)]


def holt_linear(history: Sequence[float], horizon: int) -> list[float]:
    return ets_forecast(history, horizon)


def seasonal_naive_24(history: Sequence[float], horizon: int) -> list[float]:
    return seasonal_naive(history, horizon, season=24)


def prophet_available() -> bool:
    try:
        import pandas as pd  # type: ignore  # noqa: F401
        from prophet import Prophet  # type: ignore  # noqa: F401
    except Exception:
        return False
    return True


def lightgbm_available() -> bool:
    try:
        import lightgbm as lgb  # type: ignore  # noqa: F401
        import numpy as np  # type: ignore  # noqa: F401
        import sklearn  # type: ignore  # noqa: F401
    except Exception:
        return False
    return True


def prophet_forecast(history: Sequence[float], horizon: int, *, require_full: bool = False) -> list[float]:
    try:
        import pandas as pd  # type: ignore
        from prophet import Prophet  # type: ignore
    except Exception as exc:
        raise MissingDependency("prophet is required; stdlib stand-in is holt_linear") from exc
    frame = pd.DataFrame({"ds": pd.date_range("2026-03-01", periods=len(history), freq="h"), "y": list(history)})
    model = Prophet(daily_seasonality=True, weekly_seasonality=False, yearly_seasonality=False)
    model.fit(frame)
    future = model.make_future_dataframe(periods=horizon, freq="h")
    pred = model.predict(future)
    return [float(v) for v in pred["yhat"].tolist()[-horizon:]]


def lightgbm_forecast(history: Sequence[float], horizon: int, *, require_full: bool = False) -> list[float]:
    try:
        import lightgbm as lgb  # type: ignore
        import numpy as np  # type: ignore
        import sklearn  # type: ignore  # noqa: F401
    except Exception as exc:
        raise MissingDependency("lightgbm is required; stdlib stand-in is seasonal_naive_24") from exc
    if len(history) < 8:
        return seasonal_naive(history, horizon)
    lags = 4
    xs, ys = [], []
    values = [float(v) for v in history]
    for i in range(lags, len(values)):
        xs.append(values[i - lags : i])
        ys.append(values[i])
    model = lgb.LGBMRegressor(n_estimators=20, random_state=13, verbosity=-1)
    model.fit(np.array(xs), np.array(ys))
    window = values[-lags:]
    out = []
    for _ in range(horizon):
        pred = float(model.predict(np.array([window]))[0])
        out.append(pred)
        window = window[1:] + [pred]
    return out
