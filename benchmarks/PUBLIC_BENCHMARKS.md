# Public benchmark submissions

Submission tooling writes files for a person to upload. It never posts to an external leaderboard. Recorded status is `local`, `submitted`, `accepted`, or `published`. A local result is not an official placement.

## TSB-AD

- Dataset: TSB-AD-U/M, Apache-2.0 curation; original series keep their source licenses
- Split: official TSB-AD series splits
- Metrics: VUS-PR and VUS-ROC
- Submission format: `series_id,timestamp,score`
- Status: local artifacts can be generated. Record an external attempt only after a person uploads it.

## M5-style forecasting

- Dataset: M5 hierarchy, Zenodo CC-BY-4.0 mirror preferred
- Split: last 28 days of the public M5 horizon, or the fixture horizon for CI
- Metrics: WRMSSE and WSPL
- Submission format: hierarchical point forecasts plus the nine M5 quantiles
- Status: the original M5 competition is closed. Publish the reproducible M5-style comparison. If a later compatible leaderboard accepts entries, record `submitted` only after a person uploads the files.

## tau-bench

- Dataset: public tau-bench Retail task set
- Protocol: repeated trials, reward = final DB hash equals the golden hash, report pass^k
- Harness: Phase 6 tau-retail stdio MCP server; CI uses `benchmarks/phase13/harness/tau_mock.py`
- Status: local pass^k is not an official leaderboard placement

## Synthetic fixtures

Committed Phase 13 files are synthetic stand-ins. Exporters refuse to write those results as official submissions.

## Commands

```bash
python3 benchmarks/phase13/harness/smoke.py
python3 benchmarks/phase13/harness/release_sweep.py
agent-factory benchmark-submit --input submission.json
```

Live full-dataset runs need `PHASE13_SPEND_CAP_USD` and reuse the existing hard budget guard. Default CI stays offline.
