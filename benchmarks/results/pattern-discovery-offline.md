# Pattern discovery: offline gate

This gate checks the benchmark itself. A reference solver that knows the answers must score perfectly, and data with no pattern must produce no findings. It does not measure Agent Factory. Those results are in [Benchmarks](../README.md#pattern-discovery).

## Results

| Scenario | Seed | Patterns | Reference hits | Null false discoveries | Gate |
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

## Pass thresholds

These thresholds were fixed before scoring:

- Offline planted gate: exact recovery of every planted slice and mechanism.
- Offline null gate: zero confirmed patterns.
- Timestamp-only predictions: incorrect.
- Duplicate predictions: no extra credit.
