# Exception-sensing datasets

Adapters that turn public exception logs into train and held-out cases for `examples/exception-sensing`.

The combined offline eval is `python3 benchmarks/exception-sensing/eval/run.py --offline`. Methodology is in `docs/benchmarks/exception-sensing.md`.

## Heizen

`heizen/prepare.py` downloads the Heizen zip, checks the recorded sha256, and writes a date split. CI uses the committed sample in `heizen/sample/` and makes no network or paid calls.

The committed sample is enriched so the two planted suppliers still stand out after the slice: it keeps several rows of each planted pair and at most one row per other supplier for those codes. On the full 2,000-row file the same check finds SUP-019 with 77 `B-NCF` rows against 10 for the next supplier, and SUP-007 with 45 `B-PRC` rows against 8, with no false flags. Treat those full-file counts as the result. After planting, every row of both splits gets a new id from a seeded shuffle, and the source id stays in the label file. Agent files are sorted by date and the new id, so repeats are neither the highest ids nor the last rows. Repeats keep the original date. Some original rows already look like a repeat, with the same site, supplier, and type one day apart; those pairs are not planted duplicates.

```bash
python3 benchmarks/exception-sensing/heizen/prepare.py --offline
python3 benchmarks/exception-sensing/heizen/score.py --offline
python3 -m unittest discover -s benchmarks/exception-sensing/heizen/tests
```

See `ATTRIBUTION.md` for the CC BY 4.0 credit.

## DataCo

`dataco/prepare.py` downloads the public Kaggle mirror, checks the recorded sha256, drops customer personal columns, and writes a chronological split. CI uses the committed sample in `dataco/sample/` and makes no network or paid calls.

```bash
python3 benchmarks/exception-sensing/dataco/prepare.py --offline
python3 benchmarks/exception-sensing/dataco/score.py --offline
python3 -m unittest discover -s benchmarks/exception-sensing/dataco/tests
```

See `dataco/ATTRIBUTION.md` for the source credit.

## Store inventory

`inventory/prepare.py` downloads the public Kaggle file, checks the recorded sha256, and derives exceptions with the rules in `inventory/RULES.md`. CI uses the committed sample in `inventory/sample/` and makes no network or paid calls.

```bash
python3 benchmarks/exception-sensing/inventory/prepare.py --offline
python3 benchmarks/exception-sensing/inventory/score.py --offline
python3 -m unittest discover -s benchmarks/exception-sensing/inventory/tests
```

## Perpetual inventory

`perpetual/generate.py` writes a seeded train and held-out set with planted scenarios, null controls, and near misses. Labels stay out of the agent files. CI regenerates the set offline and makes no network or paid calls.

```bash
python3 benchmarks/exception-sensing/perpetual/generate.py --offline
python3 benchmarks/exception-sensing/perpetual/score.py --offline
python3 -m unittest discover -s benchmarks/exception-sensing/perpetual/tests
```
