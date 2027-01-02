# Exception-sensing evaluation

This note describes the offline eval for `examples/exception-sensing`. The command is:

```bash
python3 benchmarks/exception-sensing/eval/run.py --offline --out /tmp/exception-sensing-scorecard.json
```

The run reads the committed samples. It makes no network request and no paid model call. CI runs the same command and the harness tests.

## Scoring steps

Each dataset reports three steps:

1. Detection and dedup
2. Attribution
3. Routing: severity, owner role, and resolution kind, where the dataset has those fields

A simple baseline is reported beside each step. Recorded answers can be passed with `--predictions`, a directory of `heizen.json`, `dataco.json`, `inventory.json`, `perpetual.json`, and `governance.json`. Missing predictions count as wrong.

Record the answers in [sealed runs](../../benchmarks/proveit/METHODOLOGY.md#sealed-runs):

```bash
python3 benchmarks/exception-sensing/eval/sealed.py --out /tmp/answers
python3 benchmarks/exception-sensing/eval/run.py --offline --predictions /tmp/answers
```

Agent Factory gets the agent-visible rows and cannot reach the labels, the repository, or the network. Without `--model` the offline rules answer. With `--model` and `--spend-cap-usd`, only calls to that model leave the sandbox, and the command is refused in CI. The audit result is saved as `integrity.json`. The scorecard sets `publishable` to true only when that file shows an isolated run with a clean audit and no predictions are missing.

The pack does not ask for the planted scenario name, so read recorded perpetual-inventory answers by root cause, duplicates, and false discoveries, not by `detection_recall`.

Without recorded answers, governance routing accuracy is not scored. The count of cases held for a person comes from the answer key. In hybrid and human-governed mode, a judgment or severity `1` answer waits for a person. Autonomous mode does not hold those answers.

## Datasets

| Dataset | Source | License | Labels |
| --- | --- | --- | --- |
| Heizen Supply Chain Exceptions | [Heizen lab](https://www.heizen.work/lab/exception-taxonomy-dataset) | CC BY 4.0 | Original family, code, severity, owner role, and resolution kind. Descriptions are seeded paraphrases. The committed sample is enriched; full-file supplier counts are the result. |
| DataCo Smart Supply Chain | [Kaggle mirror](https://www.kaggle.com/datasets/shashwatwork/dataco-smart-supply-chain-for-big-data-analysis) of the Mendeley release | CC BY 4.0 on Mendeley; the Kaggle listing says CC0 | Late delivery is original. Customer personal columns are dropped. Canceled shipments are not scored as on time. Severity, owner role, and resolution kind are derived. |
| Store inventory forecasting | [Kaggle](https://www.kaggle.com/datasets/anirudhchauhan/retail-store-inventory-forecasting-dataset) | CC0 | Exception, root cause, and consecutive-day duplicates are derived by `inventory/RULES.md`. Promo, holiday, and weather days are distractors unless a rule fires. |
| Perpetual inventory and shrink | Seeded generator in `perpetual/generate.py` | Synthetic, committed with the generator | Scenario, root cause, and duplicate links are planted. Null controls have a 0.05 false-discovery limit. |

Train and held-out splits do not share ids. Heizen and the two Kaggle files split by date. Perpetual inventory uses different stores and SKUs.

## Baselines

- Heizen severity and resolution kind: global majority, and a text majority fitted on train descriptions. The per-code majority looks up the held-out code, which agent files hide, so it is reported as `oracle_code_majority`.
- DataCo: majority late class and per-mode late rate, both learned on train.
- Store inventory: train-majority exception flag and train-majority root cause.
- Perpetual inventory: the documented rule baseline.

Heizen planted repeats share the original date, so dedup scores the unordered pair. Original rows that already share site, supplier, code, and date are left out of that score. The committed sample has none of those lookalikes.

## Limitations

- The committed samples are small. They show that scoring works. They are not industry statistics. Heizen says its file is synthetic.
- DataCo and store-inventory routing fields are derived, not source labels.
- `run.py` does not call a model. A live score needs answers recorded with `sealed.py`.
- Live-domain proof is not included.
- Roboflow vision cases are out of scope.
