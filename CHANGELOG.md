# Changelog

## Unreleased

### UI

- Fixed standing-permission configuration bounds, quorum first-approval HTTP 202, check-draft backtests, pattern review error rendering, admin-tab refresh, SSE throttling, and streamed turn tokens. See #540.

### Integrity

- Marked the published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards as superseded. Those artifacts did not execute Agent Factory; offline fixture results recorded a hardcoded Agent Factory MAE of 0.4. See #528.
- Drove the Prove It offline scorecard through `agent-factory eval`, paired bootstrap CIs with N≥50, Clopper-Pearson FDR intervals over 60 null trials, honest `holt_linear` / `seasonal_naive_24` stand-ins, SHA-256 holdout commitments, and no `oracle_predictions` fallback in generality scoring. See #528.
