"""Anomaly baselines: Isolation Forest and STL residuals, with stdlib smoke fallbacks."""

from __future__ import annotations

from typing import Sequence

from .forecasting import MissingDependency


def isolation_forest(values: Sequence[float], *, require_full: bool = False) -> list[int]:
    series = [float(v) for v in values]
    try:
        from sklearn.ensemble import IsolationForest  # type: ignore
        import numpy as np  # type: ignore
    except Exception as exc:
        if require_full:
            raise MissingDependency("scikit-learn is required for Isolation Forest") from exc
        return _zscore_flags(series)
    if len(series) < 8:
        return [0] * len(series)
    model = IsolationForest(random_state=13, contamination=0.05)
    pred = model.fit_predict(np.array(series).reshape(-1, 1))
    return [1 if int(v) < 0 else 0 for v in pred]


def stl_residuals(values: Sequence[float], season: int = 24, *, require_full: bool = False) -> list[int]:
    series = [float(v) for v in values]
    try:
        from statsmodels.tsa.seasonal import STL  # type: ignore
    except Exception as exc:
        if require_full:
            raise MissingDependency("statsmodels is required for STL residuals") from exc
        return _seasonal_residual_flags(series, season)
    if len(series) < season * 2:
        return _seasonal_residual_flags(series, season)
    fit = STL(series, period=season, robust=True).fit()
    return _residual_flags(list(fit.resid))


def _zscore_flags(series: list[float]) -> list[int]:
    if not series:
        return []
    mean = sum(series) / len(series)
    var = sum((v - mean) ** 2 for v in series) / len(series)
    std = var ** 0.5 or 1.0
    return [1 if abs(v - mean) > 3 * std else 0 for v in series]


def _seasonal_residual_flags(series: list[float], season: int) -> list[int]:
    resid = []
    for i, value in enumerate(series):
        if i >= season:
            resid.append(value - series[i - season])
        else:
            resid.append(0.0)
    return _residual_flags(resid)


def _residual_flags(resid: list[float]) -> list[int]:
    if not resid:
        return []
    mean = sum(resid) / len(resid)
    var = sum((v - mean) ** 2 for v in resid) / len(resid)
    std = var ** 0.5 or 1.0
    return [1 if abs(v - mean) > 3 * std else 0 for v in resid]
