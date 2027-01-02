---
name: benchmark-integrity
description: Check a benchmark, fixture, dataset adapter, or scoring change for leaked answers and unfair scoring before asking for review.
---

# Benchmark integrity

Work through this before you ask for review on any change under `benchmarks/`, `examples/*/eval-cases.jsonl`, or scoring code in `internal/eval` and `internal/scorecard`.

Start with the leak test. It covers the items marked **(tested)** for the fixtures listed in `benchmarks/integrity/fixtures.py`:

```bash
python3 benchmarks/integrity/fixtures.py
python3 -m unittest discover -s benchmarks/integrity/tests
```

## Input

- [ ] Labels, answers, scenario names, and planted-case words are not in the agent's input. Check columns, ids, and free text. **(tested)**
- [ ] Order and row counts do not give answers away. Planted rows are not last, newest, or in groups of a telling size. **(tested)**
- [ ] Ids are opaque. Planted rows use the same id format and text style as real rows. **(tested)**
- [ ] No single column predicts the answer almost perfectly. **(tested)**
- [ ] A sample draws every group from the whole period. Taking the first rows of each group leaves the planted rows alone at the end.

## Splits and fitting

- [ ] Train and held-out splits are chronological, or the method is stated. No id is in both. **(ids tested)**
- [ ] Baselines, thresholds, and majority answers are fitted on train only.

## Scoring

- [ ] Scoring takes predictions keyed by id from outside. It never scores labels against themselves. A file of wrong answers scores badly.
- [ ] A missing prediction counts as wrong and is reported.
- [ ] The denominators of false positives, false discoveries, and WAPE are written down and tested on an example worked by hand.

## Record

- [ ] The sample states its limits: planted rows against full-file rows, the number of distinct answers, and any item that dominates.
- [ ] Licence, source, and checksum are recorded. Personal columns are removed.

## Adding a fixture

Add it to `benchmarks/integrity/fixtures.py` in the same pull request. An unlisted exception-sensing or live-domain-proof fixture fails the test.

If the test reports something, fix the fixture first. Add an exception only when the finding is part of the task, such as extracting a name from a text. Write the reason next to it. The reviewer checks each one, and the test fails when an exception is no longer needed.
