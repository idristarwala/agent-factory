# Round 9-1 Independent Code Review: `internal/engine`

**Date:** January 1, 2027 (America/Chicago)
**Repository:** `idristarwala/agent-factory` (shallow clone at `/tmp/r9-1`)
**Commit:** `59ef6464d10215dfd0c4a8d7b776a16bf479a1d8` (`origin/main`)
**Slice:** `internal/engine` — all 69 non-test `.go` files read line by line, plus targeted audit of key test files (`tenant_runtime_test.go`, `replication_eval_test.go`, `specialist_swarm_test.go`, etc.).
**Deduplicated against:** All 20 prior review files in `/workspace/reviews/*.md` (Passes 1–3, Rounds 4–8) and Issues #858–#930.

## Verdict

**Material new gaps: YES** (9 new material gaps: 8 High, 1 Medium — none covered by prior rounds or existing issues).

*(Already covered by prior rounds and excluded from new gaps: `Factory.WithTenant` shared maps [#883 / PR #907], `StartScheduler` default-tenant-only execution [#872], `learning_curve.go` toy formula & `futureMutationHolds` [Round 5-B], `pattern_monitor.go` webhook SSRF [Round 5-C], `proveit.go:930` hardcoded N=3 replication [Round 8-4], `mcp_resources.go` OAuth key mismatch [#905], `mcp.go:178` rug-pull [Round 4-C], `streams.go` tenant isolation [#902], `lease.go` fencing token [Round 7].)*

---

## Material New Gaps

### Gap 1 (HIGH — Reliability / Production Outage): `scratchEvalFactory` closes the parent `Factory`'s live declarative data sources on every evaluation

- **Evidence:**
  - `internal/engine/labeled_eval.go:191-193`: `scratchEvalFactory` shallow-copies the live pointer `f.Declaratives[d.ID]` into `scratch.Declaratives[d.ID] = decl`.
  - `internal/engine/labeled_eval.go:143-146`: `cleanup()` calls `scratch.Close()`.
  - `internal/engine/factory.go:461-465`: `Factory.Close()` calls `f.closeDeclaratives()`, which iterates `f.Declaratives` and invokes `item.Close()` on each `*source.Declarative`.
  - Callers: `EvaluateLabeledCases` (`labeled_eval.go:93-97`) and `scoreRules` (`rule_score.go`).
- **Impact:** Every labeled evaluation or rule-scoring run destroys the parent `Factory`'s live SQL/HTTP/MCP declarative source connections for that domain, causing subsequent live `Observe` / case admissions on the domain to fail until the server restarts.
- **Why not covered:** Zero mentions of `scratchEvalFactory` or `closeDeclaratives` in any prior review or issue.
- **Proposed Title:** `Prevent scratchEvalFactory from sharing and closing parent Factory declarative sources`
- **Proposed Body:**
  `scratchEvalFactory` (`internal/engine/labeled_eval.go:191-193`) copies the live `*source.Declarative` pointer from `f.Declaratives[d.ID]` into `scratch.Declaratives[d.ID]`. When `defer cleanup()` calls `scratch.Close()`, `closeDeclaratives()` closes the parent `Factory`'s active declarative source handles.

  **Acceptance Criteria:**
  1. Do not copy owned `*source.Declarative` pointers into `scratch.Declaratives` for `scratch.Close()` to tear down (either omit `scratch.Declaratives` from `Close()` ownership or wrap/clone non-owning source handles for scratch factories).
  2. Add a regression test in `internal/engine` that registers a declarative SQL/custom source on a domain, runs `EvaluateLabeledCases`, and asserts the parent factory's declarative source remains open and functional afterward.

---

### Gap 2 (HIGH — Security / Sandbox Escape & Arbitrary File Write): `EvaluateChallengePack` discards `IsolatedEnv` and loads untrusted packs into the live `Factory`; `PreparePublicSubmission` writes to unconfined `OutDir`

- **Evidence:**
  - `internal/engine/business_value.go:314-320`:
    ```go
    _ = publicbench.IsolatedEnv(os.Environ())
    d, _, loadErr := f.LoadDomain(rec.Path, nil)
    ```
    `IsolatedEnv`'s return value is discarded (`_ =`), and the untrusted external challenge pack is loaded directly into the live production `Factory` via `f.LoadDomain(rec.Path, nil)` (which runs with `fromHTTP = false`, bypassing HTTP untrusted-pack restrictions, allowing stdio MCP commands/targets, writing lockfiles, and mutating live `f.Domains`/`f.People`).
  - `internal/engine/business_value.go:172-196`: `PreparePublicSubmission` uses caller-supplied `in.OutDir` with zero path confinement (`outDir := strings.TrimSpace(in.OutDir)`) and writes files via `publicbench.ExportTSBAD` / `ExportM5` / `ExportTau` directly into that path. (Similarly `learning_curve.go:90-96` creates `req.WorkDir` without confinement.)
- **Impact:** Evaluating an untrusted challenge pack executes with full process environment secrets and mutates live factory state; calling `PreparePublicSubmission` with an arbitrary `out_dir` writes files anywhere the server process has write permissions.
- **Why not covered:** Zero mentions of `EvaluateChallengePack`, `IsolatedEnv`, or `PreparePublicSubmission` / `OutDir` in any prior review or issue.
- **Proposed Title:** `Isolate EvaluateChallengePack in a throwaway Factory without secrets and confine PreparePublicSubmission OutDir`
- **Proposed Body:**
  `EvaluateChallengePack` (`internal/engine/business_value.go:314-320`) computes `publicbench.IsolatedEnv(os.Environ())` and immediately discards it, then loads the untrusted challenge pack into the live `Factory` with `fromHTTP = false`. Separately, `PreparePublicSubmission` (`business_value.go:172-196`) writes export artifacts to caller-supplied `in.OutDir` with no path confinement.

  **Acceptance Criteria:**
  1. Run `EvaluateChallengePack` inside an isolated throwaway `Factory` (temporary DB, offline provider, `fromHTTP = true` / untrusted-pack restrictions enforced, and secret-stripped environment for any subprocesses), never mutating the caller's live `Factory`.
  2. Confine `PreparePublicSubmission`'s `OutDir` (and `RunLearningCurveReplay`'s `WorkDir`) under a dedicated server-controlled base directory (rejecting `..`, symlinks, and absolute paths outside the base dir).
  3. Add unit tests verifying (a) `EvaluateChallengePack` does not pollute the live `Factory`'s domains/people and rejects untrusted stdio MCP/targets, and (b) `PreparePublicSubmission` refuses path-traversal `out_dir` values.

---

### Gap 3 (HIGH — Correctness / Core Discovery & Eval Integrity): Multi-round `discovery_swarm` is dead after Round 1, leaks holdout into iterative steering, under-corrects multiple testing, and breaks hypothesis ledger matching

- **Evidence:**
  - **Dead Round 2+:** `internal/engine/discovery_swarm.go:130, 136` marks every partition `"completed"` during Round 1. On Round 2+, `rankPartitions` (`discovery_swarm.go:540-549`) skips every partition with `p.Status == "completed"`, and partition statuses are never reset between rounds. Consequently, `ranked` is always empty on rounds 2..`maxRounds`; `followSlice` narrowed from Round 1 is never searched, critic `widen_search` never runs, `roundFindings`/`merged` are empty, and `stall` increments mechanically. (`TestPhase13SwarmFindsPlantedAndRejectsNull` passes only because Round 1 finds the planted pattern and breaks early.)
  - **Holdout leakage into discovery steering:** `internal/engine/discovery_swarm.go:141, 175, 202, 216` evaluates `holdoutMetric := holdoutBestEffect(merged, rawHoldout)` and `confirmSwarmPatterns(..., rawHoldout, snap)` inside every round of the discovery loop to drive arbiter decisions (`keep_lead` vs `widen_search`) and early stopping (`len(confirmed) > 0`).
  - **Multiple-testing undercorrection:** `internal/engine/discovery_swarm.go:330-344` counts total tried hypotheses (`family`), then runs `AdjustPValues` and `EBHFromP` only on `raws` (the current round's winning candidates), ignoring `family`.
  - **Broken hypothesis ledger fingerprint:** `discovery_swarm.go:418` registers hypotheses with measure `first(reqMeasure(req), "value")`, whereas `confirmSwarmPatterns` (`discovery_swarm.go:305`) hardcodes `"value"` in `HypothesisFingerprint`. Whenever `req.Measures` is non-empty, `GetHypothesisByFingerprint` misses and hypothesis records remain stuck in `testing`.
- **Impact:** Multi-round swarm discovery cannot refine or widen searches beyond Round 1, leaks holdout information into the discovery loop, under-corrects p-values across tested hypotheses, and leaves hypothesis ledgers out of sync.
- **Why not covered:** Earlier passes flagged sequential execution (Pass 3), `guard.Commit` (Pass 3), and discarded `findingContext` (Pass 2), but none caught dead Round 2+ partition statuses, holdout-steered early stopping, `family`-ignoring BH/e-BH correction, or the hardcoded `"value"` fingerprint mismatch.
- **Proposed Title:** `Fix dead multi-round loop, holdout steering leakage, multiple-testing family size, and fingerprint mismatch in discovery_swarm`
- **Proposed Body:**
  Fix four correctness and statistical-integrity bugs in `internal/engine/discovery_swarm.go`:
  1. Reset/create round-scoped partition queues between rounds so Round 2+ actually executes `followSlice` and `widen_search` partitions.
  2. Never touch `rawHoldout` inside the iterative discovery loop (use discovery-only metrics/internal CV for arbiter steering and stopping; run `confirmSwarmPatterns` once on `rawHoldout` after discovery completes).
  3. Pass the full tested-hypothesis family size (`family`) into multiple-testing adjustment (BH / e-BH) rather than adjusting only the winning candidates.
  4. Use the same `first(reqMeasure(req), "value")` measure key in `confirmSwarmPatterns` (`L305`) as in `RegisterHypothesis` (`L418`).

  **Acceptance Criteria:**
  1. A multi-round swarm test with a pattern requiring Round 2 follow-up or `widen_search` executes Round 2 partitions and finds it.
  2. No holdout record is read until after the discovery loop exits (asserted via a holdout-access counter/sentinel).
  3. Multiple-testing adjustment accounts for total `family` hypotheses tried across all rounds/partitions.
  4. When `req.Measures` is set (e.g. `["margin"]`), confirmed/rejected hypotheses transition out of `testing` in `ListHypotheses`.

---

### Gap 4 (HIGH — Correctness / Verification Bypass & Data Leakage): `ValidatePattern` silently falls back to unfiltered scores when keys miss `confirmIDs` (exploitable via untrusted `SubmitFinding`), and `applyFilters` ignores `timeRange`

- **Evidence:**
  - `internal/engine/discovery.go:1017-1020`:
    ```go
    if len(filteredBase) == 0 && len(baseline) > 0 {
        filteredBase, filteredCand = baseline, candidate
    }
    ```
    When caller-supplied `baseline`/`candidate` keys do not overlap `confirmIDs`, `ValidatePattern` silently scores the unfiltered maps while still recording `confirm_ids` and `partition` in the audit trail.
  - `internal/engine/findings.go:109`: `SubmitFinding` passes untrusted caller-supplied `in.Baseline` and `in.Candidate` directly into `ValidatePattern`, enabling an external submitter to bypass holdout filtering by supplying fabricated scores under arbitrary keys.
  - `internal/engine/discovery.go:568-586`: `applyFilters` checks `len(timeRange) == 0` in the early return and then never filters records by `timeRange` at all; investigations specifying `time_range` silently include out-of-range (including post-cutoff/future) rows.
  - Also unsynchronized reads of `f.Families` without `f.mu.RLock()` at `internal/engine/discovery.go:1011, 1329, 1336`.
- **Impact:** Holdout enforcement in `ValidatePattern` / `SubmitFinding` can be bypassed with mismatched keys, and `time_range` filters on investigations silently leak out-of-window/future records.
- **Why not covered:** Zero mentions of `ValidatePattern`'s `filteredBase` fallback or `applyFilters` ignoring `timeRange` in any prior review or issue.
- **Proposed Title:** `Fail closed on non-holdout keys in ValidatePattern and enforce timeRange in applyFilters`
- **Proposed Body:**
  1. In `ValidatePattern` (`internal/engine/discovery.go:1017-1020`), when a holdout split exists (`len(confirmIDs) > 0`) and `len(filteredBase) == 0`, refuse or fail validation closed instead of falling back to unfiltered `baseline`/`candidate`.
  2. In `applyFilters` (`internal/engine/discovery.go:568-586`), enforce `timeRange` (`start`/`from`, `end`/`to`) against record timestamp fields, failing closed on unparseable bounds.
  3. Guard all `f.Families` reads in `discovery.go:1011, 1329, 1336` with `f.mu.RLock()`.

  **Acceptance Criteria:**
  1. `ValidatePattern` and `SubmitFinding` reject or return `verdict="failed"` when provided keys do not match `confirmIDs`.
  2. `applyFilters` excludes records outside `timeRange` (verified by unit tests with pre-start and post-end timestamps).
  3. `go test -race ./internal/engine/...` passes under concurrent `ValidatePattern` and governance updates.

---

### Gap 5 (HIGH — Security / AuthZ & Cross-Domain Isolation): Missing authority checks on `DeletePersonal` and `ReviewWikiPage`, fail-open `ExportRecord` clearance, and cross-domain read/write via agent `handleWikiTool` & `readMemoryFile`

- **Evidence:**
  - `internal/engine/authority.go:157-160`: `DeletePersonal(id, actorID)` only checks that `f.person(actorID)` exists, never checking `owner`/`policy`/`delete` authority — any low-privilege actor can delete personal records.
  - `internal/engine/authority.go:206-214`: `ExportRecord(clearance)` iterates `[public, internal, private, secret]` adding each to `allowed` until `s == clearance`. An empty or unrecognized `clearance` never breaks, failing open to maximum clearance (`public`, `internal`, `private`).
  - `internal/engine/wiki.go:311-335`: `ReviewWikiPage(actorID, id, verdict)` performs zero actor lookup or authority verification; any caller (even unknown or low-privilege) can publish `human_governed` wiki pages.
  - `internal/engine/wiki_tools.go:115-118`: `handleWikiTool` only sets `args["domain_id"] = d.ID` when `args["domain_id"]` is empty. An agent executing in Domain A can pass `domain_id: "domain-B"` to read, list, answer, or ingest/write wiki sources and pages in Domain B. Moreover, `get_wiki_source`, `get_wiki_page`, and `lint_wiki_page` never check `DomainID == d.ID`.
  - `internal/engine/memory_tools.go:461-482`: `readMemoryFile` serves `/memories/wiki/...` and `/memories/sources/...` via `GetWikiPage`/`GetWikiSource` without verifying `page.DomainID == d.ID` or `src.DomainID == d.ID`.
- **Impact:** Low-privilege users can delete personal data or approve governed wiki pages; unrecognized clearance values export private records; prompt-injected or curious agents in one domain can read and poison another domain's wiki and sources.
- **Why not covered:** Zero mentions of `DeletePersonal`, `ExportRecord`, `ReviewWikiPage`, `handleWikiTool`, or `readMemoryFile` cross-domain access in any prior review or issue.
- **Proposed Title:** `Enforce authority checks on DeletePersonal/ReviewWikiPage, fail-closed ExportRecord clearance, and domain-scope agent wiki/memory tools`
- **Proposed Body:**
  Fix five authorization and domain-isolation gaps in `internal/engine`:
  1. Require `owner` or `policy` authority in `DeletePersonal` (`authority.go:157-160`) and `ReviewWikiPage` (`wiki.go:311-335`).
  2. In `ExportRecord` (`authority.go:206-214`), validate `clearance` against known `model.Sensitivity` values and fail closed (return empty) on unknown/empty clearance.
  3. In `handleWikiTool` (`wiki_tools.go:106-120`), unconditionally pin `args["domain_id"] = d.ID` (or reject mismatches) and verify fetched `WikiPage.DomainID == d.ID` / `WikiSource.DomainID == d.ID` for ID-based lookups.
  4. In `readMemoryFile` (`memory_tools.go:461-482`), verify `DomainID == d.ID` before returning wiki pages or sources.

  **Acceptance Criteria:**
  1. Unit tests verify non-policy/non-owner actors are refused by `DeletePersonal` and `ReviewWikiPage`.
  2. `ExportRecord("")` and `ExportRecord("invalid")` return zero records.
  3. Unit tests verify an agent in Domain A calling `handleWikiTool` or `readMemoryFile` cannot read or write Domain B's wiki pages or sources.

---

### Gap 6 (HIGH — Security / Governance Bypass & Future Leakage): Operator memory quarantine is silently undone by `syncSettledMemory` -> `upsertMemory`, and anti-precedent retrieval leaks future & quarantined cases

- **Evidence:**
  - `internal/engine/memory.go:654-677` & `internal/engine/memory_tools.go:508-557`: `upsertMemory` overwrites existing memory records without preserving `existing.Quarantined`, `existing.QuarantineReason`, or `existing.Archived`. Because `syncSettledMemory` runs automatically on `retrieveDecisionMemory`, `ListDomainMemories`, `handleMemoryTool`, and `RunMemoryCurator`, any operator-quarantined lesson or precedent is immediately un-quarantined on the very next read or decision.
  - `internal/engine/memory.go:281-309`: The anti-precedent loop in `retrieveDecisionMemory` omits both `f.memoryVisibleAsOf(ctx, c.ID)` (leaking future cases into point-in-time backtests) and `f.memoryCaseQuarantined(c.ID)` (re-injecting quarantined cases as anti-precedents).
- **Impact:** Operators cannot actually quarantine poisoned settled memories (lessons or precedents), and point-in-time backtests suffer future leakage through anti-precedents.
- **Why not covered:** Zero mentions of `upsertMemory`, `syncSettledMemory`, or the anti-precedent `memoryVisibleAsOf`/`memoryCaseQuarantined` omission in any prior review or issue.
- **Proposed Title:** `Preserve quarantine/archive flags in upsertMemory and enforce as-of + quarantine filters on anti-precedents`
- **Proposed Body:**
  1. In `upsertMemory` (`internal/engine/memory.go:654-677`), preserve `existing.Quarantined`, `existing.QuarantineReason`, `existing.QuarantinedAt`, `existing.QuarantinedBy`, and `existing.Archived` when syncing settled records so `syncSettledMemory` never un-quarantines operator-quarantined memories.
  2. In `retrieveDecisionMemory` (`internal/engine/memory.go:281-309`), apply `f.memoryVisibleAsOf(ctx, c.ID)` and `!f.memoryCaseQuarantined(c.ID)` to anti-precedents, matching normal precedent retrieval.

  **Acceptance Criteria:**
  1. A test quarantines a synced lesson/precedent memory, invokes `ListDomainMemories` and `retrieveDecisionMemory`, and asserts the memory remains `Quarantined == true` and is excluded from retrieval.
  2. A point-in-time backtest with a future anti-precedent case and a quarantined anti-precedent case asserts neither is returned.

---

### Gap 7 (HIGH — Security / Evaluation Integrity Bypass): `VerifyEvaluatorLock` fails open when lock is missing, `EvaluateReleaseHoldout` fails open on empty `configHash`, and `patternRawP` fabricates `0.5^n` p-values

- **Evidence:**
  - `internal/engine/evaluator_lock.go:102-108`: When `f.Store.GetEvaluatorLockByRun(kind, runID)` returns `nil` (lock deleted or never created), `VerifyEvaluatorLock` calls `f.LockEvaluator(...)` on the current (potentially tampered) files and immediately verifies the new hash against itself, returning `status="verified"` with `nil` error.
  - `internal/engine/proveit.go:820-822`:
    ```go
    if configHash == "" {
        configHash = freeze.ConfigHash
    }
    ```
    Omitting `configHash` silently skips the post-freeze configuration-change check.
  - `internal/engine/proveit.go:321-334`: `patternRawP` sets `k = n = cand.Support` unconditionally, returning `learning.BinomialTail(n, n) = 0.5^n` even when `cand.Effect <= 0`.
- **Impact:** Deleting an evaluator lock or omitting `configHash` turns anti-tampering and release-freeze gates into no-ops; `patternRawP` fabricates extreme statistical significance whenever a candidate lacks a precomputed p-value.
- **Why not covered:** Round 8-4 Gap 4 covered `evaluator.ProtectedPath` relative paths, and Round 8-2 Gap 8 covered `seriesPValue` in `internal/discovery`, but neither covered `VerifyEvaluatorLock`'s missing-lock fail-open, `EvaluateReleaseHoldout`'s empty `configHash` bypass, or `proveit.go:321` `patternRawP`.
- **Proposed Title:** `Fail closed in VerifyEvaluatorLock on missing lock, require configHash in EvaluateReleaseHoldout, and fix patternRawP fallback`
- **Proposed Body:**
  1. In `VerifyEvaluatorLock` (`internal/engine/evaluator_lock.go:102-108`), return a refusal error (`evaluator_lock_missing`) when no prior lock exists instead of creating and self-verifying a new lock.
  2. In `EvaluateReleaseHoldout` (`internal/engine/proveit.go:820-822`), fail closed when `strings.TrimSpace(configHash) == ""`.
  3. In `patternRawP` (`internal/engine/proveit.go:321-334`), stop assuming `k = n = Support`; return `1.0` (fail closed / non-significant) when a candidate has no valid test-derived p-value.

  **Acceptance Criteria:**
  1. Calling `VerifyEvaluatorLock` for a run without an existing lock returns an error.
  2. Calling `EvaluateReleaseHoldout` with `configHash == ""` returns `passed: false`.
  3. `ConfirmDiscovery` refuses or assigns `p = 1.0` when a candidate has `PValue <= 0`.

---

### Gap 8 (HIGH — Correctness / Broken Continuous Operations): `livePatternStats` always reports `PatternHealthy` on real production cases, and `patternReviewFromValidation` drops `LessonID` so pause/withdraw never disables the lesson

- **Evidence:**
  - `internal/engine/pattern_monitor.go:143-189`: `livePatternStats` scans every case in the domain regardless of whether the case matches the pattern's slice, treats any non-nil `truth` as `better++`, and when `better+worse == 0` forces `n = support; better = support` -> `effect = 1.0`, `direction = "holds"`, `PatternHealthy`. Only cases carrying synthetic `Metadata["pattern_support"] = "worse"` (written exclusively by the toy `learning_curve.go`) can ever trigger weakening or expiry.
  - `internal/engine/pattern_ops.go:175, 186, 240-259`: `patternReviewFromValidation` never populates `view.LessonID`, so `ReviewPattern(..., "pause" | "withdraw", ...)` on a pattern backed by a `PatternValidation` skips `pausePatternLesson` / `withdrawPatternLesson`, leaving the lesson active.
- **Impact:** Continuous pattern monitoring cannot detect weakening or reversed patterns in real production data (patterns stay permanently `healthy`), and operators pausing or withdrawing a validation-backed pattern fail to stop its active lesson.
- **Why not covered:** Round 5-C covered SSRF in `postPatternWebhook` (`pattern_monitor.go:225`) and Pass 3 covered human-approval bottlenecks in `ReviewPattern`, but neither caught `livePatternStats`'s hardcoded `better = support` / synthetic `pattern_support` dependency or `patternReviewFromValidation` dropping `LessonID`.
- **Proposed Title:** `Compute real slice-matched outcome stats in livePatternStats and link LessonID in patternReviewFromValidation`
- **Proposed Body:**
  1. Replace `livePatternStats` (`internal/engine/pattern_monitor.go:143-189`) so it filters cases to the pattern's slice, compares actual post-activation outcomes against the pattern's predicted direction/baseline (rather than checking synthetic `Metadata["pattern_support"]` or forcing `better = support`), and returns `unknown` when no outcome-bearing cases exist.
  2. Populate `view.LessonID` in `patternReviewFromValidation` (`internal/engine/pattern_ops.go:240-259`) by looking up the linked lesson for the validation/pattern ID so `pause` and `withdraw` actually pause/close the lesson.

  **Acceptance Criteria:**
  1. A production-style test (without `Metadata["pattern_support"]`) where live outcomes reverse on the pattern's slice transitions the monitor to `weakening` / `expired` and pauses the lesson.
  2. Calling `ReviewPattern` with `"pause"` or `"withdraw"` on a `PatternValidation`-backed pattern pauses/closes its linked `model.Lesson`.

---

### Gap 9 (MEDIUM — Concurrency & Security): Data races on `sess.tools`/`sess.advertised`, fail-open MCP resource allowlist, `restrictEnv=false` in `mcpOAuthClient`, and `WaitGroup` race in `StartScheduler`

- **Evidence:**
  - `internal/engine/sources.go:185, 222` vs `internal/engine/mcp.go:178`: `refreshMCPTools` writes `sess.tools` under `f.mcpMu`, while `domainMCPTools` and `listMCPTools` read `sess.tools` without holding `f.mcpMu` (data race).
  - `internal/engine/mcp_resources.go:151`: `sess.advertised[client]` is read without `f.mcpMu` (data race) AND fails open (`if allowed != nil && !allowed[uri]`): if `ListResources` transiently errored and left `allowed == nil`, any arbitrary URI can be read.
  - `internal/engine/mcp_resources.go:322`: `mcpOAuthClient` passes `restrictEnv = false` even for HTTP-loaded untrusted domains (`!loaded.OperatorLoaded`).
  - `internal/engine/triggers.go:281-314`: `StartScheduler` calls `wg.Add(1)` inside the background goroutine concurrently with `wg.Wait()` on shutdown, which can panic under Go's `sync.WaitGroup` reuse rules.
  - `internal/engine/cron.go:150-164`: `normalizeDOW("5-7")` produces `"5-0"`, which never matches any weekday and spins 527,040 iterations before returning an error.
- **Impact:** Data races under `-race` and concurrent MCP refreshes; transient `ListResources` failure bypasses the MCP resource allowlist; untrusted HTTP domains can read arbitrary server env vars via OAuth MCP config; graceful shutdown can panic in `StartScheduler`; valid Sunday-as-7 cron ranges (`5-7`) fail and burn CPU.
- **Why not covered:** Round 7 #905 covered OAuth client key mismatch in `mcp_resources.go:236, 281` and Round 4-C covered tool rug-pull in `refreshMCPTools`, but none of these concurrency/fail-open/cron bugs were reported.
- **Proposed Title:** `Fix MCP session data races, fail-closed resource allowlist, OAuth restrictEnv, StartScheduler WaitGroup race, and cron 5-7 DOW`
- **Proposed Body:**
  1. Synchronize all reads of `sess.tools` (`sources.go:185, 222`) and `sess.advertised` (`mcp_resources.go:151`) under `f.mcpMu`, and fail closed when `allowed == nil` in `readMCPResource`.
  2. Pass `restrictEnv = !loaded.OperatorLoaded` in `mcpOAuthClient` (`mcp_resources.go:322`).
  3. Avoid calling `wg.Add(1)` concurrently with `wg.Wait()` in `StartScheduler` (`triggers.go:281-314`) by tracking the scheduler loop itself or gating tick spawns with a mutex/channel.
  4. Handle `7` as Sunday in range endpoints (`5-7` -> `5,6,0`) in `internal/engine/cron.go:150-164`.

  **Acceptance Criteria:**
  1. `readMCPResource` refuses reads when `sess.advertised[client] == nil`.
  2. `mcpOAuthClient` enforces `restrictEnv = true` when `!loaded.OperatorLoaded`.
  3. `cron.go` parses `* * * * 5-7` and matches Fri/Sat/Sun without error.
  4. `go test -race ./internal/engine/...` passes under concurrent `refreshMCPTools` + `domainMCPTools` and rapid `StartScheduler` start/stop cycles.
