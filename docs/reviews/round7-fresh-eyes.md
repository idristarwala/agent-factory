# Round 7 Fresh-Eyes Confirmation Review

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1` (`origin/main`)  
**Methodology:** Independent fresh-eyes pass performed *before* reading `/workspace/reviews/*.md`, prioritizing Go packages and directories never cited (0 hits) or lightly cited (1–2 hits) in Rounds 1–6, followed by full deduplication against `/workspace/reviews/*.md` (Rounds 1–6) and Epic #858 (#859–#899) / #883.

## Verdict: **Material new gaps: YES**

Five material new gaps (1 Critical, 3 High, 1 Medium) were found that are **not** covered by Rounds 1–6 or Issues #858–#899 / #883. Notably, three of these defects live in surfaces that Round 6 Area C explicitly marked "Re-Verified Clean" (`internal/api/streams.go` + `internal/engine/streams.go`, `internal/confine/cmdpolicy.go`, and `internal/store/leases.go`), and one is a mathematical bug that renders `changepoint.BOCPD` completely non-functional under default options.

---

## Material New Gaps

### Gap 1 (CRITICAL): Cross-Tenant Durable Streams Isolation Breach in `Factory.WithTenant` / `initStreams()`

- **Evidence:**
  - `internal/engine/streams.go:20-28`: `initStreams()` initializes `f.Streams = streams.NewLocal(f.Store)` once on the root `Factory` (bound to the default tenant `""`).
  - `internal/engine/factory.go:300-313`: `Factory.WithTenant(ctx)` shallow-copies `clone := *f` and rebinds `clone.Store = f.Store.For(ctx)`, but **never rebinds `clone.Streams`** (nor scopes remote `streams.HTTP` stream IDs by tenant).
  - `internal/streams/local.go:15-40`: `streams.Local` holds a fixed `Store *store.Store` pointer and ignores `ctx` (`_ context.Context`) in `Create`, `Ensure`, `Head`, `Append`, `Read`, and `Wait`. Its subscriber map `l.subs` is also keyed only by raw stream `id`.
- **Impact:** Even though `internal/api/streams.go` calls `s.fac(r).StreamsBackend()`, every tenant-authenticated request hits the root `Local.Store` (default tenant `""`). Any non-default tenant reading `GET /api/streams/events` or `GET /api/events/stream` receives the **default tenant's live event stream**; any tenant writing/closing streams or publishing domain/case events overwrites and pollutes the default tenant's `durable_streams` and `stream_messages` tables.
- **Why not covered by existing issues:** Round 4 Gap C1 / Issue #883 covers `Factory.WithTenant`'s shared in-memory maps (`Domains`, `People`, `mcpSess`, etc.) and session/bearer auth, but never mentions `f.Streams` or `streams.NewLocal`. Round 6 Area C (`round6-C-security-scale.md:20`) explicitly marked `internal/api/streams.go` "Re-Verified Clean" because it uses `s.fac(r)`, missing that `s.fac(r).Streams` is still bound to the default-tenant store.
- **Proposed Issue Title:** `Rebind Durable Streams backend per tenant in Factory.WithTenant and isolate stream subscribers by tenant`
- **Proposed Issue Body:**
  ```markdown
  `Factory.WithTenant(ctx)` (`internal/engine/factory.go:300-313`) rebinds `clone.Store = f.Store.For(ctx)` but leaves `clone.Streams` pointing to the root `streams.Local` instance created in `initStreams()` (`internal/engine/streams.go:20-28`), which holds the default-tenant `*store.Store` (`internal/streams/local.go:15-40`) and ignores `ctx`. As a result, all tenant requests to `/api/streams/...` and `/api/events/stream` and all internal `publishEventStreams` calls read and write the default tenant's `durable_streams` and `stream_messages` tables.

  **Fix:**
  - In `Factory.WithTenant(ctx)`, rebind local `clone.Streams` to a tenant-scoped view backed by `clone.Store` (sharing a tenant-keyed subscriber hub keyed by `(tenantID, streamID)`), or pass `store.Store.For(ctx)` dynamically inside `streams.Local` methods.
  - For remote `streams.HTTP` backends, namespace stream IDs by tenant ID so multi-tenant streams cannot collide on a shared remote server.
  - Add a multi-tenant integration test proving Tenant A and Tenant B cannot read, append to, close, or receive live notifications for each other's streams (including `events` and `cases/{id}`).
  ```

---

### Gap 2 (HIGH): MCP `CommandPolicy` Breaks Default-Deny Allowlists, Silently Executes `ask` Commands, and Has Shell-Unpacking Bypasses

- **Evidence:**
  - **Broken default-deny / default-ask allowlists (`internal/confine/cmdpolicy.go:50-58`):** `Evaluate` initializes `decision.Action = normalizeAction(p.Default, CmdAllow)` and `rank := actionRank(decision.Action)` (3 for `deny`, 2 for `ask`), then updates `decision.Action` only when `actionRank(action) > rank`. Because `CmdAllow` has rank 1, an `allow` rule can **never** override `Default: "deny"` (rank 3) or `Default: "ask"` (rank 2). Every default-deny allowlist (`default: deny`, `rules: [{pattern: "npx", action: "allow"}]`) denies 100% of commands.
  - **Silent `ask` bypass (`internal/mcp/client.go:553-563`):** `enforceCommandPolicy()` calls `_, err := policy.Evaluate(strings.Join(c.Command, " "))`, discarding the returned `CommandDecision`. Because `Evaluate` returns `nil` error for `CmdAsk` (`cmdpolicy.go:59-64`), commands matching `action: "ask"` execute immediately with zero approval gate.
  - **Shell AST unpacking bypasses (`internal/confine/cmdpolicy.go:88-95, 142-160`):** `UnpackCommands` only unpacks `sh/bash/zsh/dash` when `wordString(call.Args[1]) == "-c"`, missing combined flags (`bash -ec "rm -rf /"`, `sh -lc "..."`), `--`, or stdin piping (`echo ... | sh`). Additionally, `wordString` silently drops `$var` and `$(...)` AST parts, so dynamic command names (`$cmd`, `$(echo rm)`) evaluate to `""` and are skipped (`if name == "" { return true }`).
- **Impact:** Operators cannot configure safe default-deny MCP command allowlists (they block everything), `ask` policies silently auto-allow execution, and deny rules can be bypassed via `bash -ec`, piped shells, or variable/subshell command names.
- **Why not covered by existing issues:** Zero mentions of `CommandPolicy`, `cmdpolicy`, `UnpackCommands`, or `enforceCommandPolicy` bugs in Rounds 1–6 or #858–#899 / #883. Round 6 Area C (`round6-C-security-scale.md:17`) marked `cmdpolicy.go` "Re-Verified Clean" without auditing `Evaluate`'s precedence loop or `enforceCommandPolicy`.
- **Proposed Issue Title:** `Fix MCP CommandPolicy default-deny allowlist bug, silent ask bypass, and shell-unpacking evasions`
- **Proposed Issue Body:**
  ```markdown
  Three security/correctness bugs break `internal/confine/cmdpolicy.go` and its caller `internal/mcp/client.go:553-563`:
  1. **Default-deny allowlists always deny (`cmdpolicy.go:50-58`):** `Evaluate` initializes `rank := actionRank(p.Default)` before matching commands. Since `deny=3 > ask=2 > allow=1`, `allow` rules can never override `default: deny` or `default: ask`. Initialize `rank := 0` and let `p.match(cmd)` supply `p.Default` per unmatched command.
  2. **`ask` policy silently executes (`mcp/client.go:553-563`):** `enforceCommandPolicy` ignores `decision.Action == confine.CmdAsk` because `Evaluate` only returns an error on `CmdDeny`. Fail closed (or require explicit approval) on `CmdAsk` for autonomous MCP launches.
  3. **Shell unpacking evasions (`cmdpolicy.go:88-95, 142-160`):** `UnpackCommands` only inspects `Args[1] == "-c"`, missing combined flags (`bash -ec`, `sh -lc`), `--`, and piped shells, and `wordString` silently drops `ParamExp`/`CmdSubst` nodes so dynamic command names are skipped instead of denied. Fail closed on dynamic/unresolvable command heads and unpack any shell `-c` flag variant.

  Add unit tests covering default-deny allowlists, `ask` enforcement, `bash -ec`, and dynamic command-head rejection.
  ```

---

### Gap 3 (HIGH): `changepoint.BOCPD` Is Mathematically Incapable of Detecting Any Change Point Under Default Options

- **Evidence:**
  - `internal/changepoint/bocpd.go:75-89`:
    ```go
    for r := range joint {
        growth[r+1] = joint[r] * pred[r] * (1 - hazard)
        cpMass += joint[r] * pred[r] * hazard
    }
    growth[0] = cpMass
    // normalize growth by norm = sum(growth)
    ```
    Algebraically, `norm = growth[0] + sum(growth[r+1]) = sum_r(joint[r] * pred[r])`, so `growth[0] / norm` simplifies **identically to `hazard`** (default `0.01`) at every timestep `t` regardless of the input data.
  - `internal/changepoint/bocpd.go:130`: `if t > 0 && growth[0] >= thresh && bestR <= 2` compares `0.01 >= 0.5` (default `Threshold: 0.5`), which is **always false** whenever `hazard < thresh`. `BOCPDResult.ChangePoints` is therefore provably empty (`[]`) for all series under default options.
  - `internal/changepoint/changepoint_test.go:98-110`: `TestBOCPDDetectsShift` only checks `if got.N != 50` and never asserts `len(got.ChangePoints) > 0`.
  - `internal/forecast/dispatch.go:650-655`: `detect_regime_shifts` with `method="bocpd"` calls `changepoint.BOCPD(history, changepoint.BOCPDOptions{})` and iterates over `res.ChangePoints`, so it **always returns zero regimes (`[]`)**.
  - `internal/timeseries/changepoint.go:42-57`: Works around the empty `ChangePoints` via a `RunLength` reset heuristic, but still sets `Score = round6(got.PChange[idx])` which is always a flat `0.01`.
- **Impact:** Online regime-shift detection (`detect_regime_shifts(method="bocpd")`) silently returns zero regimes on every retail demand/pricing/inventory series, and `timeseries.BOCPD` emits meaningless constant confidence scores (`0.01`).
- **Why not covered by existing issues:** `internal/changepoint` was only mentioned once in passing in Round 1's package inventory; no review or issue in #858–#899 identifies the `growth[0] == hazard` bug.
- **Proposed Issue Title:** `Fix BOCPD changepoint probability calculation so online regime-shift detection actually triggers`
- **Proposed Issue Body:**
  ```markdown
  In `internal/changepoint/bocpd.go:75-134`, `growth[0]` is computed as `hazard * sum_r(joint[r] * pred[r])` and normalized by `sum_r(joint[r] * pred[r])`, making `growth[0] == hazard` (0.01) identically at every timestep `t`. Because line 130 triggers only when `growth[0] >= thresh` (default 0.5), `BOCPDResult.ChangePoints` is always empty under default options. `internal/forecast/dispatch.go:650-655` (`detect_regime_shifts(method="bocpd")`) therefore always returns `regimes: []`, and `TestBOCPDDetectsShift` (`changepoint_test.go:98-110`) never asserts `len(got.ChangePoints) > 0`.

  **Fix:**
  - Detect change points using posterior mass on short run lengths after observing the post-change point(s) (e.g., `P(r_t <= k)` for small `k` such as `r_t == 1` or MAP run-length reset with posterior mass `sum_{r<=2} growth[r]`) rather than `P(r_t == 0) == hazard`.
  - Report meaningful posterior change probability in `PChange[t]` (e.g., `sum_{r<=k} P(r_t = r | x_{1:t})` when a reset occurs).
  - Strengthen `TestBOCPDDetectsShift` and add a test for `detect_regime_shifts(method="bocpd")` asserting that a clear mean/variance shift is detected near the true index and a stationary series produces zero false positives.
  ```

---

### Gap 4 (HIGH): TokenBroker OAuth Credential Lookup Always Misses Due to Key Mismatch, and Env Fallback Is Untenanted

- **Evidence:**
  - `internal/engine/mcp_resources.go:236, 281`: Stores OAuth-authenticated MCP clients in `f.oauthClients` under composite key `oauthClientKey(pending.Tenant, pending.DomainID, pending.Server)` (format `"tenant|domainID|server"`).
  - `internal/engine/lease.go:16-35` (`resolveLeaseCredential`): Looks up `f.oauthClients[provider]` using only the bare `server.Name` (`provider`, e.g., `"shopify"`), which **never matches** the `"tenant|domainID|server"` key.
  - `internal/engine/lease.go:18-20, 53-74`: `attachMCPLease` uses a single process-wide `f.broker` and bare `provider = first(server.Name, "mcp")`, and `resolveLeaseCredential` returns process-global `AGENT_FACTORY_CONNECTOR_<PROVIDER>_ACCESS_TOKEN` env vars without tenant scoping.
- **Impact:** Short-lived TokenBroker credential leasing is broken for every OAuth-authenticated MCP server (always fails with `no access token is available for <provider>`), and env-var connector tokens are shared across tenants.
- **Why not covered by existing issues:** Zero mentions of `internal/engine/lease.go` or `resolveLeaseCredential` in Rounds 1–6 or #858–#899 / #883.
- **Proposed Issue Title:** `Fix TokenBroker OAuth client key mismatch and scope leased connector credentials by tenant`
- **Proposed Issue Body:**
  ```markdown
  `internal/engine/mcp_resources.go:236` stores OAuth-authenticated MCP clients in `f.oauthClients` under `oauthClientKey(tenant, domainID, server)`, but `internal/engine/lease.go:24` (`resolveLeaseCredential`) looks up `f.oauthClients[provider]` using only the bare `server.Name`. Every OAuth MCP lease lookup therefore misses. Additionally, `resolveLeaseCredential` reads process-wide `AGENT_FACTORY_CONNECTOR_<NAME>_ACCESS_TOKEN` env vars without tenant scoping.

  **Fix:**
  - Pass the composite tenant/domain/server key (or store `tenant`, `domainID`, `server` on the broker lease) so `resolveLeaseCredential` resolves the exact tenant's OAuth client or tenant-scoped `connector_secrets` record.
  - Restrict env-var connector token fallback to single-tenant / default-tenant deployments or tenant-prefixed credentials so one tenant cannot mint leases for another tenant's connector token.
  - Add a unit test minting a lease for an OAuth MCP server and verifying `/v1/token` returns the tenant's access token and rejects cross-tenant access.
  ```

---

### Gap 5 (MEDIUM): `HeartbeatLease` / `AcquireLease` Never Verifies `fencingToken`, Defeating Split-Brain Fencing

- **Evidence:**
  - `internal/store/leases.go:59-81`: `HeartbeatLease(name, holder, fencingToken, ttl, now)` delegates directly to `AcquireLease(...)`.
  - Line 59 checks `if current.Holder == holder || expired` and unconditionally overwrites `fencing_token = ?` without verifying `current.FencingToken == fencingToken` when the lease is unexpired.
- **Impact:** If a worker/scheduler process restarts with the same `holder` name (e.g., pod hostname) or a paused goroutine with a stale `fencingToken` resumes and calls `HeartbeatLease`, it succeeds and overwrites the active incarnation's `fencing_token`, allowing two active incarnations to believe they hold the lease.
- **Why not covered by existing issues:** Round 6 Area C (`round6-C-security-scale.md:19`) explicitly marked `internal/store/leases.go` "Re-Verified Clean", missing that `HeartbeatLease` does not validate `fencingToken`.
- **Proposed Issue Title:** `Enforce fencingToken match in HeartbeatLease so stale lease incarnations cannot renew or overwrite active leases`
- **Proposed Issue Body:**
  ```markdown
  In `internal/store/leases.go:59-81`, `HeartbeatLease` delegates to `AcquireLease`, which updates the lease whenever `current.Holder == holder || expired` without checking `current.FencingToken == fencingToken`. A stale worker incarnation reusing the same `holder` name (e.g., after restart) can renew and overwrite a newer incarnation's fencing token.

  **Fix:**
  - Implement `HeartbeatLease` as a conditional update requiring `holder = ? AND fencing_token = ? AND expires_at > ?` (returning `held = false` if 0 rows affected).
  - In `AcquireLease`, only allow renewal when unexpired if both `current.Holder == holder && current.FencingToken == fencingToken`.
  - Add a unit test verifying that a heartbeat with a stale `fencingToken` for the same `holder` fails and does not extend or overwrite the active lease.
  ```

---

## Packages Inspected That Prior Reviews Never Cited (0 Cites in `/workspace/reviews/*.md`)

1. `internal/decide` (`service.go`, `review.go`, `check.go`, `pins.go`)
2. `internal/supply` (`verify.go`, `sigstore.go`, `sigstore_go.go`, `secretscan.go`)
3. `internal/predicate` (`predicate.go`, `overlap.go`)
4. `internal/reports` (`render.go`, `attach.go`)
5. `internal/scorecard` (`scorecard.go`)
6. `internal/checks` (`injection.go`)
7. `internal/publicbench` (`metrics.go`, `challenge.go`, `export.go`)
8. `internal/done` (`criteria.go`)
9. `internal/addons` (`addons.go`)
10. `internal/target` (`target.go`)
11. `internal/webui` (`embed.go`)
12. `web/src/hooks` (plus `web/src/api.ts`)

### Lightly-Cited Packages Also Deep-Inspected (1–2 Cites in Prior Reviews)
- `internal/confine` (`cmdpolicy.go`, `confine.go`) — **yielded Gap 2**
- `internal/changepoint` (`bocpd.go`, `pelt.go`, `changepoint_test.go`) — **yielded Gap 3**
- `internal/streams` (`local.go`, `http.go`) — **yielded Gap 1** (with `internal/engine/streams.go`, `factory.go`)
- `internal/secrets` (`seal.go`, `kms.go`, `broker.go`) — **yielded Gap 4** (with `internal/engine/lease.go`)
- `internal/auth` (`auth.go`, `oidc.go`, `webhook.go`)
- `internal/observe` (`service.go`, `budget.go`, `intake.go`)
- `internal/redact` (`redact.go`, `scan.go`, `stream.go`)
- `internal/images` (`images.go`)
- `internal/rca` (`localize.go`)
- `internal/learning` (`anytime.go`, `holdout.go`, `harm.go`)
- `internal/store` (`tenant.go`, `leases.go`, `s3.go`) — **yielded Gap 5**
