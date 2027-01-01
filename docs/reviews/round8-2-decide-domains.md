# Round 8-2 Independent Code Review: Decide, Predicate, Observe, Done, Target, Addons, Checks, Domains, Actions & Discovery

**Repo:** `https://github.com/idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1` (`origin/main`, shallow clone in `/tmp/r8-2`)  
**Date:** Friday, Jan 1, 2027 (CST)  
**Packages reviewed line-by-line (all non-test files + test assertion audit):**  
`internal/decide`, `internal/predicate`, `internal/observe`, `internal/done`, `internal/target`, `pkg/target`, `internal/addons`, `internal/checks`, `internal/domains`, `internal/actions`, `internal/discovery`

**Verdict: Material new gaps: YES** (12 net-new material gaps: 9 High, 3 Medium; 0 prior coverage in `/workspace/reviews/*.md` or GitHub issues `#858-#906`).

---

## Deduplication Summary

All findings below were formed independently from reading the code first, then deduplicated against all 17 files in `/workspace/reviews/*.md` and GitHub issues `#858-#906` (including `#883`). Three additional bugs we found were **dropped as already covered**:
- `HoldoutSupportsQuery` (`internal/discovery/agent.go:815-827`) and `holdoutSupportsFound` (`internal/discovery/detect.go:321-330`) `hit.PValue <= DefaultAlpha || hit.Support >= 2` bypass → already covered by Round 4B Gap 1 / `#867` (and PR `#901`).
- `executeDiscoverySQLSchema` (`internal/discovery/agent.go:576-605`) single flat `TEXT` table → already covered by `#858` / `#861`.
- `pkg/target/mcp.go:59` hardcoded `Egress: egress.Policy{AllowPrivate: true}` → already covered by Round 5D / `#884`.

Note: `internal/addons` and `internal/target` were clean. Round 7 listed `internal/checks (injection.go)`, `internal/decide`, `internal/predicate`, `internal/observe`, and `internal/done` as inspected with no findings; re-reading them line-by-line uncovered multiple High-severity security and correctness bugs below.

---

## Material New Gaps

### Gap 1 (HIGH — Security / Secret Leakage): Secret evidence values are exposed to predicates and leaked into `CheckResult.Detail`

- **Evidence:**
  - `internal/decide/answers.go:234-255` (`checkContext`): builds `predFacts` with `Secret: fact.Sensitivity == model.SensitivitySecret` (so `predicate.lookupEvidence` will refuse to read secrets), **but in the same loop** copies every `EvidencePresent` fact — including `SensitivitySecret` facts — into `evidence[fact.Name] = fact.Value`.
  - `internal/predicate/predicate.go:723-741` (`lookupEvidence`): checks `ctx.Evidence` **before** `ctx.Facts`, so it returns the raw secret value and completely ignores `f.Secret`.
  - `predicate.Evaluate` interpolates matched/mismatched values into `CheckResult.Detail`, which is persisted in the store, returned over API responses, and fed into LLM retry prompts.
- **Why not already covered:** 0 mentions of `SensitivitySecret`, `checkContext`, or `lookupEvidence` in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Do not copy secret evidence into CheckContext.Evidence so predicates and check details cannot leak secrets`
- **Proposed Issue Body:**
  > In `internal/decide/answers.go:234-255`, `checkContext` marks `Secret: fact.Sensitivity == model.SensitivitySecret` in `predFacts`, yet still copies all `EvidencePresent` facts (including secrets) into `evidence[fact.Name] = fact.Value`. Because `predicate.lookupEvidence` (`internal/predicate/predicate.go:723-741`) checks `ctx.Evidence` before `ctx.Facts`, secret evidence values are readable by predicates and interpolated into `CheckResult.Detail` (stored, exposed via API, and sent to LLMs on retry).
  >
  > **Acceptance Criteria:**
  > 1. In `checkContext` (`internal/decide/answers.go:234-255`), never copy facts with `fact.Sensitivity == model.SensitivitySecret` into the `evidence` map.
  > 2. In `predicate.lookupEvidence` (`internal/predicate/predicate.go:723-741`), check `ctx.Facts` (and enforce `f.Secret` denial) before falling back to `ctx.Evidence`.
  > 3. Add a unit test in `internal/decide` verifying that a predicate referencing a `SensitivitySecret` evidence fact cannot read its value and that the secret string never appears in `CheckResult.Detail`.

---

### Gap 2 (HIGH — Security / Governance Bypass): Taint-approval gate is dead code in `actions.Execute` and missing in `decide.prepareDecision`; standing permissions also skip check-pass verification

- **Evidence:**
  - `internal/actions/actions.go:242-251`: line 242 (`requireMatchingAcceptedDecision`) already requires `c.DecisionID != ""` and loads `dec` from the store, so `dec.ID` is **always non-empty** (even when `dec.ActorKind == "standing_permission"`). Line 249 `if c.Tainted && d.TaintPolicy.RequireApproval && dec.ID == ""` is therefore **unreachable dead code** and never blocks tainted execution.
  - `internal/decide/check.go:499-526` (`prepareDecision`): when `standingID != ""`, it never checks `c.Tainted && d.TaintPolicy.RequireApproval` (so a standing permission can auto-decide a tainted case without human approval), and it only checks `len(checks) > 0` (`hasCheck`) rather than verifying `check.Finding == model.CheckPassed` (contrast `internal/decide/sets.go:266-274`, which properly checks `Finding == CheckPassed`).
- **Why not already covered:** 0 mentions of `actions.go:249`, `prepareDecision`, or standing-permission taint/check bypass in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Enforce taint human-approval requirement and passing checks for standing-permission decisions and action execution`
- **Proposed Issue Body:**
  > Two compounding governance bugs allow standing permissions to auto-decide and auto-execute tainted cases (and cases with failed checks) without human approval:
  > 1. `internal/actions/actions.go:249-251` checks `if c.Tainted && d.TaintPolicy.RequireApproval && dec.ID == ""`, which is dead code because `requireMatchingAcceptedDecision` (`L242`) already guaranteed `dec.ID != ""` — including for `dec.ActorKind == "standing_permission"`.
  > 2. `internal/decide/check.go:499-526` (`prepareDecision`) for `standingID != ""` neither blocks tainted cases when `d.TaintPolicy.RequireApproval` is true nor verifies that checks actually passed (it only checks `len(checks) > 0`).
  >
  > **Acceptance Criteria:**
  > 1. In `decide.prepareDecision`, refuse standing-permission decisions when `c.Tainted && d.TaintPolicy.RequireApproval`, and require all required checks to have `Finding == model.CheckPassed` (matching `sets.go:266-274`).
  > 2. In `actions.Execute` (`actions.go:249-251`), refuse execution when `c.Tainted && d.TaintPolicy.RequireApproval` unless `dec.ActorKind` is a human approver (not `"standing_permission"` / automated).
  > 3. Add regression tests in `internal/decide` and `internal/actions` covering (a) tainted case + standing permission refused in both `Decide` and `Execute`, and (b) failed check + standing permission refused in `Decide`.

---

### Gap 3 (HIGH — Security / SSRF): `pkg/target/http.go` bypasses egress SSRF protection

- **Evidence:**
  - `pkg/target/http.go:97` (`NewHTTP`) and `pkg/target/http.go:428` (`client()`) construct raw `&http.Client{Timeout: timeout}` using `http.DefaultTransport` and default redirect following instead of `egress.FromEnv().Client(timeout)`.
  - `pkg/target/http.go:464-476` (`validateHTTPURL`) only checks `scheme == "http" || scheme == "https"` and `host != ""`. It performs no DNS/IP validation, no private/loopback/link-local/cloud-metadata blocking, and no redirect-target check.
  - `pkg/target` is wired into `cmd/agent-factory/main.go`, `internal/engine/factory.go`, and `pkg/factory/factory.go`.
- **Why not already covered:** Round 5D / `#884` covered `pkg/target/mcp.go:59`, and `#899` covered pattern-monitor webhooks and MCP OAuth discovery, but neither covers `pkg/target/http.go`.
- **Proposed Issue Title:** `Route pkg/target/http.go through egress SSRF protection and validate redirect targets`
- **Proposed Issue Body:**
  > `pkg/target/http.go` (`L97`, `L428`, `L464-476`) uses a raw `&http.Client{Timeout: timeout}` and only validates that URLs use `http`/`https`. Any HTTP action target (`Send`, `ReadState`, `Lookup`, `Undo`) can reach loopback, RFC1918, or cloud metadata (`169.254.169.254`) endpoints directly or via HTTP redirects.
  >
  > **Acceptance Criteria:**
  > 1. Route `pkg/target/http.go` through `egress.Policy` (defaulting to `egress.FromEnv()` when no custom client is injected) with DNS-resolved IP checks and redirect validation on all outbound calls (`URL`, `StateURL`/`ReadbackURL`, `LookupURL`, `UndoURL`).
  > 2. Validate target URLs against the egress policy at construction (`NewHTTP`) and at dial time.
  > 3. Add unit tests verifying that private/loopback/metadata URLs and 302 redirects to private IPs are blocked under default egress policy.

---

### Gap 4 (HIGH — Security / Prompt-Injection Bypass): Stage-2 injection judge truncates input to `MaxJudgeChars` (4000), allowing trivial padding bypass

- **Evidence:**
  - `internal/checks/injection.go:111-136` (`ApplyGuardrail`): Stage-1 `ScanInjection(text)` scans the entire `text` and detects injection patterns anywhere in the payload. However, lines 121-125 slice `sample := text[:cfg.MaxJudgeChars]` (default 4000 bytes) before passing `sample` to the Stage-2 `judge`.
  - If the judge sees only the benign prefix and returns `active=false`, `ApplyGuardrail` returns the **full, unredacted `text`** (`Output: text`, `Action: "pass"`).
  - Any untrusted tool output, product review, or vendor note padded with >4000 benign characters before an injection completely bypasses the guardrail.
- **Why not already covered:** Round 7 explicitly listed `internal/checks (injection.go)` as reviewed with 0 findings; 0 mentions of `MaxJudgeChars` or truncation bypass in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Fix Stage-2 prompt-injection judge truncation bypass in internal/checks/injection.go`
- **Proposed Issue Body:**
  > In `internal/checks/injection.go:111-136`, `ApplyGuardrail` runs Stage-1 `ScanInjection` over the full `text`, then truncates to `text[:cfg.MaxJudgeChars]` (default 4000) before calling the Stage-2 judge. When an attacker pads >4000 benign characters before an injection, the judge inspects only benign text, returns `active=false`, and `ApplyGuardrail` returns the full unredacted `text`.
  >
  > **Acceptance Criteria:**
  > 1. Build the Stage-2 judge sample around the matched Stage-1 hit spans (including surrounding context windows for every match) rather than blindly taking `text[:MaxJudgeChars]`.
  > 2. If hits exceed what can fit within `MaxJudgeChars`, either judge each window/chunk or fail closed (redact unjudged hit regions) — never pass an unjudged hit through unredacted.
  > 3. Add a regression test in `internal/checks/injection_test.go` with >5000 benign prefix chars followed by an active injection payload, proving the judge sees the injection and the guardrail redacts it.

---

### Gap 5 (HIGH — Security / Broken Feature & Hollow Tests): Triage cascade trusts untrusted item labels (`cheap_label`/`strong_label`) to bypass LLM labeling, ignores `cheap_model`/`strong_model`, and runs unvalidated TEXT-typed SQL

- **Evidence:**
  - **Untrusted self-labeling bypass:** `internal/observe/triage.go:381-384, 426-451` (`fixtureTriageLabel`) runs unconditionally in production before calling the LLM provider. Any incoming item with `"cheap_label": "junk"` or `"cheap_label": "keep"` (or `strong_label` / `triage_labels`) returns that label without invoking the model — letting untrusted input suppress anomalies/fraud as `junk` or flood the review queue as `keep`.
  - **Broken model cascade:** `internal/observe/triage.go:398-411` puts `modelName` (`CheapModel`/`StrongModel`) into `req.Snapshot["model"]`, which **no provider reads** (`internal/providers/providers.go:23-45` `providers.Request` has no `Model` field; grep confirms zero readers of `Snapshot["model"]`). Both cheap and strong stages call the exact same default worker model.
  - **Broken numeric SQL & missing read-only guard:** `internal/observe/triage.go:287-344` (`sqlKeepsItem`) creates every SQLite column as `TEXT` via `fmt.Sprint(value)` (so `WHERE amount > 100` does lexicographic comparison where `"20" > "100"` is true) and executes raw `stage.SQL` without read-only/authorizer protection.
  - **Hollow tests:** `internal/observe/triage_test.go:75-170` (`TestTriageCascadeUsesCheapThenStrong`, `TestTriageBudgetCapStopsCleanly`, `TestTriageSQLFilterAndNoCascadeUnchanged`) inject `"cheap_label"`/`"strong_label"` into test items and therefore pass without ever calling a model or verifying cheap-vs-strong model routing.
- **Why not already covered:** 0 mentions of `fixtureTriageLabel`, `cheap_label`, `strong_label`, `cheap_model`, `strong_model`, or `sqlKeepsItem` in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Remove production fixtureTriageLabel bypass, wire cheap_model/strong_model routing, and harden triage SQL typing/read-only enforcement`
- **Proposed Issue Body:**
  > `internal/observe/triage.go` has three compounding defects masked by fixture-driven tests in `triage_test.go`:
  > 1. `fixtureTriageLabel` (`triage.go:381-384, 426-451`) trusts `cheap_label`/`strong_label`/`triage_labels` fields inside untrusted incoming items in production, bypassing LLM triage completely.
  > 2. `labelTriageItem` (`triage.go:398-411`) places `CheapModel`/`StrongModel` in `Snapshot["model"]`, which no provider reads; both stages invoke the same default model.
  > 3. `sqlKeepsItem` (`triage.go:287-344`) stores all columns as `TEXT` (breaking numeric predicates like `amount > 100`) and executes raw `stage.SQL` without read-only enforcement (`PRAGMA query_only = ON` / authorizer).
  >
  > **Acceptance Criteria:**
  > 1. Remove `fixtureTriageLabel` from production execution (use a mock/scripted provider in tests instead).
  > 2. Add explicit model override support (e.g., `Request.Model` or stage-specific provider routing) and verify cheap vs. strong model selection in providers.
  > 3. Infer numeric (`REAL`/`INTEGER`) vs. `TEXT` column types in `sqlKeepsItem` and enforce SQLite read-only execution (`PRAGMA query_only = ON` + single-statement SELECT check).
  > 4. Rewrite `internal/observe/triage_test.go` to use a recording/scripted provider asserting real model invocations, distinct cheap/strong model routing, numeric SQL filtering (`20 > 100` is false), and that untrusted item `cheap_label`/`strong_label` fields are ignored.

---

### Gap 6 (HIGH — Correctness / Silent Data Corruption): `starlarkReadyRecords` and `parseMaybeFloat` (`fmt.Sscanf("%f")`) corrupt all ISO timestamps and digit-prefixed SKUs/IDs to `0.0`

- **Evidence:**
  - `internal/discovery/detect.go:450-459` (`parseMaybeFloat`) uses `fmt.Sscanf(asString(v), "%f", &f)`, which succeeds (`err == nil`) on any string beginning with a digit: `"2026-01-15T10:00:00Z"` → `2026`, `"1001-RED"` → `1001`, `"2026-9981"` → `2026`.
  - `internal/discovery/detect.go:69-75` (`looksNumeric`) delegates to `parseMaybeFloat`, returning `true` for all ISO timestamps and digit-prefixed SKUs/IDs.
  - `internal/discovery/agent.go:834-848` (`starlarkReadyRecords`) then checks `if looksNumeric(value)` and sets `row[key] = asFloatVal(value)`. Because `asFloatVal` (`internal/discovery/pattern.go:40-51`) uses `strconv.ParseFloat` (which fails on `"2026-01-15T10:00:00Z"`) and discards the error, it **overwrites every ISO timestamp, date, and digit-prefixed SKU/ID with `0.0`**!
  - Downstream impact: time sorting in `internal/discovery/starlark.go:152` (`sorted(items, key=stamp_of)`) breaks completely (all `ts` are `0.0`, every `onset` is `"0.0"`); `InferCategoricalKeys` (`detect.go:421`) excludes digit-prefixed SKUs/stores as "numeric"; and `inferHoldoutMeasure` (`detect.go:361`) can pick a date/ID column as the numeric measure.
- **Why not already covered:** 0 mentions of `starlarkReadyRecords`, `parseMaybeFloat`, or `Sscanf` in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Replace fmt.Sscanf in parseMaybeFloat with strict strconv.ParseFloat to stop starlarkReadyRecords from zeroing timestamps and IDs`
- **Proposed Issue Body:**
  > `parseMaybeFloat` (`internal/discovery/detect.go:450-459`) uses `fmt.Sscanf(asString(v), "%f", &f)`, which accepts prefix-numeric strings such as ISO timestamps (`"2026-01-15T10:00:00Z"`), dates (`"2026-01-15"`), and SKUs (`"1001-RED"`). Consequently, `looksNumeric` returns `true`, and `starlarkReadyRecords` (`internal/discovery/agent.go:834-848`) replaces those values with `asFloatVal(value)` — which calls `strconv.ParseFloat`, fails, and silently writes `0.0`. This destroys timestamps and time-ordering in Starlark discovery and misclassifies digit-prefixed IDs as numeric columns.
  >
  > **Acceptance Criteria:**
  > 1. Replace `fmt.Sscanf` in `parseMaybeFloat` with `strconv.ParseFloat(strings.TrimSpace(asString(v)), 64)` and reject `NaN`/`Inf`.
  > 2. Ensure `starlarkReadyRecords` only converts values when strict parsing succeeds (using the parsed `float64` directly rather than calling `asFloatVal` separately).
  > 3. Add unit tests verifying ISO timestamps (`"2026-01-15T10:00:00Z"`), dates (`"2026-01-15"`), and digit-prefixed SKUs (`"1001-RED"`) remain strings in `starlarkReadyRecords`, are kept as categorical keys by `InferCategoricalKeys`, and are never selected by `inferHoldoutMeasure`.

---

### Gap 7 (HIGH — Correctness / Broken Core Discovery Primitive): `discovery.Compare` silently drops dimensions 4..N alphabetically, has dead code breaking boolean/categorical `opt.Outcome`, makes `DetectCompared` dead code, and runs $O(N^2 log N)$ per numeric dim

- **Evidence:**
  - **Dimension truncation:** `internal/discovery/compare.go:137-140`: `if len(dims) > opt.MaxDimensions { dims = dims[:opt.MaxDimensions] }` truncates the alphabetically sorted `dims` slice to 3 elements *before* generating combinations — silently dropping dimensions 4..N (e.g., `region`, `sku`, `store`, `vendor`) from even 1-D search!
  - **Unreachable `opt.Outcome` branch:** `internal/discovery/compare.go:317-387`: line 318 sets `if measure == "" { measure = opt.Outcome }`, so `if measure != ""` (`L321`) always executes and `else if opt.Outcome != ""` (`L374-384`) is **dead code**. Any call with `opt.Outcome` set to a boolean/string outcome (`returned: true/false`, `late: "yes"/"no"`) fails `collectNumeric` (`len(inVals) == 0`) and returns `false`, producing zero findings (`NoPattern: true`).
  - **Dead `DetectCompared`:** `internal/discovery/detect.go:81-91` calls `Compare(recs, Options{MinSupport: 2})` with both `Measure == ""` and `Outcome == ""`, hitting `compare.go:385` `else { return cand, false }` on every slice — `DetectCompared` always returns empty.
  - **Quadratic blowup:** `internal/discovery/compare.go:535-558` (`numericBand`) calls `collectNumeric(records, dim)` and `sort.Float64s(vals)` **on every record** inside `compareCombo`, causing $O(N^2 log N)$ runtime on numeric dimensions.
- **Why not already covered:** 0 mentions of `compare.go`, `DetectCompared`, `MaxDimensions`, or `numericBand` bugs in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Fix discovery.Compare dimension truncation, dead opt.Outcome branch, dead DetectCompared, and O(N^2 log N) numericBand`
- **Proposed Issue Body:**
  > `internal/discovery/compare.go` (and its caller `DetectCompared` in `detect.go:81-91`) has four bugs that cripple slice discovery:
  > 1. `compare.go:137-140` truncates `dims` to `MaxDimensions` (default 3) alphabetically *before* generating combinations, hiding dimensions 4..N (like `sku`, `store`, `vendor`) even from 1-D search.
  > 2. `compare.go:317-387` assigns `measure = opt.Outcome` before `if measure != ""`, making `else if opt.Outcome != ""` (`L374-384`) unreachable dead code and causing boolean/string outcomes to fail `collectNumeric` and return zero candidates.
  > 3. `DetectCompared` (`detect.go:81-91`) passes empty `Measure` and `Outcome`, so `Compare` rejects every slice and returns empty.
  > 4. `numericBand` (`compare.go:535-558`) re-scans and re-sorts all records per row ($O(N^2 log N)$).
  >
  > **Acceptance Criteria:**
  > 1. Use `MaxDimensions` as the maximum *combination arity* (already handled by `maxCombo`), not an alphabetical cutoff on candidate dimensions.
  > 2. Only treat `opt.Outcome` as a numeric measure when its values are numeric; otherwise execute the binary/categorical outcome Fisher test branch (`L374-384`).
  > 3. Pass an inferred measure/outcome in `DetectCompared` (or remove the dead wrapper).
  > 4. Precompute sorted quantile cutpoints once per numeric dimension ($O(N log N)$ total instead of $O(N^2 log N)$).
  > 5. Add regression tests for (a) a planted signal in the 5th alphabetical dimension (`vendor`), (b) boolean/string `opt.Outcome`, (c) `DetectCompared`, and (d) `Compare` performance on 5,000+ rows with numeric dimensions.

---

### Gap 8 (HIGH — Correctness / Fabricated Statistical Significance): `seriesPValue` fabricates $0.5^{	ext{support}}$ p-values and `holdoutSupportsFound` `zero_run` fallback confirms every non-numeric row as zero

- **Evidence:**
  - `internal/discovery/detect.go:286-298` (`seriesPValue`): ignores `n` (`_ = n`) and returns `learning.BinomialTail(support, support)` ($0.5^{	ext{support}}$). For any `mean_shift`, `zero_run`, `threshold_cross`, `cluster_count`, `pelt_*`, or `residual_bias` pattern with 15–20 rows, this fabricates $p < 10^{-5}$ regardless of variance, effect size, or null distribution.
  - `internal/discovery/detect.go:348-355` (`holdoutSupportsFound` `zero_run` fallback): iterates over **every field** of every matching holdout record and tests `asFloatVal(value) == 0`. Because `asFloatVal` (`pattern.go:40-51`) ignores parse errors and returns `0` for any string (`id`, `store`, `ts`, `table`), `zeros == matched` is **always true** whenever a record has any string field — falsely confirming every `zero_run` pattern with $ge 8$ holdout rows!
- **Why not already covered:** 0 mentions of `seriesPValue` or the `zero_run` `asFloatVal == 0` fallback bug in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Replace fabricated BinomialTail(support, support) in seriesPValue and fix zero_run holdout fallback checking string fields`
- **Proposed Issue Body:**
  > Two statistical bugs in `internal/discovery/detect.go` fabricate significance and false holdout confirmations:
  > 1. `seriesPValue` (`detect.go:286-298`) ignores `n` (`_ = n`) and returns `learning.BinomialTail(support, support)` ($0.5^{	ext{support}}$), fabricating tiny p-values for `mean_shift`, `zero_run`, `threshold_cross`, `cluster_count`, `pelt_*`, and `residual_bias` regardless of variance or sample size.
  > 2. `holdoutSupportsFound` (`detect.go:348-355`) checks `asFloatVal(value) == 0` across *every* field of a holdout row; because `asFloatVal` returns `0` for any non-numeric string (`id`, `store`, `ts`), `zeros == matched` is always true and every `zero_run` with $ge 8$ holdout rows is falsely confirmed.
  >
  > **Acceptance Criteria:**
  > 1. Replace `seriesPValue` with an actual statistical test appropriate to the detector (e.g., `levelShiftTest` / Welch t-test for `mean_shift`/`pelt_*`, exact binomial/Poisson rate test against the baseline non-slice rate for `zero_run`/`threshold_cross`).
  > 2. In `holdoutSupportsFound`'s `zero_run` check, inspect only the pattern's `Measure` column using `measureValue(rec, measure)` (never treating missing/string fields as `0`) and require an actual contiguous run of zeros.
  > 3. Add unit tests verifying (a) a noisy series with 20 rows does not get a tiny p-value from `seriesPValue`, and (b) holdout records with non-zero measure values plus string IDs do **not** confirm a `zero_run`.

---

### Gap 9 (HIGH — Security / SQL Read-Only Bypass): `sqlLooksReadOnly` only checks space-padded keywords, trivially bypassed by newlines, tabs, or semicolons

- **Evidence:**
  - `internal/discovery/preflight.go:42-56` (`sqlLooksReadOnly`): checks `strings.Contains(lower, " attach ")`, `" pragma "`, `" insert "`, etc. with leading and trailing ASCII spaces.
  - `internal/discovery/agent.go:576-635` (`executeDiscoverySQLSchema`): relies solely on `sqlLooksReadOnly` before calling `db.Query(query)` on a `modernc.org/sqlite` connection that has no `PRAGMA query_only = ON` and no SQLite authorizer.
  - A model-generated or prompt-injected query using tabs/newlines/semicolons (e.g., `SELECT 1;
ATTACH	DATABASE '/path/to/store.db' AS x; SELECT * FROM x.cases`) passes `sqlLooksReadOnly`.
- **Why not already covered:** 0 mentions of `sqlLooksReadOnly` bypass in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Harden discovery SQL read-only enforcement with PRAGMA query_only, single-statement parsing, and normalized keyword checks`
- **Proposed Issue Body:**
  > `sqlLooksReadOnly` (`internal/discovery/preflight.go:42-56`) only checks for space-padded keywords (`" attach "`, `" pragma "`, etc.), which is trivially bypassed using newlines, tabs, comments, or semicolons, and `executeDiscoverySQLSchema` (`internal/discovery/agent.go:576-635`) executes the query without `PRAGMA query_only = ON` or a SQLite authorizer.
  >
  > **Acceptance Criteria:**
  > 1. Set `PRAGMA query_only = ON;` immediately after loading rows into the in-memory SQLite DB and before running the untrusted query (and forbid `ATTACH`/`DETACH`/`PRAGMA` via SQLite authorizer or strict lexer).
  > 2. Reject multi-statement queries (semicolons outside string literals) and tokenize SQL properly (stripping comments and normalizing whitespace) instead of space-padded substring matching.
  > 3. Add security tests verifying `SELECT 1;
ATTACH	DATABASE ...` and comment-obfuscated DDL/DML/PRAGMA payloads are rejected.

---

### Gap 10 (MEDIUM — Correctness / False Readback & Cross-Tenant State): `pkg/target/http.go` and `pkg/target/mcp.go` self-confirm `Verify()` from local memory when readback URL/tool is unset, and share unbounded state across tenants

- **Evidence:**
  - `pkg/target/http.go:117-131, 270-275` and `pkg/target/mcp.go:101-114, 144-159, 173-180`: when `StateURL`/`ReadbackURL` (HTTP) or `StateTool` (MCP) is empty, `Send`/`SendContext` mutates local in-memory `h.state`/`m.state` with the requested `content`. When `actions.VerifyAction` (`internal/actions/actions.go:634`) later calls `ReadState()`, the target returns that same local `h.state`/`m.state` and reports `State: "matched"` — falsely certifying remote readback verification without ever querying the remote system.
  - Furthermore, `h.state`/`m.state` and `h.applied`/`m.applied` are shared across all tenants (not tenant-scoped) and `applied` grows without bound.
- **Why not already covered:** 0 mentions of `ReadbackURL`/`StateURL`/`StateTool` self-confirming readback or shared `applied` map in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Do not self-confirm Verify() from local target memory when readback endpoint/tool is unconfigured, and bound/isolate target state`
- **Proposed Issue Body:**
  > In `pkg/target/http.go:117-131, 270-275` and `pkg/target/mcp.go:101-114, 144-159, 173-180`, when `StateURL`/`ReadbackURL` or `StateTool` is unconfigured, `Send` writes the requested content into an in-memory map and `ReadState` returns that same map, causing `actions.VerifyAction` to report `State: "matched"` without ever verifying remote state. In addition, `state` and `applied` are shared across tenants and `applied` is unbounded.
  >
  > **Acceptance Criteria:**
  > 1. When `StateURL`/`ReadbackURL` (HTTP) or `StateTool` (MCP) is unset, `ReadState` must return an explicit "readback unsupported/unconfigured" error/status rather than echoing local `state`, so `VerifyAction` does not record a false `matched` verification.
  > 2. Key any in-memory idempotency/state cache by tenant (or remove process-global mutable state) and cap its size with LRU/TTL eviction.
  > 3. Add tests verifying that an HTTP/MCP target without a readback URL/tool does not report `State: "matched"`.

---

### Gap 11 (MEDIUM — Correctness / Governance & Spending Bypass): Pin overwrite guard ignores human field edits, `actionAmount` returns 0 for `json.Number`/currency strings, and `WithdrawAction` refuses `pending_second_approval`

- **Evidence:**
  - `internal/decide/check.go:567` + `internal/decide/pins.go:173-181`: `refusePinOverwrite(c, d, dec.ConfirmedAnswer, prop.Fields, automated)` passes original `prop.Fields` (non-empty on multi-field domains), so `pinConflictsFor` checks the **original proposed fields** instead of the reviewer's corrected `dec.ConfirmedAnswer`. Editing a field to overwrite a pin bypasses the pin guard, and editing a conflicting field to match the pin is falsely refused.
  - `internal/actions/helpers.go:42-61` (`actionAmount`): returns `0` for `json.Number` and currency-prefixed strings (e.g., `"$500"`) and does not reject/abs negative amounts, silently bypassing standing-permission spend limits in `AssertPermission`/`ConsumeStanding`.
  - `internal/actions/actions.go:669` (`WithdrawAction`): only permits withdrawal when state is `ActionProposed || ActionAuthorized`, omitting `ActionPendingSecondApproval` (returning `too_late: true` even though the action has not been sent).
- **Why not already covered:** 0 mentions of `refusePinOverwrite`, `actionAmount`, or `WithdrawAction` in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Fix pin overwrite check on edited multi-field answers, actionAmount parsing for spend limits, and WithdrawAction for pending_second_approval`
- **Proposed Issue Body:**
  > Three governance correctness bugs in `internal/decide` and `internal/actions`:
  > 1. `internal/decide/check.go:567` passes original `prop.Fields` to `refusePinOverwrite`, causing `pinConflictsFor` (`pins.go:173-181`) to ignore reviewer edits in `dec.ConfirmedAnswer`.
  > 2. `internal/actions/helpers.go:42-61` (`actionAmount`) fails to parse `json.Number` and currency strings (e.g. `"$500"`) and accepts negative values, bypassing standing-permission spend caps.
  > 3. `internal/actions/actions.go:669` (`WithdrawAction`) omits `ActionPendingSecondApproval`, falsely returning `too_late: true` before execution.
  >
  > **Acceptance Criteria:**
  > 1. Parse `dec.ConfirmedAnswer` into the effective field map before calling `refusePinOverwrite`.
  > 2. Handle `json.Number`, trimmed currency strings, and absolute/non-negative validation in `actionAmount`.
  > 3. Allow `WithdrawAction` when `act.State == model.ActionPendingSecondApproval`.
  > 4. Add unit tests for all three cases.

---

### Gap 12 (MEDIUM — Correctness / Predicate & Intake Bugs): `predicate.compareFloat` drops `"neq"`, `lookup` leaks whole `ctx.Answer` on missing subfields, `overlap.go` miscomputes UNSAT/disjoint overlap, and `ConfirmIntake` stalls confirmed cases

- **Evidence:**
  - `internal/predicate/predicate.go:546, 618-642`: `compareFloat` has no `"neq"` case, so `diff`/`ratio` with `compare: "neq"` and `tolerance: 0` always evaluates to `false`.
  - `internal/predicate/predicate.go:676-683`: `lookup` for `answer.<missing_field>` matches `ns == "answer"` and falls through to return the entire `ctx.Answer` instead of `(nil, false, false)`.
  - `internal/predicate/overlap.go:242-246`: `if eq[field] == val { return false }` returns false UNSAT when `eq[field]` is unset (`""`) and `neq` checks `""`; `overlap.go:76` (`legacyOverlap`) returns `false` when two scopes filter on different fields (false negative for policy overlap).
  - `internal/observe/intake.go:253-257`: `ConfirmIntake` transitions a pending case to `CaseInProgress` without enqueueing an `advance` work item (unlike investigations at line 273); because `AdmitCase` forced `AutoAdvance = false`, confirmed cases stay permanently stuck.
- **Why not already covered:** 0 mentions in `/workspace/reviews/*.md` or `#858-#906`.
- **Proposed Issue Title:** `Fix predicate compareFloat("neq"), missing answer.<field> lookup, scope overlap edge cases, and ConfirmIntake case stalling`
- **Proposed Issue Body:**
  > Four correctness bugs in `internal/predicate` and `internal/observe`:
  > 1. `predicate.go:618-642` (`compareFloat`) omits `"neq"`, making `diff`/`ratio` with `compare: "neq"` and `tolerance: 0` always `false`.
  > 2. `predicate.go:676-683` (`lookup`) returns the entire `ctx.Answer` when looking up a missing `answer.<field>`.
  > 3. `overlap.go:242-246` treats an absent `eq[field]` as `""` and falsely reports UNSAT for `neq ""`; `overlap.go:76` (`legacyOverlap`) returns `false` when two scopes constrain disjoint fields.
  > 4. `observe/intake.go:253-257` (`ConfirmIntake`) sets `CaseInProgress` without enqueueing an `advance` work item, stalling confirmed cases.
  >
  > **Acceptance Criteria:**
  > 1. Add `case "neq": return left != right` to `compareFloat`.
  > 2. Return `(nil, false, false)` in `lookup` when `rest != ""` and `ctx.AnswerFields` does not contain `rest`.
  > 3. Check `v, ok := eq[field]; ok && v == val` in `overlap.go:242-246`, and return `true` in `legacyOverlap` when two scopes constrain disjoint fields.
  > 4. Enqueue an `advance` work item in `ConfirmIntake` for confirmed cases (matching the investigation path at line 273).
  > 5. Add unit tests for all four fixes.
