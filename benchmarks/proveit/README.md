# Prove It

Baselines, sealed holdouts, the release-blocking false-discovery gate, and the published release scorecard.

## Scorecard

```bash
python3 benchmarks/proveit/reproduce.py --offline
make release-prep VERSION=1.3.2
python3 benchmarks/proveit/reproduce.py --from-csv benchmarks/proveit/scorecards/v1.3.2
python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/v1.3.2 --commit "$(git rev-parse HEAD)"
```

`--live` requires `PHASE13_SPEND_CAP_USD` and is refused in CI. Methodology: [METHODOLOGY.md](METHODOLOGY.md). Latest scorecard: [../PROVEIT_SCORECARD.md](../PROVEIT_SCORECARD.md). The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory; those artifacts are superseded until v1.3.3 regeneration.

## Offline smoke

```bash
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
python3 benchmarks/proveit/smoke.py
python3 -m unittest discover -s benchmarks/proveit/tests
```

The smoke runner is deterministic, uses no network, and makes no paid model calls. It checks sealed-holdout coverage, runs lightweight baseline equivalents, and scores the Agent Factory discovery path on null and planted trials.

## Baselines

Release sweeps install the pinned libraries in `requirements.txt` and run seasonal naive, ETS, Prophet, LightGBM, Isolation Forest, STL residuals, SQL `GROUP BY`, and one single-LLM model. Every method sees the same agent-visible split. Labels stay under `labels/`. Forecast cutoffs hide future rows. Inapplicable pairs are `not_applicable`. Failed baselines are reported as errors.

## Sealed holdouts

`manifests/holdouts.json` lists every domain, split type, and commitment. Sealed rows, labels, and private seeds are not stored in git. Pull-request workflows cannot request a sealed split. A release freezes prompts, packs, lessons, and thresholds, then evaluates a fresh seed.

## FDR gate

Null trials include independent random data and structured noise. FDR is the average false-discovery proportion. Each pattern-finding domain and the pooled result must be `<= 0.05`. Planted recall must meet the pre-registered floor. The gate calls `agent-factory proveit discover`, which uses the engine detector, hypothesis ledger, FDR correction, and holdout confirmation.
