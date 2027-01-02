# Pattern discovery benchmark

This benchmark measures whether an agent can isolate the exact slice and mechanism of a recurring pattern. A flagged timestamp without `store_id`, `category`, `supplier_id`, or `service_node` does not receive full credit.

It covers phases 13 to 15 of the [benchmark suite](../README.md). The harness, manifests, domain packs, and fixtures are in this folder. Large datasets are downloaded separately.

## Run it offline

```bash
python3 benchmarks/phase13/harness/smoke.py
python3 benchmarks/phase13/harness/path_metrics.py
python3 -m unittest discover -s benchmarks/phase13/tests
```

The smoke test is deterministic, uses no network, and makes no LLM calls. `.github/workflows/evaluation.yml` runs it in the `evaluate` job.

The offline gates are:

- The deterministic oracle recovers every planted pattern on seeds 7, 13, and 21.
- Each deterministic null control yields zero confirmed patterns.
- Timestamp-only, wrong-slice, wrong-mechanism, and duplicate predictions do not receive extra credit.
- `python3 benchmarks/phase13/harness/path_metrics.py` reports offline planted recall and FDR by discovery path (`hypothesis_loop`, `tool_scan`, `model_plan`, `repair_retry`, `pack_detector`) and by finding source (`model_plan`, `pack_detector`, `tool_scan`). Combined run scores can hide a fallback hit, so model-plan recall is counted only from findings whose source is `model_plan`. It makes no paid model calls.

## Planted-pattern harness

```bash
python3 - <<'PY'
from pathlib import Path
import sys
sys.path.insert(0, "benchmarks/phase13")
from harness.generate import generate_scenario, write_scenario
write_scenario(generate_scenario(13), Path("/tmp/phase13-seed-13"))
PY
python3 benchmarks/phase13/scripts/grade.py \
  --labels /tmp/phase13-seed-13/labels/ground_truth.json \
  --predictions /tmp/phase13-seed-13/oracle.jsonl
```

`generate_scenario(seed)` starts from a clean synthetic baseline and injects 3–5 modes:

- phantom inventory: on-hand > 0 and sales = 0 for 48 hours in one store/category/SKU
- supplier lead-time creep
- ticket bursts tied to one POS version
- promotional spike
- regime shift

`generate_v170_scenario(seed)` is the shared generator for domains 13 to 15. Every positive scenario plants phantom inventory, lead-time creep, a POS-version ticket burst, and a seasonality break, plus an optional fifth mode. Harmless seasonality, holiday, and promotion distractors keep a spike from being enough. Ground-truth manifests live under `labels/manifest.json` with seed, baseline id and checksum, mechanism, slice, window, and effect size. Restricted or uncached baselines are skipped and replaced with the synthetic equivalent; they are never committed.

The same seed, baseline, and configuration reproduce identical tables and labels. Ground truth is written only under `labels/`. Agent-visible CSVs live under `agent/`. Later hours are reserved under `heldout/` for replay.

The random-data null control keeps the same schema and size, draws dimensions and outcomes independently, and labels the scenario with zero patterns. `generate_scenario(..., structured_null=True)` adds shared seasonality and autocorrelated noise without a planted mechanism. `variety=True` shuffles planted mechanisms so release seeds are not copies of development seeds.

## Dataset tracks

| Track | Datasets | Domain pack |
| --- | --- | --- |
| Domain 13 ticketing and incident RCA | AnoMod, AIOps 2019/2020, MSDS, UCI/Kaggle ITSM, Ubuntu/GitHub duplicates | `domains/incident-rca` |
| Domain 14 inventory anomalies | FreshRetailNet-50K, SAPiBench, DataCo, UCI Online Retail II, PrimaForja EOQ | `domains/inventory-anomaly` |
| Domain 15 forecasting and regime shifts | TSB-AD/TimeEval, M5, Monash/GluonTS, GEFCom | `domains/forecast-regime` |

PrimaForja is CC-BY-NC-4.0 and gated. CI uses `fixtures/inventory/primaforja`. MSDS is CC-BY-4.0 and downloaded at run time. Restricted, login-only, and unverified datasets are skipped with a recorded reason.

Manifests with source URL, version, license, checksum, and access notes are in [manifests/datasets.json](manifests/datasets.json). Datasets that need a login, request form, or organizer terms are marked `manual_download`.

```bash
python3 benchmarks/phase13/scripts/download.py
python3 benchmarks/phase13/scripts/prep.py --sample 500
```

`download.py` fetches public files into `benchmarks/phase13/cache/`. Manual datasets print the access note and skip. `prep.py` samples a chronological subset when a download is present and otherwise copies the synthetic fixture.

## Live runs

Live scoring is opt-in. It requires a spending cap and refuses the most expensive models unless `--include-expensive` is set:

```bash
python3 benchmarks/phase13/harness/live.py --spend-cap-usd 5 --model google/gemini-3.8-flash
```

Each pack's cases are answered in a [sealed run](../proveit/METHODOLOGY.md#sealed-runs). The report is written to `eval-results/phase13-live-gate.json` with the audit result, and the command fails when the result may not be published. `--check-only` checks the cap, the model, and the key without calling a model.

Report slice accuracy, mechanism accuracy, joint precision/recall/F1, false discoveries, abstentions, errors, latency, tokens, and cost per dataset and model. Baselines, sealed holdouts, and the false-discovery gate are part of the [release scorecard](../proveit/README.md).

## Domain packs

Each pack is a declarative folder (`domain.yaml`, `schema.json`, `policies.yaml`, `SKILL.md`) loadable by `internal/domains`. Packs may declare `pattern_vocab` with their own slice keys, mechanisms, time fields, data mappings, fixtures, and generic detectors. New fields do not add names to `internal/engine`.

The non-retail packs are `incident-rca`, `energy-load`, `finance-anomaly`, and `healthcare-ops`. CI uses synthetic fixtures, and the healthcare data is entirely synthetic.

```bash
python3 benchmarks/phase13/harness/generality.py
python3 benchmarks/phase13/harness/pack_guard.py --binary ./agent-factory
./agent-factory learning-curve --dataset online-retail --scenario stable --months 6
```

```bash
./agent-factory domain test benchmarks/phase13/domains/pattern-discovery --require-eval
```

## Retail business-value scoring

Every retail dataset in the release sweep names a versioned cost file in `manifests/datasets.json`. Missing configuration fails validation. Changing a cost file changes the reported dollars and hours without a code change. The offline smoke scores Agent Factory, a baseline, the oracle, and no-action under low, default, and high sensitivity, then writes a deterministic CSV.

## Public benchmark adapters

TSB-AD export and VUS metrics, M5-style WRMSSE/WSPL, and the tau-bench mock driver live in `harness/public.py` and `harness/tau_mock.py`. Synthetic fixtures cannot be exported as official submissions. `harness/release_sweep.py` refreshes local status and never uploads.
