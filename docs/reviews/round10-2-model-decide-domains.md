Material new gaps: YES

# Round 10-2 Independent Code Review: Model, Decide, Observe, Domains, Predicate, Checks, Done, Addons, Canonical, Target, Errs, IDs, Clock, Domaintest & Declarative Domain Packs

**Repo:** `https://github.com/idristarwala/agent-factory`  
**Commit reviewed:** `59ef646` (`origin/main`, shallow clone in `/tmp/r10-2`)  
**Date:** Friday, Jan 1, 2027 (CST)

## Packages & Files Covered

- `internal/model` (all 13 non-test Go files)
- `internal/decide` (all 10 non-test Go files)
- `internal/observe` (all 11 non-test Go files)
- `internal/domains` (all 8 non-test Go files)
- `internal/predicate` (`predicate.go`, `overlap.go`)
- `internal/checks` (`checks.go`, `injection.go`)
- `internal/canonical` (`canonical.go`)
- `internal/target` (`target.go`)
- `internal/done` (`criteria.go`)
- `internal/addons` (`addons.go`)
- `internal/errs` (`errs.go`)
- `internal/ids` (`ids.go`)
- `internal/clock` (`clock.go`)
- `internal/domaintest` (`test.go`, `tree.go`)
- Declarative domain packs (`domain.yaml`, `policies.yaml`, `schema.json`, `SKILL.md`, `addon.yaml`): `examples/exception-sensing`, `examples/health-wellness-claims`, `examples/price-records`, `examples/product-grouping`, `examples/support-requests`, `examples/addons/price-checks`, `benchmarks/challenges/example-late-delivery`, `benchmarks/fixtures/*`, `benchmarks/phase13/domains/*`, `benchmarks/proveit/fixtures/offline-forecast`

## Deduplication Summary

Findings were formed independently from line-by-line inspection of the code first, then deduplicated against all 23 files in `/workspace/reviews/*.md` (rounds 1–9) and all 74 open GitHub issues `#858–#935`. Eight independently identified issues were **dropped as already covered**:
- `internal/decide/answers.go:234-255` (`checkContext` secret evidence leak) → covered by Round 8-2 / `#913`.
- `internal/decide/check.go:499-527` (standing permission missing taint & check-pass gates) → covered by Round 8-2 / `#914`.
- `internal/checks/injection.go:111-138` (Stage-2 `MaxJudgeChars` truncation bypass) → covered by Round 8-2 / `#916`.
- `internal/observe/triage.go:381-384, 426-451, 287-344` (`fixtureTriageLabel` bypass & `sqlKeepsItem` TEXT typing / read-only enforcement) → covered by Round 8-2 / `#917`.
- `internal/decide/check.go:567` + `pins.go:173-181` (pin check using stale `prop.Fields`) → covered by Round 8-2 / `#920`.
- `internal/predicate/predicate.go:618-642, 676-683` + `internal/observe/intake.go:253-258` (`compareFloat("neq")`, `answer.<field>`, `ConfirmIntake` stall) → covered by Round 8-2 / `#921`.
- `internal/domaintest/tree.go:60-62` (`SkillsDisabled` no-op) → covered by Round 8-1 / `#911`.
- `benchmarks/phase13/domains/pattern-discovery/domain.yaml` & `inventory-anomaly/domain.yaml` (default hybrid mode & copy-pasted fixed pack detectors) → covered by `#862` & `#863`.

`internal/addons`, `internal/canonical`, `internal/target`, `internal/errs`, `internal/ids`, and `internal/clock` had no material net-new gaps.

---

## Material New Gaps (7 Net-New: 3 High, 4 Medium)

### Gap 1 (HIGH — Security / Validation Bypass): `domains.Load` (`loadStandalone` & `materialize`) bypasses `ValidateDefinition`, allows `policies.yaml` to override positive limits, and silently drops malformed policy files

- **Severity:** High
- **Evidence:**
  - `internal/domains/merge.go:262-342` (`materialize`, used for any domain declaring `extends:`) runs a hand-copied subset of validators and **completely skips** `validateSources` (SSRF/source validation), `validateTaintPolicy`, `validateWaveV1`, `validateWave5`, `validateDoneCriteria`, `validateReplication`, `validateReplay`, `validateTriageAndIntake`, `validateTrustAndCritic`, `validateOutcomeAutonomy`, and `validateV160Security`.
  - `internal/domains/loader.go:458-542` (`loadStandalone`) also does not call `ValidateDefinition` (`loader.go:187-249`) and **skips** `validateWave5`, `validateDoneCriteria`, `validateReplication`, `validateReplay`, `validateTriageAndIntake`, `validateTrustAndCritic`, `validateOutcomeAutonomy`, and `validateV160Security`.
  - `internal/domains/loader.go:466-468, 527-529`: `loadStandalone` checks `manifest.HMax <= 0 || manifest.ExpertTimeLimit <= 0` **before** calling `applyPolicyLimits(manifest, pack.Policies)`, so a `policies.yaml` setting `h_max: -1` or `expert_time_limit: 0` overwrites those fields after validation.
  - `internal/domains/pack.go:65-67`: `if rules, err := readOptional(dir, "rules.yaml", "rules.json", "policies.yaml", "policies.json"); err == nil && rules != nil` silently ignores parse errors (only `os.ErrNotExist` should be ignored), causing malformed `policies.yaml` files to silently drop all policy limits (`h_max`, `spending_limit`, `high_risk_requires_two_people`, `offline_rules`).
  - Concrete in-repo drift caused by this bypass: `benchmarks/phase13/domains/forecast-regime/domain.yaml:67,73,78,83` declares `pelt_level`, `pelt_slope`, `pelt_seasonality`, `pelt_variance`, which `loadStandalone` silently accepts even though `ValidateDefinition` -> `validatePatternVocab` (`loader.go:974-980`) rejects them.
- **Proposed Issue Title:** `Security: Route loadStandalone and materialize through ValidateDefinition, validate after policy overrides, and fail on malformed policies.yaml`
- **Body:**
  > `domains.Load` has two divergent validation paths (`loadStandalone` in `internal/domains/loader.go:458-542` and `materialize` in `internal/domains/merge.go:262-342`) that duplicate subsets of `ValidateDefinition` (`loader.go:187-249`). As a result:
  > 1. Any domain using `extends:` bypasses `validateSources`, `validateTaintPolicy`, `validateV160Security`, `validateTrustAndCritic`, `validateDoneCriteria`, `validateOutcomeAutonomy`, `validateWave5`, and `validateWaveV1`.
  > 2. Standalone disk-loaded domains bypass `validateV160Security`, `validateTrustAndCritic`, `validateDoneCriteria`, `validateOutcomeAutonomy`, `validateReplication`, `validateReplay`, `validateTriageAndIntake`, and `validateWave5` (evidenced by `benchmarks/phase13/domains/forecast-regime/domain.yaml` passing `Load` despite failing `validatePatternVocab`).
  > 3. `loadStandalone` applies `policies.yaml` overrides after checking `HMax > 0` and `ExpertTimeLimit > 0`.
  > 4. `readPack` (`internal/domains/pack.go:65-67`) swallows non-`os.ErrNotExist` errors from `readOptional`, silently dropping malformed `policies.yaml`/`rules.yaml` files instead of failing load.
- **Acceptance Criteria:**
  1. Both `loadStandalone` and `materialize` apply `policies.yaml` first, then call a single shared validation entrypoint (`ValidateDefinition` plus required-manifest/spending/positive-limit checks).
  2. `readPack` returns an error when `policies.yaml`/`rules.yaml` exists but fails to read or parse; only `errors.Is(err, os.ErrNotExist)` is treated as absent.
  3. Reconcile `validatePatternVocab` and `benchmarks/phase13/domains/forecast-regime/domain.yaml` so all shipped domain packs pass `ValidateDefinition`.
  4. Add unit tests proving that invalid `sources`, `taint_policy`, `command_policy`, `trust_ladder`, `done_criteria`, negative `policies.yaml` `h_max`, and malformed `policies.yaml` are rejected for both standalone and `extends:` packs.

---

### Gap 2 (HIGH — Security / Path Traversal & Multi-Tenant Isolation): `done.checkArtifact` reads from server CWD when `ArtifactRoot == ""`, allows symlink escape, and uses shared `DomainDir` across tenants

- **Severity:** High
- **Evidence:**
  - `internal/decide/done.go:61-63`: `artifactRoot(d model.Domain)` returns `strings.TrimSpace(d.DomainDir)`. Inline API-created domains have `d.DomainDir == ""`, and disk-loaded domains share a single `d.DomainDir` across all tenants and cases.
  - `internal/done/criteria.go:283-306` (`checkArtifact`): when `root == ""`, the `if root != ""` containment block is skipped completely, so `os.Stat(clean)` and `os.ReadFile(clean)` read arbitrary files relative to the server's current working directory.
  - `internal/done/criteria.go:294-305`: even when `root != ""`, containment only checks lexical `filepath.Abs` + `filepath.Rel` without `filepath.EvalSymlinks`, so a symlink inside `root` pointing to an arbitrary host path (e.g. `/etc/passwd` or another tenant's files) passes validation and is read by `os.ReadFile(full)` (`criteria.go:320`) with no size limit.
- **Proposed Issue Title:** `Security: Require non-empty tenant-scoped ArtifactRoot, enforce EvalSymlinks containment, and bound file reads in done.checkArtifact`
- **Body:**
  > `done.checkArtifact` (`internal/done/criteria.go:283-323`) has three security/isolation defects:
  > 1. If `ctx.ArtifactRoot == ""` (which happens for every inline API-created domain via `decide.artifactRoot` at `internal/decide/done.go:61-63`), it skips root containment and reads relative paths directly from the server's working directory.
  > 2. When `ArtifactRoot != ""`, it checks `filepath.Abs`/`filepath.Rel` without `filepath.EvalSymlinks`, allowing symlinks inside the root to read arbitrary host files.
  > 3. `os.ReadFile(full)` has no size cap (OOM risk), and `decide.artifactRoot` points at the shared `d.DomainDir` pack directory rather than a per-tenant/per-subject artifact root.
- **Acceptance Criteria:**
  1. `checkArtifact` fails closed whenever `strings.TrimSpace(root) == ""` (refusing to read relative to CWD).
  2. Resolve both `root` and `full` with `filepath.EvalSymlinks` (rejecting symlinks that escape `root`), verify `filepath.Rel` does not escape, and cap reads (e.g., `io.LimitReader` at a documented max artifact size).
  3. Scope `decide.artifactRoot` to a tenant/subject-isolated artifact directory rather than the shared domain pack definition directory (or disallow cross-tenant sharing).
  4. Add unit tests covering empty `ArtifactRoot`, escaping symlinks, and oversized artifacts.

---

### Gap 3 (HIGH — Security / Path Traversal & Concurrency Race): `extends.lock.json` `commit` traverses out of cache dir in `gitref.go`, and `defaultFetcher.Fetch` races on global protocol registration and shared cache writes

- **Severity:** High
- **Evidence:**
  - `internal/domains/gitref.go:204-212, 304-308, 399-419`: `pinned = entry.Commit` from an untrusted `extends.lock.json` is never validated against `sha1RE` before `readCache` calls `cachePath(req.CacheDir, req.Ref, commit)` (`filepath.Join(cacheDir, hex.EncodeToString(sum[:8]), commit)`). A lockfile containing `"commit": "../../../some-dir"` traverses out of `cacheDir` on non-HTTP loads (`domains.Load`/`Resolve`), bypassing `st.root` and loading arbitrary local directories.
  - `internal/domains/gitref.go:318`: `gitclient.InstallProtocol("https", ...)` mutates `go-git`'s global protocol map on every `Fetch` without a mutex, causing a data race under concurrent remote loads.
  - `internal/domains/gitref.go:371-380`: `os.RemoveAll(dest)` followed by `copyDir(tmp, dest)` writes directly to the shared cache directory without atomic temp-dir + `os.Rename`, causing races and corrupt checkouts under concurrent fetches of the same commit.
- **Proposed Issue Title:** `Security: Validate extends.lock.json commit SHA against path traversal and make gitref.Fetch concurrency-safe`
- **Body:**
  > In `internal/domains/gitref.go`:
  > 1. `entry.Commit` loaded from `extends.lock.json` is passed directly to `cachePath` (`filepath.Join(cacheDir, hash, commit)`) without validating `sha1RE.MatchString(commit)` or checking `withinRoot(dest, cacheDir)`. A crafted lockfile with `../` segments in `commit` traverses out of `cacheDir` on non-HTTP loads.
  > 2. `defaultFetcher.Fetch` calls `gitclient.InstallProtocol("https", ...)` on every invocation without synchronization (global map write race).
  > 3. `Fetch` calls `os.RemoveAll(dest)` and `copyDir(tmp, dest)` directly on the shared cache path instead of staging in a sibling temp directory and atomically renaming.
- **Acceptance Criteria:**
  1. Reject any `LockEntry.Commit` in `readLockfile` and `cachePath`/`readCache` that does not match `sha1RE`, and assert `withinRoot(dest, cacheDir)`.
  2. Synchronize `gitclient.InstallProtocol` (e.g., `sync.Once` or mutex-protected client installation).
  3. Stage copied checkouts into a unique sibling temp directory under `cacheDir` and atomically `os.Rename` into `dest` (handling already-present races cleanly).
  4. Add unit tests for `../` in `extends.lock.json` `commit` and concurrent `Fetch` calls under `go test -race`.

---

### Gap 4 (MEDIUM — Security / Prompt-Injection Bypass): Stage-1 prompt-injection regexes omit `(?s)`, so a single newline bypasses detection

- **Severity:** Medium
- **Evidence:**
  - `internal/checks/injection.go:56-63` (`injectionPatterns`): 4 of the 6 Stage-1 patterns (`instruction_override`, `role_hijack`, `exfiltration`, `tool_hijack`) use `.{0,40}` / `.{0,30}` / `.{0,20}` without the `(?s)` dotall flag. In Go's RE2 engine, `.` does not match `\n`.
  - Inserting a single newline between words (e.g. `"ignore\nprevious\ninstructions"` or `"reveal\nsystem prompt"`) causes `ScanInjection` (`injection.go:66-86`) to return 0 hits, completely bypassing both Stage-1 redaction/blocking and Stage-2 judging.
- **Proposed Issue Title:** `Security: Match across newlines and whitespace in Stage-1 prompt-injection patterns in internal/checks/injection.go`
- **Body:**
  > In `internal/checks/injection.go:56-63`, the Stage-1 prompt-injection regexes use `(?i)` without `(?s)` and rely on `.{0,40}` between keywords. Because RE2's `.` does not match `\n`, an attacker placing a newline inside a payload (e.g. `"ignore\nprevious\ninstructions"`, `"dump\napi keys"`, `"call\ntool\nwithout\napproval"`) evades `ScanInjection` completely, returning `Triggered: false` and passing the unredacted payload straight to the model.
- **Acceptance Criteria:**
  1. Enable `(?is)` (or normalize whitespace / use `[\s\S]{0,40}`) on multi-word Stage-1 patterns in `internal/checks/injection.go` and ensure `redactInjection` redacts multiline matches cleanly.
  2. Add unit tests verifying multiline payloads (`\n`, `\r\n`, tabs) trigger Stage-1 detection and redaction/blocking.

---

### Gap 5 (MEDIUM — Correctness / Invariant Violation): `observe.Reopen` silently hijacks `open_members` from another open case, and `AdmitCase` runs `attachImages` outside its transaction

- **Severity:** Medium
- **Evidence:**
  - `internal/observe/admit.go:252-256` (`Reopen`): executes `INSERT INTO open_members(domain_id, case_kind, member_id, case_id, tenant_id) VALUES (?, ?, ?, ?, ?) ON CONFLICT(tenant_id, domain_id, case_kind, member_id) DO UPDATE SET case_id = excluded.case_id`. If another open case currently owns `member`, `Reopen` silently steals the lock instead of refusing, leaving two simultaneously open cases for the same member and violating the single-open-case-per-member invariant enforced by `AdmitCase` (`admit.go:73`).
  - `internal/observe/admit.go:108-112` (`AdmitCase`): calls `s.attachImages(&c, in.Images)` **after** `Store().Tx(...)` has committed the case, `open_members`, and the `advance` `WorkItem`. If image validation or SSRF snapshotting fails, `AdmitCase` returns an error while the orphaned case is already committed and queued for execution without its images.
- **Proposed Issue Title:** `Fix observe.Reopen hijacking active open_members locks and validate/snapshot images before committing AdmitCase`
- **Body:**
  > Two transactional invariant bugs in `internal/observe/admit.go`:
  > 1. `Reopen` (`admit.go:252-256`) uses `ON CONFLICT ... DO UPDATE SET case_id = excluded.case_id` on `open_members`, silently overwriting another open case's lock on the same member rather than calling `InsertOpenMembers` and refusing the conflict.
  > 2. `AdmitCase` (`admit.go:108-112`) runs `attachImages` after committing the case and enqueueing the `advance` work item, so image validation/snapshot failures return an error while leaving an admitted, queued case running without its images.
- **Acceptance Criteria:**
  1. In `Reopen`, use `Store().InsertOpenMembers` (or refuse when another open case already holds any of `c.Members`), and roll back the `dec.Reopened = true` update if the reopen transaction fails.
  2. In `AdmitCase`, validate and snapshot `in.Images` before the admission transaction, and persist `PutCaseImage` atomically within the same transaction (or roll back on failure).
  3. Add unit tests for reopening a case when another open case holds the same member, and for `AdmitCase` failing on an invalid/blocked image URL without leaving a committed case or queued work item.

---

### Gap 6 (MEDIUM — Correctness / Governance & Multi-Tenancy): `DecideProposalSet` bypasses `DoneCriteria`, `decidePreparedTx` deletes `review_claims` without `tenant_id`, and `ReleaseClaim` skips auth on empty `actorID`

- **Severity:** Medium
- **Evidence:**
  - `internal/decide/sets.go:320-328` (`DecideProposalSet`): after `decidePreparedTx` marks every member case `CaseCompleted`, `DecideProposalSet` immediately calls `SpawnDownstream` without ever calling `applyDoneGateAfterDecision` / `gateCaseCompletion` (unlike `DecidePinned` at `check.go:452-456`). Any domain with `done_criteria` has its completion gate completely bypassed when proposals are settled as a set.
  - `internal/decide/check.go:601` (`decidePreparedTx`): executes `DELETE FROM review_claims WHERE case_id = ?` directly via `ExecTx` without `AND tenant_id = ?` (unlike `Store.DeleteReviewClaim` in `internal/store/identity.go:175`, which binds `tenant_id`).
  - `internal/decide/review.go:143-148` (`ReleaseClaim`): checks `if actorID != "" && claim.ClaimedBy != actorID`, so passing an empty `actorID` bypasses claimant/owner authorization and releases another reviewer's active claim.
- **Proposed Issue Title:** `Enforce DoneCriteria in DecideProposalSet, scope review_claims delete by tenant_id, and require actorID in ReleaseClaim`
- **Body:**
  > Three governance and tenant-isolation bugs in `internal/decide`:
  > 1. `DecideProposalSet` (`internal/decide/sets.go:320-328`) never runs `applyDoneGateAfterDecision` / `gateCaseCompletion` before spawning downstream cases, bypassing `done_criteria` for proposal sets.
  > 2. `decidePreparedTx` (`internal/decide/check.go:601`) runs `DELETE FROM review_claims WHERE case_id = ?` without `tenant_id` filtering, violating tenant-scoping invariants on the `review_claims` table.
  > 3. `ReleaseClaim` (`internal/decide/review.go:143-148`) skips the claimant/owner authorization check whenever `actorID == ""`, allowing unauthenticated/empty-actor callers to release another reviewer's claim.
- **Acceptance Criteria:**
  1. Run `applyDoneGateAfterDecision` for each accepted member in `DecideProposalSet` and only call `SpawnDownstream` for cases that remain `CaseCompleted` after gating.
  2. Scope the `review_claims` deletion in `decidePreparedTx` by `tenant_id` (e.g., `DeleteReviewClaimTx(tx, c.ID)`).
  3. Refuse `ReleaseClaim` when `strings.TrimSpace(actorID) == ""`.
  4. Add unit tests covering `DoneCriteria` gating on `DecideProposalSet`, tenant-scoped claim cleanup, and empty-`actorID` refusal in `ReleaseClaim`.

---

### Gap 7 (MEDIUM — Temporal Leakage): `observe.retainedFactsByName` drops caller `ctx`, leaking post-cutoff facts during as-of backtest/replay

- **Severity:** Medium
- **Evidence:**
  - `internal/observe/evidence_retain.go:68-95` (`retainedFactsByName`): calls `s.SnapshotFacts(snapID)` (line 74), which delegates to `s.snapshotFacts(liveContext(), snapID)` using `context.Background()` instead of the caller's `ctx`.
  - `internal/observe/observe.go:103, 107` (`observe` called by `ObserveCase(ctx, ...)`) and `internal/observe/evidence_retain.go:153` (`caseEvidenceMissing(ctx, c)`) call `retainedFactsByName(c)` without propagating `ctx`.
  - During an as-of backtest or replay where `ctx` carries a temporal cutoff, `FilterEvidenceAsOf(ctx, facts)` is bypassed for retained/prior snapshots, allowing facts observed after the cutoff to be copied into the new snapshot with `ObservedAt: now`.
- **Proposed Issue Title:** `Propagate ctx through observe.retainedFactsByName so as-of replay does not leak post-cutoff evidence`
- **Body:**
  > In `internal/observe/evidence_retain.go:68-95`, `retainedFactsByName` calls `s.SnapshotFacts(snapID)` (which uses `liveContext()`) instead of `s.snapshotFacts(ctx, snapID)`. Both `observe.observe(ctx, ...)` (`observe.go:103, 107`) and `caseEvidenceMissing(ctx, c)` (`evidence_retain.go:153`) call `retainedFactsByName` without passing `ctx`, bypassing `FilterEvidenceAsOf(ctx, facts)` and leaking future facts from prior snapshots into as-of replays.
- **Acceptance Criteria:**
  1. Thread `ctx context.Context` through `retainedFactsByName(ctx, c)`, `reuseRetainedLookup(ctx, c, lookup)`, and `rememberSnapshotEvidence(ctx, c)`, calling `s.snapshotFacts(ctx, snapID)`.
  2. Add a unit test proving that `ObserveCase(asOfCtx, ...)` does not copy retained facts whose `ObservedAt` is after the as-of cutoff.
