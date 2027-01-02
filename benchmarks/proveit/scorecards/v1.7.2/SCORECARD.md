# Prove It scorecard v1.7.2

> **Invalid results:** The forecast, false discovery, generality, and learning curve sections of the v1.3.3 to v1.9.0 Prove It scorecards are not valid measurements. The forecast rows repeated the last value and did not run the forecasting engine. Every domain was scored on the same rows. Generality did not run Agent Factory. The learning curves used made-up constant data. The corrected results are in `benchmarks/proveit/scorecards/v1.9.0-corrected`.

This scorecard is generated from recorded run output. Offline fixture results and live results stay in separate sections. Modeled retail dollars are estimates, not measured production savings.

- Mode: `offline`
- Release: `1.7.2`
- Latest stable link: `benchmarks/PROVEIT_SCORECARD.md`
- Methodology: `benchmarks/proveit/METHODOLOGY.md`
- FDR gate passed: `true`
- Publication complete: `true`

## Offline comparisons against baselines

| Result | Count |
| --- | --- |
| Wins | 2 |
| Ties | 0 |
| Losses | 2 |
| Inconclusive | 0 |

## Per-dataset results

| Dataset | Metric | Agent Factory | Best baseline | Comparison |
| --- | --- | --- | --- | --- |
| offline-forecast-fixture | mae | 0.435714 | 0.000000 (seasonal_naive) | loss |

## Baseline lift

| Dataset | Method | Metric | Lift | Comparison |
| --- | --- | --- | --- | --- |
| offline-forecast-fixture | ets | mae | 0.377363 | win |
| offline-forecast-fixture | holt_linear | mae | 0.377363 | win |
| offline-forecast-fixture | seasonal_naive | mae | -0.435714 | loss |
| offline-forecast-fixture | seasonal_naive_24 | mae | -0.435714 | loss |

## False discoveries

| Domain | Trials | FDR | Recall | Passed |
| --- | --- | --- | --- | --- |
| energy-load | 60 | 0.000000 | 0.625000 | true |
| finance-anomaly | 60 | 0.000000 | 0.625000 | true |
| forecast-regime | 60 | 0.000000 | 0.625000 | true |
| healthcare-ops | 60 | 0.000000 | 0.625000 | true |
| incident-rca | 60 | 0.000000 | 0.625000 | true |
| inventory-anomaly | 60 | 0.000000 | 0.625000 | true |
| pattern-discovery | 60 | 0.000000 | 0.625000 | true |
| phase-13-incident-cluster | 60 | 0.000000 | 0.625000 | true |
| phase-14-inventory-censor | 60 | 0.000000 | 0.625000 | true |
| phase-15-forecast-hierarchy | 60 | 0.000000 | 0.625000 | true |

## Cross-field generality

- Index: `1.000000`
- Worst domain: `1.000000`
- Runnable non-retail packs: `4/4`

| Pack | Field | Runnable | Score | Relative | FDR |
| --- | --- | --- | --- | --- | --- |
| energy-load | energy | true | 1.000000 | 1.000000 | 0.000000 |
| finance-anomaly | finance | true | 1.000000 | 1.000000 | 0.000000 |
| forecast-regime | retail | false | 0.000000 | 0.000000 | 0.000000 |
| healthcare-ops | healthcare | true | 1.000000 | 1.000000 | 0.000000 |
| incident-rca | it-incidents | true | 1.000000 | 1.000000 | 0.000000 |
| inventory-anomaly | retail | false | 0.000000 | 0.000000 | 0.000000 |
| pattern-discovery | retail | false | 0.000000 | 0.000000 | 0.000000 |

## Retail business value

Figures below are modeled from versioned cost files.

| Method | Scenario | Stockout dollars | Overstock cost | Net value |
| --- | --- | --- | --- | --- |
| agent_factory | default | 0.000000 | 0.000600 | 26.416100 |
| ets | default | 0.000000 | 0.000800 | 26.415900 |
| holt_linear | default | 0.000000 | 0.000800 | 26.415900 |
| no_action | default | 9.650000 | 0.000000 | 20.350000 |
| oracle | default | 0.000000 | 0.000000 | 26.666700 |
| seasonal_naive | default | 0.000000 | 0.000000 | 26.416700 |
| seasonal_naive_24 | default | 0.000000 | 0.000000 | 26.416700 |

## Learning curves

| Dataset | Scenario | Month | Learning MAE | Frozen MAE | Delta vs frozen |
| --- | --- | --- | --- | --- | --- |
| energy-gefcom | regime | 1 | 7.500000 | 10.000000 | -2.500000 |
| energy-gefcom | regime | 2 | 0.000000 | 10.000000 | -10.000000 |
| energy-gefcom | regime | 3 | 0.000000 | 10.000000 | -10.000000 |
| energy-gefcom | regime | 4 | 20.000000 | 10.000000 | 10.000000 |
| energy-gefcom | regime | 5 | 12.500000 | 10.000000 | 2.500000 |
| energy-gefcom | regime | 6 | 10.000000 | 10.000000 | 0.000000 |
| retail-inventory | stable | 1 | 7.500000 | 10.000000 | -2.500000 |
| retail-inventory | stable | 2 | 0.000000 | 10.000000 | -10.000000 |
| retail-inventory | stable | 3 | 0.000000 | 10.000000 | -10.000000 |
| retail-inventory | stable | 4 | 0.000000 | 10.000000 | -10.000000 |
| retail-inventory | stable | 5 | 0.000000 | 10.000000 | -10.000000 |
| retail-inventory | stable | 6 | 0.000000 | 10.000000 | -10.000000 |

## Prior releases

Prior published scorecards used different protocols. They are historical references, not paired offline comparisons.

| Release | Protocol | Headline |
| --- | --- | --- |
| 0.9.0 | historical_live | phases 1-5 and 7-12: 4851/5360 = 90.5%; phase 6 tau-bench Retail: 78/80 = 97.5% |
| 1.1.0 | offline_fixture | in-tree fixture exact-match 1.000 on four starter packs |

## Live results

- Status: `not_run`
- Notes: Live sweeps are manual, require PHASE13_SPEND_CAP_USD, and are excluded from pull-request CI.

## Limitations

- Offline fixtures show the mechanism. They do not prove production savings.
- Sealed holdout rows, labels, and private seeds stay outside this artifact.
- Restricted datasets are referenced by license and checksum only.
- Where Agent Factory loses, ties, or the interval is inconclusive, this scorecard says so.
