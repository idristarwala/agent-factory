# Document extraction provenance

- Source: openFDA drug labeling API, U.S. Food and Drug Administration.
- URL: https://open.fda.gov/apis/drug/label/
- License: openFDA data are public. openFDA terms: https://open.fda.gov/license/. The labeling texts are US Government work.
- Sample: 60 Structured Product Labels whose published `brand_name` appears in the excerpt. Expected answers are the published `brand_name` and `route`. Dosage form is not scored. 36 train, 24 held-out.
- Rebuild: `python3 benchmarks/live-domain-proof/prepare.py`. openFDA adds and changes labels, so a rebuild draws different ones. The committed files are the sample that is scored.
