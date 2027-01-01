# Round 9-2 Independent Fresh-Eyes Review: Steward, Lessons, Learning, Swarm & BizValue

**Commit reviewed:** `59ef6464d10215dfd0c4a8d7b776a16bf479a1d8` (`origin/main` at `/tmp/r9-2`)  
**Slice reviewed (line-by-line):** `internal/steward`, `internal/lessons`, `internal/learning`, `internal/bizvalue`, and swarm/team code (`internal/engine/discovery_swarm.go`, `internal/runtime/{swarm.go,swarm_board.go,team_order.go,team_talk.go,specialists.go}`, `internal/model/swarm.go`, `internal/domains/team_order.go`, `internal/store/swarm.go`, `internal/api/swarms.go`), plus corresponding unit tests.  
**Methodology:** All non-test files in the slice were read line by line and findings were formed independently before reading `/workspace/reviews/*.md` or checking issues `#858–#930`.

## Verdict

**Material new gaps: YES** (12 material new gaps: 2 Critical, 6 High, 4 Medium)

---

## Material New Gaps

### Gap 1 — [CRITICAL] Multi-round swarm discovery is completely dead after Round 1

- **Evidence:**
  - `internal/engine/discovery_swarm.go:92-137`: In Round 1, every partition is claimed, searched, marked `claimed.Status = "completed"` (`L130`), and persisted via `f.Store.CompletePartition(claimed, claimed.FencingToken)` (`L133`).
  - `internal/engine/discovery_swarm.go:540-549` (`rankPartitions`): Skips every partition where `p.Status == "completed"` (`L543-545`). On Round 2+, `rankPartitions(partitions)` returns an empty slice `[]`, so **zero partitions ever run in Round 2..N**.
  - `internal/store/swarm.go:280-284` (`ClaimPartition`): Even if `rankPartitions` did not skip completed partitions, `ClaimPartition` refuses to claim any row with `part.Status == "completed"` (returning `held = false`).
  - Consequence: Follow-up slice narrowing (`followSlice`, `discovery_swarm.go:180-194`) and critic wake-up widening (`followSlice = map[string]any{}`, `L163`) are completely dead code; Round 2+ always produces empty `roundFindings`, `metric == 0`, and `stall++`.
- **Why not already covered:** Prior passes flagged sequential partition execution (`Pass 3`), discarded `findingContext` (`Pass 2`), and `guard.Commit` charging `EstimatedCost` (`#868`), but no review or issue noticed that Round 2+ executes zero partitions because `rankPartitions` and `ClaimPartition` permanently skip partitions completed in Round 1.
- **Proposed Issue Title:** `Fix multi-round swarm discovery partition lifecycle so Round 2+ actually executes follow-up and widened searches`
- **Proposed Issue Body:**
  - **Problem:** `runSwarmInvestigation` marks every partition `completed` in Round 1 (`internal/engine/discovery_swarm.go:130`). On Round 2+, `rankPartitions` (`L543`) skips all `completed` partitions and `Store.ClaimPartition` (`internal/store/swarm.go:280`) refuses to claim `completed` rows. As a result, Rounds 2..N never execute any partition, rendering `followSlice` narrowing and critic-triggered widening dead code.
  - **Acceptance Criteria:**
    1. Scope partition leases and completion state per `(investigation_id, round, partition_key)` (or explicitly reset/create partitions for each new round when follow-up or widening starts).
    2. Preserve crash-resume semantics within a round (skipping partitions already completed in `startRound`) without blocking subsequent rounds.
    3. Add a unit test verifying that a 2+ round swarm investigation executes partitions in Round 2 with the narrowed `followSlice` and, after a critic wake-up, executes Round 3 with the widened slice.

---

### Gap 2 — [CRITICAL] Holdout leakage in swarm discovery (direct search over holdout records + in-loop holdout steering)

- **Evidence:**
  - `internal/engine/discovery_swarm.go:287-291` (`runPartitionSearch`):
    ```go
    if cases, err := f.ListDiscoveryCases(run.DomainID); err == nil && len(cases) > 0 && len(req.Records) == 0 {
        records = casesToDiscoveryRecords(cases)
        records = filterPartitionRecords(records, part)
    }
    ```
    When `len(req.Records) == 0` (the standard domain-cases investigation path), `runPartitionSearch` discards the discovery-only `records` argument (and any `followSlice` filter) and reloads **all** domain cases—including the holdout split.
  - `internal/engine/discovery_swarm.go:566-569` (`filterPartitionRecords`): When `req.PartitionBy` is empty, `part.PartitionKey == "all"`, so `filterPartitionRecords` returns **all records unchanged**, feeding the entire dataset including holdout directly into `RunDiscoverySpecialist`.
  - `internal/engine/discovery_swarm.go:141-178, 202`: Inside the multi-round loop, every round computes `holdoutMetric := holdoutBestEffect(merged, rawHoldout)` (`L141`), evaluates `objectiveCheck` against `holdoutMetric` (`L142`), uses `holdoutMetric >= metric` to steer the arbiter to `"keep_lead"` (`L175`), and runs `confirmSwarmPatterns(..., rawHoldout, ...)` (`L202`). Repeatedly peeking at `rawHoldout` inside the search loop invalidates the holdout guarantee.
- **Why not already covered:** `#867` covers temporal/entity holdout splitting and holdout-bypass flags in `internal/engine/discovery.go`, and Round 8-4 covered `eval.RunLiveComparison`, but no review or issue identified `runPartitionSearch` overwriting discovery records with all domain cases or `runSwarmInvestigation` steering rounds on `rawHoldout`.
- **Proposed Issue Title:** `Eliminate holdout leakage in discovery_swarm.go (runPartitionSearch reload and in-loop holdout evaluation)`
- **Proposed Issue Body:**
  - **Problem:** In `internal/engine/discovery_swarm.go`, `runPartitionSearch` (`L288-291`) reloads all domain cases when `len(req.Records) == 0`, and `filterPartitionRecords` (`L567`) returns all records when `PartitionKey == "all"`, leaking holdout records directly into discovery search. Additionally, `runSwarmInvestigation` (`L141-178, L202`) evaluates `rawHoldout` on every round to steer objective flags, arbiter verdicts, and confirmation.
  - **Acceptance Criteria:**
    1. Remove the `f.ListDiscoveryCases` reload from `runPartitionSearch` (always search only the pre-split discovery subset passed in), and enforce `part.RecordIDs` filtering even for `"all"` partitions.
    2. Keep `rawHoldout` strictly sealed until the search loop terminates; perform holdout confirmation once on the final candidate set after all rounds finish.
    3. Add a regression test proving that holdout-only patterns cannot be discovered during `runSwarmInvestigation` (both with `req.Records == nil` and `req.PartitionBy == nil`).

---

### Gap 3 — [HIGH] Swarm `confirmSwarmPatterns` ignores total hypothesis family size in FDR/e-BH and breaks ledger updates on non-`"value"` measures

- **Evidence:**
  - `internal/engine/discovery_swarm.go:330-343`: Queries `family, _ := f.Store.CountTriedHypotheses(run.DomainID, run.ID)` (`L330`), then passes only `raws` (length `len(candidates)`, the merged winners from the current round) to `learning.AdjustPValues(raws, method)` (`L342`) and `learning.EBHFromP(raws, ...)` (`L343`). Hypotheses tried across partitions and earlier rounds that did not appear in `candidates` are completely excluded from multiple-testing correction, severely under-correcting FDR.
  - `internal/engine/discovery_swarm.go:305` vs `418`: `runPartitionSearch` registers each hypothesis with measure `first(reqMeasure(req), "value")` (`L305`), whereas `confirmSwarmPatterns` looks it up with hardcoded `"value"` (`L418`: `HypothesisFingerprint(cand.Slice, cand.Mechanism, "value", snapHash)`). For any real retail measure (`"revenue"`, `"units"`, `"shrink"`, `"margin"`), the fingerprint never matches, `GetHypothesisByFingerprint` returns `nil`, and ledger rows stay permanently stuck in `testing`.
- **Why not already covered:** `#880` addresses FDR in `internal/engine/discovery.go` and `discovery/fdr.py`, but no review flagged `discovery_swarm.go:330-343` dropping `family` or `discovery_swarm.go:418` hardcoding `"value"`.
- **Proposed Issue Title:** `Fix hypothesis-family FDR multiplicity and measure fingerprint mismatch in confirmSwarmPatterns`
- **Proposed Issue Body:**
  - **Problem:** `confirmSwarmPatterns` (`internal/engine/discovery_swarm.go:330-343`) computes `family` from the hypothesis ledger but adjusts p-values and e-values using only `len(candidates)`. At `L418`, it hardcodes `"value"` as the measure in `HypothesisFingerprint`, mismatching `L305` (`first(reqMeasure(req), "value")`) and leaving non-`"value"` ledger rows stuck in `testing`.
  - **Acceptance Criteria:**
    1. Adjust p-values and e-BH across the full family size `max(family, len(candidates))` (e.g., padding unobserved/rejected tried hypotheses with `p = 1.0` or using family-aware BH/BY/e-BH).
    2. Use the same resolved measure (`first(cand.Measure, first(reqMeasure(req), "value"))`) at both `RegisterHypothesis` and `GetHypothesisByFingerprint`.
    3. Add unit tests verifying (a) adjusted p-values scale with total ledger `family` count, and (b) hypotheses with measure `"shrink"` transition from `testing` to `supported`/`rejected`/`inconclusive` in the ledger.

---

### Gap 4 — [HIGH] `bizvalue.Score` awards `no_action` and zero-finding methods 100% analyst savings (beating the oracle), and `AgentVisibleCopy` fails to strip ground truth

- **Evidence:**
  - `internal/bizvalue/score.go:246-268`:
    ```go
    manualHours := float64(alerts) * cfg.Assumed.ManualMinutesPerAlert / 60.0
    ...
    if in.Method == "no_action" {
        reviewed, correct, falseDisc = 0, 0, 0
    }
    reviewHours := (float64(reviewed)*cfg.Assumed.ReviewMinutesPerFind + float64(falseDisc)*cfg.Assumed.FalseDiscoveryMinutes) / 60.0
    saved := manualHours - reviewHours
    ```
    **Worked example** (using `fixtureCosts()` from `score_test.go`: `AlertCount=10`, `ManualMinutesPerAlert=12`, `ReviewMinutesPerFind=4`, `AnalystHourlyUSD=40`):
    - `oracle` / `agent_factory` with 3 correct findings: `manualHours = 2.0`, `reviewHours = 0.2`, `AnalystHoursSaved = 1.8`, `AnalystSavingsUSD = $72`.
    - `no_action` (or a broken detector that emits 0 findings): `reviewed = 0`, `reviewHours = 0`, `AnalystHoursSaved = 2.0`, `AnalystSavingsUSD = $80` — **strictly beating the oracle on analyst savings!**
    - `TestHandCalculatedStockoutOverstockAnalystAndCost` (`score_test.go:47-55`) never asserts `stock.AnalystHoursSaved` or `stock.NetValue` on `noAction`.
  - `internal/bizvalue/score.go:420-423`: `AgentVisibleCopy(predictions []byte) []byte` returns `append([]byte(nil), predictions...)` without stripping `latent_demand` or `ground_truth`, and `TestScorerDoesNotWriteGroundTruth` (`score_test.go:196-210`) passes input that never contained those fields (tautological test).
- **Why not already covered:** Pass 2 noted `internal/bizvalue/score.go` is grader-only and proposed a runtime materiality engine, but never audited `score.go`'s formulas or `AgentVisibleCopy`.
- **Proposed Issue Title:** `Fix inverted analyst-savings formula for no_action/zero-finding methods and strip ground truth in bizvalue.AgentVisibleCopy`
- **Proposed Issue Body:**
  - **Problem:** `bizvalue.Score` (`internal/bizvalue/score.go:246-268`) computes `saved = manualHours - reviewHours` unconditionally, so `no_action` and zero-finding detectors get 100% analyst hours saved (more than the oracle). Meanwhile, `AgentVisibleCopy` (`L421`) copies bytes verbatim without redacting `latent_demand` or `ground_truth`.
  - **Acceptance Criteria:**
    1. `no_action` must yield `AnalystHoursSaved == 0` and `AnalystSavingsUSD == 0`; methods should only earn manual-triage time savings proportional to alerts actually triaged/resolved (e.g., `correct` findings or covered alerts) minus review and false-discovery overhead.
    2. `AgentVisibleCopy` must parse JSON/JSONL and recursively strip `latent_demand`, `ground_truth`, and any sealed truth keys (returning an error or sanitized bytes).
    3. Update `score_test.go` to assert `no_action` has `0` analyst savings, a 0-finding method cannot beat the oracle, and `AgentVisibleCopy` strips `latent_demand`/`ground_truth` when present in the input.

---

### Gap 5 — [HIGH] `learning.boundedScore` double-divides `MetricMASE` by `spec.Scale`

- **Evidence:**
  - `internal/learning/score.go:204-209` (`metricError`): For `MetricMASE`, returns `abs / scale` (already dimensionless / scaled by `spec.Scale`).
  - `internal/learning/score.go:222-227` (`boundedScore`): Places `MetricMASE` in the same `case MetricMAE, MetricRMSE, MetricMASE, MetricPinball:` branch and returns `1 / (1 + err/scale)` = `1 / (1 + abs / scale^2)`, dividing by `spec.Scale` a second time.
  - **Worked example:** Forecast = 110, Actual = 100, naive seasonal `Scale = 10`. True `MASE = |110 - 100| / 10 = 1.0` (no better than naive baseline; expected bounded score `1 / (1 + 1.0) = 0.50`). Actual `boundedScore` computes `1 / (1 + 1.0/10) = 0.9091`. When `Scale = 100`, a naive-equivalent forecast scores `0.9901`!
  - `internal/learning/score_test.go` has zero tests for `MetricMASE`.
- **Why not already covered:** No prior review cited `internal/learning/score.go`, `MetricMASE`, or `boundedScore`.
- **Proposed Issue Title:** `Fix double division by spec.Scale for MetricMASE in learning.boundedScore`
- **Proposed Issue Body:**
  - **Problem:** `metricError` (`internal/learning/score.go:204-209`) divides `abs` by `spec.Scale` to compute MASE, and `boundedScore` (`L222-227`) divides `err` by `spec.Scale` a second time, producing `1 / (1 + abs/scale^2)` and drastically inflating scores whenever `scale > 1`.
  - **Acceptance Criteria:**
    1. Move `MetricMASE` out of the `err/scale` branch in `boundedScore` so it computes `1 / (1 + err)` (matching dimensionless error metrics).
    2. Add unit tests in `internal/learning/score_test.go` verifying `MASE = 1.0` scores `0.5` regardless of `spec.Scale` (e.g., `Scale = 1, 10, 100`).

---

### Gap 6 — [HIGH] Steward overwrites held-out ground-truth labels and regrades its own swarm upward in autonomous mode

- **Evidence:**
  - `internal/steward/build.go:691-694`: In `examine(ctx)`, `r.checkAnswers(ctx, r.heldOut, team)` runs directly on the held-out evaluation split.
  - `internal/steward/answers.go:196-249, 285`: Under default `Governance == "autonomous"`, `judgeDoubt` sends disagreements between the swarm's answers and the held-out ground-truth labels to `r.steward`—the **exact same model** that designed the swarm. If `r.steward` decides the ground truth was wrong, `applyChecks` mutates `r.heldOut` (`build.go:693`), regrades `r.build.Single` and `r.build.Team` against the mutated labels (`L697-699`), and persists the altered `HeldOut` to the domain.
  - `r.judge()` (`build.go:809`) and `ImproveSwarm` adoption decisions then evaluate `GoalMet` and team adoption using the self-regraded score.
  - (Related dead code at `build.go:800 vs 809`: `buildSummary(r.build)` runs at `L800` before `r.judge()` sets `r.build.Baseline` at `L809`, so `withBaseline` in `buildSummary` is never populated.)
- **Why not already covered:** Round 5-A covered `len(r.practice) == 0` early exit in `steward/build.go`, and Round 4-A covered `ModelTier` stripping. No prior review audited `internal/steward/answers.go` or the steward mutating held-out labels.
- **Proposed Issue Title:** `Prevent steward from overwriting held-out ground-truth labels and self-regrading its own swarm in autonomous mode`
- **Proposed Issue Body:**
  - **Problem:** In `internal/steward/build.go:691-699` and `internal/steward/answers.go:196-285`, under autonomous mode the steward model that built the swarm adjudicates disagreements on `r.heldOut`, overwrites held-out ground-truth labels, and regrades its own swarm upward before `r.judge()` and adoption.
  - **Acceptance Criteria:**
    1. Never allow the steward model to mutate `r.heldOut` or regrade `r.build.Team`/`r.build.Single` for `GoalMet` or adoption decisions; record suspected held-out label discrepancies as advisory `AnswerChecks` only (or require an independent human/arbiter review outside the build's adoption gate).
    2. Move `r.judge()` before `buildSummary(r.build)` so `r.build.Baseline` is populated before summary generation.
    3. Add a unit test verifying that in autonomous mode, `checkAnswers` cannot flip a failing held-out `GoalMet` to passing by rewriting held-out labels.

---

### Gap 7 — [HIGH] Cross-tenant & unbounded memory leak in `lessons.State.replicationHoldout`, plus fake N-run replication on cached scores

- **Evidence:**
  - `internal/lessons/host.go:30` & `internal/lessons/replication.go:144-167`: `State.replicationHoldout` is a process-wide `map[string]ReplicationEvidence` shared across all tenants (via `s.shared()`), keyed **only by `subjectID`** (no tenant ID, no domain ID), and entries are **never evicted**—retaining full `Holdout []map[string]any` datasets in heap forever. One tenant's pattern subject (e.g., `"slice_difference|map[store:1]"`) overwrites and leaks into another tenant's replication gate!
  - `internal/lessons/replication.go:108-121` (`RescorePromotedSubject`):
    ```go
    base := floatSlice(pattern.Holdout["baseline_scores"])
    cand := floatSlice(pattern.Holdout["candidate_scores"])
    if len(base) == 0 || len(cand) == 0 {
        base, cand, err = s.ReplayPatternScores(subjectID)
    }
    ```
    When `pattern.Holdout` already stores `baseline_scores` and `candidate_scores`, `RescorePromotedSubject` skips `ReplayPatternScores` and evaluates `PatternReplicationPassed(base, cand)` on the exact same cached slices across all N runs—turning a worst-of-N replication gate into an identical N-times loop over one cached result.
- **Why not already covered:** Round 5-B marked `internal/replication/gate.go` clean, and Round 8-4 covered fabricated N=3 summary in `scorecard`, but no review audited `internal/lessons/replication.go`.
- **Proposed Issue Title:** `Scope and bound lessons.State.replicationHoldout per tenant and require fresh replays in RescorePromotedSubject`
- **Proposed Issue Body:**
  - **Problem:** `State.replicationHoldout` (`internal/lessons/host.go:30`, `replication.go:144-167`) is shared across tenants without a tenant key and never evicted (leaking cross-tenant holdout data and unbounded memory). Additionally, `RescorePromotedSubject` (`replication.go:108-121`) reuses cached `baseline_scores`/`candidate_scores` from `pattern.Holdout` instead of running fresh replays across the N replication runs.
  - **Acceptance Criteria:**
    1. Key `replicationHoldout` by `(tenantID, domainID, subjectID)` and bound its size/TTL (e.g., LRU or explicit cleanup after `RunReplicationGate` completes).
    2. In `RescorePromotedSubject`, execute a fresh replay per replication run (passing run index/seed) rather than re-checking cached `baseline_scores`/`candidate_scores`.
    3. Add multi-tenant isolation and multi-run non-cached replay tests for `RunReplicationGate`.

---

### Gap 8 — [HIGH] `lessons.ActivateLesson` checks conflicts against active lessons across all domains, blocking unrelated domains

- **Evidence:**
  - `internal/lessons/learning.go:1157`:
    ```go
    if conflicts := learning.FindConflicts(lesson, s.ActiveLessons()); len(conflicts) > 0 {
        return model.Configuration{}, s.Host.Refuse("Activate", "it conflicts with an active lesson")
    }
    ```
  - `internal/lessons/learning.go:509-519` (`ActiveLessons`): Calls `s.Host.FindField("lesson", "state", string(model.LessonActive))` with **no filter on `lesson.DomainID`** (contrast `PeerLessons` at `L522`, which properly uses `s.Host.FindDomain("lesson", candidate.DomainID)`).
  - As a result, activating a lesson in Domain A with broad scope (e.g., `{"kind": "all"}` or a shared field like `category: "grocery"`) permanently blocks Domain B from activating any lesson with overlapping scope and a different effect.
- **Why not already covered:** No prior review cited `ActiveLessons` or `ActivateLesson` conflict scoping.
- **Proposed Issue Title:** `Scope lessons.ActivateLesson conflict check to the target lesson's DomainID`
- **Proposed Issue Body:**
  - **Problem:** `ActivateLesson` (`internal/lessons/learning.go:1157`) passes `s.ActiveLessons()` (`L509-519`)—which returns active lessons from all domains in the tenant—into `learning.FindConflicts`. Unrelated domains with overlapping scope keys block each other from activating lessons.
  - **Acceptance Criteria:**
    1. Filter active lessons to `lesson.DomainID` (e.g., `s.ActiveLessonsForDomain(lesson.DomainID)`) in `ActivateLesson` and any other domain-scoped conflict checks.
    2. Add a regression test verifying that an active lesson in Domain A does not block activating a conflicting-effect lesson with the same scope in Domain B, while same-domain conflicts are still refused.

---

### Gap 9 — [MEDIUM] Divide-by-zero (`+Inf` alpha) for discovered rules with empty `About` and unsynchronized cross-tenant `learnedAt` throttle in `rules_learn.go`

- **Evidence:**
  - `internal/lessons/rules_learn.go:446-470`:
    - `L448-451`: Increments `discovered` only when `rule.Source == model.RuleDiscovered && rule.About != ""`.
    - `L465-466`: For any `rule.Source == model.RuleDiscovered`, sets `alpha = ruleAlpha / float64(discovered)`.
    - `DraftFromGap` (`gaps.go:344-365`) creates `RuleDiscovered` lessons with `About == ""`. When `discovered == 0`, `ruleAlpha / 0.0` evaluates to `+Inf` in IEEE-754 float64, disabling the significance threshold for that rule!
  - `internal/lessons/rules_learn.go:685-688`: Reads and writes `s.shared().learnedAt` (a single process-wide `time.Time` across all tenants) **without holding `learnMu`**—causing both a Go data race under concurrent requests and cross-tenant DoS/throttling (one tenant's learning run suppresses all other tenants' automatic rule learning for 15 minutes).
- **Why not already covered:** No prior review cited `internal/lessons/rules_learn.go`.
- **Proposed Issue Title:** `Fix +Inf alpha divide-by-zero and unsynchronized cross-tenant learnedAt throttle in lessons/rules_learn.go`
- **Proposed Issue Body:**
  - **Problem:** In `internal/lessons/rules_learn.go:446-470`, `discovered` counts only rules with `About != ""`, while `L466` divides `ruleAlpha / float64(discovered)` for all `RuleDiscovered` rules (producing `+Inf` when `discovered == 0`). At `L685-688`, `s.shared().learnedAt` is accessed without locking and shared across all tenants.
  - **Acceptance Criteria:**
    1. Count all `RuleDiscovered` candidates in `discovered` (and guard `max(discovered, 1)` before dividing).
    2. Track `learnedAt` in a map keyed by `(tenantID, domainID)` protected by `learnMu`.
    3. Add unit tests covering `RuleDiscovered` with empty `About` and concurrent multi-tenant calls under `go test -race`.

---

### Gap 10 — [MEDIUM] Missing `RuleMu` lock in `PauseHarmfulOutcomeRules`, plus `evaluateTrustPromotion` persists expanded caps on pending/blocked promotions and ignores `ExpansionHalted`

- **Evidence:**
  - `internal/lessons/outcome_autonomy.go:1077`: `PauseHarmfulOutcomeRules` calls `s.PauseLessonAs(lesson.ID, "system", ...)` **without acquiring `s.RuleMu().Lock()`**, violating the explicit locking contract documented at `internal/lessons/drift.go:594` (`"PauseLessonAs requires s.RuleMu()"`) and racing with concurrent `ActivateLesson` / `PauseLesson` / `WithdrawLesson`.
  - `internal/lessons/outcome_autonomy.go:478-507` (`evaluateTrustPromotion`):
    - `L478` assigns `rec.BlastRadiusCap, rec.CostCapUSD = capsForLevel(cfg, want)` **before** checking `!agentsDecide(d)` (`L485`) or `ArbiterAllowsExpansion` (`L495`). When promotion is held for human approval or blocked by the arbiter, `s.SaveTrust(rec)` persists the **expanded** caps onto the unpromoted record.
    - `L496` sets `rec.ExpansionHalted = true`, but nothing in `evaluateTrustPromotion` checks `rec.ExpansionHalted` on subsequent runs before promoting `rec.Level = want` at `L506`.
- **Why not already covered:** Round 5-D (Gap D5) covered silent rollback failure, unadjusted pre/post scoring, and opt-in default in `outcome_autonomy.go`, and Round 5-B (Gap B3) covered `UpdatePolicy` holdout leakage. Neither covered the missing `RuleMu` lock in `PauseHarmfulOutcomeRules` or `evaluateTrustPromotion` persisting expanded caps and ignoring `ExpansionHalted`.
- **Proposed Issue Title:** `Fix RuleMu data race in PauseHarmfulOutcomeRules and cap/halt bugs in evaluateTrustPromotion`
- **Proposed Issue Body:**
  - **Problem:** `PauseHarmfulOutcomeRules` (`internal/lessons/outcome_autonomy.go:1077`) calls `PauseLessonAs` without holding `s.RuleMu()`. In `evaluateTrustPromotion` (`L478-507`), `BlastRadiusCap` and `CostCapUSD` are overwritten with the next level's caps before human-approval and arbiter checks, and `ExpansionHalted` is never checked before promoting.
  - **Acceptance Criteria:**
    1. Acquire `s.RuleMu().Lock()` / `defer s.RuleMu().Unlock()` around `PauseLessonAs` in `PauseHarmfulOutcomeRules`.
    2. Compute `wantBlast, wantCost := capsForLevel(cfg, want)` into local variables; only assign them to `rec` when promotion actually succeeds, and refuse autonomous promotion while `rec.ExpansionHalted` is true.
    3. Add unit tests under `-race` for concurrent `PauseHarmfulOutcomeRules` + `ActivateLesson`, and tests asserting pending/blocked promotions keep current-level caps.

---

### Gap 11 — [MEDIUM] Broken `MaxCaseHarm` magnitude extraction in replay (`harmCasesFromReplay`) and dead Wilson upper-bound check in `learning.EvaluateHarm`

- **Evidence:**
  - `internal/lessons/helpers.go:742-748` (`harmCasesFrom`): Initializes every worse case with `Magnitude: 1`.
  - `internal/lessons/helpers.go:504-525` (`harmCasesFromReplay`): Reads `row["baseline_score"]` and `row["candidate_score"]` (singular), whereas `replay.go:348` writes `"baseline_scores"` and `"candidate_scores"` (plural `[]float64`). Even if keys matched, `L520` only updates `Magnitude` when `base - cand > cases[i].Magnitude`, which can never happen for `[0,1]` scores when `Magnitude` starts at `1`. Consequently, any domain with `MaxCaseHarm < 1` rejects every single regression regardless of actual score drop.
  - `internal/learning/harm.go:119-123`: `if rate > policy.MaxHarmRate && upper > policy.MaxHarmRate` — because the Wilson upper bound `upper` is always `>= rate`, `upper > policy.MaxHarmRate` is dead code! When `broken=1, evaluated=20` (`rate = 0.05`, `upper = 0.1455`) with `MaxHarmRate = 0.05`, the upper-bound check fails to reject.
  - `internal/learning/harm.go:148`: When `broken > 0` passes bounded harm tolerance, `Verdict` is still returned as `"passed_no_regressions"`, misrepresenting the outcome to callers and audit logs.
- **Why not already covered:** No prior review cited `harmCasesFromReplay`, `MaxCaseHarm`, or `learning.EvaluateHarm`.
- **Proposed Issue Title:** `Fix replay harm-magnitude extraction (harmCasesFromReplay) and Wilson upper-bound/verdict bugs in learning.EvaluateHarm`
- **Proposed Issue Body:**
  - **Problem:** `harmCasesFromReplay` (`internal/lessons/helpers.go:504-525`) looks up nonexistent singular `baseline_score`/`candidate_score` keys and cannot reduce the default `Magnitude: 1`. In `internal/learning/harm.go:119`, `rate > MaxHarmRate && upper > MaxHarmRate` makes the Wilson upper-bound guard dead code, and `L148` labels passing non-zero regressions `"passed_no_regressions"`.
  - **Acceptance Criteria:**
    1. In `harmCasesFromReplay`, compute per-case harm magnitude from mean `baseline_scores` minus mean `candidate_scores` (falling back to `1` only when replay score slices are absent).
    2. In `learning.EvaluateHarm`, reject when `upper > policy.MaxHarmRate` (or `rate > policy.MaxHarmRate || upper > policy.MaxHarmRate`), and return a distinct passing verdict (e.g., `"passed_bounded_harm"`) when `broken > 0`.
    3. Add unit tests for `MaxCaseHarm = 0.25` with a `0.1` replay regression, and for `EvaluateHarm` with `broken=1, evaluated=20, MaxHarmRate=0.05`.

---

### Gap 12 — [MEDIUM] Dead `max_turns_per_specialist` budget check and ignored context cancellation in `runtime.RunSpecialist`

- **Evidence:**
  - `internal/runtime/specialists.go:712` & `774-781`: `parsed` is initialized to `map[string]any{}` (non-nil) at `L712`. At `L774`, `if turns >= policy.MaxTurnsPerSpecialist && parsed == nil && run.Status == "completed"` is **permanently false (dead code)** whenever the specialist exhausts all turns calling tools without ever entering `L742`. The specialist exits with `Status: "completed"` and `Answer: nil` instead of `Status: "budget_exhausted"`, `Detail: "max_turns_per_specialist"`.
  - `internal/runtime/specialists.go:760-761`:
    ```go
    for _, call := range resp.ToolCalls {
        trace := r.ExecuteToolCall(liveContext(), c, d, scoped, call, turns, r.ApplicableLessonsFrom(c, d, facts), nil)
    ```
    Passes `liveContext()` (`context.Background()`) instead of the case's timeout/cancellation context (`call.context()`, also shadowed by the loop variable `call`), so tool calls ignore `MaxWallTimeSeconds` and parent cancellation.
- **Why not already covered:** Round 4-A covered `ModelTier` stripping in `specialists.go:550`, but no review flagged `L712/774` dead `max_turns_per_specialist` handling or `L761` ignoring `call.context()`.
- **Proposed Issue Title:** `Fix dead max_turns_per_specialist exhaustion check and propagate timeout context to ExecuteToolCall in runtime.RunSpecialist`
- **Proposed Issue Body:**
  - **Problem:** In `internal/runtime/specialists.go`, `parsed := map[string]any{}` (`L712`) makes `parsed == nil` (`L774`) dead code, so specialists exhausting `MaxTurnsPerSpecialist` report `"completed"` with an empty answer. At `L761`, `ExecuteToolCall` receives `liveContext()` instead of the bounded case context, ignoring `MaxWallTimeSeconds`.
  - **Acceptance Criteria:**
    1. Initialize `var parsed map[string]any` (nil) so `L774` triggers `budget_exhausted` / `max_turns_per_specialist` when no final report is produced within `MaxTurnsPerSpecialist`.
    2. Rename the tool-call loop variable (e.g., `tc`) and pass `call.context()` to `ExecuteToolCall`.
    3. Add unit tests verifying (a) a specialist that only emits tool calls for `MaxTurnsPerSpecialist` turns ends with `Status == "budget_exhausted"` and `Detail == "max_turns_per_specialist"`, and (b) cancelling the context cancels in-flight tool execution.
