Material new gaps: YES

# Round 10-3 Independent Code Review: Security, Secrets, Egress, Confinement, Redaction, MCP, Streams, Replication, Images, LLM Provenance, and Store

**Commit reviewed:** `origin/main` at `59ef6464d10215dfd0c4a8d7b776a16bf479a1d8` (fresh shallow clone in `/tmp/r10-3`).
**Methodology:** Independent line-by-line code review completed first, then deduplicated against `/workspace/reviews/*.md` (Rounds 1–9) and open GitHub issues `#858–#935`.

## Packages and Files Covered
- `internal/auth`: `auth.go`, `oidc.go`, `webhook.go`
- `internal/secrets`: `broker.go`, `kms.go`, `seal.go`
- `internal/egress`: `egress.go`
- `internal/confine`: `cmdpolicy.go`, `confine.go`
- `internal/redact`: `redact.go`, `scan.go`, `stream.go`
- `internal/mcp`: `client.go`, `env.go`, `oauth.go`, `oauth_interactive.go`, `resources.go`, `rpc.go`
- `internal/streams`: `backend.go`, `http.go`, `local.go`
- `internal/replication`: `gate.go`
- `internal/images`: `images.go`
- `internal/llm`: `provenance.go`
- `internal/store` (focused on 0- and low-citation files): `deferred.go`, `done_evaluations.go`, `eval_triggers.go`, `hot_columns.go`, `images_lineage_addons.go`, `lesson_usage.go`, `migrate.go`, `notify.go`, `obs.go`, `observations.go`, `outcome_audit.go`, `timestamps.go`, `tool_trust.go`, `triage_intake.go`, `connector_secrets.go`, `tenant_keys.go`, `board.go`, `s3.go`, `wiki.go`, `store.go`, `tenant.go`, `lifecycle.go`, `identity.go`, `streams.go` (key helpers), `swarm.go` (key helpers)

*(Findings already covered by Rounds 1–9 or open issues `#883`, `#886`, `#902`, `#903`, `#905`, `#925`, `#928`, `#933` were excluded.)*

---

## Material New Gaps

### Gap 1 — CRITICAL (Multi-Tenancy / Tenant Isolation)
**Proposed Title:** `Security: Prevent JSON body tenant_id from overriding Store.currentTenantID() in extractHotColumns, Put, PutTx, and AppendEvent`

**Evidence:**
- `internal/store/hot_columns.go:214-227`: `extractHotColumns(kind, id string, raw []byte, tenant string)` initializes `hot := hotColumns{TenantID: tenant}`, then unconditionally overwrites it with any `"tenant_id"` string found inside the JSON payload:
  ```go
  if bodyTenant := stringField(decoded, "tenant_id"); bodyTenant != "" {
      hot.TenantID = bodyTenant
  }
  ```
- `internal/store/store.go:453-462` (`Put`): inserts `hot.TenantID` into `records(tenant_id)` with `ON CONFLICT(tenant_id, kind, id) DO UPDATE`.
- `internal/store/store.go:478-490` (`putRawTx`, used by `PutTx` and by `Put` for proposals/actions): writes `hot.TenantID` into `records` and passes `hot.TenantID` to `syncLessonUsageTx(tx, kind, storedID, raw, hot.TenantID)`.
- `internal/store/store.go:918-925` (`AppendEvent`): computes `MAX(seq)+1` and inserts into `events` using `hot.TenantID`.
- `internal/store/store.go:1088-1101` (`refuseForeignRecordTx`): only queries `WHERE kind = ? AND id = ? AND COALESCE(tenant_id, '') = s.currentTenantID()` and never checks whether `hot.TenantID` differs from `s.currentTenantID()`.

**Body:**
When a tenant-scoped store (`store.For(ctx)`) writes any record or event whose JSON body includes a `"tenant_id"` field pointing to another tenant, `extractHotColumns` silently overrides `s.currentTenantID()` with the body's `tenant_id`. This allows cross-tenant record injection, cross-tenant overwrites on matching `(kind, id)`, cross-tenant `lesson_usage` pollution, and cross-tenant event injection into `events`. While reading `body.tenant_id` was only needed during the legacy v13 schema backfill (`backfillRecordHotColumns` at `hot_columns.go:194`), live writes must treat `s.currentTenantID()` as authoritative.

**Acceptance Criteria:**
- [ ] `Put`, `PutTx`, and `AppendEvent` always persist using `s.currentTenantID()` (never overriding it from JSON body `tenant_id`), or fail closed with an error if a caller-supplied `tenant_id` disagrees with `s.currentTenantID()`.
- [ ] `backfillRecordHotColumns` (if still needed for legacy v13 migrations) uses a separate backfill-only helper that cannot be reached by live writes.
- [ ] Regression test proving that `store.For(tenantACtx).Put("case", "c1", map[string]any{"tenant_id": "tenant-b", ...})` and `AppendEvent` cannot write into or overwrite `tenant-b`'s records, `lesson_usage`, or `events`.

---

### Gap 2 — HIGH (Security / Reliability / Scale)
**Proposed Title:** `Re-wrap active process DEK in Store.RotateSecrets, reuse persisted wrapped DEK in secrets.Seal/Rotate, and bound dekCache`

**Evidence:**
- `internal/store/lifecycle.go:325-367` (`Store.RotateSecrets`): rotates `inbound_triggers`, `meta.auth_session_secret`, and `connector_secrets`, but never re-wraps the active row (`dek-active`) in `encryption_keys`.
- `internal/store/store.go:55` and `internal/secrets/seal.go:99-130, 405-434`: on startup, `store.Open` calls `secrets.EnsureProcessDEK()`, which loads `encryption_keys` via `ActiveEncryptionKey()` and unwraps it with `unwrapDEK()`. After rotating `AGENT_FACTORY_MASTER_KEY`, running `RotateSecrets()`, and retiring `AGENT_FACTORY_MASTER_KEY_PREVIOUS`, the next process restart fails to unwrap `dek-active` and `store.Open` fails to boot.
- `internal/secrets/seal.go:40, 248-268, 318, 436-440`: `sealConfigured` (line 263) and `RotateAAD` (line 318) call `wrapDEK(dek)` on every single seal/rotate instead of reusing the wrapped DEK persisted by `EnsureProcessDEK`. Under AWS KMS, every `Seal`/`Rotate` triggers a live `TrentService.Encrypt` network RPC. Under both KMS and local master key, every call produces a fresh random-nonce ciphertext and inserts `dekCache[string(wrapped)] = dek` into the unbounded global map `dekCache`, leaking memory and plaintext DEK copies over the process lifetime.

**Body:**
Two closely related envelope-encryption defects break key rotation and long-running operation:
1. `RotateSecrets` omits `encryption_keys`, so completing a master-key rotation (removing `AGENT_FACTORY_MASTER_KEY_PREVIOUS`) bricks the next restart.
2. `sealConfigured` and `RotateAAD` re-wrap `processDEK` on every call, defeating the cached process-DEK design (causing per-seal KMS RPCs) and growing `dekCache` without bound.

**Acceptance Criteria:**
- [ ] `Store.RotateSecrets` re-wraps the active `encryption_keys` row under the current master key / KMS key and persists it.
- [ ] `EnsureProcessDEK` caches both the plaintext `processDEK` and its current `(wrappedDEK, kekID)` (invalidated/refreshed on rotation), so `sealConfigured` and `RotateAAD` reuse it without per-call KMS `Encrypt` RPCs.
- [ ] `dekCache` is bounded (e.g., fixed-size LRU/FIFO cap) so long-running processes do not leak memory.
- [ ] End-to-end test: initialize with `KEY_1`, seal secrets, rotate to `KEY_2` with `PREVIOUS=KEY_1`, run `RotateSecrets()`, clear `PREVIOUS` and reset in-memory DEK cache, reopen store with only `KEY_2`, and verify `store.Open` succeeds and all secrets decrypt; also assert KMS wrap count does not grow linearly with `Seal` calls.

---

### Gap 3 — HIGH (Reliability / Correctness)
**Proposed Title:** `Fix streams.Local.Wait infinite miss on offset="now" and sanitize stream IDs in streams.HTTP.streamURL`

**Evidence:**
- `internal/streams/local.go:115-124` and `70-85`: `Wait(ctx, id, offset, timeout)` passes `offset` unchanged into `l.Read(ctx, id, offset, 1000)` on every loop iteration. When `offset == "now"`, `Read` sets `after = stream.NextSeq - 1` (lines 83–85) using the stream's *current* tail. When a new message arrives and wakes `Wait`, the next iteration calls `Read` with `"now"` again, advancing `after` past the newly appended message and returning 0 messages until `timeout` expires.
- `internal/streams/http.go:42-44`: `streamURL(id)` builds `h.BaseURL + "/" + strings.TrimPrefix(id, "/")` without escaping path segments or rejecting `..`, `?`, or `#`, allowing malformed stream IDs to traverse paths or inject query parameters against the remote Durable Streams server.

*(Distinct from `#933`, which covers the `Read`-before-`Subscribe` lost-wakeup race on Postgres and missing HTTP status validation in `HTTP.Wait`.)*

**Body:**
Long-polling a Durable Stream from the live tail (`offset="now"`) is fundamentally broken in `streams.Local.Wait`: every wakeup re-evaluates `"now"` to the new tail, so callers waiting for the next live message never receive it and always time out. In `streams.HTTP`, raw string concatenation of `id` into the URL path permits path traversal and query injection.

**Acceptance Criteria:**
- [ ] In `streams.Local.Wait`, when `offset == "now"`, resolve the concrete starting tail offset once before entering the wait loop (using the stream's `TailOffset` captured before/with subscription) so newly appended messages after `Wait` begins are returned immediately.
- [ ] `streams.HTTP.streamURL` validates/escapes each path segment (rejecting `..`, `?`, `#`, and control characters).
- [ ] Tests proving `Local.Wait(ctx, id, "now", 2*time.Second)` returns a message appended concurrently after `Wait` starts, and `HTTP.streamURL` rejects or safely escapes traversal/query characters.

---

### Gap 4 — HIGH (Multi-Node Correctness / Reliability)
**Proposed Title:** `Make Store.ClaimScheduleFire atomic across Postgres nodes and handle concurrent conflicts in PutTriggerRun and Remember`

**Evidence:**
- `internal/store/eval_triggers.go:284-304` (`ClaimScheduleFire`): checks `SELECT id FROM trigger_runs WHERE trigger_id = ? AND idempotency_key = ? ...`, then executes `UPDATE inbound_triggers SET last_run_at = ?, updated_at = ? WHERE id = ? AND enabled = 1 AND COALESCE(tenant_id, '') = ?` without checking `RowsAffected()` and without inserting a claim row into `trigger_runs`.
  - If the trigger is disabled (`enabled = 0`) or missing, `UPDATE` affects 0 rows, yet `ClaimScheduleFire` returns `claimed = true, nil`.
  - Under PostgreSQL `READ COMMITTED` (`store.go:985`), two concurrent scheduler instances calling `ClaimScheduleFire(triggerID, windowKey, now)` both observe `sql.ErrNoRows` in `trigger_runs` and both return `claimed = true`, double-firing the scheduled discovery/workflow run.
- `internal/store/eval_triggers.go:215-241` (`PutTriggerRun`) and `internal/store/store.go:1121-1141` (`Remember`): both execute `SELECT` then `INSERT` inside a `READ COMMITTED` transaction without `ON CONFLICT DO NOTHING`. Under concurrent duplicate webhook deliveries or idempotent API retries on Postgres, the second transaction hits a unique-constraint violation and returns an error instead of the existing record.

**Body:**
Multi-node continuous discovery and webhook triggers rely on `ClaimScheduleFire`, `PutTriggerRun`, and `Remember` for exactly-once deduplication. On PostgreSQL (which runs at `READ COMMITTED`), non-atomic check-then-insert/update patterns race under concurrency, causing either duplicate scheduled executions or spurious unique-constraint failures on idempotent retries; `ClaimScheduleFire` also claims disabled triggers because it ignores `RowsAffected()`.

**Acceptance Criteria:**
- [ ] `ClaimScheduleFire` verifies the trigger is enabled (e.g., `UPDATE ... WHERE enabled = 1` with `RowsAffected() == 1`) and atomically claims `(tenant_id, trigger_id, windowKey)` via `INSERT ... ON CONFLICT(tenant_id, trigger_id, idempotency_key) DO NOTHING` (checking `RowsAffected() == 1`).
- [ ] `PutTriggerRun` and `Remember` use `INSERT ... ON CONFLICT DO NOTHING` and fetch the existing row when `RowsAffected() == 0`, returning `(existing, false, nil)` / `(existing, nil)` without error under concurrency.
- [ ] Tests verifying: (a) `ClaimScheduleFire` returns `false` for disabled triggers and allows only one winner under concurrent calls for the same `windowKey`; (b) concurrent `PutTriggerRun` and `Remember` calls with the same idempotency key never fail with unique-constraint errors.

---

### Gap 5 — MEDIUM (Security / Egress)
**Proposed Title:** `Enforce egress.Policy.ValidateURL on initial requests inside Policy.Client RoundTripper and egress.Do`

**Evidence:**
- `internal/egress/egress.go:131-154` (`ValidateURL`), `238-250` (`Policy.Client`), `285-287` (`Do`): `Policy.Client` attaches `p.DialContext` (which checks resolved IP and host allowlist) and `p.CheckRedirect` (which calls `p.ValidateURL` on 3xx redirects), but never validates `req.URL` on the initial request.
- Consequently, any caller using `egress.Do(req)` or `policy.Client(timeout).Do(req)` without manually calling `ValidateURL` beforehand bypasses the HTTPS-only requirement (`egress.go:144-146`) and the embedded-credentials rejection (`egress.go:140-142`) on hop 0.

**Body:**
`egress.Policy.Client` is documented as the SSRF-safe HTTP client for outbound fetches, yet its URL validation (`https` enforcement and rejecting `user:pass@host`) only executes on redirects, not on the initial request. Wrapping `transport` in a `RoundTripper` that calls `p.ValidateURL(req.URL)` before delegating ensures every caller of `egress.Do` or `policy.Client` gets uniform protection on all hops.

**Acceptance Criteria:**
- [ ] `Policy.Client` wraps its `http.RoundTripper` so every outgoing request runs `p.ValidateURL(req.URL)` before dialing.
- [ ] Tests confirming `egress.Do` / `Policy.Client(0).Do` rejects `http://example.com` and `https://user:pass@example.com` on the initial request (without needing a redirect), while still allowing allowlisted loopback `http://` in tests.

---

### Gap 6 — MEDIUM (Security / Secret Leakage)
**Proposed Title:** `Align redact.Text, redact.ContainsSecret, and redact.Scan on registered live secrets and Slack/GitHub/AWS token patterns`

**Evidence:**
- `internal/redact/redact.go:113-165` (`ContainsSecret`) and `internal/redact/scan.go:66-96` (`scanText`): neither checks `registeredSecrets()` from `redact.Register` (used for minted `TokenBroker` lease tokens in `internal/secrets/broker.go:149`).
- `internal/redact/redact.go:15-26` (`secretPatterns`): lacks the `slackTokenPattern` (`xox[baprs]-...`), `githubPatPattern` (`github_pat_...`), and `awsSecretPattern` (`aws_secret_access_key=...`) patterns defined in `internal/redact/scan.go:20-22`. Because `secretPatterns[1]` requires `secret` immediately before `[:=]`, `aws_secret_access_key=...` and bare `xoxb-...` / `github_pat_...` tokens are flagged by `Scan` yet pass through `redact.Text`, `redact.Value` (`Store.AppendEvent`), and `StreamRedactor` unredacted.

*(Distinct from `#925`, which covers `StreamRedactor` PEM holdback and `ContainsSecret` recursion.)*

**Body:**
Secret detection (`Scan` / `ContainsSecret`) and secret scrubbing (`Text` / `Value` / `StreamRedactor`) have diverged: live lease tokens registered with `redact.Register` are invisible to `Scan` and `ContainsSecret`, while Slack tokens, fine-grained GitHub PATs, and AWS secret access keys detected by `Scan` are not scrubbed by `redact.Text`.

**Acceptance Criteria:**
- [ ] `redact.Text` (and thus `Value` and `StreamRedactor`) scrubs `xox[baprs]-...`, `github_pat_...`, and `aws_secret_access_key` / `secret_access_key` values.
- [ ] `redact.ContainsSecret` and `redact.Scan` detect any secret registered via `redact.Register`.
- [ ] Unit tests covering both directions (registered live secrets detected by `Scan` and `ContainsSecret`; Slack, GitHub PAT, and AWS secret values scrubbed by `Text` and `Value`).

---

### Gap 7 — MEDIUM (Evaluation Validity / Correctness)
**Proposed Title:** `Fail closed on NaN scores and thresholds in replication.WorstOfN`

**Evidence:**
- `internal/replication/gate.go:54-95`: in `WorstOfN`, if any of the `n` runs has `Score: math.NaN()` (with `Passed: true, DoneOK: true, Error: ""`), `score < out.Worst` (line 72) evaluates to `false`, leaving `out.Worst` equal to the passing score of the other runs (e.g., `1.0`). Line 87 (`out.Worst+1e-12 < threshold`) then evaluates to `false` and `WorstOfN` returns `Passed: true` with `Mean: NaN`. Similarly, a `NaN` or negative/infinite `threshold` is not rejected.

**Body:**
Promotion gates must fail closed on non-finite metrics. Because Go floating-point comparisons with `NaN` are always `false`, a single `NaN` replication score silently passes the worst-of-N gate as long as another run has a finite passing score.

**Acceptance Criteria:**
- [ ] `WorstOfN` treats any run with `math.IsNaN(run.Score) || math.IsInf(run.Score, 0)` as a failed run (`score = 0`, `failed = true`), and fails closed if `math.IsNaN(threshold) || math.IsInf(threshold, 0)`.
- [ ] Unit test proving `WorstOfN` with scores `[1.0, math.NaN(), 1.0]` returns `Passed: false`.

---

### Gap 8 — MEDIUM (Reliability / Concurrency)
**Proposed Title:** `Evict expired/revoked leases in TokenBroker; cap MCP stdio line reads, narrow markUnsupported, and fix c.oauth data race`

**Evidence:**
- `internal/secrets/broker.go:148-164, 247-255`: `TokenBroker.Revoke` marks `item.revoked = true` without removing the entry from `b.leases`, and expired leases are never swept from `b.leases` or unregistered from `redact.extraTokens`. In continuous operation, `b.leases` grows without bound, `authorize()` does an O(N) linear scan over all historical leases, and `redact.extraTokens` accumulates stale tokens indefinitely. *(Distinct from `#905`.)*
- `internal/mcp/client.go:778`: `readStdout` calls `stdout.ReadBytes('\n')` with no size limit (unlike HTTP's `maxHTTPBody = 1 << 20`), allowing a buggy or hostile stdio MCP server to OOM the process.
- `internal/mcp/client.go:513-533`: `markUnsupported("resources/subscribe")` marks every `resources/*` method (`resources/list`, `resources/read`, `resources/subscribe`, `resources/unsubscribe`) unsupported. On MCP servers that support listing/reading resources without subscriptions, a single `SubscribeResource` call permanently disables `ListResources` and `ReadResource`.
- `internal/mcp/oauth.go:119-121, 227-229` and `internal/mcp/oauth_interactive.go:393-395`: lazy allocation `if c.oauth == nil { c.oauth = &oauthState{} }` is unsynchronized, creating a data race under concurrent MCP HTTP calls.

**Body:**
Several long-running reliability and concurrency bugs affect credential leasing and MCP client connections: unbounded lease/redaction-list retention in `TokenBroker`, unbounded stdio reads in `mcp.Client`, over-broad capability blacklisting in `markUnsupported`, and an unsynchronized lazy field init on `Client.oauth`.

**Acceptance Criteria:**
- [ ] `TokenBroker` deletes revoked leases from `b.leases` immediately and sweeps expired leases (removing from `b.leases` and calling `redact.Unregister`) on `Mint`/`authorize` or a periodic sweep.
- [ ] `mcp.Client.readStdout` enforces a bounded maximum line length (e.g., `maxHTTPBody`) and fails the pending call cleanly if exceeded.
- [ ] `markUnsupported` only disables the specific method that returned `-32601` (or only disables `resources/read` when `resources/list` itself is unsupported, never disabling `resources/list`/`resources/read` because `resources/subscribe` is unsupported).
- [ ] `Client.oauth` is initialized under `c.mu` (or embedded as a value `oauthState`) so concurrent calls pass `go test -race`.

---

### Gap 9 — LOW-MEDIUM (Correctness / Auth & Confinement)
**Proposed Title:** `Fix confine.PathForWrite CWD Lstat bug and auth.rsaKey JWKS key-use filtering`

**Evidence:**
- `internal/confine/confine.go:78-80`: `PathForWrite(root, candidate)` runs `if _, err := os.Lstat(candidate); err == nil { return Path(root, candidate) }` BEFORE joining a relative `candidate` with `root`. If a relative path (e.g., `report.json`) happens to exist in the process's current working directory but not yet under `root`, `os.Lstat` succeeds and delegates to `Path(root, candidate)`, which fails `EvalSymlinks` with `Forbidden("path escapes the allowed root")`.
- `internal/auth/oidc.go:127-158` (`rsaKey`): ignores `key.Use` (can select an encryption key `"use": "enc"` instead of `"use": "sig"`) and returns only the first matching RSA key when `kid` is empty, failing valid ID tokens when a JWKS contains multiple RSA keys.

**Body:**
Two edge-case correctness bugs in confinement and OIDC verification:
1. `PathForWrite` checks `os.Lstat` on an unresolved relative `candidate` against the process CWD rather than `resolvedRoot`, causing spurious `Forbidden` errors whenever CWD contains a same-named file.
2. `auth.rsaKey` does not filter out non-signing JWKs (`use != "" && use != "sig"`) and does not try remaining candidate RSA keys when `kid` is omitted.

**Acceptance Criteria:**
- [ ] `PathForWrite` resolves `root` and joins relative `candidate` with `resolvedRoot` before calling `os.Lstat`.
- [ ] `auth.rsaKey` skips keys where `key.Use != "" && !strings.EqualFold(key.Use, "sig")`, and `ParseAndVerifyIDToken` tries all matching candidate RSA keys when `header.Kid == ""`.
- [ ] Unit tests for both fixes.
