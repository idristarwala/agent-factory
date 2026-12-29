---
name: forecast-regime
description: Identify regime changes, hierarchy slices, and forecast strategy.
---

# Forecasting and regime shifts

- Name the series or hierarchy slice and the mechanism: trend shift, seasonality break, variance spike, local store anomaly, or chain-wide promotion.
- Intermittent demand uses a Croston-style strategy. Multi-seasonal series use a seasonal-naive baseline unless a regime shift is present.
- Temperature thresholds and holiday bridges are findings only when those covariates were known at the forecast origin.
- Do not use future targets or later covariates.
