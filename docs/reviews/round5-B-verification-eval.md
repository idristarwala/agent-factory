# Round 5 Deep Review — Area B: Verification, Leakage & Evaluation Validity

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1577669bc7adfd82747f546bfb53b1c4fd` (`1852ee1`, detached `origin/main` at `/tmp/review-D`), plus open PR `#829` (`origin/grok/765-live-domain-proof@03bb131`) and newly merged PR `#845` (DataCo late-delivery adapter).  
**Prior artifacts reviewed (no duplicates repeated):**
- `/workspace/reviews/agent-factory-goal-review-2027-01-01.md` (Pass 1)
- `/workspace/reviews/agent-factory-goal-review-2nd-pass-2027-01-01.md` (Pass 2)
- `/workspace/reviews/agent-factory-goal-review-3rd-pass-2027-01-01.md` (Pass 3)
- `/workspace/reviews/round4-A-discovery-analytics.md`, `round4-B-verification-eval.md`, `round4-C-security-scale.md`, `round4-D-action-orchestration-ui.md`
- Epic `#858` and all 32 children (`#859`–`#891`), including `#883`.

---

## Verdict: **Material New Gaps — YES (4 new material gaps: 3 High, 1 Medium)**

Round 4-B (`#880`, `#881`, `#882`, plus the `#867` holdout-bypass amendment) closed major holes in discovery holdout confirmation, post-selection FDR, `generality.py`/`fdr.py`, Steward splits, PR `#829`, and Heizen's oracle baseline. However, a fresh-eyes audit of the remaining verification, causal, forecasting, outcome-autonomy, and scorecard code at `1852ee1` uncovered **4 additional material gaps** not covered by any prior review or issue.

---

## 1. Material New Gaps

### Gap B1 (HIGH): Published `Prove It` Learning-Curve Replay (`internal/engine/learning_curve.go`) Is a Constant-100 Toy Formula That Leaks Holdout Labels, Never Runs Forecasting/Runtime, and Has a Tautological Anti-Leakage Check

**Code evidence:**
- `docs/evaluation.md:51` and `benchmarks/proveit/scorecards/v1.9.0/SCORECARD.md:94-110` publish 6-month learning curves labeled `energy-gefcom` and `retail-inventory` claiming *"A copy that learns against a frozen copy over six simulated months"*.
- `generateCurveSeries` (`internal/engine/learning_curve.go:472-484`) **ignores `req.Dataset`** and generates a 24-point constant toy array (`lag := 100.0`, `Actual := 110.0` in `stable`, or `110.0` months 1–3 -> `90.0` months 4–6 in `regime`), producing the exact integer MAEs (`0.000000`, `10.000000`, `20.000000`) published in `SCORECARD.md`.
- `openCurveCopy` / `seedCurveHoldout` (`L350-396`) hardcodes `OfflineRules: {"forecast": 100.0}` and pre-seeds 6 holdout cases with the **exact ground-truth answer** (`correct the forecast to 110`, `L392`) before replay begins.
- `stepCurveCopy` (`L413-455`) hardcodes `pred := 100.0`, never calls the forecasting engine or agent runtime, and discards `visible` (`_ = visible`, `L454`).
- `run.Summary["sealed_holdout"]` (`L260-265`) claims `"release_test_scored_after_replay": true`, yet the replay loop (`L140-156`) calls `RecordOutcome` and `applyLearningCurveApproval` across **all `i := 0..len(series)-1`**, including `i >= holdEnd` (the release-test rows).
- `futureMutationHolds` (`L512-529`) never verifies that pre-cutoff predictions remain unchanged under `req.MutateFuture`: it only checks `!seen.At.After(point.At)` on `visibleCurve` (which filters `!point.At.After(asOf)` by construction), returning `true` tautologically.

**Proposed issue (or amendment to `#881`):**
- **Title:** `Replace toy constant-100 learning-curve replay with real chronological forecasting replay and genuine future-mutation leakage test`
- **Body:**
  > `internal/engine/learning_curve.go` ignores `req.Dataset` (`L472-484`), hardcodes `pred := 100.0` (`L413`, discarding `visible` at `L454`), pre-seeds 6 holdout cases with the exact answer `110` (`L392`), learns over `i >= holdEnd` while claiming `release_test_scored_after_replay: true` (`L260-265`), and uses a tautological `futureMutationHolds` check (`L512-529`).
  > Replace the synthetic constant-100 series with real dataset-backed chronological series, invoke the real forecasting/runtime engine at each origin, freeze learning at `holdEnd` so `release_test` is genuinely scored post-replay, and make `futureMutationHolds` run two passes (unmutated vs. future-mutated) asserting identical pre-cutoff predictions.
  > Regenerate `benchmarks/proveit/scorecards/` and update `docs/evaluation.md` so published learning curves reflect real engine behavior.

---

### Gap B2 (HIGH): Statistical Unsoundness in `internal/causal/causal.go` — Unadjusted Multi-Testing in `DiscoverGraph`, Post-Selection Lag Fishing, Single-Shuffle Placebo, and Non-HAC Normal Z-Tests

**Code evidence:**
- **No multiple-testing control in `DiscoverGraph`:** `internal/causal/causal.go:90-131` tests up to `24 * 23 * 3 = 1,656` directed lagged edges at raw `p <= alpha` (`0.05`) with **zero** FDR / Benjamini-Yekutieli / Bonferroni correction (`L115-116`), expecting ~83 false causal edges on 24 independent white-noise series. It labels the result `Method: "pcmci"` (`L131`) while conditioning only on lag-`lag` values (omitting intermediate lags `1..lag-1` of the target) and using i.i.d. `corrPValue`.
- **Post-selection lag fishing & non-HAC normal p-values in `estimateEffect`:** When `lag < 0` (the default in `EstimateEffect`, `L137`), `bestLag(x, y, DefaultMaxLag)` (`L159-160`) selects the lag maximizing `|pearson(x, y)|` on the **same** series, then `olsEffect` (`L358-392`) computes an unadjusted normal z-test (`math.Erfc(z / math.Sqrt2)`, `L390`) with no t-distribution for small `dof`, no HAC/Newey-West SE for autocorrelated time series, and no multiple-lag correction.
- **Single-shuffle placebo & lax survival gate:** `placeboX := shuffleCopy(x)` (`L178`) runs a **single** shuffle rather than a permutation distribution, and `out.Survived` (`L195`) uses `p <= 0.1` instead of `alpha = 0.05`.

**Proposed issue (or amendment to `#869`):**
- **Title:** `Fix statistical soundness in internal/causal: BY/FDR graph edge control, HAC standard errors, lag-selection correction, and multi-permutation placebos`
- **Body:**
  > `DiscoverGraph` (`internal/causal/causal.go:90-131`) tests up to 1,656 lagged edges at raw `p <= 0.05` without FDR control and omits intermediate target lags; `estimateEffect` (`L151-196, L358-392`) cherry-picks `bestLag` on the same sample, uses an i.i.d. normal z-test instead of HAC/Newey-West t-statistics, runs only a single placebo shuffle (`L178`), and passes `Survived` at `p <= 0.1` (`L195`).
  > Apply Benjamini-Yekutieli FDR adjustment across all tested edges in `DiscoverGraph`, condition on target lags `1..maxLag`, use HAC/Newey-West standard errors and Student-t p-values in `olsEffect`, correct or sample-split lag selection, run multi-resample block-permutation placebos, and enforce `alpha = 0.05`.
  > Add null AR(1) multi-series tests proving false-edge rate stays `<= 0.05`.

---

### Gap B3 (HIGH): Holdout Leakage & Invalid Model/Policy Selection in `internal/lessons/outcome_autonomy.go`

**Code evidence:**
- **Holdout leakage into model & threshold selection:** `UpdatePolicy` (`internal/lessons/outcome_autonomy.go:911-965`) computes `train, holdout := splitOutcomeHoldout(forecasts)` (`L911`), but then loops over **all `forecasts` (`train + holdout`)** (`L917-953`) to compute `forecastSum` and `modelMeans` for selecting `candidate.SelectedModel` and `candidate.VerificationMinScore`.
- **Silent fallback to training data:** `splitOutcomeHoldout` (`L993-999`) returns `scores, scores` whenever `len(scores) < 4`, and `L956-958` falls back to `eval = forecasts` when `holdout` is empty.
- **Invalid holdout scoring of model & verification changes:** `policyHoldoutScore` (`L1027-1060`) never evaluates `policy.VerificationMinScore`, never re-scores `policy.SelectedModel` (instead multiplying non-matching model rows by an arbitrary `0.99` penalty at `L1051-1053`, which rewards whichever model has more rows in `holdout` regardless of accuracy), and `L959` uses `<` so ties always retain untested changes.
- **Adaptive holdout reuse:** The same `holdout` partition is re-evaluated on every new outcome without retiring consumed holdout samples (`learning.HoldoutUse`).

**Proposed issue (or amendment to `#861`):**
- **Title:** `Fix holdout leakage and invalid model/threshold scoring in outcome_autonomy.go UpdatePolicy`
- **Body:**
  > `internal/lessons/outcome_autonomy.go:911-1060` selects `SelectedModel` and `VerificationMinScore` using all `forecasts` (`train + holdout`, `L917-953`), falls back to scoring on training data when `len(scores) < 4` (`L993-999`), never evaluates `VerificationMinScore` in `policyHoldoutScore`, and applies a row-count-biased `0.99` penalty (`L1051-1053`) instead of comparing per-model holdout error.
  > Fit calibration, model selection, and verification thresholds strictly on chronological `train`, compare candidate models on out-of-sample `holdout` without the `0.99` hack, fail closed when `holdout` is below minimum sample size, and retire consumed holdout windows across policy updates.
  > Add regression tests verifying zero holdout leakage and rejection of worse/untested policy changes.

---

### Gap B4 (MEDIUM): `ImputeStockouts` (`internal/forecast/intermittent.go`) Downward-Biases Imputed Demand with Unflagged Future Stockout Zeros

**Code evidence:**
- In `ImputeStockouts` (`internal/forecast/intermittent.go:138-189`), `flags[i] = censored` is set incrementally inside a single forward loop (`L147`). As soon as a stockout window closes at `end = i - 1`, `neighborDemand(sales, flags, start, end)` (`L159`) scans forward `for i := end + 1; i < len(sales) && len(vals) < 8; i++ { if censored[i] { continue } ... }` (`L181-186`).
- Because `flags[end+1 .. n-1]` has **not yet been populated** (all `false`), `censored[i]` is always `false` for future indices—so subsequent zero-sale stockout periods within 4–8 steps are averaged into `fill` as true zero demand!

**Proposed issue (or amendment to `#879`):**
- **Title:** `Fix two-pass stockout flagging bug in ImputeStockouts so future stockout zeros do not bias imputed demand`
- **Body:**
  > `ImputeStockouts` (`internal/forecast/intermittent.go:138-189`) calls `neighborDemand` inside the same loop that populates `flags`, leaving `flags[end+1:]` all `false`; as a result, `neighborDemand` (`L181-186`) averages subsequent stockout zeros into imputed demand as true zeros.
  > Precompute `flags[0..n-1]` in a first pass before imputing windows (and support a causal past-only mode for rolling forecast origins).
  > Add a unit test with back-to-back stockout windows separated by 1–2 in-stock periods verifying that subsequent stockout zeros are excluded from `fill`.

---

## 2. Surfaces Checked and Verified Clean

- **Newly merged PR `#845` (`benchmarks/exception-sensing/dataco/`):** Verified clean at `1852ee1`—chronological split by `heldout_from`, PII and label columns stripped and asserted by `leak_report`, canceled shipments excluded from on-time class, and majority/per-mode baselines learned strictly on `train` (no Heizen-style oracle leak).
- **`internal/learning/stats.go` & `anytime.go`:** Exact log-space `BinomialTail`, proper BH/BY/Holm/Bonferroni adjustments, and valid Vovk-Wang `PToE` / `EBH`.
- **`internal/replication/gate.go` & `internal/evaluator/manifest.go`:** Clean fail-closed worst-of-N promotion gate and SHA-256 evaluator hash lock.

---

## 3. Proposed Edits to Existing Issues

1. **`#881` (Prove It scorecard validity):** Fold in Gap B1 (`internal/engine/learning_curve.go`) so all three broken sections of `v1.9.0/SCORECARD.md` (`generality.py`, `fdr.py`, and `learning_curve.go`) are fixed together before regenerating published scorecards.
2. **`#869` (Causal/counterfactual intervention analysis):** Fold in Gap B2 (`internal/causal/causal.go`) so existing `DiscoverGraph` and `EstimateEffect` tools meet the same statistical standard as the new CATE/experiment primitives.
3. **`#861` (Autonomous outcome-grounded learning):** Fold in Gap B3 (`internal/lessons/outcome_autonomy.go:911-1060`) so live autonomous policy updates do not leak holdout outcomes or use the `0.99` row-count penalty.
4. **`#879` (Retail forecasting autonomy):** Fold in Gap B4 (`internal/forecast/intermittent.go:138-189`) to fix two-pass stockout flagging.
