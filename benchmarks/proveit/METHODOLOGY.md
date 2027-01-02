# Release scorecard methodology

This document defines every metric on the Prove It scorecard, the direction of improvement, aggregation, intervals, error handling, holdout rules, and limitations.

The scorecard is generated from recorded run output by `python3 benchmarks/proveit/reproduce.py`. Pull-request CI uses the offline mode. A live sweep is manual and requires `PHASE13_SPEND_CAP_USD`.

## Result classes

Each comparable row is a **win**, **tie**, **loss**, or **inconclusive** difference.

- **win**: Agent Factory is better than the baseline by more than `1e-6`, and a published interval does not contain zero.
- **tie**: the absolute difference is at most `1e-6`.
- **loss**: Agent Factory is worse by more than `1e-6`, and a published interval does not contain zero.
- **inconclusive**: a method failed, a pair is `not_applicable`, a score is missing, or the confidence interval contains zero.

Offline fixture results and live results are reported in separate sections.

## Metrics

| Metric | Applies to | Direction | Notes |
| --- | --- | --- | --- |
| MAE, MAPE, sMAPE, pinball, RMSE, WAPE, MASE | Forecasting | Lower is better | Zero actuals stay finite |
| Accuracy, exact match, joint F1 | Classification and pattern finding | Higher is better | Domains 13–15 require exact slice and mechanism |
| MASE, WRMSSE | Domain 15 forecasting | Lower is better | Compared with seasonal-naive and Croston baselines |
| Lift | Agent Factory minus baseline, or the reverse for error metrics | Higher is better | Negative lift is published |
| FDR | Pattern finding, on null controls and on planted patterns | Lower is better | Release gate: every pattern-finding domain and the pooled result `<= 0.05` on both |
| Planted recall | Planted-pattern trials | Higher is better | Floor is `0.5` |
| Generality index | Non-retail packs | Higher is better | Formula published before scoring |
| Modeled stockout dollars, overstock carrying cost, analyst hours, cost per correct finding | Retail | Context-specific | Modeled estimates from versioned cost files |
| Learning-curve MAE and frozen-copy delta | Chronological replay | Lower MAE is better | Point-in-time cutoff; the frozen copy never activates new lessons; the baseline repeats the same weekday of the week before |

## What each part runs

- **Forecast comparison.** `agent-factory forecast` forecasts 60 independent hourly series, ten seeds each of six shapes. Every baseline gets the same histories.
- **False discoveries.** `agent-factory proveit discover` runs on each domain's own generated data, with that domain's columns, series, and patterns. Each domain has 60 null scenarios and 12 planted ones. The engine proposes patterns from the discovery rows and confirms them on held-out rows. Only confirmed patterns are scored.
- **Generality.** The same discovery command runs on each pack with other seeds. The score is F1 over exact slice and mechanism. SQL search and anomaly detectors read the same rows and are scored on the slice alone, because they cannot name a mechanism. Changing every held-out number must not change what the engine proposes.
- **Learning curves.** Two copies forecast real daily series, UCI Online Retail and UCI household power, one day at a time. Outcomes of the development days can teach the learning copy. A lesson becomes active only when it helps on holdout days. Nothing is learned from the release-test days. The replay runs twice, the second time with every later value changed, and earlier forecasts must stay the same.

The seeds of the false-discovery and generality runs are not used for building the detectors.

Predictions are matched to planted patterns with exact matches first, so their order does not affect the score.

## Sealed runs

Agent Factory runs where the answers are out of reach. `benchmarks/integrity/seal.py` does this for the false-discovery, generality, and forecast parts, for live runs, for Phase 13, and for recorded exception-sensing answers.

- The workspace is empty except for the binary, the domain packs without their answer files, and the input of that run. It has no git history.
- The answers are in another directory. That directory and the repository are covered by an empty file system in the run's own mount namespace, so no tool or MCP server started by the run can read them.
- The network is off. A live run reaches one address, a recorder that forwards model calls to the provider, stops at the spending cap, and keeps the provider key outside the sandbox.
- Cases get neutral numbers in place of ids that describe the answer. Answers are scored by id after the run, outside it.

After the run, the audit checks every command line, input file, and model call for answer fields, held-out ids, and answer values that the pack and the evidence do not mention. It also checks these and every output for the path of an answer file and for the canary, a random string written beside each answer. One finding fails the run. A run that recorded nothing, or had no answers to look for, fails too.

The scorecard shows the audit of each part under "Sealed runs". Verification refuses a scorecard with a missing, failed, or unisolated part, and a learning curve whose earlier forecasts moved when the future changed.

The learning curve is not part of that table. Its data ships inside the binary, so it relies on the changed-future check instead.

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
