# Retail demand provenance

- Source: UCI Machine Learning Repository, Online Retail II.
- URL: https://archive.ics.uci.edu/dataset/502/online+retail+ii
- DOI: 10.24432/C5CG6D
- License: Creative Commons Attribution 4.0 International (CC BY 4.0)
- Sample: United Kingdom invoices only. Cancellations and non-positive quantities were dropped. Each stock item contributes one forecast window: the last complete week in the extract, 2011-11-28, from the eight calendar weeks before it. The file ends on Friday 2011-12-09, so the week of 2011-12-05 is not used. Weeks with no sales are zeros, including a zero target. Train and held-out sets use different stock items, so a held-out week cannot appear in any training history. 36 train, 24 held-out.
- Rebuild: `python3 benchmarks/live-domain-proof/prepare.py` (needs `openpyxl` only when regenerating).
