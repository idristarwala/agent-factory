# Exception-sensing datasets

Adapters that turn public exception logs into train and held-out cases for `examples/exception-sensing`.

## Heizen

`heizen/prepare.py` downloads the Heizen zip, checks the recorded sha256, and writes a date split. CI uses the committed sample in `heizen/sample/` and makes no network or paid calls.

The committed sample is enriched so the two planted suppliers still stand out after the slice: it keeps several rows of each planted pair and at most one row per other supplier for those codes. On the full 2,000-row file the same check finds SUP-019 with 77 `B-NCF` rows against 10 for the next supplier, and SUP-007 with 45 `B-PRC` rows against 8, with no false flags. Treat those full-file counts as the result. Planted repeats use ordinary `EX-` ids and a paraphrase that also appears on original rows, so a duplicate has to be matched on its content.

```bash
python3 benchmarks/exception-sensing/heizen/prepare.py --offline
python3 benchmarks/exception-sensing/heizen/score.py --offline
python3 -m unittest discover -s benchmarks/exception-sensing/heizen/tests
```

See `ATTRIBUTION.md` for the CC BY 4.0 credit.
