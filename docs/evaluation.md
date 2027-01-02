# Evaluation

There are three ways to measure Agent Factory: score your own domain, run the built-in evaluation of the learning loop, and reproduce the release scorecard.

## Score your own domain

Put past cases with known answers in a JSON or JSONL file, then score the domain:

```bash
./agent-factory eval \
  --domain examples/product-grouping \
  --cases examples/product-grouping/eval-cases.jsonl
```

Each row holds the evidence and an `expected` answer. For a domain with several answer fields, `expected` is an object. The report covers exact-match and per-field accuracy, how often a person was asked, false positives, check results, time, and cost. For numeric answers it also scores repeating today's value and records the design score, that baseline, and the skill over it. Add `--live` to use your configured model.

To gate a domain in CI, name the file `eval-cases.jsonl` and set thresholds:

```bash
./agent-factory domain test my-domain --require-eval \
  --min-exact-match 0.8 --min-check-pass 0.8
```

A domain can set its own `min_exact_match` and `min_check_pass` in `test.yaml`. Thresholds on the command line win over that file.

## Check the learning loop

```bash
./agent-factory evaluate
```

This runs offline on synthetic cases and writes reports to `eval-results/`. It has three parts:

- **Baselines A to F** show how answers change as lessons, checks, and review are added.
- **Planted lessons** send useful, harmful, and conflicting lessons through the real test. A useful lesson must activate, and a harmful one must not.
- **Reviewer check** plants right and wrong answers and reports how many the automated reviewer catches.

`--live` compares Agent Factory with a single prompt that is given the same notes.

## Release scorecard

Every release includes a scorecard, called Prove It, that compares Agent Factory with independent baselines. `internal/scorecard` builds and verifies the published files. Published scorecards use offline fixtures unless they include a live section.

| Part | What it measures |
| --- | --- |
| Baselines | Classical forecasting and anomaly methods, SQL slice search, and a single model, on the same data and graders |
| Sealed holdouts | Data whose rows and labels stay outside the repository. Only commitment hashes are public |
| False discoveries | Pattern discovery on each field's own data, with and without a planted pattern. A release is blocked above a 5% rate |
| Generality | Domain packs from several fields, run on the same unmodified engine |
| Learning curves | A copy that learns against a frozen copy over six months of real daily data |
| Business value | Modeled retail cost and analyst hours, from published assumptions |

Agent Factory runs [sealed](../benchmarks/proveit/METHODOLOGY.md#sealed-runs): it cannot reach the answers, the repository, or any network address except the model. Every run is then checked for leaked answers, and a scorecard without a clean check is refused.

```mermaid
flowchart LR
  Public["Development data"] --> Runs["Agent Factory and baselines"]
  Sealed["Sealed holdouts"] --> Gates["Release gates"]
  Runs --> Gates
  Runs --> Card["Scorecard, CSV files, and manifest"]
  Gates --> Card
  Card --> Release["Release"]
```

Reproduce the offline scorecard without a model provider:

```bash
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
python3 benchmarks/proveit/smoke.py
python3 benchmarks/proveit/reproduce.py --offline
```

The offline scorecard uses small fixtures, so it shows that the pipeline works. The live sweeps in [Benchmarks](../benchmarks/README.md) measure accuracy with real models.

## Live-domain proof

`BuildSwarm` can be measured on small public domains with `make live-domain-proof`. Each domain gets a goal and training cases only. Held-out cases stay unseen until the build finishes. The harness compares the built team, one agent, and a hand-written baseline, and stops at a spend cap. A stopped run can resume from its results directory with a higher cumulative cap. `make live-domain-proof-offline` runs the same harness against a fake provider. Method, datasets, and licenses are in [Live-domain proof](benchmarks/live-domain-proof.md).

The Heizen exception adapter is separate. `python3 benchmarks/exception-sensing/heizen/prepare.py --offline` loads the committed sample, and `python3 benchmarks/exception-sensing/heizen/score.py --offline` checks that labels stay out of the agent files, that the two planted supplier patterns are found, and that severity and resolution kind are reported next to a text baseline fitted on train descriptions. The per-code majority is labeled `oracle_code_majority` because it uses the held-out code. The committed sample is enriched; the full-file result is SUP-019 with 77 `B-NCF` rows against 10, and SUP-007 with 45 `B-PRC` rows against 8.

The combined offline eval is `python3 benchmarks/exception-sensing/eval/run.py --offline`. It writes a scorecard with detection and dedup, attribution, and routing for all four slices. The methodology is in [Exception-sensing evaluation](benchmarks/exception-sensing.md).

The DataCo late-delivery adapter is `python3 benchmarks/exception-sensing/dataco/prepare.py --offline` and `python3 benchmarks/exception-sensing/dataco/score.py --offline`. It drops personal columns, leaves canceled shipments out of the on-time class, and reports derived routing labels. Detection, dedup, and slice scores take predictions keyed by id. The majority and per-mode baselines are learned on train.

Store-inventory exceptions are derived by `benchmarks/exception-sensing/inventory/RULES.md`. Run `python3 benchmarks/exception-sensing/inventory/prepare.py --offline` and `python3 benchmarks/exception-sensing/inventory/score.py --offline`. Detection, dedup, and attribution score predictions keyed by id. Distractor false-positive rates count only clear days.

The perpetual-inventory generator is `python3 benchmarks/exception-sensing/perpetual/generate.py --offline` and `python3 benchmarks/exception-sensing/perpetual/score.py --offline`. Agent ids do not name the scenario. Scoring takes predictions keyed by id, checks duplicate links, and reports false discoveries over everything flagged.

Live outcomes are ingested with `POST /api/outcomes`. In an `autonomous` domain, or one that enables `outcome_autonomy`, those outcomes also score findings and actions, set per-type trust, apply learned calibration, and roll back degrading changes. Pass `higher_is_better` or set it on the domain before an action outcome can be scored. `control_pre` and `control_post`, or `counterfactual`, separate the action's effect from a season, and `guardrails` lists metrics that must not get worse. `GET /api/outcome-autonomy` and `agent-factory outcome-loop` show the closed loop.

- [Latest scorecard](../benchmarks/PROVEIT_SCORECARD.md)
- [Methodology](../benchmarks/proveit/METHODOLOGY.md): metrics, intervals, and holdout rules
- [Pattern discovery benchmark](../benchmarks/phase13/README.md)
