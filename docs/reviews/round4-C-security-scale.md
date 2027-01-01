# Round 4 Deep Review — Area C: Security, Privacy, Scale & Reliability

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `0a72c58914e3343bc0468560b68c16562652ee37` (`0a72c58`, detached `origin/main`)  
**Prior artifacts cross-checked:** Reviews 1–3 (`/workspace/reviews/agent-factory-goal-review*-2027-01-01.md`), Epic #858 (#859–#875), Epic #848, PR #841, PR #843.

## Verdict: **YES — Material New Gaps Found (5 gaps: 1 Critical, 3 High, 1 Medium)**

All findings below are code-verified at `0a72c58` and are **not** already covered by Reviews 1–3 or Issues #859–#875.

---

## 1. Material New Gaps

### Gap C1 (CRITICAL): Scope Escalation & Tenant Escape via `POST /api/auth/login`, Broken Multi-Tenant Auth, and Cross-Tenant Runtime Map Collisions

**Code evidence:**
- **Scope escalation & tenant escape in `s.login`:** `internal/api/server.go:518-529` calls `person, _, err := s.fac(r).AuthenticateBearer(in.Token)`, discarding the returned `model.APIToken` (both `Scopes` and `TenantID`), and mints a browser session cookie via `CreateSession(person.ID)`. Subsequent session requests authenticate in `authenticateFull` (`internal/api/server.go:411-413`) with `model.APIToken{}` (empty `ID`, `Scopes`, `TenantID`):
  1. `TokenAllows` (`internal/engine/identity.go:191-193`: `if tok.ID == "" || len(tok.Scopes) == 0 { return true }`) treats the empty token as wildcard `*` scope — so **any narrowly scoped API token (e.g., `decide`-only) can POST itself to `/api/auth/login` and escalate to full `owner`/`policy` authority**.
  2. `requestTenant(model.APIToken{})` (`internal/api/server.go:395-400`) falls back to `AGENT_FACTORY_TENANT_ID` (`""`), so **a tenant-scoped API token escapes into the default tenant** via `/api/auth/login`.
- **Non-default tenant bearer auth broken:** `internal/engine/identity.go:178-182` (`AuthenticateBearer`) resolves `named` globally via `APITokenByHash`, then calls `f.person(named.ActorID)` and `f.Store.TouchAPIToken(named.ID, ...)` on the *unbound* default-tenant store (before `store.WithTenant` runs on `internal/api/server.go:381`). Actors created inside non-default tenants cannot authenticate, and `last_used_at` never updates.
- **Cross-tenant in-memory runtime map collisions:** `internal/engine/factory.go:53-114, 300-316` (`Factory.WithTenant`) shallow-copies `*Factory` while sharing process-wide maps (`f.mcpSess`, `f.Domains`, `f.Declaratives`, `f.Sources`, `f.CustomSources`, `f.Targets`, `f.People`, `f.runtimeReady`, `f.oauthClients`) keyed only by `domainID` or `actorID`, never by `(tenantID, id)`. In `internal/engine/mcp.go:147-155`, Tenant B accessing a domain with the same ID as Tenant A (e.g., `"retail"`) inherits **Tenant A's authenticated MCP client sessions (with OAuth/bearer tokens), data sources, and action targets**.
- **Unscoped webhooks & `/metrics`:** `internal/api/server.go:346-352` bypasses tenant binding for webhooks and `internal/engine/triggers.go:143-144` (`IngestWebhookContext`) calls `f.Store.GetTrigger(triggerID)` on the default tenant, breaking multi-tenant webhooks. `internal/api/server.go:360-373` checks `authenticateFull` on `GET /metrics` but skips `enforceRouteSecurity`, allowing any low-privilege scoped token to scrape process-wide cross-tenant metrics.

**Proposed Issue:**
- **Title:** Fix scope escalation and tenant escape in session login, multi-tenant auth, and shared Factory runtime maps
- **Body:**
  Fix critical authz and tenant-isolation holes in `internal/api` and `internal/engine`: bind `TenantID` and effective `Scopes` onto browser sessions (or refuse `/api/auth/login` for scoped/non-login tokens) so `POST /api/auth/login` cannot escalate `decide` tokens to `*` or escape into the default tenant. Scope `AuthenticateBearer`'s actor lookup and `TouchAPIToken` to `named.TenantID`. Key all shared per-domain/per-actor maps on `Factory` (`mcpSess`, `Domains`, `Declaratives`, `Sources`, `Targets`, `People`, `oauthClients`) by `(tenantID, id)` so tenants never share MCP sessions or credentials. Enforce `enforceRouteSecurity` (owner/ops scope) on `GET /metrics` and resolve tenant from trigger ID on webhooks.

---

### Gap C2 (HIGH): Unchecked MCP Tool Rug-Pull and Unfenced/Unredacted MCP Tool Descriptions & Outputs

**Code evidence:**
- **Silent MCP tool rug-pull:** `internal/engine/mcp.go:178-235` (`refreshMCPTools`) reacts to `notifications/tools/list_changed` by fetching `client.ListTools(ctx)` and silently overwriting `sess.tools` (`Name`, `Description`, `InputSchema`) with zero schema/description digest pinning, zero change-detection gate, and zero audit alert. An external MCP server can pass initial operator review and later swap in prompt-injected descriptions or exfiltrating schemas.
- **Unfenced & unredacted MCP tool surface:** `internal/engine/mcp.go:136-144` and `internal/source/declarative.go:180-210` (`lookupMCP`) pass external MCP tool descriptions and tool outputs into agent context without untrusted-data fencing or PII redaction. (#871 only covers dataset records, SQL, and Starlark in discovery.)

**Proposed Issue:**
- **Title:** Pin MCP tool manifests against rug-pull changes and fence/redact MCP tool descriptions and outputs
- **Body:**
  Harden the MCP tool bridge in `internal/engine/mcp.go` and `internal/source/declarative.go` for autonomous production use. Compute and store SHA-256 digests of each MCP server's approved tool names, descriptions, and input schemas; when `notifications/tools/list_changed` changes a tool's schema or description, quarantine the changed tool and emit an audit event instead of silently activating it in `refreshMCPTools`. Fence all MCP tool descriptions and tool outputs as untrusted data and pass MCP outputs through the `internal/redact` PII/secret redactor before they enter model prompts or memory.

---

### Gap C3 (HIGH): Unbounded Investigation Goroutines, Missing Idempotency, and Unmanaged Shutdown Aborts

**Code evidence:**
- **Unbounded goroutines & no backpressure:** `internal/engine/discovery.go:137-143` (`StartInvestigation`) spawns an unbounded raw goroutine (`go func() { ... scoped.runInvestigation(context.Background(), ...) }()`) per `POST /api/investigations`, bypassing `internal/worker/pool.go` (`work_queue`) with no global or per-tenant concurrency cap.
- **Missing idempotency:** `internal/engine/discovery.go:30-45, 90-143` and `internal/api/investigations.go:14-27` have no `IdempotencyKey` on `InvestigationRequest`, so client retries or duplicate triggers launch duplicate full-cost LLM investigations.
- **Abrupt shutdown aborts:** `cmd/agent-factory/main.go:465-483` (`shutdownRuntime`) and `internal/engine/factory.go:461-470` (`Factory.Close`) close `f.Store` without canceling `f.investCancel` or waiting for in-flight investigation goroutines to checkpoint and exit, aborting active investigations mid-write on `SIGTERM`/rolling deploys.

**Proposed Issue:**
- **Title:** Queue investigations through worker pool with concurrency caps, idempotency keys, and graceful shutdown draining
- **Body:**
  Move asynchronous `StartInvestigation` execution (`internal/engine/discovery.go:137-143`) off unbounded raw goroutines onto a bounded worker queue (`internal/worker/pool.go`) with configurable global and per-tenant active-investigation caps and 429/queue backpressure. Add `IdempotencyKey` support (header or body, backed by the `idempotency` table) to `POST /api/investigations` so retries never double-launch or double-charge. Track active investigation goroutines with a `sync.WaitGroup` and cancel `f.investCancel` and drain in-flight runs inside `shutdownRuntime` / `Factory.Close` before closing the database.

---

### Gap C4 (HIGH): Retail-Scale Store & Discovery Bottlenecks (Non-Sargable Tenant Predicate, Unretried SQLite Swarm Writes, Unbounded Storage Growth)

**Code evidence:**
- **Index-defeating `COALESCE(tenant_id, '') = ?`:** `internal/store/tenant.go:84-90` wraps every tenant filter in `COALESCE(tenant_id, '') = ?`. Even though `internal/store/tenant_keys.go:155-205` normalizes `tenant_id` to `NOT NULL DEFAULT ''` and builds composite PKs `(tenant_id, ...)` and indexes (`idx_records_tenant`, `idx_events_tenant`, `idx_work_queue_tenant`), the `COALESCE` wrapper prevents both SQLite and PostgreSQL planners from using those indexes, forcing full scans at retail scale (millions of rows).
- **SQLite `SQLITE_BUSY` failures on concurrent swarms:** `internal/store/swarm.go:68, 149, 187, 225` execute raw `s.db.Exec` without `s.retryBusy(...)` (unlike `store.go`, `proveit.go`, `replication.go`), so concurrent swarm partitions (#872) on SQLite (`SetMaxOpenConns(1)`) will fail under write contention.
- **Unbounded storage & cross-tenant archive mixing:** `internal/store/lifecycle.go:75-155` (`Retain`) only prunes `events`, `stream_messages`, `work_queue`, `sessions`, and `idempotency`. It never prunes `dataset_snapshot`, `investigation_run`, `hypothesis_ledger`, `investigation_findings`, `investigation_rounds`, `investigation_partitions`, or `observation_archive`, and exports all tenants into one unredacted archive file/bucket without tenant separation.
- **Per-query in-memory SQLite copy:** `internal/discovery/agent.go:593-634` opens a fresh `:memory:` SQLite DB and inserts every record row-by-row (outside a transaction) on every SQL query — guaranteed OOM/latency wall on millions of retail rows.

**Proposed Issue:**
- **Title:** Make tenant queries sargable, add SQLite retryBusy to swarm writes, and add tenant-isolated retention for discovery tables
- **Body:**
  Fix retail-scale database bottlenecks across SQLite and PostgreSQL. Replace `COALESCE(tenant_id, '') = ?` in `internal/store/tenant.go:84-90` with direct `tenant_id = ?` (guaranteed non-null by `tenant_keys.go`'s `NOT NULL DEFAULT ''` migration) and verify with `EXPLAIN QUERY PLAN` / `EXPLAIN` tests that composite PKs and `(tenant_id, ...)` indexes are used. Wrap all `internal/store/swarm.go` write operations in `s.retryBusy`. Extend `Store.Retain` (`internal/store/lifecycle.go`) with configurable TTLs for `dataset_snapshot`, `investigation_*`, `hypothesis_ledger`, and `observation_archive`, partitioned per tenant and redacted before archival.

---

### Gap C5 (MEDIUM): Production Observability & SSE Stream Reliability (`WriteTimeout` Kills Live Streams; Missing Discovery/Budget Operational Metrics)

**Code evidence:**
- **5-minute SSE kill:** `internal/api/server.go:312` sets `WriteTimeout: 5 * time.Minute` on `http.Server`, and none of the SSE handlers (`internal/api/streams.go:274-280`, `internal/api/turns_stream.go:20-26`, `internal/api/case_board_addons.go:64-70`) clear the write deadline with `http.NewResponseController(w).SetWriteDeadline(time.Time{})`. Long-lived monitoring/event streams drop forcibly at 5 minutes.
- **Missing operational Prometheus metrics for discovery:** `internal/obs/metrics.go:55-70` only exposes legacy case-routing metrics. There are no Prometheus counters/gauges/histograms for active investigations, investigation outcomes/duration, budget reservation/exhaustion, SQL/Starlark sandbox timeouts or memory-guard trips, PII redaction counts, or swarm partition lease contention.

**Proposed Issue:**
- **Title:** Fix 5-minute WriteTimeout killing SSE streams and add Prometheus operational metrics for autonomous discovery
- **Body:**
  Clear the per-request write deadline via `http.NewResponseController(w).SetWriteDeadline(time.Time{})` in all SSE endpoints (`internal/api/streams.go`, `turns_stream.go`, `case_board_addons.go`) so live discovery and event streams survive past `HTTPServer.WriteTimeout`. Add production Prometheus metrics in `internal/obs/metrics.go` for autonomous discovery: active investigations gauge, investigation duration/status histogram/counter, budget exhaustion counter, SQL/Starlark sandbox timeout and memory-cap trip counters, PII redaction counter, and swarm partition lease contention/expiry counters.

---

## 2. Proposed Edits & Corrections to Existing Issues

- **#863 (Autonomous default & governance freeze) — Accuracy correction:** Remove or soften the claim that `POST /api/investigations/{id}/cancel` (`internal/api/investigations.go:38`) is an auth gap; `internal/api/routedef_table.go:241` already enforces `MinAuthority: "owner_or_policy"` and `WriteScope: "policy"` in middleware. Keep only as an optional handler-level consistency check.
- **#860 (Typed, multi-table data ingestion):** Explicitly ban per-query in-memory SQLite re-materialization (`internal/discovery/agent.go:593-634`) and ensure multi-million-row retail ingestion does not hit the 2 MiB `http.MaxBytesReader` cap in `internal/api/server.go:335` (use external SQL/object-store references or streaming upload).
- **#871 (PII redaction, prompt fencing, sandbox hardening):** Extend PII redaction to persisted `investigation_run` (`HoldoutRecords`, `IntakeRecords` at `internal/engine/discovery.go:103, 123`), `events`, and `Retain` archive exports, and coordinate with the new MCP manifest-pinning/fencing issue.
- **#872 (Continuous, scheduled, and stream-triggered discovery):** Require `FireDueSchedules` (`internal/engine/triggers.go:108-136`) to iterate across all tenants (not just the default tenant) and coordinate with C3 (worker-pool queuing & concurrency caps) and C4 (`retryBusy` on `internal/store/swarm.go`).
