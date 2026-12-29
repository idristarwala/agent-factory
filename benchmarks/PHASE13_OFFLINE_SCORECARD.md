# Phase 13 offline scorecard

Measured on the current tree with the deterministic oracle. No network and no LLM calls.

## Planted-pattern gate

| Scenario | Seed | Patterns | Oracle joint hits | Null false discoveries | Gate |
| --- | --- | --- | --- | --- | --- |
| planted | 13 | 5 | 5/5 | — | pass |
| planted | 7 | 3 | 3/3 | — | pass |
| planted | 21 | 4 | 4/4 | — | pass |
| null | 13 | 0 | — | 0 | pass |
| null | 99 | 0 | — | 0 | pass |

Reproduce:

```bash
python3 benchmarks/phase13/harness/smoke.py
python3 -m unittest discover -s benchmarks/phase13/tests
```

The committed fixtures are `benchmarks/phase13/fixtures/planted-seed-13` and `benchmarks/phase13/fixtures/null-seed-13`.

## Dataset fixture graders

Synthetic fixtures stand in for licensed downloads. Oracle predictions on those fixtures recover the labeled slice and mechanism. Live model scores are not in this file; a live scorecard needs a spending cap and the download steps in [phase13/README.md](phase13/README.md).

## Pass thresholds

These thresholds were fixed before scoring:

- Offline planted gate: exact recovery of every planted slice and mechanism.
- Offline null gate: zero confirmed patterns.
- Timestamp-only predictions: incorrect.
- Duplicate predictions: no extra credit.
