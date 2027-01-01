# Round 9-3 Independent Fresh-Eyes Review: Runtime, Sandbox, Providers & Uncovered Packages

**Commit reviewed:** `59ef646` (`origin/main`)  
**Methodology:** Fresh shallow clone at `/tmp/r9-3`. All non-test source files in the slice were audited line-by-line and all findings were formed **before** reading `/workspace/reviews/*.md` or deduplicating against Rounds 1–8 and Issues `#858–#930`.

## Verdict

**Material new gaps: YES** — 12 material new gaps found (2 Critical, 8 High, 2 Medium), none of which are covered by Rounds 1–8 or Issues `#858–#930`.

## Packages Covered (8 packages, 96 non-test files, 70 test files)

Explicitly assigned slice:
1. `internal/runtime` (38 src, 20 test) — agent tool loop, specialists, verifiers, deferred tools, board, compaction, capabilities, guardrails
2. `internal/worker` (1 src, 1 test) — leased worker pool
3. `internal/codemode` (5 src, 5 test) — Starlark sandbox, allocation guard, stats & pattern modules
4. `internal/causal` (1 src, 1 test) — lagged partial-correlation graph discovery & OLS effect estimation
5. `internal/providers` (22 src, 32 test) — LLM HTTP/SSE provider clients, retries, circuit breaker, web search, role routing

Additional `internal/` packages uncovered by `round7-fresh-eyes`, `round8-1..4`, and the other Round 9 slices (`engine`; `steward`, `lessons`, `learning`, `swarm`, `bizvalue`):
6. `internal/governance` (13 src, 5 test) — arbiter, fresh-context critic, trust ladder, quorum overrides, standing permissions, rule review
7. `internal/obs` (5 src, 2 test) — OTLP tracing, Prometheus metrics, HTTP middleware, structured logging
8. `internal/source` (11 src, 4 test) — declarative HTTP/GraphQL/SQL/MCP evidence connectors, keyset pagination, TTL cache, JSONPath, templating

---

## Material New Gaps

### Gap 1 — [CRITICAL] `HandleDeferredPause` and `ExpireDeferredPauses` unconditionally auto-approve deferred human approvals without calling the arbiter model

- **Severity:** Critical (Security / Autonomous Governance Bypass)
- **Evidence:**
  - `internal/runtime/governance.go:32-48`: In `HandleDeferredPause`, when `kind == model.DeferredKindHumanApproval && mode == model.GovernanceAutonomous`, the code computes:
    ```go
    approved := !strings.EqualFold(fmtSprint(payload["arbiter"]), "reject")
    if strings.EqualFold(d.Arbiter.OfflineVerdict, "reject") {
        approved = false
    }
    out := map[string]any{"approved": approved, "arbiter": true, "governance_mode": mode, "audited": true, "deferred": false}
    ```
    It **never calls the arbiter LLM provider**, unconditionally defaults `approved = true` unless the tool payload itself specifies `arbiter: "reject"` or the offline test fixture says `"reject"`, and emits a misleading `arbiter_deferred_decision` event with `actor_id: "arbiter"`.
  - `internal/runtime/governance.go:122-135`: In `ExpireDeferredPauses` (hybrid-mode timeout fallback), when `fallback == model.DeferredFallbackAutoArbitrate`, the code sets `approved := fallback == model.DeferredFallbackAutoArbitrate` (`true`) and calls `ResolveDeferredInternal` with `Approved: true` without ever invoking the arbiter model.
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` (Rounds 1–8) for `HandleDeferredPause`, `ExpireDeferredPauses`, `auto_arbitrate`, or `DeferredFallbackAutoArbitrate`. Prior reviews covered `ArbitrateDestructive` and `actions.Execute`, not the deferred-tool approval paths in `internal/runtime/governance.go`.
- **Proposed Title:** `Route autonomous and auto_arbitrate deferred human_approval pauses through real fail-closed arbiter evaluation`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `HandleDeferredPause` (`internal/runtime/governance.go:32-48`) and `ExpireDeferredPauses` (`internal/runtime/governance.go:122-135`) auto-approve `human_approval` deferred tool pauses in autonomous mode and on hybrid `auto_arbitrate` timeout without invoking the arbiter model, while recording fake `arbiter_deferred_decision` audit events.
  - **Acceptance Criteria:**
    1. `HandleDeferredPause` (in autonomous mode) and `ExpireDeferredPauses` (when `fallback == DeferredFallbackAutoArbitrate`) must invoke the real fail-closed arbiter evaluation (same provider/budget/receipt pipeline as `governance.ArbitrateDestructive`) and persist an `ArbiterReceipt`.
    2. Never trust `payload["arbiter"]` from the tool output to decide approval; fail closed (`approved: false`) whenever the arbiter is unconfigured, errors, times out, or returns an unparseable verdict.
    3. Add regression tests proving that (a) autonomous `HandleDeferredPause` calls the live arbiter and fails closed on error/unconfigured provider, and (b) `ExpireDeferredPauses` with `auto_arbitrate` invokes the arbiter and denies when the arbiter rejects or fails.

---

### Gap 2 — [CRITICAL] Built-in tool handlers in `ExecuteToolCall` bypass tool-offer checks (`if !ok`) and `GuardTool`

- **Severity:** Critical (Security / Tool Scoping & Policy Bypass)
- **Evidence:**
  - `internal/runtime/tools.go:678-682`: `tool, ok := findTool(tools, call.Function.Name)` checks whether the tool was offered to this agent.
  - `internal/runtime/tools.go:721-843`: The comment at line 751 states `// A model can name any tool, so only one this agent was offered may run.` — yet **only** `forecast.ToolNames()` (`L752`) and `toolWebSearch` (`L770`) check `if ok`.
  - The following handlers dispatch **before** `if !ok` (`L844`) and **before** `GuardTool` (`L850`):
    - `toolCodeMode` (`L721`)
    - `toolAwaitApproval` (`L732`)
    - `HandlePatternTool` (`L741`)
    - `HandleCompareRecordsTool` (`L789`)
    - `HandleMCPResourceTool` (`L799`)
    - `HandleMemoryTool` (`L809`) — stateful/mutating memory writes
    - `HandleWikiTool` (`L819`) — stateful/mutating wiki writes
    - `HandleBuiltinTool` (`L830`)
- **Impact:** Any LLM — including a restricted specialist whose `scoped` tool list excludes these tools, or a domain with `OfferAwaitApproval == false` or without memory/wiki/MCP-resource tools enabled — can invoke them simply by emitting their name in `tool_calls`. All of them also bypass `GuardTool` (policy hooks and `forbid_tool` active lessons).
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for this dispatch-order bypass in `ExecuteToolCall`.
- **Proposed Title:** `Enforce offered-tool allowlist and GuardTool policy checks before dispatching built-in tools in ExecuteToolCall`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `ExecuteToolCall` (`internal/runtime/tools.go:721-843`) dispatches `code_mode`, `await_approval`, pattern, compare, MCP resource, memory, wiki, and capability built-ins before checking `if !ok` (`L844`) and before running `GuardTool` (`L850`). A model can invoke unoffered tools by name and bypass `forbid_tool` lessons and domain policy hooks.
  - **Acceptance Criteria:**
    1. Require `ok == true` (tool present in the offered `tools` slice) for every tool dispatch path in `ExecuteToolCall`, returning `"unknown tool ..."` when not offered.
    2. Apply `forbid_tool` lesson checks and domain policy hooks to built-in tools as well (separating read-only enforcement only where a built-in is explicitly authorized to mutate case-scoped memory/wiki).
    3. Add regression tests proving that a specialist or domain that was not offered `memory`, `wiki`, `mcp_resource`, `code_mode`, or `await_approval` cannot invoke them by name, and that a `forbid_tool` lesson or denying policy hook blocks them.

---

### Gap 3 — [HIGH] `RunSpecialist` passes `liveContext()` (`context.Background()`) to `ExecuteToolCall`, bypassing `BlockToolAsOf` temporal-leakage guards and cancellation

- **Severity:** High (Evaluation Validity / Leakage & Reliability)
- **Evidence:**
  - `internal/runtime/specialists.go:760-762`:
    ```go
    for _, call := range resp.ToolCalls {
        trace := r.ExecuteToolCall(liveContext(), c, d, scoped, call, turns, r.ApplicableLessonsFrom(c, d, facts), nil)
    ```
    `liveContext()` returns `context.Background()` (`internal/runtime/loop_helpers.go:227`), discarding `call.context()` (which carries both the `AsOf` timestamp used by `r.host.BlockToolAsOf(ctx, ...)` at `tools.go:665` and the specialist wall-time/worker-lease cancellation context).
  - `internal/runtime/specialists.go:760-772`: `RunSpecialist` also never checks `parseDeferredResult(trace.Result)`, so a deferred-approval gate payload from `DestructiveToolGate` or `GateCriticForTool` is simply serialized back to the specialist LLM instead of pausing the run.
  - `internal/runtime/specialists.go:712, 774`: `parsed := map[string]any{}` is initialized non-nil, so `if turns >= policy.MaxTurnsPerSpecialist && parsed == nil && run.Status == "completed"` at line 774 is **dead code** — a specialist that exhausts all turns on tool calls is falsely marked `"completed"` with an empty answer instead of `"budget_exhausted"`.
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for `RunSpecialist` passing `liveContext()` or bypassing `BlockToolAsOf`.
- **Proposed Title:** `Pass call.context() into ExecuteToolCall in RunSpecialist so AsOf leakage guards and cancellation apply, and fix dead turn-exhaustion check`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `RunSpecialist` (`internal/runtime/specialists.go:761`) calls `ExecuteToolCall(liveContext(), ...)`, stripping `AsOf` temporal-leakage guards (`BlockToolAsOf`) and cancellation/deadlines from specialist tool calls. It also ignores deferred-pause tool results and initializes `parsed` to a non-nil empty map (`L712`), making the `parsed == nil` turn-exhaustion check at `L774` dead code.
  - **Acceptance Criteria:**
    1. Pass `call.context()` (not `liveContext()`) to `ExecuteToolCall` in `RunSpecialist`, and propagate `ctx` into `codemode.Run` (`internal/runtime/codemode.go:66`), `tool.Client.CallTool` (`internal/runtime/tools.go:888`), and `ApplyToolResultGuardrail` (`internal/runtime/tools.go:653`).
    2. Handle `parseDeferredResult(trace.Result)` in `RunSpecialist` (refusing or propagating pause rather than feeding the deferred map back as a normal tool result).
    3. Fix `parsed` initialization / exhaustion check so specialists exhausting `MaxTurnsPerSpecialist` without a valid report are marked `budget_exhausted`.
    4. Add regression tests proving `BlockToolAsOf` blocks specialist tool calls during `AsOf` runs and that turn-exhausted specialists report `budget_exhausted`.

---

### Gap 4 — [HIGH] Cold verifier (`InspectCold`) and adversarial verifier (`InspectProposal`) fail open on model errors/truncation/unparseable output and omit secret redaction

- **Severity:** High (Security / Verification Integrity & Secret Leakage)
- **Evidence:**
  - `internal/runtime/verifier.go:147-165` (`InspectCold`):
    - Initializes `result := coldVerifierResult{Verdict: "confirm", ...}` (`L147`).
    - Never checks `resp.Failed` or `resp.Truncated`.
    - If `parsed == nil` or `parsed["verdict"]` is missing/unrecognized, `result.Verdict` remains `"confirm"` (fail-open!).
    - Even if individual `result.Claims` have `Status == "rejected"`, `InspectCold` still returns `Verdict: "confirm"` unless the model also explicitly set `verdict: "reject"`.
    - `coldReq.Snapshot` (`L121-132`) is not passed through `redact.Value`.
  - `internal/runtime/verifier.go:422-445` (`InspectProposal`):
    - Initializes `result := verifierResult{Verdict: model.VerifierApprove, ...}` (`L434`).
    - Never checks `resp.Failed` or `resp.Truncated`, and fails open to `VerifierApprove` on unparseable JSON or unrecognized verdict values.
    - `verifyReq.Snapshot` (`L422-424`, including `c.ToolTraces`) is not passed through `redact.Value`.
    - `ReviseAfterVerifier` (`L458`) calls `author.Complete(context.Background(), reviseReq)` instead of `r.host.CallContext(c.ID)`.
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for `InspectCold` or `InspectProposal` fail-open defaults or missing redaction.
- **Proposed Title:** `Make InspectCold and InspectProposal fail closed on model failure, truncation, unparseable verdicts, or rejected claims, and redact snapshots`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** Both `InspectCold` (`internal/runtime/verifier.go:147-165`) and `InspectProposal` (`internal/runtime/verifier.go:425-445`) default to `"confirm"` / `"approve"`, ignore `resp.Failed` / `resp.Truncated`, approve unparseable responses, ignore rejected claims in `InspectCold`, and skip `redact.Value` on outbound snapshots.
  - **Acceptance Criteria:**
    1. Default both verifiers to `"reject"` (fail-closed) and reject whenever `resp.Failed`, `resp.Truncated`, `parsed == nil`, or `parsed["verdict"]` is not an explicitly recognized enum value.
    2. In `InspectCold`, force `Verdict = "reject"` whenever any claim in `result.Claims` has `Status != "confirmed"`.
    3. Pass `coldReq.Snapshot` and `verifyReq.Snapshot` through `redact.Value` and use `r.host.CallContext(c.ID)` in `ReviseAfterVerifier`.
    4. Add unit tests covering failed, truncated, malformed-JSON, unknown-verdict, and rejected-claim responses for both verifiers.

---

### Gap 5 — [HIGH] Fresh-context critic never calls an LLM in production (static boilerplate + broken substring check) and `GateCriticForTool` caches approval without tool arguments

- **Severity:** High (Security / Governance Control Defect)
- **Evidence:**
  - `internal/governance/critic.go:78-110`: `runCritic` only checks test fixture `s.Host.CriticFixture()`; when nil (always in production), it calls `defaultCriticObjections`, which never invokes any model and always returns static boilerplate: `"Evidence <ref> should be checked before this action proceeds."`.
  - `internal/governance/critic.go:223-236`: `verifyFact` tests `strings.Contains(blob, claim) || strings.Contains(claim, strings.ToLower(fmt.Sprint(item.Value)))`. Because `claim` is the static boilerplate string, `supported` is randomly `true` (blocking all autonomous actions) when `item.Value` happens to be a short substring like `"1"`, `"a"`, `"e"`, or `""`, and `false` (unconditionally allowing all costly/destructive actions!) for ordinary values like `"42.5"` or `"store_104"`.
  - `internal/governance/critic.go:419-435, 463-466`: `GateCriticForTool` short-circuits via `s.latestApprovedCritic(c.ID, "", toolName)`, which checks **only** `(caseID, toolName)` and returns `row.Approved || row.Decision == model.CriticDecisionAllow`. Once any call to `toolName` on a case is allowed or approved (e.g., a small/benign call), every subsequent call to `toolName` on that case with completely different arguments (e.g., a $100,000 refund or deleting another target) bypasses the critic completely.
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for `defaultCriticObjections`, `runCritic`, `latestApprovedCritic`, or `GateCriticForTool`.
- **Proposed Title:** `Replace stubbed defaultCriticObjections with real isolated-context LLM critic and bind tool critic approvals to canonical argument hashes`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `internal/governance/critic.go` never invokes a live model when `CriticFixture` is unset, instead running a broken substring check against hardcoded boilerplate that silently allows most destructive/costly actions and arbitrarily blocks others. In addition, `latestApprovedCritic` caches approvals by `(caseID, toolName)` without hashing arguments, letting a single allowed call exempt later calls with arbitrary parameters.
  - **Acceptance Criteria:**
    1. When a live provider is available and no test fixture is set, `runCritic` must invoke an isolated-context LLM call (e.g., `RoleJudge`/`RoleVerifier` with only `CriticContext`, no planner conversation) returning structured objections, failing closed on error/truncation.
    2. Fix `verifyFact` so it validates cited evidence accurately rather than matching `strings.Contains(boilerplate, value)`.
    3. Include a canonical hash of tool arguments (and action target/content) in `CriticReview` and `latestApprovedCritic`, and do not treat a prior `CriticDecisionAllow` on different arguments as blanket approval for subsequent calls.
    4. Add regression tests proving (a) a live critic is called when no fixture is set, and (b) approving/allowing `toolName` with args A does not bypass `GateCriticForTool` for args B.

---

### Gap 6 — [HIGH] Tool secret-scan `flag` mode leaks unredacted `args` to external tools, and `else if` lets secret patterns bypass prompt-injection guardrails

- **Severity:** High (Security / Secret Exfiltration & Prompt-Injection Bypass)
- **Evidence:**
  - `internal/runtime/tools.go:705-720`: When `ScanToolSecrets(d, call.Function.Name, args)` returns `len(findings) > 0` with `scanErr == nil` (i.e., `SecretPolicy == "flag"` or unset when trust ladder is inactive), lines 716-718 assign `trace.Arguments = mapped` (redacted), **but never overwrite `args`**. Lines 878 and 894 then pass the **unredacted `args`** directly to `CallAddonHTTPTool` and `tool.Client.CallTool`.
  - `internal/runtime/tools.go:646-658`: In `ExecuteToolCall`'s `defer`:
    ```go
    if findings, redacted, scanErr := r.host.ScanToolSecrets(...); len(findings) > 0 {
        trace.Result = redacted
        ...
    } else if guarded, verdict := r.ApplyToolResultGuardrail(...); verdict.Triggered {
        trace.Result = guarded
        ...
    }
    ```
    Because `ApplyToolResultGuardrail` is in an `else if` branch, any tool response that contains a secret-like token (e.g., an attacker-planted dummy `sk-...` string) when `SecretPolicy != "block"` **completely skips prompt-injection detection, redaction, and blocking**.
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for either the `trace.Arguments` vs `args` leak or the `else if` guardrail bypass in `ExecuteToolCall`.
- **Proposed Title:** `Redact outbound tool args before dispatch and always run ApplyToolResultGuardrail after secret scanning`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** In `internal/runtime/tools.go:715-720`, secret findings under `flag` policy redact `trace.Arguments` but still forward unredacted `args` to external HTTP/MCP tools. In `tools.go:646-658`, placing `ApplyToolResultGuardrail` in an `else if` after `ScanToolSecrets` allows any tool output containing a dummy secret pattern to bypass prompt-injection redaction/blocking.
  - **Acceptance Criteria:**
    1. Overwrite `args = mapped` (not only `trace.Arguments`) whenever `ScanToolSecrets` detects secrets in tool arguments and redacts them.
    2. Run `ApplyToolResultGuardrail` unconditionally on the (redacted) `trace.Result` whenever `!trace.IsError` (i.e., remove the `else` coupling to `len(findings) > 0`).
    3. Add regression tests asserting (a) external tools receive redacted args when a secret is flagged, and (b) a tool output containing both a secret pattern and a prompt injection is both secret-redacted and injection-guarded.

---

### Gap 7 — [HIGH] `codemode.fromStarlark` stack-overflows the Go process on cyclic lists/dicts; `evalJSONBatch` ignores timeout & memory limits; `prepareStarlark` breaks helper `def` functions

- **Severity:** High (Security / Unrecoverable Process DoS & Sandbox Correctness)
- **Evidence:**
  - `internal/codemode/interp.go:441-482`: `fromStarlark` recursively traverses `*starlark.List` and `*starlark.Dict` with **no visited-pointer cycle detection or depth limit**. Because Starlark lists and dicts are mutable, a 3-line script (`a = []; a.append(a); result = a`, or passing cyclic `rawArgs` to `call()`) causes infinite recursion in `fromStarlark`, crashing the entire Go server process with an unrecoverable `runtime: goroutine stack exceeds 1000000000-byte limit` fatal error (cannot be caught by `recover()`). Same crash is reachable via `stats.group_by` at `internal/codemode/stats.go:462`.
  - `internal/codemode/interp.go:61-63, 122-176`: `EvalLimits` routes any script starting with `{` or `[` to `evalJSONBatch`, which ignores `ctx` (no timeout/cancellation check between tool calls) and ignores `limits.MemoryMB` (never calls `state.account`). It also rejects valid Starlark list/dict expressions like `[x for x in range(10)]`.
  - `internal/codemode/interp.go:265-297`: `prepareStarlark` checks `strings.HasPrefix(strings.TrimSpace(line), "return ")` on **indented** lines too, so any script defining a helper function (`def f(x): return x + 1\nresult = f(2)`) gets wrapped in `def __codemode():` with no top-level `return`, causing `__result__` to become `None` and silently discarding `result`.
- **Why it isn't covered:** Prior review (`agent-factory-goal-review-3rd-pass:36`) covered only `guardStarlarkAlloc`'s static-literal `*` bypass. There are 0 hits across `/workspace/reviews/*.md` for `fromStarlark` cycle crashes, `evalJSONBatch` limit bypasses, or `prepareStarlark` helper-function corruption.
- **Proposed Title:** `Prevent cyclic Starlark stack-overflow crashes in fromStarlark, enforce limits in evalJSONBatch, and fix prepareStarlark helper returns`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `fromStarlark` (`internal/codemode/interp.go:441-482`) lacks cycle/depth tracking, allowing a 3-line cyclic Starlark container to crash the Go process with an unrecoverable stack overflow. `evalJSONBatch` (`L122-176`) bypasses `ctx` cancellation and `limits.MemoryMB`, and `prepareStarlark` (`L265-297`) misclassifies indented `return` statements inside `def` blocks as top-level returns.
  - **Acceptance Criteria:**
    1. Add cycle detection (tracking active container pointers) and a max nesting depth to `fromStarlark` (returning an error rather than recursing infinitely), and reject cyclic/container keys in `stats.group_by`.
    2. Enforce `ctx.Err()` and `limits.MemoryMB` accounting inside `evalJSONBatch` (or remove the `{`/`[` prefix heuristic when the input is valid Starlark).
    3. Only treat top-level (zero-indentation) `return` statements as script-level returns in `prepareStarlark`.
    4. Add regression tests for cyclic list/dict scripts, `evalJSONBatch` timeout/memory caps, and Starlark scripts with helper `def ... return` functions.

---

### Gap 8 — [HIGH] `internal/source/sql.go` keyset pagination has SQL injection in `keysetPredicate`, breaks on `DESC` ordering, and breaks page 2+ on parameterless PostgreSQL queries

- **Severity:** High (Security / SQL Injection & Data-Source Correctness)
- **Evidence:**
  - `internal/source/sql.go:411-425` (`keysetPredicate`) & `323-336` (`wrapSQLPage`): While `joinIdents` (`L427-437`) validates `OrderBy`/`keys` via `safeSQLOrder`, `keysetPredicate` interpolates `keys[j]` and `keys[i]` **verbatim into `WHERE` without calling `safeSQLIdent`**, allowing SQL injection if any unsafe `CursorKeys`/`OrderBy` value is supplied.
  - `internal/source/sql.go:404-425, 439-449, 468-475`: `safeSQLOrder` explicitly permits `"col DESC"`, and `cursorKeys` falls back to `opt.OrderBy`. When `OrderBy` is `["created_at DESC"]`, `keysetPredicate` emits **invalid SQL** (`WHERE (created_at DESC > ?)`), uses the wrong comparison operator (`>` instead of `<` for `DESC`), and `encodeSQLCursor` looks up `row["created_at DESC"]` (always `nil`).
  - `internal/source/sql.go:341-343`: `if strings.Contains(inner, "$1") { wrapped = rewriteQuestionPlaceholders(...) }`. For any PostgreSQL (`pgx`) query with **no parameters in `inner`** (e.g., `SELECT id, sku, qty FROM store_inventory`), `strings.Contains(inner, "$1")` is false, so page 2's `WHERE (id > ?)` is never rewritten to `$1` and **fails with a PostgreSQL syntax error**.
- **Why it isn't covered:** Prior review (`agent-factory-goal-review-3rd-pass:35`) covered only `ReadOnlySQL`/`stripSQLComments` string-literal lexing. There are 0 hits across `/workspace/reviews/*.md` for `keysetPredicate`, `wrapSQLPage`, or `rewriteQuestionPlaceholders`.
- **Proposed Title:** `Fix SQL keyset pagination in internal/source/sql.go: validate identifiers, support DESC direction, and rewrite Postgres placeholders for parameterless queries`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `keysetPredicate` (`internal/source/sql.go:411-425`) interpolates cursor column names into `WHERE` without `safeSQLIdent`, emits invalid SQL and wrong comparison direction on `DESC` order keys, and `wrapSQLPage` (`L341-343`) skips `?` -> `$N` rewriting for PostgreSQL queries without `$1`, breaking page 2+.
  - **Acceptance Criteria:**
    1. Parse each `OrderBy`/`CursorKeys` entry into `(column, dir)`, reject any entry failing `safeSQLIdent(column)`, use `<` for `DESC` and `>` for `ASC` in `keysetPredicate`, and key `encodeSQLCursor` by `column` (not `"column DESC"`).
    2. Detect PostgreSQL dialect from the connection/driver (not `strings.Contains(inner, "$1")`) so keyset `?` placeholders are always rewritten to `$N` on Postgres even when the inner query has zero parameters.
    3. Add unit tests covering unsafe cursor keys (rejected), `DESC` multi-page keyset pagination (correct order, no duplicates/skips), and parameterless Postgres-style `$1` placeholder rewriting.

---

### Gap 9 — [HIGH] `causal.olsEffect` fails to center treatment `x` when `controls` is empty, deflating standard errors by 10x–1000x on non-zero-mean retail series

- **Severity:** High (Analytics Correctness / False-Positive Causal Effects)
- **Evidence:**
  - `internal/causal/causal.go:345-348`:
    ```go
    func residualize(y []float64, controls [][]float64) []float64 {
        if len(controls) == 0 {
            return append([]float64{}, y...)
        }
    ```
  - `internal/causal/causal.go:361-394` (`olsEffect`): Fits `olsMulti(y, [x, controls...])` **with an intercept** (`row[0] = 1`), then computes `rx := residualize(x, controls)` and `ssx = sum(rx[i]^2)`, `se = math.Sqrt(sigma2 / ssx)`.
  - When `len(controls) == 0`, `residualize(x, nil)` returns **uncentered** `x`, so `ssx = sum(x_i^2)` instead of `sum((x_i - mean(x))^2)`! For any positive retail series (e.g., prices ~$50, inventory ~500, sales ~10,000), `sum(x_i^2)` exceeds `sum((x_i - mean(x))^2)` by 100x–1,000,000x, underestimating `se` by 10x–1,000x and driving `p` to `0.0` on pure noise.
  - `internal/codemode/pattern.go:221-239`: `pattern.estimate_causal_effect` **always** calls `causal.EstimateEffect(parsed, treatment, outcome, nil)` (`controls = nil`), guaranteeing every CodeMode causal effect call hits this bug.
- **Why it isn't covered:** `round5-B-verification-eval.md` (Gap B2) covered multi-testing in `DiscoverGraph`, post-selection lag fishing, single-shuffle placebo, and non-HAC normal z-tests, but **never identified** the uncentered-`ssx` bug in `residualize`/`olsEffect` (0 hits for `olsEffect` or `residualize` across all reviews).
- **Proposed Title:** `Center x in causal.residualize / olsEffect when controls is empty (and accept controls in pattern.estimate_causal_effect)`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** When `len(controls) == 0`, `residualize(x, controls)` (`internal/causal/causal.go:345-348`) returns raw `x` without subtracting `mean(x)`, so `olsEffect` (`L380-394`) computes `ssx = sum(x_i^2)` instead of `sum((x_i - mean(x))^2)`. On non-zero-mean series (virtually all retail metrics), this deflates `se` by orders of magnitude and produces extreme false-positive p-values. `pattern.estimate_causal_effect` (`internal/codemode/pattern.go:234`) always passes `controls = nil`.
  - **Acceptance Criteria:**
    1. When `len(controls) == 0`, `residualize` must return `centered(y)` (subtracting the sample mean, matching the intercept term in `olsMulti`).
    2. Expose optional `controls` in `pattern.estimate_causal_effect`.
    3. Add a regression test verifying that shifting `x` by `+10000` does not change `Estimate`, `se`, or `PValue` in `EstimateEffect(series, treatment, outcome, nil)`.

---

### Gap 10 — [HIGH] `SubscribeBoard` closes channel `ch` while its background goroutine is still sending, causing a `send on closed channel` server crash

- **Severity:** High (Reliability / Concurrency Panic)
- **Evidence:**
  - `internal/runtime/board.go:191-233`: `SubscribeBoard` spawns a goroutine that calls `flush()` on notifications or every 200ms, executing `case ch <- msg:` (`L209`).
  - `internal/runtime/board.go:236-255`: The returned `cancel()` function calls `close(stop)`, acquires `r.boardMu`, removes `ch` from `r.boardSubs`, and **immediately calls `close(ch)` (`L253`) without waiting for the goroutine to exit**.
  - If `cancel()` executes while the goroutine is inside `flush()` (between `L200` and `L213`), `ch <- msg` at `L209` panics with `send on closed channel`, crashing the entire Go process.
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for `SubscribeBoard` or `boardSubs`.
- **Proposed Title:** `Fix send-on-closed-channel panic in runtime.SubscribeBoard by closing ch from the producer goroutine or waiting on goroutine exit`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `SubscribeBoard` (`internal/runtime/board.go:191-255`) closes `ch` inside `cancel()` without synchronizing with the background goroutine that sends on `ch` inside `flush()`, causing a fatal `send on closed channel` panic when a client unsubscribes concurrently with a board poll/notify.
  - **Acceptance Criteria:**
    1. Own `close(ch)` exclusively in the producer goroutine (via `defer close(ch)` when `<-stop` exits) or wait on a `done` channel before closing `ch` in `cancel()`, and also respect `<-stop` inside the `flush` send loop.
    2. Add a concurrent stress test under `go test -race` that rapidly publishes board messages while subscribing and cancelling subscribers, confirming zero panics and zero data races.

---

### Gap 11 — [MEDIUM] Streaming provider client (`stream.go`) never retries HTTP 429/5xx, ignores `req.Patience`, and has no response-body size cap

- **Severity:** Medium (Reliability / Rate-Limit Resilience & Memory Safety)
- **Evidence:**
  - `internal/providers/stream.go:130-149` (`streamWithRetry`): Retries only when `transientReadError(err)` is true (`L142`). HTTP 429 (`ErrRate`) and 5xx (`ErrProvider`) returned by `statusError` (`L187`) do **not** satisfy `transientReadError`, so streaming calls fail immediately on a single 429/502/503 without backoff, never honor `Retry-After`, and never increment `obs.IncProvider429` / `obs.IncProviderError`.
  - `internal/providers/stream.go:176`: `streamOnce` calls `p.client.Do(httpReq)` instead of `p.clientFor(req).Do(httpReq)`, silently ignoring `req.Patience` on long streaming completions.
  - `internal/providers/stream.go:369-399`: `readSSETokens` scans `resp.Body` directly without `io.LimitReader(resp.Body, maxProviderBody)` (unlike `completeOnce` at `providers.go:675`), allowing a runaway or hostile SSE stream to grow `text strings.Builder` unboundedly in memory.
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for `streamWithRetry`, `streamOnce`, or `readSSETokens`.
- **Proposed Title:** `Add 429/5xx backoff retries, req.Patience timeout support, and maxProviderBody cap to providers.Stream`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `internal/providers/stream.go` fails immediately on HTTP 429/5xx without retry or `Retry-After` backoff, ignores `req.Patience`, omits `obs` provider error/429 metrics, and reads SSE bodies without a total byte cap.
  - **Acceptance Criteria:**
    1. Retry retryable HTTP statuses (429, 500, 502, 503, 504) with `backoffDuration` / `Retry-After` in `streamWithRetry` (before any tokens have been emitted to `onToken`), and record `obs.IncProvider429` / `obs.IncProviderError`.
    2. Use `p.clientFor(req).Do(httpReq)` in `streamOnce`.
    3. Wrap `resp.Body` with `io.LimitReader(resp.Body, maxProviderBody)` (or enforce a total byte cap in `readSSETokens`).
    4. Add unit tests verifying 429 retry with `Retry-After`, `req.Patience` application, and rejection of oversized SSE streams.

---

### Gap 12 — [MEDIUM] Unbounded in-memory maps in `source.ttlCache` and `runtime.claims`, plus trust-ladder `"not-yet"` normalization gap and overly broad `GrantStanding` check

- **Severity:** Medium (Continuous-Operation Scalability & Governance Correctness)
- **Evidence:**
  - `internal/source/cache.go:38-45` & `internal/source/http.go:123-125`: `cacheKey` includes `req.CaseID`, so every case inserts a unique key into `ttlCache.items`. `ttlCache.put` never evicts expired entries and enforces no max entry count, causing unbounded memory growth over continuous operation.
  - `internal/runtime/context.go:19, 91-111`: `NoteClaim` inserts `claims[caseID]` into a process-global map, and `ObserveProposal` only deletes it when a proposal is created; any case that fails, pauses, or dead-letters before proposing leaks in `claims` forever.
  - `internal/governance/trust.go:73-78`: `declaredToolTier` checks `cfg.Tools[name]` against `ToolTierAllowed`, `ToolTierNotYet`, `ToolTierNever`, omitting the `"not-yet"` hyphenated alias that `normalizeTrustLadder` (`L23-25`) accepts for `DefaultTier`. A domain configuring `tools: { send_email: "not-yet" }` silently falls through to `DefaultTier` (`"allowed"`).
  - `internal/governance/standing.go:43-45`: `GrantStanding` checks `if !hasAuthority(person, d, action) && !hasAuthority(person, d, "decide")`, allowing any actor with basic `"decide"` authority to grant standing permissions for arbitrary actions (including `"*"`) that they do not hold authority for, contradicting its own error message (`"granted only by a person who holds that authority"`).
- **Why it isn't covered:** 0 hits across `/workspace/reviews/*.md` for `ttlCache`, `NoteClaim`, `declaredToolTier`, or `GrantStanding`.
- **Proposed Title:** `Bound source.ttlCache and runtime.claims memory, normalize per-tool "not-yet" tier, and tighten GrantStanding authority check`
- **Proposed Body & Acceptance Criteria:**
  - **Problem:** `source.ttlCache` and `runtime.claims` grow unboundedly in long-running servers; `declaredToolTier` silently ignores hyphenated `"not-yet"` in `cfg.Tools`; and `GrantStanding` lets `"decide"`-only actors grant standing permission for actions they lack authority to perform.
  - **Acceptance Criteria:**
    1. Cap `source.ttlCache` size and sweep expired entries on `put`; bound/evict stale `runtime.claims` entries (and clear on work completion/failure in `worker.Pool`).
    2. Normalize `"not-yet"` -> `model.ToolTierNotYet` (and case-insensitive tool name lookup) in `declaredToolTier`.
    3. Require `hasAuthority(person, d, action)` (or owner/policy authority for `action == "*"`) in `GrantStanding`.
    4. Add unit tests for cache eviction/bounds, `"not-yet"` per-tool tier enforcement, and `GrantStanding` refusal for unauthorized actions.

---

## Deduplication Notes (Already Covered — Excluded Above)

The following issues were also observed independently during our line-by-line pass and confirmed to be **already covered** by prior reviews (excluded from the 12 new gaps above):
- `internal/worker/pool.go:84-89` (`CaseTraceContext` overwriting `jobCtx` and severing `cancelJob`): covered by `round5-C-security-scale.md:21`.
- `internal/codemode/guard.go:32-65` (`guardStarlarkAlloc` static-literal `*` bypass): covered by `agent-factory-goal-review-3rd-pass-2027-01-01.md:36`.
- `internal/causal/causal.go:90-131` (`DiscoverGraph` unadjusted multiple testing & omitting target lags): covered by `round5-B-verification-eval.md:42-53`.
- `internal/source/sql.go:50-96` (`ReadOnlySQL` / `stripSQLComments` string-literal lexing): covered by `agent-factory-goal-review-3rd-pass-2027-01-01.md:35`.
