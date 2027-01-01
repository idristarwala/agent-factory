# Round 5 Deep Review — Area D: Finding-to-Action Loop, Orchestration, Extension Points, UI/API & Wave Integration

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1577669bc7adfd82747f546bfb53b1c4fd` (`origin/main`, detached HEAD at `/tmp/review-B`).  
**Prior artifacts reviewed (no duplicates repeated):** All 3 goal-review passes (`agent-factory-goal-review-*.md`), all 4 Round 4 reports (`round4-{A,B,C,D}-*.md`), Epic `#858`, all 32 child issues (`#859`–`#891`), and standalone security issue `#883`.

---

## Verdict: **Material New Gaps: YES (1 High gap + 4 targeted edits to existing issues)**

Area D is now close to saturation after Round 4 (`#888`–`#891`). Auditing the remaining surfaces with fresh eyes found **one material new gap (High)** inside `internal/lessons/outcome_autonomy.go`—which `#873` plans to reuse directly for canary monitoring and automatic rollback—plus **four concrete edits** to existing issues (`#858`, `#884`/`#889`, `#875`, and `#862`/`#866`).

---

## 1. Material New Gap

### Gap D5 (HIGH): `internal/lessons/outcome_autonomy.go` silently drops failed rollbacks, scores actions with unadjusted pre/post scalars, and defaults OFF in autonomous mode

**Evidence:**
- **Silent rollback failure with no retry, dead-letter, or rollout pause:** `CloseOutcomeAfterRecord` (`internal/lessons/outcome_autonomy.go:427-444`) discards the errors of all four closed-loop actions:
  ```go
  _, _ = s.ApplyTrustFromScores(d, score.FindingType)
  if score.Kind == model.OutcomeKindAction && score.ActionResult == model.ActionDegraded && score.ActionID != "" {
      _ = s.RollbackDegradedAction(d, score, out)
  }
  _ = s.FeedOutcomePolicy(d)
  _ = s.PauseHarmfulOutcomeRules(d, score)
  ```
  When `RollbackDegradedAction` (`L841-885`) fails (e.g., target HTTP/MCP timeout or 5xx), it writes `Status = "failed"` or `"unknown"` to `outcome_rollback` (`L872`) and returns an error—which `CloseOutcomeAfterRecord` silently throws away. A repo-wide grep for `RollbackFailed`/`RollbackUnknown`/`outcome_rollback` confirms **nothing retries failed/unknown rollbacks, alerts an operator, or pauses further canary rollouts** for that finding type, and `POST /api/outcomes` still returns HTTP 200.
- **Unadjusted scalar pre/post action scoring:** `scoreActionMetrics` (`internal/lessons/outcome_autonomy.go:405-425`) judges every action solely on `rel := (*post - *pre) / max(|*pre|, 1)` for a single metric, with **no control-group/counterfactual lift** (despite `#869` adding DiD/CATE), **no seasonality/holiday adjustment**, and **no multi-metric guardrails** (e.g., gross margin vs. sales lift vs. stockout rate). In retail, a seasonal ramp or post-holiday dip will falsely auto-promote trust (`ActionImproved`) or falsely trigger `RollbackDegradedAction` (`ActionDegraded`).
- **Opt-in default disables the loop in autonomous mode:** `OutcomeAutonomyOn(d)` (`internal/lessons/outcome_autonomy.go:91-92`) returns `d.OutcomeAutonomy.Enabled` (default `false`), and `ScoreOutcomeRecord` (`L320-324`) returns an empty score when `HigherIsBetter == nil`. Even after `#863` makes `GovernanceAutonomous` the default, the closed outcome-scoring, trust-promotion, and automatic-rollback loop stays **silently off** unless explicitly configured per domain.

**Why material:** `#873` explicitly states it will *"reus[e] `internal/lessons/outcome_autonomy.go` canary and drift-rollback machinery."* Shipping autonomous retail canaries on top of `outcome_autonomy.go` as-is means degraded rollbacks can fail silently without retry or circuit-breaking, seasonal shifts will corrupt trust promotion/rollback decisions, and default autonomous domains will silently skip outcome closure.

**Proposed issue (or amendment to `#873` before Wave 4 starts):**
- **Title:** `Harden outcome_autonomy loop: durable rollback retries, counterfactual/multi-metric action scoring, and autonomous-mode default`
- **Body:**
  > `internal/lessons/outcome_autonomy.go` has three gaps blocking safe reuse by `#873`: `CloseOutcomeAfterRecord` (`L427-444`) silently discards `RollbackDegradedAction` errors with no retry queue, operator alert, or canary pause when `outcome_rollback` records `failed`/`unknown` (`L841-885`); `scoreActionMetrics` (`L405-425`) compares only a single raw `PreMetric` vs. `PostMetric` scalar with no counterfactual/control-group lift or multi-metric margin/stockout guardrails; and `OutcomeAutonomyOn` (`L91-92`) defaults to `false` even in `GovernanceAutonomous` mode.
  > Add durable retry + backoff + dead-letter alerting and automatic finding-type canary pause on `RollbackFailed`/`RollbackUnknown`; support counterfactual/DiD lift (`#869`) and multi-metric guardrails in `scoreActionMetrics`; and enable outcome autonomy by default when a domain runs in `GovernanceAutonomous` mode (with explicit metric direction required before canary rollout). Add unit tests covering transient target undo failures, seasonal false-rollback prevention, and default autonomous activation.

---

## 2. Proposed Edits to Existing Issues

1. **`#858` (Epic wave ordering — Wave 1 vs. Wave 2 dependency inversion on `#876`):**
   - **Issue:** `#858` puts `#867` (verification fixes) and `#880` (full-multiplicity FDR) in **Wave 1**, while placing `#876` (generalized finding ontology beyond univariate `Slice`, `internal/discovery/pattern.go:10-31`) in **Wave 2** with the contradictory note *"before #870 and #867 finalize."* Merging `#867` and `#880` against the old univariate `Slice` struct and then rewriting `Pattern`/`Finding` in Wave 2 guarantees rework and merge conflicts across `#867`, `#880`, `#862`, `#866`, and `#870`.
   - **Edit:** Freeze `#876`'s generalized `Finding` schema/interface in **Wave 1** (immediately after `#860`) so `#867`, `#880`, `#862`, `#866`, and `#870` build against one stable contract.

2. **`#884` (MCP manifest pinning) & `#889` (Actions/target decoupling):**
   - **Evidence:** `pkg/target/mcp.go:57` constructs mutating MCP action targets with hardcoded `Egress: egress.Policy{AllowPrivate: true}` (bypassing domain egress policy) and without manifest pinning. `#884` currently covers read-only `internal/mcp` domain servers but omits `pkg/target/mcp.go`, which executes real mutating retail actions for `#873`/`#889`.
   - **Edit:** Extend `#884` (and cross-reference in `#889`) so `pkg/target/mcp.go` enforces domain egress policy (never hardcoding `AllowPrivate: true`) and pins mutating MCP target tool manifests before `Send`/`Undo`.

3. **`#875` (Autonomous discovery UI and API surface):**
   - **Evidence:** The repository maintains three client SDKs (`sdk/go/client.go`, `sdk/python/agent_factory_sdk/client.py`, `sdk/ts/src/index.ts`) that already wrap `/api/v1/investigations` and `/api/v1/outcomes`, yet `#875` and `#891` never mention `sdk/`.
   - **Edit:** Add updating `sdk/go`, `sdk/python`, and `sdk/ts` alongside `openapi.json` to `#875`'s scope/acceptance criteria so programmatic retail users can call the new hypothesis-tree, materiality, experiment, intervention, and detector endpoints.

4. **`#862` (8–15 turn exploration loop) & `#866` (Multi-agent hypothesis tree and debate):**
   - **Evidence:** `internal/discovery/loop.go:68-92` appends `scanNotes` and `ledger` on every turn and sends the full accumulated slices into `promptDiscoveryLoop` (`L70`) with no compaction or token cap. Scaling from 4 turns to 8–15 turns plus multi-agent debate/falsification (`#866`) risks context-window overflow and quadratic token spend.
   - **Edit:** Require bounded turn-history compaction / structured hypothesis-tree summaries in `#862` and `#866` so prompt size stays within a configured token budget across 8–15 turns.
