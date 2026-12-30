---
name: forecast-regime
description: Identify regime changes, hierarchy slices, and forecast strategy.
---

# Forecasting and regime shifts

- Name the series or hierarchy slice and the mechanism: trend shift, seasonality break, variance spike, local store anomaly, or chain-wide promotion.
- Call forecasting tools instead of inventing numbers: `forecast_series`, `backtest_forecast`, `select_forecast_model`, `classify_demand_pattern`, `forecast_intermittent`, `impute_stockouts`, `reconcile_hierarchy`, `calibrate_intervals`, `forecast_global_panel`, `detect_regime_shifts`, and `residual_regime_critic`.
- Intermittent demand uses Croston, SBA, or TSB. Multi-seasonal series use a seasonal-naive baseline unless a regime shift is present.
- Temperature thresholds and holiday bridges are findings only when those covariates were known at the forecast origin.
- Do not use future targets or later covariates. Honor `as_of` cutoffs. Treat `go-fallback` results as fallbacks, never as statsforecast, LightGBM, or Chronos.
- `forecast_tsfm` fails when foundation-model weights are missing.
