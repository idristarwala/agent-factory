# Patterns and forecasting

Most work in Agent Factory is one case at a time. These tools look at a whole dataset, to find a recurring cause or to forecast a series.

## Investigate a dataset

Pattern discovery is experimental. With live models it finds about three in four known patterns, and some findings are wrong, so treat a result as a lead to check. Measured results are in [Benchmarks](../benchmarks/README.md#pattern-discovery).

The steward can also build an investigation swarm from a goal and named dataset tables, with no labeled cases:

```bash
./agent-factory build --goal "Find unusual store sales" --mode investigation --datasets tables.json
```

Those agents may run read-only SQL, sandboxed Starlark, and pattern tools. SQL writes, DDL, and `ATTACH` are refused. Each tool call counts against the budget.

Load a domain that suits the data, then ask a question:

```bash
./agent-factory load-domain benchmarks/phase13/domains/incident-rca
./agent-factory investigate --domain incident-rca \
  --question "Which service and release explain the late tickets?" \
  --records records.json
./agent-factory investigation --id <id> --results
```

`--records` also accepts JSONL or CSV, or a comma-separated list of table files. `POST /api/investigations` accepts `records` or named `tables`.

Name the numeric column to explain with `--measure`. Without it, the column that the question names is used. If the question does not settle it, the run fails and lists the columns to choose from.

An investigation returns ranked patterns, an explicit "no pattern" result, or an execution error. Each pattern names the affected slice, such as a store or a version, and the likely mechanism. An open-ended investigation (`open_ended: true`) stores unverified findings, and a run that never gives a final answer ends as `incomplete`.

### How a pattern is confirmed

1. The records are split. When they have timestamps, later windows are held out. Otherwise whole entities are held out. Agents search one part, and the other is held back.
2. Agents look at the data, form ideas, and test them over up to 15 turns. Then they look for the cause of what they found, for up to three more. Every comparison is counted, so trying many ideas raises the bar.
3. Statistics are computed from the records by ordinary code, never taken from a model's answer.
4. A pattern must hold on the held-back records, be large enough to matter, and pass a false-discovery correction.
5. A finding is also checked against holiday, promo, and seasonal confounders, data-quality artifacts, and whether the query actually tests the stated claim. A novel mechanism is not dropped just because it is missing from the pack list.

Confirmed patterns appear under **Findings**, with what each one costs, the ideas behind it, and the tests and changes that came from it. **Look for problems** on that page starts an investigation from your own files. An owner approves or undoes a change there. To review a pattern, open **Advanced**, then **Patterns found**. Approving one drafts a rule but does not activate it. Agent Factory checks confirmed patterns again over time and raises an alert when one stops holding.

Each pattern also carries what the agent said about it and the query behind its numbers. A pattern can rest on a value the agent computed, such as a return rate from two tables, and that value is computed again on the later data before the pattern is confirmed.

### What a pattern is worth

Patterns are ranked by money, not by how certain they are. Each one carries an `impact`: the change in profit over the affected rows, its 95% interval, the inputs it used, and a cautious `risk_adjusted` value, which is the end of the interval nearest to zero. A loss is negative. More sales at a lower margin can lose money, and such a pattern is marked `unprofitable_lift` and ranks below every lift that earns some.

The estimate reads prices, costs, margins, stock, waste, and working hours from the same tables the agents see, and joins them by shared keys such as `item_id`. When an input is missing, the impact is reported as unknown with the name of what is missing. It is never reported as zero. Pass `economics` with the request to name a column the estimate could not recognize, or to give a value no table holds:

```json
{"economics": {"currency": "USD", "columns": {"units": "v1"}, "rates": {"annual_carrying_rate": 0.25, "holding_days": 7}, "min_material": 500}}
```

Roles are `units`, `unit_price`, `unit_cost`, `unit_margin`, `revenue`, `margin`, `margin_rate`, `cost_of_goods`, `unmet_units`, `stockout`, `on_hand`, `lost_units`, `returned_units`, `labor_hours`, `labor_minutes`, `hourly_wage`, `expense`, `annual_carrying_rate`, `holding_days`, and `stockout_penalty_per_event`.

`max_cost_usd` and `max_tokens` limit what an investigation may spend, and `max_prompt_tokens` limits the size of each request to the model. Without a cost or token limit, an investigation stops at 1,000,000 tokens for each partition and round. An investigation over several tables (`open_ended`) stops after 30 minutes unless you set `max_wall_ms`, and uses `temperature` and `model_seed` when the model accepts them.

Pass `"swarm": true` to `POST /api/investigations` to have several specialists share findings over multiple rounds within a fixed budget. Later rounds search again. Holdout records stay sealed until those rounds finish, then confirmation corrects for every comparison the run made.

Findings from other tools can be submitted with `POST /api/findings`. They go through the same confirmation.

### Analysis tools

Domains that declare `pattern_vocab` give agents these read-only tools. They are also available with `agent-factory pattern`.

| Tool | Purpose |
| --- | --- |
| `decompose_series` | Split a series into trend, seasonality, and remainder |
| `score_anomalies` | Score unusual points after removing trend and seasonality |
| `detect_changepoints` | Find where a series changes level, slope, or variance. The online method, `bocpd`, reports level changes only, and a steady trend counts as one. It reports nothing in the first 15 points |
| `score_subsequences` | Find unusual stretches |
| `slice_drilldown` | Compare one slice with the rest |
| `localize_multidim_rca` | Find the smallest combination of dimensions behind a change |
| `discover_causal_graph`, `estimate_causal_effect` | Suggest lagged causes and try to refute them. Pass `controls` to hold other series constant |
| `estimate_impact` | Say what a difference is worth in money, or which input is missing |
| `correlate_logs_traces` | Line up logs and traces |

Investigations can also be granted these tools. They read the tables of the run, or the rows of a read-only `query`, and change nothing.

| Tool | Purpose |
| --- | --- |
| `estimate_elasticity` | Measure how units respond to price and promotions, including effects on related items |
| `estimate_treatment_effect` | Estimate what a treatment does, adjusted for confounders, overall and for each segment |
| `design_experiment` | Plan matched pairs, a split of regions, or a switchback, with its power |
| `read_experiment` | Measure the lift of a finished test by difference in differences |
| `optimize_plan` | Solve a linear or integer program, such as a markdown, assortment, or labor plan |
| `simulate_policy` | Compare stock policies or prices on the same simulated futures |
| `mine_associations` | Find items that are bought together, or that avoid each other |
| `build_entity_graph` | Link people, stores, or suppliers that share more than chance allows |
| `list_sources`, `schema_catalog` | Show which sources exist, and the columns and joins of the loaded tables |
| `request_data` | Record which missing data would settle a hypothesis. It fetches nothing |
| `propose_change` | Propose a change that would fix a verified finding. It sends nothing |

`GET /api/data-requests` lists the recorded requests. Source listings leave out addresses, credentials, and anything that looks like an answer key.

### Estimate an effect and test it

`estimate_treatment_effect` takes an `outcome`, a `treatment`, and the `confounders` that move both, such as holidays, promotions, season, and store tier. Put columns with many values, such as the store, in `hold`. Name `segments` to get an effect for each part. The verdict is one of:

- `supported`: the effect is significant and passed every check
- `refuted`: a check failed. Next period's treatment already predicts this period's outcome, or the effect does not agree between subsets
- `not_significant`: the data does not show an effect
- `untested`: there was no unit and time column, or too little data, to run the checks

`hidden_bias` says how strong an unmeasured cause would have to be to remove the effect.

`design_experiment` takes the length of the test in `periods` and the smallest effect worth finding in `min_effect_percent`. A plan that would miss that effect too often has `powered: false` and says how many comparisons it needs. The factory does not start the test.

When the test is over, send its rows to `POST /api/outcomes/experiments`:

```json
{
  "domain_id": "dom_...",
  "higher_is_better": true,
  "finding_id": "fnd_...",
  "spec": {"kind": "matched_pairs", "outcome": "sales", "unit": "store_id", "time": "day", "group": "group", "pair": "pair", "start": "2026-03-02", "end": "2026-03-29"},
  "rows": [{"store_id": "S1", "day": "2026-02-02", "group": "treatment", "pair": 1, "sales": 1200}]
}
```

The factory measures the lift itself. It records an outcome only when the interval leaves out zero and the groups moved alike before the test. The outcome compares the treated units with what they would have shown without the treatment. Set `reserved_from` to refuse a test that reaches into periods kept for final scoring.

### Fix what was found

A rollout turns a verified finding into a change, tries it on a few units, and undoes it when it does not help. Propose one with `POST /api/rollouts`, or let an agent do it with `propose_change`:

```json
{
  "domain_id": "pricing",
  "finding_id": "fnd_123",
  "name": "Lower the price of SKU 42",
  "target": "price_service",
  "content": {"sku": "SKU-42", "price": 9.0},
  "units_field": "stores",
  "units": ["S01", "S02", "S03", "S04", "S05", "S06", "S07", "S08", "S09", "S10"],
  "scope": {"sku": ["SKU-42"]},
  "measure": {
    "column": "gross_profit", "higher_is_better": true,
    "unit": "store", "time": "day", "periods": 7, "min_effect_percent": 5
  },
  "history": [{"store": "S01", "day": "2026-03-01", "gross_profit": 412.5}],
  "source": "daily_sales",
  "simulation": {"price": {
    "current_price": 10, "new_price": 9, "current_units": 120, "unit_cost": 5,
    "elasticity": -2.4, "elasticity_se": 0.3, "periods": 7
  }}
}
```

- **Reason:** give a `simulation` of a price or a stock policy, a `treatment` with its `dose`, or the `experiment_id` of a verified test. The factory works each one out again. It rejects a change that loses profit, also when the change sells more, and one that costs more than it brings.
- **Groups:** the factory picks matched pairs from `history`. One unit of each pair gets the change first, and the other keeps the old way until the end. The history needs about four times the `periods` of the test.
- **Approval:** `governance_mode` decides who signs off. See [rollout limits](DOMAIN_AUTHORING.md#rollout-limits).
- **Result:** the change goes to the other units after a clear gain. A loss, a worse `guards` metric, or an unclear canary undoes it. A clear result is stored as a verified outcome.
- **Data:** `source` names a source of the domain that returns the same rows later. Without one, send them to `POST /api/rollouts/{id}/observe`.

The target must be one of the `allowed_actions` and must support undo.

## Forecast a series

Agents call statistical tools for numbers and do not predict them directly.

```bash
./agent-factory forecast --tool forecast_series --input forecast.json
```

| Tool | Purpose |
| --- | --- |
| `forecast_series` | Forecast one series. If `model` is omitted or `auto`, the tool backtests the go-fallback models on the series and uses the winner |
| `backtest_forecast`, `select_forecast_model` | Compare models on past data and pick one |
| `forecast_intermittent`, `classify_demand_pattern` | Handle demand with many zeros |
| `impute_stockouts` | Estimate demand hidden by stockouts. `past_only` uses only the periods before each stockout |
| `reconcile_hierarchy` | Make forecasts add up across a hierarchy |
| `calibrate_intervals` | Produce prediction intervals |
| `forecast_global_panel` | Fit one model across many series, and forecast new series from similar ones |
| `forecast_tsfm` | Use a time-series foundation model |
| `detect_regime_shifts` | Find changes in behavior. Use the default method for seasonal series; `bocpd` reports level changes only |

Promotions, price changes, and holidays that are already planned improve a forecast. For one series, pass `covariates` with a value for each past period and `future_covariates` with the plan for each step of the horizon. For a panel, pass the plan as `future` rows with a time `t`. A future row that holds an outcome is refused. If the plan leaves out something that mattered in the past, the result lists the assumption under `assumed`.

To stock for a service level, ask for that share in `quantiles`, such as 0.95. The ranges come from how far off earlier forecasts of the same series were, so they can reach further up than down. `quantile_method` says what they were measured on. It is `normal_approximation` when the series is too short for that.

A panel series with fewer than eight rows, or none, is forecast from the series that share the most `attributes` with it, given in `series`. The result lists it under `cold_start`.

To forecast as of a past date, pass `as_of` with `timestamps`, one for each value, or pass `cutoff_index`. Later values are left out. `as_of` without readable timestamps is an error.

Pass `inventory` with the series when stock is known. One stock level per period is the usual shape. Weekly flows with a level at each end of every period are also accepted: eight flows with nine levels uses the opening level of each week, and the last level is the close after the last week. `forecast_series`, `backtest_forecast`, and the other tools that fit the series use that same pairing. `backtest_forecast` fills stockouts only in each training fold, and it scores the observed holdout rather than an imputed one. To forecast those nine levels, pass them as `values` and omit `inventory`. Any other length is refused, and the error names the expected shape. Periods with no stock and no sales are filled in before fitting.

The built-in Go models are labeled `go-fallback` in every result. For statsforecast, LightGBM, Chronos, or TimesFM, run the optional [Python sidecar](../tools/forecast_mcp/README.md). Requesting a model that is not installed returns an error, not a substitute.

When `forecast_series` is called with no model, or with `model: auto`, it does not default to Holt-Winters. It scores `naive`, `seasonal_naive`, `theta`, `arima`, `holt_winters`, and `mstl` by recency-weighted rolling-origin MAE on the history it was given, then forecasts with the winner. A series too short for two training folds repeats the last value. `select_forecast_model` keeps that same choice for a non-intermittent series. The optional statsforecast sidecar uses the same two-fold rolling-origin rule. When inventory is given, `forecast_series`, `select_forecast_model`, and `backtest_forecast` impute each training fold from that fold alone. Sold-out holdout weeks are left out of the score, including for Croston, SBA, and TSB. The final forecast uses the full imputed history. If `select_forecast_model` picks Croston, SBA, or TSB, the returned forecast is that intermittent model. The result includes `selected`, `selection_reason`, and `scores` so an agent or a report can see the choice. Name a model to skip that search.

Gemini workers, including OpenRouter models named `google/gemini-…`, receive these tool schemas in Gemini's accepted subset so a forecasting build can call them. Other providers still see the original JSON Schema.

## Learn from outcomes

Send actual values to `POST /api/outcomes`. They are matched with earlier predictions, and a sustained error drafts a rule for approval. `GET /api/calibration` shows forecast accuracy, and `POST /api/backtests` replays the past using only the data available at the time. In an `autonomous` domain, or with `outcome_autonomy.enabled`, those outcomes also score findings and actions, set per-type trust, apply the learned calibration scale, and roll back degrading changes. Outcomes with a `source` and a `method` also teach the swarm and decide which kinds of pattern discovery looks at first. See `GET /api/outcome-autonomy` and `agent-factory outcome-loop`.
