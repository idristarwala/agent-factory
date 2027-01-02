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
| Document extraction | [openFDA drug labels](https://open.fda.gov/apis/drug/label/) | public openFDA labeling | 36 | 24 | field accuracy for brand and route |

Provenance notes sit beside each sample. `datasets.json` lists the source URLs and licenses. The committed files are small derived samples, not the original archives.

## Splits

Training and held-out identifiers do not overlap. Classification samples keep every label in the training split. Retail training cases forecast the week of 2011-11-21. Held-out retail cases forecast the later week of 2011-11-28, from a later origin, and they use different stock items. Missing retail weeks, including a zero target, are zeros. The incomplete week of 2011-12-05 is not used. The training split keeps enough distinct targets that the forecast stays a numeric answer.

Held-out answers stay in a sealed directory outside the factory workspace. The factory is given plain fields only, such as `text` or `history`, with no answer and no case id. Support case ids are hashes of the message, so the id does not contain the queue name. The factory answers those cases with `agent-factory run`, and the harness scores the predictions by row order against the sealed answers. Each model call is saved as it happens, so a run that is killed can still be audited. A resume keeps the earlier transcripts. It cannot clear a failed audit, and it fails when scored domains have no transcripts. A canary string is stored only in the sealed answer file. After the run, the harness audits every model request and reply for that canary, the sealed answer path, and held-out answers or ids that appear during the build. A failed audit fails the run. The scorecard records whether each call sent a temperature or a seed.

## Models

Live runs use OpenRouter:

- workers: `deepseek/deepseek-v4.1-flash-1214`
- steward: `moonshotai/kimi-k3.1-pro`
- judge: `mistralai/mistral-large-4-0`
- arbiter: `deepseek/deepseek-v4-pro-0813`

All four publish their weights.

Steward, judge, and arbiter must be three different models. Override them with `--steward-model`, `--judge-model`, and `--arbiter-model`. The harness refuses a run where any two of those roles share a model. Each call is priced at its own model's catalog rate per million prompt and reply tokens: DeepSeek V4.1 Flash $0.30/$1.20, Kimi K3.1 Pro $2/$10, Mistral Large 4 $0.70/$2.10, and DeepSeek V4 Pro $1.32/$3.96. Several hosts serve these models, so each request also tells OpenRouter to use only hosts at or below that rate. The harness refuses older Flash models such as Gemini 2.5 Flash. Workers still refuse the expensive models blocked by the Phase 13 live gate.

## Cost cap

`--spend-cap-usd` defaults to 5. Every model call, including held-out evals, goes through a local proxy that reserves money before the call and refuses the call when the remaining cap cannot cover that reservation. Each call reserves the catalog price of its prompt plus `max_tokens` before it is sent. A request with no `max_tokens` is sent with 8192, and the reservation covers that reply. A timeout, a dropped connection, or a successful reply with no usable cost is charged that reservation. Each build and held-out eval receives the remaining cap plus headroom as the factory spending limit, so a worst-case reservation does not stop the factory while the proxy still has room. The proxy remains the hard stop. If the proxy refuses a call, or a build's single-agent or team test has a budget error, the domain is unfinished and the scorecard does not treat it as a single-agent result. A failed or timed-out build counts its recorded cost, the factory spend, or the proxy delta. It does not charge the whole remaining cap. When the cap is reached, the harness stops, marks unfinished domains, and writes the scorecard. Results, the factory databases, and `spend.json` are saved after each domain and each finished step, so a crash can be resumed too.

To continue a stopped run, raise the total cap and resume that results directory:

```bash
python3 benchmarks/live-domain-proof/harness/run.py --offline --resume benchmarks/live-domain-proof/results/<dir> --spend-cap-usd 10
```

The new cap is the cumulative total, not an extra allowance. It must be higher than the spend already recorded. The saved run keeps the full list of domains it meant to run, including ones it never reached. Finished domains stay as they are and are not rerun. An unfinished build keeps its saved database and continues with `agent-factory build --resume`, so finished rounds and prior spend stay. `--build-timeout-seconds` defaults to 0, which means no timeout; the spend cap is the hard stop. A timeout asks the build to stop so its record is saved. Specialists stay on until the team eval has finished. Prior spend counts against the new cap. If other calls are still holding a reservation, the proxy waits for them to settle before it refuses. The scorecard shows total spend across attempts and records each attempt with its cap. Budget refusals are not scored as wrong answers. Eval token totals are priced at the dearer of the worker and steward catalog rates.

A live run of all four domains is meant to cost a few dollars. The default cap is the hard stop.

## Baselines

- Incident triage: the training majority priority among cases that share the most recorded fields. Impact and urgency are not in the cases, because in this extract those two fields determine priority.
- Retail demand: Holt linear exponential smoothing on the eight-week history. This is a pure-Python fallback, not statsforecast.
- Support routing: TF-IDF features and one-versus-rest logistic regression fit on the training messages.
- Document extraction: a regular expression for the brand and a fixed route word list.

These are simple hand-written baselines, not production systems.

## How to run

Offline dry-run, no API key:

```bash
python3 benchmarks/live-domain-proof/harness/run.py --offline
```

Live run:

```bash
export OPENROUTER_API_KEY=...
python3 benchmarks/live-domain-proof/harness/run.py --spend-cap-usd 5
```

`make live-domain-proof-offline` and `make live-domain-proof` are the same commands when `make` is installed.

Both write `results.json` and `SCORECARD.md` under `benchmarks/live-domain-proof/results/<date>/` or `<date>-offline/`.

## Limitations

- The samples are small, so a few cases move the score.
- One model pairing is measured.
- Dry-run numbers come from a fake provider and are not accuracy evidence.
- Catalog token prices estimate eval cost. A gateway invoice can differ.
- Document extraction scores published openFDA `brand_name` and `route` only. The brand must appear in the excerpt.
- Incident cases omit impact and urgency. In this extract those two fields determine priority, so leaving them in would make the hand-written rule score every held-out case.
- A missing forecast is scored as a full miss. A live scorecard is published only after a live run.
- The retail sample keeps distinct training answers and a zero week. Held-out item 20668 accounts for 1,656 of the 2,671 units in the WAPE denominator.
