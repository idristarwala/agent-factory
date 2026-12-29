# Retail cost assumptions

These files are the versioned unit-economics inputs for retail business-value scoring. Each retail dataset in `benchmarks/phase13/manifests/datasets.json` and each applicable retail phase names one of these files in `cost_assumptions`. Scoring refuses to run when the referenced file is missing.

Every file records:

- `currency`
- `observed` fields that come from the dataset
- `assumed` defaults used when the public extract does not publish a rate
- `sensitivity.low` and `sensitivity.high` overrides
- the shared decision policy `replenish_to_forecast_investigate_confirmed`

Reported dollars and analyst hours are **modeled estimates**, not measured production savings. Changing a number in these files changes the scorecard without a code change.
