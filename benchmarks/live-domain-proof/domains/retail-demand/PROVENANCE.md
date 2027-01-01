# Retail demand provenance

- Source: UCI Machine Learning Repository, Online Retail II.
- URL: https://archive.ics.uci.edu/dataset/502/online+retail+ii
- DOI: 10.24432/C5CG6D
- License: Creative Commons Attribution 4.0 International (CC BY 4.0)
- Sample: United Kingdom invoices only. Cancellations and non-positive quantities were dropped. Weekly unit totals were built for stock items with at least 16 weeks of history. Each case gives the previous eight weeks and asks for the next week's units. 36 train, 24 held-out.
- Rebuild: `python3 benchmarks/live-domain-proof/prepare.py` (needs `openpyxl` only when regenerating).
