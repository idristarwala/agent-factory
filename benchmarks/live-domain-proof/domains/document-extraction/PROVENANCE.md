# Document extraction provenance

- Source: openFDA drug labeling API, U.S. Food and Drug Administration.
- URL: https://open.fda.gov/apis/drug/label/
- License: openFDA data are public. openFDA terms: https://open.fda.gov/license/. The labeling texts are US Government work.
- Sample: 60 Structured Product Labels with a brand name, route, description, and dosage text. Expected `form` is derived from the dosage text with a fixed word list, documented in `prepare.py`. 36 train, 24 held-out.
- Rebuild: `python3 benchmarks/live-domain-proof/prepare.py`
