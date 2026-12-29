# Changelog

## Unreleased

### Security

- Bound interactive MCP OAuth callbacks to a short-lived `SameSite=Lax` state cookie, validated discovered OAuth endpoints with HTTPS and egress checks, expired pending OAuth state, gated MCP resource refresh on `ResourcesChanged()`, and refused unadvertised `read_mcp_resource` URIs. See #538.
- Scoped private Git tokens to `AGENT_FACTORY_GIT_AUTH_HOSTS` (default `github.com`) and required `GIT_AUTH_TOKEN_ENV` names to start with `AGENT_FACTORY_GIT_`. See #538.
- Refused unreviewed add-ons declared in `domain.yaml` and refreshed configuration checks after those pins. See #538.
- Scorecard and public-benchmark HTTP writes now require owner or policy authority, confine `out_dir` to `AGENT_FACTORY_ALLOWED_ROOT`, reject unsafe scorecard version segments, and refuse generality fixtures outside the repository root. See #531.
- Token scopes now fail closed, sensitive reads require an explicit scope, privileged mutations require owner or policy authority, holdout splits stay append-only, and rate limits use the rightmost untrusted forwarded IP and the authenticated actor. See #532.
- Tenant isolation now follows request context through `Store.For` / `Factory.WithTenant`, namespaces record and stream IDs per tenant, and scopes idempotency, sessions, retention, and queue metrics. See #533.

### Integrity

- Marked the published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards as superseded. Those artifacts did not execute Agent Factory; offline fixture results recorded a hardcoded Agent Factory MAE of 0.4. See #528.
- Drove the Prove It offline scorecard through `agent-factory eval`, paired bootstrap CIs with N≥50, Clopper-Pearson FDR intervals over 60 null trials, honest `holt_linear` / `seasonal_naive_24` stand-ins, SHA-256 holdout commitments, and no `oracle_predictions` fallback in generality scoring. See #528.
- Removed hardcoded Phase 13 detectors, oracle label reads, prompt-string metric rigging, and regime peeking from `internal/engine`. Discovery now uses pack-declared generic detectors and `discovery.Compare`. Empty holdouts and empty release-holdout maps fail closed. See #529.
