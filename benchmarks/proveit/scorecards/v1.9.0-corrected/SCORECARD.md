# Prove It scorecard v1.9.0-corrected

This scorecard is generated from recorded run output. Offline fixture results and live results stay in separate sections. Modeled retail dollars are estimates, not measured production savings.

- Mode: `offline`
- Release: `1.9.0-corrected`
- Latest stable link: `benchmarks/PROVEIT_SCORECARD.md`
- Methodology: `benchmarks/proveit/METHODOLOGY.md`
- FDR gate passed: `true`
- Publication complete: `true`

## Offline comparisons against baselines

| Result | Count |
| --- | --- |
| Wins | 2 |
| Ties | 0 |
| Losses | 0 |
| Inconclusive | 2 |

## Per-dataset results

| Dataset | Metric | Agent Factory | Best baseline | Comparison |
| --- | --- | --- | --- | --- |
| offline-forecast-series | mae | 5.076010 | 4.733591 (seasonal_naive) | loss |

## Baseline lift

| Dataset | Method | Metric | Lift | Comparison |
| --- | --- | --- | --- | --- |
| offline-forecast-series | ets | mae | 4.287215 | win |
| offline-forecast-series | holt_linear | mae | 4.287215 | win |
| offline-forecast-series | seasonal_naive | mae | -0.342419 | inconclusive |
| offline-forecast-series | seasonal_naive_24 | mae | -0.342419 | inconclusive |

## False discoveries

| Domain | Trials | FDR | Recall | Passed |
| --- | --- | --- | --- | --- |
| energy-load | 60 | 0.000000 | 1.000000 | true |
| finance-anomaly | 60 | 0.000000 | 1.000000 | true |
| forecast-regime | 60 | 0.000000 | 0.888889 | true |
| healthcare-ops | 60 | 0.000000 | 1.000000 | true |
| incident-rca | 60 | 0.000000 | 1.000000 | true |
| inventory-anomaly | 60 | 0.004630 | 1.000000 | true |
| pattern-discovery | 60 | 0.000000 | 0.875000 | true |
| phase-13-incident-cluster | 60 | 0.000000 | 1.000000 | true |
| phase-14-inventory-censor | 60 | 0.000000 | 1.000000 | true |
| phase-15-forecast-hierarchy | 60 | 0.000000 | 0.833333 | true |

## Cross-field generality

- Index: `1.000000`
- Worst domain: `1.000000`
- Runnable non-retail packs: `4/4`

| Pack | Field | Runnable | Score | Relative | FDR |
| --- | --- | --- | --- | --- | --- |
| energy-load | energy | true | 1.000000 | 1.000000 | 0.000000 |
| finance-anomaly | finance | true | 1.000000 | 1.000000 | 0.000000 |
| forecast-regime | retail | true | 0.971429 | 1.000000 | 0.000000 |
| healthcare-ops | healthcare | true | 1.000000 | 1.000000 | 0.000000 |
| incident-rca | it-incidents | true | 1.000000 | 1.000000 | 0.000000 |
| inventory-anomaly | retail | true | 1.000000 | 1.000000 | 0.000000 |
| pattern-discovery | retail | true | 0.909091 | 1.000000 | 0.000000 |

## Retail business value

Figures below are modeled from versioned cost files.

| Method | Scenario | Stockout dollars | Overstock cost | Net value |
| --- | --- | --- | --- | --- |
| agent_factory | default | 0.647400 | 0.000000 | 5.769300 |
| ets | default | 0.000000 | 0.005300 | 6.411400 |
| holt_linear | default | 0.000000 | 0.005300 | 6.411400 |
| no_action | default | 9.650000 | 0.000000 | -9.650000 |
| oracle | default | 0.000000 | 0.000000 | 6.666700 |
| seasonal_naive | default | 0.000000 | 0.001800 | 6.414900 |
| seasonal_naive_24 | default | 0.000000 | 0.001800 | 6.414900 |

## Learning curves

| Dataset | Scenario | Month | Learning MAE | Frozen MAE | Delta vs frozen |
| --- | --- | --- | --- | --- | --- |
| household-power | regime | 1 | 4.066919 | 4.066919 | 0.000000 |
| household-power | regime | 2 | 3.007433 | 3.007433 | 0.000000 |
| household-power | regime | 3 | 3.295097 | 3.295097 | 0.000000 |
| household-power | regime | 4 | 4.754692 | 4.754692 | 0.000000 |
| household-power | regime | 5 | 9.479015 | 9.479015 | 0.000000 |
| household-power | regime | 6 | 6.921129 | 6.921129 | 0.000000 |
| online-retail | stable | 1 | 4590.961750 | 4590.961750 | 0.000000 |
| online-retail | stable | 2 | 4149.370059 | 4149.370059 | 0.000000 |
| online-retail | stable | 3 | 5733.353169 | 5733.353169 | 0.000000 |
| online-retail | stable | 4 | 5673.425880 | 5673.425880 | 0.000000 |
| online-retail | stable | 5 | 5567.995302 | 5567.995302 | 0.000000 |
| online-retail | stable | 6 | 4839.168090 | 4839.168090 | 0.000000 |

## Sealed runs

Answers, the repository, and the network were out of reach. Every input, model call, and output was then checked for leaked answers.

| Part | Runs | Isolated | Audit passed |
| --- | --- | --- | --- |
| false_discoveries | 720 | true | true |
| forecast | 60 | true | true |
| generality | 189 | true | true |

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
