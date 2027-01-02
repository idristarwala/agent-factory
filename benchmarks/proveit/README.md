# Release scorecard (Prove It)

This harness compares Agent Factory with independent baselines and produces the scorecard published with each release. [Evaluation](../../docs/evaluation.md#release-scorecard) gives an overview, and [Methodology](METHODOLOGY.md) defines every metric.

## Run it offline

```bash
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
python3 benchmarks/proveit/smoke.py
python3 -m unittest discover -s benchmarks/proveit/tests
python3 benchmarks/proveit/reproduce.py --offline
```

Offline runs are deterministic, use no network, and make no model calls. They need Linux, because every run of Agent Factory is [sealed](METHODOLOGY.md#sealed-runs).

## Check a published scorecard

```bash
python3 benchmarks/proveit/reproduce.py --from-csv benchmarks/proveit/scorecards/v1.9.0
python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/v1.9.0 \
  --commit "$(git rev-parse HEAD)" --released
```

Leave out `--released` when preparing a release. The check then also requires the code and data to match the scorecard. See [Releasing](../../docs/RELEASING.md).

## Baselines

Every method sees the same data. Labels are kept from agents, and forecast cutoffs hide future rows.

| Method | Used for |
| --- | --- |
| Seasonal naive, ETS, Prophet, LightGBM | Forecasting |
| Isolation Forest, STL residuals | Anomalies |
| SQL `GROUP BY` search | Finding slices |
| One strong model | All tasks |

Install the pinned libraries in `requirements.txt` for a full run. Without them, the harness uses simpler stand-ins and labels them as such. A pair that does not apply is marked `not_applicable`, and a failed baseline is reported as an error.

## Release gates

- **Sealed holdouts.** `manifests/holdouts.json` lists each split and its commitment hash. The rows, labels, and private seeds are stored outside git, and pull requests cannot request them.
- **False discoveries.** Each pattern-finding domain, and all of them together, must stay at or below 5%, both on data with no pattern, over at least 60 trials, and on data with a planted pattern. They must also find at least half of the planted patterns.
- **Sealed runs.** A scorecard is refused when a result has no record of a sealed run with a clean audit.

## Live runs

`--live` calls real models. It needs a spending cap in `PHASE13_SPEND_CAP_USD` and is refused in CI. Cases are answered in sealed runs and scored by id outside them. Live results are kept separate from offline ones.
