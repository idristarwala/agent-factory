# Changelog

## Unreleased

### Runtime

- Honored SQL `ORDER BY col DESC`, left `?` inside string literals and JSONB operators unchanged, assigned unique Gemini stream tool-call IDs, converted Gemini `anyOf` null to `nullable`, pinned the Postgres migration advisory lock to one connection, reused the process DEK when sealing, and wired `agent-factory proveit release-gate`. See #539.

### Integrity

- Marked the published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards as superseded. Those artifacts did not execute Agent Factory; offline fixture results recorded a hardcoded Agent Factory MAE of 0.4. See #528.
- Drove the Prove It offline scorecard through `agent-factory eval`, paired bootstrap CIs with N≥50, Clopper-Pearson FDR intervals over 60 null trials, honest `holt_linear` / `seasonal_naive_24` stand-ins, SHA-256 holdout commitments, and no `oracle_predictions` fallback in generality scoring. See #528.
