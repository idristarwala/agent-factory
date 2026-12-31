# Pattern discovery: live models

Recorded on 2026-12-31 through OpenRouter, on the discovery changes made for issue #661. The target of finding 75% of planted patterns is not met.

## Results

Three sets of generated data were used, and none of them was used while tuning. Each set has 6 seeds run in 3 domains, which gives 18 runs and 90 planted patterns. A hit must name the exact slice and the cause.

| Method | Seeds 51–56 | Seeds 61–66 | Seeds 71–76 | Total | Wrong findings |
| --- | --- | --- | --- | --- | --- |
| Previous detector, no model | 48 | 51 | 48 | 147/270 (54%) | 0 |
| Current detector, no model | 54 | 51 | 57 | 162/270 (60%) | 0 |
| Qwen4 35B and the detector | 57 | 65 | 59 | 181/270 (67%) | 15 |
| DeepSeek V4.1 Flash and the detector | 59 | 61 | 60 | 180/270 (67%) | 11 |

- The code had small fixes between the sets. Seeds 71–76 ran on the final engine code.
- On data with no pattern there were no wrong findings: 0 in 24 Qwen runs and 0 in 3 DeepSeek runs. DeepSeek has too few of these runs to say much.
- One run cost about $0.001 with Qwen and $0.003 with DeepSeek.

## A goal without a domain pack

DeepSeek was also given only a goal and the data, on seeds 61–66. It found the right slice for 64% of the patterns, but named the cause exactly for only 22%. Without a pack, names are general, such as `slice_difference`.

## What is missed

- Short events that ended before the holdout period, such as most ticket bursts. They cannot be checked again on later data.
- Level shifts that are smaller than the normal swings of the series.
- Some changes in a repeating cycle, which look like a jump in level.

## Reproduce

The models are `qwen/qwen4-35b-a3b` and `deepseek/deepseek-v4.1-flash-1214`. For each seed, `generate_v170_scenario` in `benchmarks/phase13/harness/generate.py` makes the data and `grade_predictions` in `benchmarks/phase13/harness/grade.py` scores it. The command under test is `agent-factory proveit discover --domain DOMAIN --records FILE --holdout FILE`, with the domains `incident-rca`, `inventory-anomaly`, and `forecast-regime`. The detector rows use `AGENT_FACTORY_PROVIDER=offline`.
