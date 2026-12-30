# Evaluation

The harness uses synthetic data only. It shows the mechanism. It does not prove value on real operational data.

Forecasting excellence is scored offline with `python3 benchmarks/proveit/forecast_excellence.py` after building `agent-factory`. That script invokes the binary, labels Go fallbacks honestly, and lists metrics that need Chronos weights, LightGBM, statsforecast, restricted retail extracts, or a live OpenRouter sweep as unverified.

```bash
./agent-factory evaluate
```

That generates cases into `eval-data/`, runs baselines A–F with five repeats, runs the planted-lesson gate, and measures the proposal reviewer with planted right and wrong answers. Reports land in `eval-results/`, including `eval-results/planted.json` and `eval-results/reviewer.json`. The reviewer report records catch rate and false-rejection rate across starter domains. It measures the current reviewer and does not change reviewer design.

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

The completed v0.9.0 12-phase real-world sweep, including the τ-bench Retail multi-turn MCP harness, is documented in [benchmarks/README.md](../benchmarks/README.md). Results are in [benchmarks/V0.9.0_MASTER_SCORECARD.md](../benchmarks/V0.9.0_MASTER_SCORECARD.md). The v1.4.0 sweep of the same 12 domains, on the trimmed 7-cell matrix, is in [benchmarks/V1.4.0_SCORECARD.md](../benchmarks/V1.4.0_SCORECARD.md). The v1.7.1 sweep of 15 domains, including pattern-finding domains 13–15, is in [benchmarks/V1.7.1_SCORECARD.md](../benchmarks/V1.7.1_SCORECARD.md). Those live figures measured v1.7.1; v1.7.2 has not been re-swept.

## Pattern-finding analysis tools

Domains that declare `pattern_vocab` receive deterministic read-only tools: `decompose_series`, `score_anomalies`, `detect_changepoints`, `score_subsequences`, `slice_drilldown`, `localize_multidim_rca`, `discover_causal_graph`, `estimate_causal_effect`, and `correlate_logs_traces`. The same tools are listed on the operator MCP surface and in the Starlark `pattern` module. They read agent-visible records only, bound input size, and never return ground-truth labels. Anomaly scorecards report VUS-PR and VUS-ROC. Point-adjusted F1 is not used.

## Phase 13: pattern finding and root-cause discovery

Phase 13 grades dataset-level discovery. A prediction is fully correct only when both the exact slice (`store_id`, `category`, `supplier_id`, `service_node`, or the dataset's equivalent) and the root-cause mechanism match. A flagged timestamp alone is incorrect.

```bash
python3 benchmarks/phase13/harness/smoke.py
```

That offline smoke injects 3–5 planted failure modes from a seed, checks a random-data null control, and scores synthetic fixtures for the ticketing, inventory, and forecasting tracks. It makes no network or LLM calls. Methodology, manifests, and download steps are in [benchmarks/phase13/README.md](../benchmarks/phase13/README.md). The offline gate is in [benchmarks/PHASE13_OFFLINE_SCORECARD.md](../benchmarks/PHASE13_OFFLINE_SCORECARD.md). v1.7.0 reuses that harness: `generate_v170_scenario` plants the four required failure modes, the grader is hash-locked, and timestamp-only answers receive no full credit. Domains 13–15 (`incident-rca`, `inventory-anomaly`, `forecast-regime`) run offline on synthetic fixtures. Live specialist discovery runs a bounded tool-using hypothesis loop over registered scan tools, including labeled forecasting and regime tools when the domain enables them, and records recall and FDR by path. Empty or failed plans continue the loop or fall back to the pack detector. Restricted datasets are skipped with a recorded reason. Domain 15 reports MASE and WRMSSE next to seasonal-naive and Croston baselines.

## Prove It overview

v1.3.0 Prove It covers baselines (#492), sealed holdouts (#493), the FDR gate (#494), cross-field generality (#495), retail business value (#496), learning-curve replay (#497), public submissions and the adversarial challenge (#498), and the release scorecard (#499). The evaluation pipeline and methodology are in [proveit.md](proveit.md) and [benchmarks/proveit/METHODOLOGY.md](../benchmarks/proveit/METHODOLOGY.md). The latest published scorecard is [benchmarks/PROVEIT_SCORECARD.md](../benchmarks/PROVEIT_SCORECARD.md). The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory; those artifacts remain superseded; the v1.3.3 scorecard is generated by the offline pipeline that invokes the `agent-factory` binary. The current offline pipeline invokes `agent-factory eval`.

```bash
python3 benchmarks/proveit/reproduce.py --offline
python3 benchmarks/proveit/reproduce.py --from-csv benchmarks/proveit/scorecards/v1.7.2
```

## Prove It: baselines, sealed holdouts, and the FDR gate

v1.3.0 Wave 1 adds an external comparison and two release gates.

```bash
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
python3 benchmarks/proveit/smoke.py
python3 -m unittest discover -s benchmarks/proveit/tests
```

The baseline runner in `benchmarks/proveit/` scores seasonal naive, ETS, Prophet, LightGBM, Isolation Forest, STL residuals, SQL `GROUP BY` slice search, and a single-LLM baseline on the same agent-visible inputs and graders as Agent Factory. Offline smoke uses stdlib equivalents and a scripted single-LLM stand-in. Full classical libraries are pinned in `benchmarks/proveit/requirements.txt` for release sweeps. Inapplicable method/task pairs are marked `not_applicable`. Lift is Agent Factory minus baseline for higher-is-better metrics and the reverse for error metrics, with paired bootstrap intervals. Live single-LLM and Agent Factory runs require `PHASE13_SPEND_CAP_USD` and exclude the most expensive models unless `--include-expensive` is set.

Every phase and Phase 13 pack has a sealed holdout. Public manifests store split versions and commitment hashes only. Pull-request CI checks disjointness, confirms sealed files are absent from git, and refuses tuning access to a sealed split. A release freezes the configuration hash and needs a fresh test seed that is not a development or retired seed.

The false-discovery gate runs the Agent Factory detector, hypothesis ledger, `learning.AdjustPValues`, and holdout confirmation on independent and structured-noise null controls. FDR is the average false-discovery proportion across null trials. Every pattern-finding domain and the pooled result must stay at or below 0.05, and planted recall must meet the pre-registered floor. Missing results and errors fail closed.

The baseline runner also reports modeled retail dollars for each forecast method, using the same replenishment policy as the oracle and no-action references. Phase 13 smoke scores retail business value from versioned cost files and runs the offline TSB-AD, M5-style, and tau-bench mock checks. Reported dollars are modeled estimates. Public submission files stay local until a person uploads them. See [benchmarks/PUBLIC_BENCHMARKS.md](../benchmarks/PUBLIC_BENCHMARKS.md) and [benchmarks/CHALLENGE.md](../benchmarks/CHALLENGE.md).

## Cross-field generality

Packs declare `pattern_vocab` (`slice_keys`, `mechanisms`, `time_fields`, `data_mappings`, `tasks`, fixtures, and generic detectors). The published index is:

```text
generality = (runnable_non_retail / n_non_retail) * mean(min(1, score_i / max(best_baseline_i, epsilon)))
```

The worst-domain relative score is reported separately. A pack fails if its null-control false-discovery rate exceeds 0.05. Each pack is split with the Wave 1 chronological sealed-holdout policy: discovery uses the public development partition, confirmation uses the sealed holdout, and the release-test partition stays sealed. Relative scores use the Wave 1 baseline runner on the same development rows. IT incidents, energy, finance, and healthcare run from declarative packs and synthetic fixtures.

```bash
python3 benchmarks/phase13/harness/generality.py
python3 benchmarks/phase13/harness/pack_guard.py --binary ./agent-factory
./agent-factory generality
```

## Learning-curve replay

A chronological replay covers at least six simulated months on one retail and one non-retail series. The series is split with the Wave 1 chronological sealed-holdout policy and the report records those cuts. Replay still walks the full six months in time order with the point-in-time cutoff on each copy's call context, so later expiry can be observed. Two isolated copies start from the same state. Both predict with only data available at the simulated clock, then outcomes are revealed. The report also compares the learning copy with a last-value baseline on the same visible history. The learning copy records live outcomes and applies the `governed_assess` policy: confirm, classify, assess, preview, and activate only after a passing assessment. Production defaults stay unchanged; live outcomes still never auto-activate a lesson. The frozen copy never activates new lessons. Reports include monthly and cumulative MAE, WAPE, sMAPE, and pinball loss, the frozen-copy delta, and lesson expiry metrics.

```bash
./agent-factory learning-curve --dataset retail-inventory --scenario stable --months 6
./agent-factory learning-curve --dataset energy-gefcom --scenario regime --months 6
```
