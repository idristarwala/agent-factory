# Attribution

DataCo Smart Supply Chain is used as a late-delivery exception slice.

- Mendeley: https://data.mendeley.com/datasets/8gx2fvg2k6/5 (CC BY 4.0)
- Kaggle mirror: https://www.kaggle.com/datasets/shashwatwork/dataco-smart-supply-chain-for-big-data-analysis (listed as CC0)
- Existing license note: `benchmarks/phase13/manifests/datasets.json`
- Existing 5-row fixture: `benchmarks/phase13/fixtures/inventory/dataco`

Customer name, email, password, street, city, zip, and precise location columns are dropped. Labels come from `Late_delivery_risk` and `Delivery Status`. Severity, owner role, and resolution kind are derived by the rules in `RULES.md`. They are not DataCo labels.

The committed sample is a small derived subset with those personal columns removed.
