---
name: running-evals
description: Run the offline evaluation harness.
---

# Run evals

```bash
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
./agent-factory evaluate
```

This writes `eval-data/` and `eval-results/`. Baselines A–F use 5 repeats. The planted-lesson gate runs each lesson through real replay assessment and must keep a harmful lesson from becoming active and must allow a useful lesson to become active. `./agent-factory evaluate --live` compares Agent Factory with a single-prompt baseline when a live provider is configured.

Pre-launch labeled evaluation:

```bash
./agent-factory eval --domain examples/product-grouping --cases examples/product-grouping/eval-cases.jsonl
```

Prove It offline smoke:

```bash
python3 benchmarks/proveit/smoke.py
```

