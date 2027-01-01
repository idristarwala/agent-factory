# Exception-sensing datasets

Adapters that turn public exception logs into train and held-out cases for `examples/exception-sensing`.

## Heizen

`heizen/prepare.py` downloads the Heizen zip, checks the recorded sha256, and writes a date split. CI uses the committed sample in `heizen/sample/` and makes no network or paid calls.

```bash
python3 benchmarks/exception-sensing/heizen/prepare.py --offline
python3 benchmarks/exception-sensing/heizen/score.py --offline
python3 -m unittest discover -s benchmarks/exception-sensing/heizen/tests
```

See `ATTRIBUTION.md` for the CC BY 4.0 credit.
