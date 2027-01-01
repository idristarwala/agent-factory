# Round 6 Deep Review — Area C: Security, Privacy, Scale & Reliability

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1577669bc7adfd82747f546bfb53b1c4fd` (`1852ee1`, detached `origin/main`; unchanged since Round 5)  
**Prior artifacts cross-checked:** Goal reviews 1–3, Round 4 reviews (`round4-A..D`), Round 5 reviews (`round5-A..D`), Epic #858 (#859–#899), and standalone security issue #883.

## Executive Verdict: **Material new gaps: NO**

Area C (security, privacy/PII, scale, reliability, and continuous operation) has reached saturation at `1852ee1`. No new commits landed since Round 5, and all material issues across authn/authz, tenancy, secrets, SSRF/egress, prompt injection, sandboxing, MCP trust, PII, worker pools, queues, leases, scheduler, SQLite/PostgreSQL scale, retention, crash recovery, and observability are either verified clean in code or already tracked in Epic #858 (#868, #871, #872, #884–#887, #898, #899) and standalone #883.

---

## 1. Surfaces Re-Verified Clean (No New Gaps)

- **OIDC core protocol (`internal/engine/oidc.go`, `internal/auth/oidc.go`):** PKCE S256, one-time `TakeOIDCState` replay check, nonce verification, issuer match, and JWKS signature verification are implemented cleanly.
- **Path & command confinement (`internal/confine/confine.go`, `cmdpolicy.go`):** Uses `filepath.EvalSymlinks`, `filepath.Rel`, null-byte rejection, and refuses host paths when `AGENT_FACTORY_ALLOWED_ROOT` is unset.
- **Secrets encryption at rest (`internal/secrets/seal.go`):** AES-256-GCM envelope encryption, HKDF key derivation, DEK wrapping, and rotation are sound.
- **Distributed scheduler leases (`internal/store/leases.go`):** Transactional `AcquireLease` with `FOR UPDATE` on PostgreSQL, atomic expiry takeover, and fencing tokens.
- **Durable streams API (`internal/api/streams.go`):** Properly enforces `requireStreamMutator` on writes and uses `s.fac(r)` tenant-scoped views.
- **Outbound HTTP clients:** All remaining non-`egress` clients are operator-configured endpoints (LLM providers, OTLP exporter, TSFM sidecar, S3 archive); the two tenant/domain-reachable SSRF bypasses (`pattern_monitor.go`, `mcp/oauth_interactive.go`) are already tracked in #899.

---

## 2. Optional Minor Edits to Existing Issues (Not New Issues)

1. **#883 (Auth/tenancy security):** In `internal/engine/oidc.go:159-167` (`mergeOIDCAuthorities`), OIDC re-login unions `existing.Authorities` with IdP-mapped roles instead of replacing IdP-managed roles, so revoking an `owner`/`policy` group in the IdP does not revoke the actor's authority on subsequent logins. Worth folding into #883 while touching session/OIDC auth.
2. **#886 (Store scale & retention):** `internal/store/s3.go:34` calls `http.DefaultClient.Do(req)` with no HTTP timeout inside `putS3Object`; give it a bounded client timeout (e.g., 60s) so an S3 stall cannot hang `runRetentionLoop` indefinitely.
