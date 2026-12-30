# Prove It methodology

This document defines every metric on the v1.3.0 Prove It scorecard, the direction of improvement, aggregation, intervals, error handling, holdout rules, and limitations.

The scorecard is generated from recorded run output by `python3 benchmarks/proveit/reproduce.py`. Pull-request CI uses the offline mode. A live sweep is manual and requires `PHASE13_SPEND_CAP_USD`.

## Result classes

Each comparable row is a **win**, **tie**, **loss**, or **inconclusive** difference.

- **win**: Agent Factory is better than the baseline by more than `1e-6`, and a published interval does not contain zero.
- **tie**: the absolute difference is at most `1e-6`.
- **loss**: Agent Factory is worse by more than `1e-6`, and a published interval does not contain zero.
- **inconclusive**: a method failed, a pair is `not_applicable`, a score is missing, or the confidence interval contains zero.

Offline fixture results and live results are reported in separate sections. Historical v0.9.0 and v1.1.0 scorecards used different protocols and are listed as prior-release references.

## Metrics

| Metric | Applies to | Direction | Notes |
| --- | --- | --- | --- |
| MAE, MAPE, sMAPE, pinball, RMSE, WAPE, MASE | Forecasting | Lower is better | Zero actuals stay finite |
| Accuracy, exact match, joint F1 | Classification and pattern finding | Higher is better | Domains 13–15 require exact slice and mechanism |
| MASE, WRMSSE | Domain 15 forecasting | Lower is better | Compared with seasonal-naive and Croston baselines |
| Lift | Agent Factory minus baseline, or the reverse for error metrics | Higher is better | Negative lift is published |
| FDR | Null-control pattern finding | Lower is better | Release gate: every pattern-finding domain and the pooled result `<= 0.05` |
| Planted recall | Planted-pattern trials | Higher is better | Floor is `0.5` |
| Generality index | Non-retail packs | Higher is better | Formula published before scoring |
| Modeled stockout dollars, overstock carrying cost, analyst hours, cost per correct finding | Retail | Context-specific | Modeled estimates from versioned cost files |
| Learning-curve MAE and frozen-copy delta | Chronological replay | Lower MAE is better | Point-in-time cutoff; frozen copy never activates new lessons |

## Aggregation

- Per-dataset rows keep the original metric.
- Baseline lift is reported for every applicable method. Failed baselines stay in the table as errors.
- Headline comparison counts are unweighted tallies of win/tie/loss/inconclusive lift rows.
- The generality index is `(runnable_non_retail / n_non_retail) * mean(min(1, score_i / max(best_baseline_i, epsilon)))`. The worst-domain relative score is reported separately.
- Business-value rows use the same replenishment policy for Agent Factory, baselines, oracle, and no-action. Low, default, and high sensitivity stay labeled modeled.

## Confidence intervals

Paired bootstrap intervals use seed `13` and 200 draws over at least 50 per-case errors, matching `benchmarks/proveit/lift.py`. FDR intervals are Clopper-Pearson 95% bounds over at least 60 null trials. An interval that contains zero is inconclusive.

## Errors and abstentions

Engine or provider errors and `cannot_answer` abstentions count as incorrect for accuracy metrics. They are never dropped. A failed baseline is an error row. `unknown` and `failed` evidence stay distinct from `absent`.

## Holdout rules

Public manifests store split versions and SHA-256 commitment hashes only. Sealed rows, labels, and private seeds stay outside git. Discovery uses the public development partition. Confirmation uses the sealed holdout. The release-test partition stays sealed until a frozen candidate is evaluated. Pull-request CI cannot request a sealed split.

## Limitations

- Offline fixtures show the mechanism. They do not prove value on restricted operational data.
- Restricted datasets are referenced by license and checksum. They are not redistributed.
- Live OpenRouter sweeps are excluded from default CI.
- Modeled retail dollars are not measured production savings.
