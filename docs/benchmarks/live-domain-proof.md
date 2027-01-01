# Live-domain proof methodology

This proof asks whether a goal plus labeled data is enough for `BuildSwarm` to build a working agent team. It is the measurement for issue #765. The harness lives in `benchmarks/live-domain-proof/`.

A live run is manual. Pull-request CI runs the offline dry-run only.

## What is measured

For each domain the harness:

1. Gives `BuildSwarm` only the goal and the training cases.
2. Scores the built domain on held-out cases that were never in that training file.
3. Scores the same held-out cases with one agent, with the team when `BuildSwarm` kept a team, and with a hand-written baseline.
4. Records the domain metric, build cost, run cost, latency, and run errors.

`BuildSwarm` still holds back about a third of the training cases for its own final test. Those cases are not the external holdout.

## Domains and datasets

| Domain | Source | License | Train | Held-out | Metric |
| --- | --- | --- | --- | --- | --- |
| Incident triage | [UCI incident event log](https://archive.ics.uci.edu/dataset/498/incident+management+process+enriched+event+log) | CC BY 4.0 | 36 | 24 | accuracy |
| Retail demand | [UCI Online Retail II](https://archive.ics.uci.edu/dataset/502/online+retail+ii) | CC BY 4.0 | 36 | 24 | WAPE, with MAE also recorded |
| Support routing | [Banking77](https://github.com/PolyAI-LDN/task-specific-datasets/tree/master/banking_data) | CC BY 4.0 | 36 | 24 | accuracy |
| Document extraction | [openFDA drug labels](https://open.fda.gov/apis/drug/label/) | public openFDA labeling | 36 | 24 | field accuracy |

Provenance notes sit beside each sample. `datasets.json` lists the source URLs and licenses. The committed files are small derived samples, not the original archives.

## Splits

Training and held-out identifiers do not overlap. Classification samples keep every label in the training split. The held-out files are used only after the build finishes.

## Models

Live runs use OpenRouter:

- workers: `google/gemini-3.8-flash`
- steward, arbiter, and judge: `x-ai/grok-4.7`

The harness refuses older Flash models such as Gemini 2.5 Flash and refuses the expensive models already blocked by the Phase 13 live gate.

## Cost cap

`--spend-cap-usd` defaults to 5. Each build receives the remaining cap as `--spending-limit`, which is the factory's hard build budget. After a build, the domain limit is raised only by what is left of the total cap so held-out evals can run. When the cap is reached, the harness stops and writes the scorecard for the domains that finished.

A live run of all four domains is meant to cost a few dollars. The default cap is the hard stop.

## Baselines

- Incident triage: a short impact-and-urgency rule, with the training majority as fallback.
- Retail demand: repeat the latest known week (`today`).
- Support routing: keyword rules for the eight queues.
- Document extraction: regular expressions and a fixed route and form word list.

These are simple hand-written baselines, not production systems.

## How to run

Offline dry-run, no API key:

```bash
make live-domain-proof-offline
```

Live run:

```bash
export OPENROUTER_API_KEY=...
make live-domain-proof
```

Both write `results.json` and `SCORECARD.md` under `benchmarks/live-domain-proof/results/<date>/` or `<date>-offline/`.

## Limitations

- The samples are small, so a few cases move the score.
- One model pairing is measured.
- Dry-run numbers come from a fake provider and are not accuracy evidence.
- Catalog token prices estimate eval cost. A gateway invoice can differ.
- openFDA `form` labels are derived from dosage text with a documented word list.
- Incident priority in this extract is strongly related to impact and urgency, so the hand-written rule is a strong baseline.
