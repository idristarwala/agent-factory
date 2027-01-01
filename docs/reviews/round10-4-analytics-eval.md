Material new gaps: YES

# Round 10-4 Independent Deep Review — Analytics, Evaluation, Discovery, Actions & Benchmarks

- **Repo & Commit:** `https://github.com/idristarwala/agent-factory` @ `origin/main` (`59ef6464d10215dfd0c4a8d7b776a16bf479a1d8`), fresh shallow clone in `/tmp/r10-4`.
- **Methodology:** Formed all findings independently from line-by-line code review first, then deduplicated against `/workspace/reviews/*.md` (rounds 1–9) and open GitHub issues (`#858`–`#935+`).

## Packages & Files Covered

- `internal/rca`: `localize.go`
- `internal/evaluator`: `manifest.go`
- `internal/scorecard`: `scorecard.go`
- `internal/publicbench`: `challenge.go`, `export.go`, `metrics.go`
- `internal/supply`: `secretscan.go`, `verify.go`, `sigstore.go`, `sigstore_go.go`
- `internal/timeseries`: `anomaly.go`, `changepoint.go`, `mstl.go`, `robust.go`, `subseq.go`, `vus.go`
- `internal/changepoint`: `bocpd.go`, `classify.go`, `pelt.go`
- `internal/forecast`: `auto.go`, `conformal.go`, `dispatch.go`, `hierarchy.go`, `intermittent.go`, `metrics.go`, `models.go`, `panel.go`, `series.go`, `tsfm.go`
- `internal/eval`: `eval.go`, `reviewer.go`, `sift.go`
- `internal/discovery`: `agent.go`, `compare.go`, `detect.go`, `event.go`, `host.go`, `loop.go`, `measure.go`, `pattern.go`, `preflight.go`, `profile.go`, `starlark.go`
- `internal/actions`: `actions.go`, `delivery.go`, `helpers.go`, `host.go`, `practice.go`, `service.go`
- `benchmarks/`: `exception-sensing/{dataco,heizen,inventory}/{manifest.json,prepare.py,score.py}`, `proveit/{fdr.py,lift.py,metrics.py,holdouts.py,runner.py,forecast_excellence.py,baselines/forecasting.py,fixtures/offline-forecast/domain.yaml}`, `phase13/harness/{grade.py,leakcheck.py,bizvalue.py,forecast.py}`

---

## Material New Gaps (8)

### Gap 1 (HIGH — Security / Idempotency): `actions.Authorize` never checks `action.State`, allowing re-authorization and double-execution of already-delivered actions

- **Evidence:**
  - `internal/actions/actions.go:95-174` (`Authorize`): Loads `preview` and `action` by `previewID`, validates decision/authority, and unconditionally mints a brand-new `model.Authorization` (line 154), sets `action.State = model.ActionAuthorized` (line 163), overwrites `action.AuthorizationID = auth.ID` (line 165), and saves both. It **never** checks whether `action.State` is still `model.ActionProposed` (or rejects `ActionSent`, `ActionConfirmed`, `ActionShadowed`, `ActionUndone`, `ActionVoid`, `ActionUnknown`).
  - `internal/actions/actions.go:225-398` (`Execute`): Only checks `action.AuthorizationID == "" || action.State == model.ActionPendingSecondApproval` (line 267) and marks `auth.ID` used via `UseAuthorization` (line 323). Because re-calling `Authorize(oldPreviewID, ...)` created a fresh unused `auth.ID` and reset `action.State`, `Execute(actionID, ...)` dispatches the external side-effect to the target a **second time** (bypassing single-use authorization semantics and causing duplicate side-effects on any target without `RemembersKey`).
- **Why not already covered:** 0 mentions in `/workspace/reviews/*.md` or open issues `#858`–`#935+`.
- **Proposed Issue Title:** `Prevent actions.Authorize and Execute from re-authorizing or re-executing already-dispatched or terminal actions`
- **Proposed Issue Body:**
  > `Service.Authorize` (`internal/actions/actions.go:95-174`) does not check `action.State` before issuing a new `model.Authorization` and resetting `action.State = model.ActionAuthorized`. Calling `Authorize` a second time with a previously used `previewID` overwrites `action.AuthorizationID` with a fresh unused authorization, allowing `Service.Execute` (`internal/actions/actions.go:225-398`) — which also does not enforce that `action.State == model.ActionAuthorized` — to dispatch an already-confirmed, sent, undone, or voided external action again.
- **Acceptance Criteria:**
  1. `Service.Authorize` refuses any action whose `State` is not `model.ActionProposed` (returning a conflict/refusal error for `ActionAuthorized`, `ActionPendingSecondApproval`, `ActionSent`, `ActionConfirmed`, `ActionShadowed`, `ActionUndone`, `ActionVoid`, `ActionUnknown`).
  2. `Service.Execute` verifies `action.State == model.ActionAuthorized` before dispatching (including inside the SQLite/Postgres transaction where `UseAuthorization` runs so concurrent `Execute` calls cannot race).
  3. Add unit tests proving that re-calling `Authorize(previewID, ...)` on an already-confirmed or voided action is refused and cannot trigger a second `tgt.Send`.

---

### Gap 2 (HIGH — Point-in-Time Leakage): `forecast.ApplyCutoff`, `toolBacktest`, and `toolImpute` leak future observations into training and backtests

- **Evidence:**
  - `internal/forecast/series.go:113-135` (`ApplyCutoff`):
    - Line 113: `if strings.TrimSpace(asOf) == "" || len(stamps) != len(values)` silently returns all values with `DroppedFuture: 0, LeakageEvents: 0` when `as_of` is supplied on a series without timestamps (even when `refuseFuture == true`).
    - Lines 124–134: Inside the timestamp loop, any observation with an empty timestamp (`ts == ""`) or an unparseable timestamp (`parseTime(ts) != nil`) is **kept** instead of dropped or refused — a future row with a non-RFC3339 format (e.g., `2027/01/05` or Unix epoch) silently leaks into training even when `as_of` and `refuse_future: true` are set.
  - `internal/forecast/dispatch.go:260-263, 300-321` (`toolBacktest`):
    - Line 261–263 computes `period = DetectPeriod(observed)` over the **full** `observed` series (including all held-out folds).
    - Line 300 sets `foldPeriod := period`, and lines 309–311 only recompute `foldPeriod = DetectPeriod(train)` when `model == "auto"`. Every named model (`seasonal_naive`, `holt_winters`, `mstl`, etc.) receives the full-series leaked `period`.
    - Even when `model == "auto"`, line 321 scores `MASE(scoredActual, scoredPoint, train, period)` using the full-series leaked `period` instead of `foldPeriod`.
  - `internal/forecast/dispatch.go:526-544` (`toolImpute`): Calls `ParseSeries` directly without calling `ApplyCutoff`, silently ignoring `as_of` and `cutoff_index` and allowing `neighborDemand` to impute using future post-cutoff observations.
- **Why not already covered:** 0 mentions in `/workspace/reviews/*.md` or open issues `#858`–`#935+`.
- **Proposed Issue Title:** `Fail closed on unstamped/unparseable timestamps in forecast.ApplyCutoff and eliminate period/imputation lookahead in toolBacktest and toolImpute`
- **Proposed Issue Body:**
  > Three point-in-time leakage bugs allow future observations to influence forecasting and backtests:
  > 1. `ApplyCutoff` (`internal/forecast/series.go:113-135`) silently skips cutoff enforcement when `as_of` is set on an unstamped series and silently retains rows with empty or unparseable timestamps even when `refuseFuture` is true.
  > 2. `toolBacktest` (`internal/forecast/dispatch.go:260-321`) runs `DetectPeriod(observed)` across the entire series including holdout folds, leaking the period to all non-`auto` models and to `MASE` scaling even in `auto` mode.
  > 3. `toolImpute` (`internal/forecast/dispatch.go:526-544`) bypasses `pitObserved` / `ApplyCutoff`, silently ignoring `as_of` and `cutoff_index`.
- **Acceptance Criteria:**
  1. `ApplyCutoff` returns an error when `asOf != ""` and `len(stamps) != len(values)`, and fails closed (refuses when `refuseFuture == true`, or drops and counts as invalid/unverified) on empty or unparseable timestamps when `asOf != ""`.
  2. `toolBacktest` detects `foldPeriod = DetectPeriod(train)` inside each fold for **all** models whenever `requestedPeriod <= 0`, and passes `foldPeriod` to `MASE`.
  3. `toolImpute` applies `as_of` / `cutoff_index` via `pitObserved` before calling `ImputeStockouts`.
  4. Add unit tests proving (a) unparseable/missing timestamps cannot bypass `ApplyCutoff` with `as_of`, (b) `toolBacktest` period detection is invariant to future holdout values, and (c) `toolImpute` respects `as_of` / `cutoff_index`.

---

### Gap 3 (HIGH — Security / Symlink Traversal): `publicbench.IntakeChallenge` follows symlinks, bypassing `maxChallengeBytes` and reading arbitrary host files

- **Evidence:**
  - `internal/publicbench/challenge.go:57-90` (`IntakeChallenge`): Walks `root` with `filepath.WalkDir` and never checks `d.Type()&fs.ModeSymlink != 0`.
  - Line 66–73 calls `d.Info()` (which is `Lstat` on a symlink, returning the ~20-byte symlink path length, bypassing `maxChallengeBytes`), and line 78 calls `os.ReadFile(path)` (which follows the symlink and reads arbitrary host files outside `root`, including arbitrarily large files or sensitive files like `/etc/passwd` or credentials).
  - Accepted packs retain those symlinks in `ChallengePack.Files` for downstream evaluation.
- **Why not already covered:** Round 9-1 covered `EvaluateChallengePack` discarding `IsolatedEnv` and `PreparePublicSubmission` `OutDir`; `IntakeChallenge` symlink traversal has 0 mentions in `/workspace/reviews/*.md` or open issues `#858`–`#935+`.
- **Proposed Issue Title:** `Reject symlinks in publicbench.IntakeChallenge to prevent host file reads and size-cap bypass`
- **Proposed Issue Body:**
  > `IntakeChallenge` (`internal/publicbench/challenge.go:57-90`) does not reject symlinks during `filepath.WalkDir`. Because `d.Info()` inspects the symlink itself (`Lstat`), a symlink pointing to an arbitrary or huge host file bypasses `maxChallengeBytes` and is read by `os.ReadFile(path)`, and the pack is accepted with the symlink intact.
- **Acceptance Criteria:**
  1. Immediately refuse any directory entry in `IntakeChallenge` where `d.Type()&fs.ModeSymlink != 0` (and verify `root` itself and required files are not symlinks escaping `root`).
  2. Cap `os.ReadFile` reads with an `io.LimitReader` bounded by the remaining `maxChallengeBytes` budget.
  3. Add a unit test proving `IntakeChallenge` rejects a challenge pack containing a symlink (both relative escaping `root` and absolute).

---

### Gap 4 (HIGH — Integrity / Tamper Verification): `scorecard.Verify` fails open on tampered `scorecard.json` gates, empty `csv_sha256`, and edited CSV cell values

- **Evidence:**
  - `internal/scorecard/scorecard.go:676-701`: `Verify` rebuilds `rebuilt, tables := Build(recorded, ...)` on line 679, but then checks `scorecard["complete"]` (line 680), `scorecard["gates"]["fdr_passed"]` (line 694), and `scorecard["gates"]["holdouts_complete"]` (line 698) on the **untrusted on-disk `scorecard.json`** instead of comparing `scorecard` against `rebuilt`.
  - `internal/scorecard/scorecard.go:716-720`:
    ```go
    if want := mapString(nestedMap(manifest["csv_sha256"]), name); want != "" && want != digest {
    ```
    If `csv_sha256` is omitted or emptied in `manifest.json`, `want == ""` silently skips checksum verification instead of failing closed.
  - `internal/scorecard/scorecard.go:702-715`: Only checks `len(published) != len(tables[name])` (row count), never comparing CSV contents against `WriteCSV(columns[name], tables[name])`. Editing published CSV numbers (keeping row count unchanged) and clearing `manifest.json`'s `csv_sha256` passes `Verify` with zero errors.
- **Why not already covered:** Round 8-3 covered `scorecardDir` path traversal and Round 8-4 covered `ReplicationSummary` (`#930`); `scorecard.Verify` fail-open checks have 0 mentions in `/workspace/reviews/*.md` or open issues `#858`–`#935+`.
- **Proposed Issue Title:** `Fail closed in scorecard.Verify by requiring manifest CSV digests and verifying scorecard.json and CSV bytes against rebuilt recorded.json`
- **Proposed Issue Body:**
  > `scorecard.Verify` (`internal/scorecard/scorecard.go:663-731`) claims to fail closed on inconsistent artifacts, but:
  > 1. Checks `complete`, `fdr_passed`, and `holdouts_complete` on the on-disk `scorecard.json` without verifying that `scorecard.json` matches `rebuilt` from `recorded.json`.
  > 2. Skips CSV SHA-256 verification when `manifest["csv_sha256"][name]` is missing or empty (`want != ""`).
  > 3. Only compares CSV row counts against `tables[name]`, never verifying that CSV contents match `WriteCSV(columns[name], tables[name])`.
- **Acceptance Criteria:**
  1. Require a non-empty SHA-256 entry in `manifest["csv_sha256"]` for every file in `scorecardCSVFiles` and fail if any entry is missing or mismatches.
  2. Compare every published CSV file's normalized bytes against `WriteCSV(columns[name], tables[name])` and compare canonical `scorecard.json` (including `complete` and `gates`) against `rebuilt`.
  3. Add unit tests proving `Verify` fails when (a) `manifest.json` omits `csv_sha256`, (b) a single CSV cell value is modified with the same row count, or (c) `scorecard.json` flips `fdr_passed` to `true` while `recorded.json` failed FDR.

---

### Gap 5 (HIGH — Benchmark Methodology / Evaluation Validity): `benchmarks/proveit/runner.py` never runs Agent Factory's forecasting engine and violates bootstrap independence

- **Evidence:**
  - `benchmarks/proveit/runner.py:127-194` (`run_agent_factory_forecasts`) & `benchmarks/proveit/fixtures/offline-forecast/domain.yaml:1-36`:
    - `domain.yaml` defines `goal: Forecast the next observed value from the last available lag` with a single source `forecast`.
    - `runner.py:137-145` pre-computes `case["lag"]` (`history[-1]`) in Python and feeds it as `evidence: [{"name": "forecast", "value": case["lag"]}]` to `agent-factory eval` with `AGENT_FACTORY_PROVIDER=offline`, which simply echoes back `history[-1]`.
    - Agent Factory's actual forecasting engine (`internal/forecast`: `forecast_series`, `select_forecast_model`, etc.) is **never invoked**. Every published Prove It scorecard (`v1.3.3`–`v1.9.0`) is comparing a pre-computed naive lag-1 echo against real forecasting baselines (`seasonal_naive_24`, `holt_linear`, `prophet`, `lightgbm`).
  - `benchmarks/proveit/runner.py:118-124` (`_forecast_cases`):
    - Generates `n = 56` cases via `history = [40 + ((j + i) % 24) * 0.2 for j in range(72)]` and `actual = 40 + ((72 + i) % 24) * 0.2`.
    - All 56 cases are 1-step phase shifts of the **exact same deterministic 24-step periodic sawtooth** (only 24 unique points repeated 2.33x, zero noise), violating the independence assumption of the paired bootstrap (`MIN_PAIRED_N = 50`) in `benchmarks/proveit/lift.py:25-62`.
- **Why not already covered:** Prior reviews noted that `v1.9.0` ran in `offline` mode and flagged `ReplicationSummary` (`#930`) and fake learning curves (`#892`), but never flagged that `run_agent_factory_forecasts` echoes `history[-1]` instead of invoking `internal/forecast` or that `_forecast_cases(56)` repeats a single 24-point deterministic sawtooth.
- **Proposed Issue Title:** `Invoke Agent Factory's actual forecasting engine in proveit/runner.py and replace the repeated 24-point sawtooth with >=50 independent series`
- **Proposed Issue Body:**
  > `benchmarks/proveit/runner.py:127-194` (`run_agent_factory_forecasts`) does not invoke Agent Factory's forecasting tools (`forecast_series` / `select_forecast_model`). Instead, it passes `history[-1]` as pre-computed evidence to `offline-forecast/domain.yaml` under `AGENT_FACTORY_PROVIDER=offline`, which echoes `history[-1]`. In addition, `_forecast_cases(56)` (`runner.py:118-124`) generates 56 phase-shifted copies of a single deterministic 24-step sawtooth, so the paired bootstrap in `lift.py` (`MIN_PAIRED_N = 50`) resamples duplicated points rather than 50+ independent series.
- **Acceptance Criteria:**
  1. Update `run_agent_factory_forecasts` to invoke the `agent-factory` binary's real forecasting path (e.g., `forecast_series` / `select_forecast_model` with `model="auto"`) on each case's `history`, never passing pre-computed `lag` as an answer.
  2. Replace `_forecast_cases` with at least 50 genuinely independent seeded series (varying trend, seasonality, intermittency, and noise) or distinct real-dataset series so the paired bootstrap confidence intervals in `lift.py` are statistically valid.
  3. Add a test verifying that Agent Factory's forecast predictions on seasonal/trending series differ from naive lag-1 `history[-1]` and that all `N >= 50` cases have distinct histories.

---

### Gap 6 (MEDIUM — Algorithmic Correctness): `changepoint.PELT` prunes inside the inner loop and uses invalid `K = 0` pruning for negative `Cost: "var"` values

- **Evidence:**
  - `internal/changepoint/pelt.go:53-67`:
    ```go
    for _, s := range candidates {
        ...
        cost := f[s] + costFn(s, t)
        if cost+penalty < best {
            best = cost + penalty
            bestS = s
        }
        // PELT prune: keep s if it can still be optimal.
        if cost <= best {
            next = append(next, s)
        }
    }
    ```
    1. `if cost <= best` is evaluated **before** `best = f[t]` is finalized across all candidates, so early candidates are tested against stale `best` values (degrading pruning to O(n²)).
    2. More critically, `segmentCost` (`pelt.go:131`) for `Cost: "var"` returns `n * math.Log(math.Max(sse/(n-1), 1e-12))`, which is **negative** whenever segment variance `< 1` (e.g., rates, conversion ratios, fill rates in `[0, 1]`). Standard PELT pruning `f[s] + C(s,t) + K <= f[t]` with `K = 0` requires `C(s, t) + C(t, u) <= C(s, u)`, which fails when `C` can be negative (or non-shifted log-likelihood), allowing the true optimal changepoint to be pruned!
- **Why not already covered:** Issue `#932` (Round 8-4 Gap 8) covers `defaultPenalty` scale-invariance and `ClassifyChange` slope/seasonalCorr, not the in-loop pruning bug or negative variance-cost pruning violation in `pelt.go:53-67, 131`.
- **Proposed Issue Title:** `Fix PELT two-pass pruning and valid constant K for negative variance segment costs`
- **Proposed Issue Body:**
  > In `internal/changepoint/pelt.go:53-67`, PELT evaluates `if cost <= best` inside the same loop that computes `best = f[t]`, AND applies `K = 0` pruning to `Cost: "var"` (`pelt.go:131`), whose Gaussian log-variance cost `n * log(var)` is negative whenever variance `< 1`. With negative segment costs, `f[s] + C(s,t) <= f[t]` can prune the globally optimal segmentation.
- **Acceptance Criteria:**
  1. Compute `best = f[t]` across all candidates in pass 1, then prune in pass 2 using `f[s] + costFn(s, t) + K <= f[t]`.
  2. For `Cost: "var"`, either use a valid lower-bound shift / `K` that preserves the PELT pruning inequality (Killick et al. 2012: Gaussian MLE `C(s,t) = n * log(sse/n)` satisfies `C(s,t) + C(t,u) <= C(s,u)` with `K = 0` only when using MLE `sse/n` rather than `sse/(n-1)` — note `sse/(n-1)` violates subadditivity for small `n`!) or disable pruning when the inequality does not hold.
  3. Add a unit test comparing `PELT(..., Cost: "var")` against exact unpruned DP on sub-unit variance series (`var < 1`) and asserting identical optimal cost and changepoints.

---

### Gap 7 (MEDIUM — Evaluation Correctness): `benchmarks/phase13/harness/grade.py` greedy order-dependent matching lets a wrong-slice match steal gold from a later exact joint match

- **Evidence:**
  - `benchmarks/phase13/harness/grade.py:155-209` (`grade_predictions`):
    - Loops over `confirmed` predictions in input order. For each prediction, lines 164–173 pick the highest-scoring `gold_idx` across **all** `planted` patterns (including already-used ones), accepting `score = 1` (mechanism-only match with wrong slice) as a match.
    - Line 191 adds `gold_idx` to `used_gold` even when `slice_ok == False` (`joint == False`).
    - If prediction 0 has `(wrong slice, right mechanism)` and prediction 1 has `(right slice, right mechanism)`, prediction 0 claims `gold_idx` in `used_gold`, and prediction 1 is discarded on lines 177–190 as a `duplicate` with `joint_match: False`. This silently depresses `joint_hits`, `joint_recall`, `joint_precision`, and `joint_f1` and inflates `false_discoveries` purely based on prediction ordering.
- **Why not already covered:** Round 6-B reviewed `grade.py:140-220` for duplicate/timestamp-only counting and missed the order-dependent greedy gold-stealing bug; 0 mentions in `/workspace/reviews/*.md` or open issues `#858`–`#935+`.
- **Proposed Issue Title:** `Fix order-dependent greedy matching in phase13/harness/grade.py so partial matches cannot steal gold from exact joint matches`
- **Proposed Issue Body:**
  > `grade_predictions` (`benchmarks/phase13/harness/grade.py:155-209`) matches predictions sequentially in input order and marks `gold_idx` in `used_gold` even on a partial (mechanism-only, wrong-slice) match. A later exact joint match for the same planted pattern is then discarded as a duplicate, making `joint_recall`, `joint_precision`, `joint_f1`, and `false_discoveries` depend on prediction ordering.
- **Acceptance Criteria:**
  1. Match exact joint hits (`slice_ok and mech_ok`) in a first pass (or solve maximum-weight bipartite matching over `(pred_idx, gold_idx)` with weight 2 for joint, 1 for partial) before assigning partial matches, and prefer unused gold indices over already-used ones.
  2. Add a unit test asserting that `grade_predictions(labels, [wrong_slice_right_mech, exact_joint])` and `grade_predictions(labels, [exact_joint, wrong_slice_right_mech])` produce identical `joint_hits == 1`, `joint_recall`, `joint_precision`, and `false_discoveries`.

---

### Gap 8 (MEDIUM — Evaluation Correctness): `benchmarks/phase13/harness/bizvalue.py` credits `no_action` with 100% analyst time savings

- **Evidence:**
  - `benchmarks/phase13/harness/bizvalue.py:123-140` (`score`):
    - Line 124 computes `manual = alerts * manual_minutes_per_alert / 60.0`.
    - Lines 126–134 skip finding review when `method == "no_action"` (`reviewed = 0`, `review = 0.0`).
    - Line 136 computes `saved = manual - review = manual`, and line 139 subtracts `saved_usd` from `total` cost.
    - Thus `no_action` receives **100% of `analyst_hours_saved` and `analyst_savings_usd`** for doing nothing — outscoring any active detector (including the oracle!) on analyst savings.
- **Why not already covered:** Round 9-2 Gap 4 reported this exact bug in the Go package `internal/bizvalue/score.go:246-268`, but did **not** cover the Python benchmark harness copy in `benchmarks/phase13/harness/bizvalue.py:123-140` (0 mentions in `/workspace/reviews/*.md` or open issues `#858`–`#935+`).
- **Proposed Issue Title:** `Fix inverted analyst-savings formula for no_action in benchmarks/phase13/harness/bizvalue.py`
- **Proposed Issue Body:**
  > `benchmarks/phase13/harness/bizvalue.py:123-140` has the same inverted analyst-savings bug recently identified in `internal/bizvalue/score.go`: when `method == "no_action"`, `review` is `0`, so `saved = manual - review` credits `no_action` with 100% of `analyst_hours_saved` and `analyst_savings_usd`, inflating its `net_value` above methods that actually review findings.
- **Acceptance Criteria:**
  1. Set `analyst_hours_saved = 0.0` and `analyst_savings_usd = 0.0` for `method == "no_action"` (and zero-finding methods) in `benchmarks/phase13/harness/bizvalue.py`, matching the Go `internal/bizvalue` fix.
  2. Add a Python unit test asserting `no_action` receives `0.0` analyst hours saved and cannot beat the oracle on analyst savings.

---

## Deduplication Log (Independently Found, Already Covered)

The following issues were independently identified during code review and dropped because prior rounds or open issues already track them:

| Finding | Covered By |
| --- | --- |
| `changepoint.BOCPD` constant hazard fixes `growth[0] == hazard` so default `thresh=0.5` never triggers | Round 7 Gap 3 (`#904`) |
| `discovery.seriesPValue` ignores `n` (`0.5^support`) & `holdoutSupportsFound` `zero_run` `asFloatVal(string)==0` | Round 8-2 Gap 8 |
| `discovery.HoldoutSupportsQuery` / `holdoutSupportsFound` `hit.Support >= 2` bypass | Round 4-B |
| `discovery.sqlLooksReadOnly` whitespace bypass + `executeDiscoverySQLSchema` missing `PRAGMA query_only` & `QueryContext` | Round 8-2 Gap 9 & Pass 3 |
| `forecast.ImputeStockouts` single-pass `flags` bug biases future stockout neighbors | Round 5-B Gap B4 |
| `forecast.ReconcileMinT` infinite recursion on cyclic hierarchy | Round 8-4 Gap 13 (`#931`) |
| `actions.Execute` `c.Tainted && RequireApproval && dec.ID == ""` dead code & standing permission bypass | Round 8-2 |
| `evaluator.ProtectedPath` relative path bypass (`holdout/...`, `sealed/...`) | Round 8-4 Gap 4 (`#929`) |
| `eval.RunSIFT` ignores `Evaluate` when `Judge == nil`, ignores `BudgetUSD`, leaf-only `Lstat` in `GuardCandidatePatch` | Round 8-4 Gap 10 (`#927`) |
| `scorecard.ReplicationSummary` fabricates `N=3` from single run | Round 8-4 (`#930`) |
| `scorecard.scorecardDir` path traversal in `Load(version)` | Round 8-3 |
| `publicbench.AUPRC` non-deterministic tie handling | Round 8-4 Gap 11 (`#932`) |
| `supply/sigstore.go` airgap untrusted `integratedTime` & substring `leafHasOIDCIssuer` | Round 8-3 Gap 4 |
