# Evaluation

The harness uses synthetic data only. It shows the mechanism. It does not prove value on real operational data.

```bash
./agent-factory evaluate
```

That generates cases into `eval-data/`, runs baselines A–F with five repeats, and runs the planted-lesson gate. Reports land in `eval-results/`, including `eval-results/planted.json`.

Baselines A–F compare how answers change as lessons, checks, and review routing are added. The planted-lesson gate sends each planted lesson through the real replay assessment path. It must keep a harmful lesson from becoming active and must allow a useful lesson to become active.

```bash
./agent-factory evaluate --live
```

`--live` compares Agent Factory with a single-prompt baseline given the same notes. When no live provider is configured, the report records `offline_unavailable`.

See `.agents/skills/running-evals/SKILL.md` and Diagram 3 in [ARCHITECTURE.md](ARCHITECTURE.md) for the learning loop the planted gate exercises.

## Labeled past-case evaluation

```bash
./agent-factory eval --domain examples/product-grouping --cases examples/product-grouping/eval-cases.jsonl
```

Each JSON or JSONL row names evidence and a known `expected` answer. Multi-field domains use an object `expected`. The scorecard reports total cases, exact-match and field-level accuracy, intervention precision and recall, false-positive rate, custom check pass rate, per-case diffs, and latency or token cost. The same runner is available at `POST /api/domains/{id}/evaluate`. `agent-factory domain test <dir>` runs the same labeled cases in an ephemeral database and fails when exact-match or check-pass rates fall below the configured thresholds. `.github/workflows/evaluation.yml` enforces those thresholds on the starter domains.

The completed v0.9.0 12-phase real-world sweep, including the τ-bench Retail multi-turn MCP harness, is documented in [benchmarks/README.md](../benchmarks/README.md). Results are in [benchmarks/V0.9.0_MASTER_SCORECARD.md](../benchmarks/V0.9.0_MASTER_SCORECARD.md).

## Phase 13: pattern finding and root-cause discovery

Phase 13 grades dataset-level discovery. A prediction is fully correct only when both the exact slice (`store_id`, `category`, `supplier_id`, `service_node`, or the dataset's equivalent) and the root-cause mechanism match. A flagged timestamp alone is incorrect.

```bash
python3 benchmarks/phase13/harness/smoke.py
```

That offline smoke injects 3–5 planted failure modes from a seed, checks a random-data null control, and scores synthetic fixtures for the ticketing, inventory, and forecasting tracks. It makes no network or LLM calls. Methodology, manifests, and download steps are in [benchmarks/phase13/README.md](../benchmarks/phase13/README.md). The offline gate is in [benchmarks/PHASE13_OFFLINE_SCORECARD.md](../benchmarks/PHASE13_OFFLINE_SCORECARD.md).
