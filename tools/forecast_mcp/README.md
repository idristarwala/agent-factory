# Forecasting MCP sidecar

Optional stdio MCP server for real forecasting libraries.

```bash
PYTHONPATH=tools python3 -m forecast_mcp
```

Domain packs can declare:

```yaml
mcp:
  - name: forecast
    transport: stdio
    command: python3
    args: ["-m", "forecast_mcp"]
    read_only_tools: [forecast_series, forecast_tsfm, forecast_global_panel]
    env:
      PYTHONPATH: tools
```

Stdio MCP children do not inherit the factory environment. Declare `PYTHONPATH` (and any model directory variables the sidecar needs) in `env`.

- `statsforecast`, LightGBM, Chronos, and TimesFM are optional.
- Requesting a missing backend fails. The sidecar never labels a stdlib fallback as statsforecast, LightGBM, or Chronos.
- `forecast_series` with no model, or `model: auto`, backtests the available models on the series with recency-weighted rolling-origin MAE and reports `selected` and `selection_reason`. A series too short for two training folds repeats the last value. The stdlib fallback and the statsforecast path both follow that rule. When inventory is given, each training fold is imputed on its own. Sold-out holdout weeks are left out of the score. Eight flows with nine stock levels use each week's opening stock. The stdlib fallback does not default to Holt-Winters.
- Foundation-model weights come from `AGENT_FACTORY_TSFM_MODEL_DIR` or `AGENT_FACTORY_TSFM_HTTP_URL`. Missing weights fail explicitly.
- Required CI does not install these libraries or download weights.
