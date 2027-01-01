# Round 5 Deep Review — Area C: Security, Privacy, Scale & Reliability

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1577669bc7adfd82747f546bfb53b1c4fd` (`origin/main`, detached HEAD in `/tmp/review-A`)  
**Prior artifacts cross-checked:** Reviews 1–3 (`/workspace/reviews/agent-factory-goal-review*-2027-01-01.md`), all four Round 4 reviews (`round4-A..D`), Epic #858 (#859–#891), and standalone security issue #883.

## Executive Verdict: **Material new gaps: YES (2 material new gaps: 1 High, 1 Medium-High; plus 2 concrete edits to #872 and #885)**

Fresh-eyes inspection of Area C confirms that most core security and scale foundations are either already solid (`internal/secrets/seal.go` AES-256-GCM/HKDF/DEK wrapping, `internal/auth/oidc.go` RS256/JWKS/nonce verification, `internal/auth/webhook.go` constant-time HMAC-SHA256, `internal/api/server.go` CSRF/Origin/SameSite cookies, `internal/egress/egress.go` SSRF client, `internal/store/store.go` SQLite WAL/read-pool & PG pooling, `internal/providers` `io.LimitReader`/timeouts/breakers) or already tracked by #868, #871, #872, and #883–#887.

However, **two material, code-verified gaps** remain untracked:

---

## 1. Material New Gaps

### Gap C5-1 (HIGH): Worker Pool Context Detachment (Zombie Workers on Lease Loss/Shutdown), Missing Panic Recovery, and Single-Tenant `work_queue` Stranding

**Code evidence (`1852ee1`):**
- **Detached cancellation context:** `internal/worker/pool.go:86-91` creates `jobCtx, cancelJob := context.WithCancel(ctx)`, then overwrites `jobCtx = c` whenever `p.Factory.CaseTraceContext(item.CaseID)` succeeds. In `internal/runtime/context.go:56-72`, `CaseTraceContext` builds `obs.WithCaseID(context.Background(), caseID)`, completely detaching `jobCtx` from `ctx` and `cancelJob`. When `RenewLease` fails (`worker/pool.go:108-111` calls `cancelJob()`) or when `Pool.Stop()` / `SIGTERM` cancels `ctx`, the running job's context is **never cancelled** — allowing lease-lost zombie workers to keep executing tools and burning LLM budget concurrently with the new lease holder.
- **No panic recovery:** `internal/worker/pool.go:60-132` (`Pool.loop`) has no `defer recover()` around `AdvanceCaseFenced`. A single panic permanently kills the worker goroutine, silently reducing pool concurrency until the pool stalls.
- **Single-tenant `work_queue` stranding:** `cmd/agent-factory/main.go:389` and `cmd/agent-factory/ops.go:38` start a single `worker.New(f, n)` on the root `Factory` (default tenant `""`). `Store.ClaimWork` (`internal/store/strict.go:266-271`) filters `AND COALESCE(tenant_id, '') = ''`, and `worker/pool.go:118` runs `AdvanceCaseFenced` on the root `Factory`. Work enqueued for any non-default tenant is permanently stranded in `work_queue` and never claimed — which will also strand multi-tenant investigations once #885 moves them onto `work_queue`.

**Proposed Issue:**
- **Title:** `Fix worker pool context detachment on lease loss, add panic recovery, and make ClaimWork multi-tenant`
- **Body:**
  Fix three reliability and multi-tenancy defects in `internal/worker/pool.go`, `internal/runtime/context.go:56-72`, and `internal/store/strict.go:261-295`. Thread `jobCtx` as the parent context into `CaseTraceContext(ctx, caseID)` instead of starting from `context.Background()`, so lease loss (`cancelJob()`) and shutdown (`ctx.Done()`) immediately cancel in-flight LLM calls and tool runs. Wrap each claimed job in `defer recover()` that logs the stack, marks the work item failed, and keeps the worker goroutine alive. Make `Store.ClaimWork` claim across all tenants (returning `TenantID` on `WorkItem`) and dispatch execution via `p.Factory.WithTenant(item.TenantID)` so non-default tenant work and #885 queued investigations are never stranded.

---

### Gap C5-2 (MEDIUM-HIGH): SSRF Egress Bypass & Untracked Goroutine in Pattern Monitor Webhooks (plus `http.DefaultClient` Fallback in MCP OAuth Discovery)

**Code evidence (`1852ee1`):**
- **Direct SSRF bypass on domain webhooks:** `internal/engine/pattern_monitor.go:214-240` reads domain-configured `d.PatternMonitor.Webhook` or `d.ReviewOps.NotifyWebhook` and launches an untracked goroutine `go f.postPatternWebhook(webhook, alert)` (`L219`). `postPatternWebhook` (`L225-240`) sends an unredacted JSON POST via raw `&http.Client{Timeout: 5 * time.Second}`, completely bypassing `internal/egress` (no HTTPS requirement, no loopback/RFC1918/link-local/`169.254.169.254` blocking, no DNS-rebinding guard, no allowlist). Any domain/policy editor or imported domain pack (#888) can point `pattern_monitor.webhook` at cloud metadata or internal services.
- **Unbounded `http.DefaultClient` fallback in MCP OAuth discovery:** `internal/mcp/oauth_interactive.go:75, 96, 149, 185` falls back to `http.DefaultClient` (no timeout and no `internal/egress` SSRF check) when `client == nil` in `DiscoverProtectedResource`, `DiscoverAuthServer`, and `OAuthConfig.discover`.

**Proposed Issue:**
- **Title:** `Route pattern-monitor webhooks and MCP OAuth discovery fallbacks through egress SSRF protection`
- **Body:**
  Replace the raw `&http.Client{Timeout: 5 * time.Second}` in `internal/engine/pattern_monitor.go:225-240` (`postPatternWebhook`) with `egress.FromEnv().Client(5 * time.Second)`, redact alert payloads before outbound delivery, and track webhook delivery with bounded concurrency/shutdown draining instead of fire-and-forget goroutines. In `internal/mcp/oauth_interactive.go:75, 96, 149, 185`, replace all `http.DefaultClient` fallbacks with an `egress.FromEnv().Client(...)` bounded-timeout client so direct callers of `DiscoverProtectedResource` and `DiscoverAuthServer` cannot bypass SSRF checks or hang indefinitely. Add unit tests verifying loopback/RFC1918/metadata webhook URLs are refused.

---

## 2. Proposed Edits to Existing Issues

1. **#872 (Continuous, scheduled, and stream-triggered retail discovery):** Expand the multi-tenant scheduler requirement beyond `FireDueSchedules` to **all 7 jobs in `runSchedulerTick`** (`internal/engine/triggers.go:251-275`: `FireDueSchedules`, `RunAllMemoryCurators`, `MineAllDomains`, `TickReviewOps`, `PullAllOutcomes`, `CloseAllOutcomeLoops`, and `MonitorConfirmedPatterns`) plus startup `Factory.Recover()` (`internal/runtime/work.go:61-87`). Today all of them run solely on the default tenant `""`, silently skipping non-default tenants.
2. **#885 (Queue investigations through worker pool with concurrency caps, idempotency keys, and graceful shutdown draining):** Add an explicit dependency on Gap C5-1 (multi-tenant `ClaimWork`, `CaseTraceContext` parent-context propagation, and worker panic recovery) so queued multi-tenant investigations are actually claimed, cancelled on lease loss/shutdown, and isolated from panics.
