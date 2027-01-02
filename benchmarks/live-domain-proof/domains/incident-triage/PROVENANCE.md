# Incident triage provenance

- Source: UCI Machine Learning Repository, Incident management process enriched event log.
- URL: https://archive.ics.uci.edu/dataset/498/incident+management+process+enriched+event+log
- DOI: 10.24432/C57S4H
- License: Creative Commons Attribution 4.0 International (CC BY 4.0)
- Sample: the first recorded event of each incident, then 60 incidents stratified by priority. `train.jsonl` has 36 cases. `holdout.jsonl` has 24 cases. The holdout is never passed to `BuildSwarm`.
- Fields kept: category, subcategory, symptom, contact type, location. Impact and urgency were dropped because, in this extract, those two fields determine priority. Caller and assignee identifiers were dropped.
- Rebuild: `python3 benchmarks/live-domain-proof/prepare.py`
