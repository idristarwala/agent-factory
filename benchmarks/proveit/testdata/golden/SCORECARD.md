# Prove It scorecard v1.3.0

This scorecard is generated from recorded run output. Offline fixture results and live results stay in separate sections. Modeled retail dollars are estimates, not measured production savings.

- Mode: `offline`
- Release: `1.3.0`
- Latest stable link: `benchmarks/PROVEIT_SCORECARD.md`
- Methodology: `benchmarks/proveit/METHODOLOGY.md`
- FDR gate passed: `true`
- Publication complete: `true`

## Offline comparisons against baselines

| Result | Count |
| --- | --- |
| Wins | 1 |
| Ties | 1 |
| Losses | 0 |
| Inconclusive | 0 |

## Per-dataset results

| Dataset | Metric | Agent Factory | Best baseline | Comparison |
| --- | --- | --- | --- | --- |
| offline-forecast-fixture | mae | 0.400000 | 0.500000 (seasonal_naive) | win |

## Baseline lift

| Dataset | Method | Metric | Lift | Comparison |
| --- | --- | --- | --- | --- |
| offline-forecast-fixture | ets | mae | 0.000000 | tie |
| offline-forecast-fixture | seasonal_naive | mae | 0.100000 | win |

## False discoveries

| Domain | Trials | FDR | Recall | Passed |
| --- | --- | --- | --- | --- |
| pattern-discovery | 8 | 0.000000 | 1.000000 | true |

## Cross-field generality

- Index: `1.000000`
- Worst domain: `1.000000`
- Runnable non-retail packs: `1/1`

| Pack | Field | Runnable | Score | Relative | FDR |
| --- | --- | --- | --- | --- | --- |
| energy-load | energy | true | 1.000000 | 1.000000 | 0.000000 |

## Retail business value

Figures below are modeled from versioned cost files.

| Method | Scenario | Stockout dollars | Overstock cost | Net value |
| --- | --- | --- | --- | --- |
| seasonal_naive | default | 4.000000 | 3.000000 | 10.000000 |

## Learning curves

| Dataset | Scenario | Month | Learning MAE | Frozen MAE | Delta vs frozen |
| --- | --- | --- | --- | --- | --- |
| retail-inventory | stable | 1 | 1.200000 | 1.500000 | -0.300000 |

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
