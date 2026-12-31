# Pattern discovery: live models

Recorded on 2026-12-31 through OpenRouter, on the discovery changes made for issue #661. The target is to find 75% of planted patterns. Results are at the target, not clearly above it.

## Results

The data is generated, and these seeds were not used while tuning. There are 12 seeds run in 3 domains, which gives 36 runs and 180 planted patterns. A hit must name the exact slice and the cause. The previous version was run on the same data.

| Method, seeds 101–106 and 111–116 | Previous version | Current version | Wrong findings, previous | Wrong findings, current |
| --- | --- | --- | --- | --- |
| Built-in detector, no model | 108/180 (60%) | 126/180 (70%) | 0 | 0 |
| Qwen4 35B and the detector | 115/180 (64%) | 134/180 (74%) | 13 | 5 |
| DeepSeek V4.1 Flash and the detector | not run | 135/180 (75%) | not run | 8 |

- An earlier build of the current version was run on seeds 81–86 and 91–96. The detector found 117/180, Qwen 136/180 with 16 wrong findings, and DeepSeek 132/180 with 6. Most of Qwen's wrong findings named a past event as a lasting shift, which the current version no longer does.
- After review the rule for past events was tightened. The detector found the same 126/180 with no wrong findings. A second Qwen run on the same data found 137/180 with 5 wrong findings.
- On data with no pattern there were no wrong findings: 0 in 18 Qwen runs on that earlier build, and 0 in 60 detector runs on the current version. DeepSeek had 0 in 3 runs on an older version, which is too few to say much.
- One run cost about $0.001 with Qwen and $0.003 with DeepSeek.

## Events that are already over

A burst or stockout that ended before the holdout cannot be repeated on later data. It is confirmed by a stricter test on the discovery data and labeled `event_over`. The holdout does not support such a finding on its own.

## A goal without a domain pack

DeepSeek was also given only a goal and the data, on an older version and seeds 61–66. It found the right slice for 64% of the patterns, but named the cause exactly for only 22%. Without a pack, names are general, such as `slice_difference`.

## What is missed

- Changes in a repeating cycle. No pack detector covers them, so only a model can find them, and it finds fewer than half.
- Level shifts that are smaller than the normal swings of the series.
- Promotions that the detector's half-and-half comparison does not see.
- Two events that overlap in one slice.

## Reproduce

The models are `qwen/qwen4-35b-a3b` and `deepseek/deepseek-v4.1-flash-1214`. For each seed, `generate_v170_scenario` in `benchmarks/phase13/harness/generate.py` makes the data and `grade_predictions` in `benchmarks/phase13/harness/grade.py` scores it. The command under test is `agent-factory proveit discover --domain DOMAIN --records FILE --holdout FILE`, with the domains `incident-rca`, `inventory-anomaly`, and `forecast-regime`. The detector rows use `AGENT_FACTORY_PROVIDER=offline`.
