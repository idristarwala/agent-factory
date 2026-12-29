# Prove It (v1.3.0)

Prove It publishes evidence that Agent Factory is compared with independent baselines on held-out data, and that anyone can regenerate the release scorecard from recorded results.

This overview covers issues [#492](https://github.com/idristarwala/agent-factory/issues/492) through [#499](https://github.com/idristarwala/agent-factory/issues/499).

| Issue | What it adds |
| --- | --- |
| #492 | Classical, SQL, and single-LLM baselines on every sweep |
| #493 | Sealed per-domain holdouts and a fresh release test set |
| #494 | Release-blocking false-discovery gate at FDR 5% or less |
| #495 | Cross-field generality and a domain-pack coupling guard |
| #496 | Retail business-value scoring in modeled dollars and analyst hours |
| #497 | Chronological learning-curve replay against a frozen copy |
| #498 | Local public-benchmark submission files and an adversarial domain-pack challenge |
| #499 | Versioned, reproducible Prove It scorecard for every release |

## Evaluation pipeline

```mermaid
flowchart TB
  Catalog["Domain catalog and pack manifests"] --> Public["Public train and development splits"]
  Catalog --> Sealed["Sealed holdout and fresh release test"]
  Public --> Baselines["Classical SQL and single-LLM baselines"]
  Public --> Factory["Agent Factory discovery and scoring"]
  Baselines --> Lift["Lift wins ties losses inconclusive"]
  Factory --> Lift
  Factory --> FDR["Null-control FDR gate"]
  Sealed --> Freeze["Frozen candidate hash"]
  Freeze --> HoldoutGate["Release holdout gate"]
  Lift --> Generality["Cross-field generality"]
  FDR --> Generality
  HoldoutGate --> Generality
  Generality --> Value["Modeled retail business value"]
  Value --> Curves["Learning-curve replay"]
  Curves --> Recorded["Recorded run output"]
  Recorded --> Scorecard["JSON CSVs manifest Markdown"]
  Scorecard --> Release["Release publication"]
```

Pull-request CI runs the offline path only. It uses scripted or offline providers and makes no paid model calls. A live sweep is manual, requires `PHASE13_SPEND_CAP_USD`, and is stored separately from offline fixtures.

## Reproduce the scorecard

```bash
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
python3 benchmarks/proveit/reproduce.py --offline
make release-prep VERSION=1.3.1
python3 benchmarks/proveit/reproduce.py --from-csv benchmarks/proveit/scorecards/v1.3.1
python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/v1.3.1 --commit "$(git rev-parse HEAD)"
```

The latest stable link is [benchmarks/PROVEIT_SCORECARD.md](../benchmarks/PROVEIT_SCORECARD.md). Versioned artifacts live under `benchmarks/proveit/scorecards/v1.3.1/`. Metric definitions are in [benchmarks/proveit/METHODOLOGY.md](../benchmarks/proveit/METHODOLOGY.md).

HTTP: `GET /api/proveit/scorecard`, `GET /api/proveit/scorecards`, `GET /api/proveit/scorecard/{version}`, `POST /api/proveit/scorecard`. CLI: `agent-factory proveit scorecard`.

## Release rule

The release checklist and `.github/workflows/release.yml` require the scorecard for the tagged version. Evaluate and release check out full git history and verify with `--commit` set to HEAD. Publication fails if the artifact is missing, incomplete, inconsistent with its CSVs, leaking secrets or sealed labels, failing a blocking gate, or recorded against a commit that is neither HEAD nor an ancestor of HEAD.
