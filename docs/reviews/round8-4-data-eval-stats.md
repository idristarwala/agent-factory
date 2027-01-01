# Round 8-4 Independent Code Review: Data, Eval & Statistics Slice

**Commit reviewed:** `origin/main` at `1852ee1` (shallow clone in `/tmp/r8-4`)
**Date:** 2027-01-01
**Packages reviewed line by line:** `internal/store` (all 34 non-test files + SQL/tenant/migration/transaction checks), `internal/streams`, `internal/eval`, `internal/rca`, `internal/scorecard`, `internal/reports`, `internal/publicbench`, `internal/replication`, `internal/evaluator`, `internal/changepoint` (beyond the known BOCPD bug), `internal/timeseries`, `internal/forecast`.

## Verdict

**Material new gaps: YES**

Thirteen material, previously unfiled bugs and vulnerabilities were identified across SQL/PostgreSQL execution, multi-tenant secret rotation, anti-tampering guards, evaluation integrity, path traversal, and core statistical/forecasting math. All findings were formed independently first and then deduped against all 17 files in `/workspace/reviews/*.md` and GitHub issues `#858-#906`. Numerical and behavioral claims were reproduced directly against `origin/main` (`1852ee1`).

---

## Findings

### Gap 1 (CRITICAL / HIGH): PostgreSQL syntax error in `Store.ClaimWork` (`FOR UPDATE SKIP LOCKED LIMIT 1`) and unfenced work-queue updates

- **Severity:** High (complete worker-queue outage on PostgreSQL + TOCTOU fencing race)
- **Evidence:**
  - `internal/store/strict.go:275-279`:
    ```go
    if s.dialect == Postgres {
        query += ` FOR UPDATE SKIP LOCKED LIMIT 1`
    } else {
        query += ` LIMIT 1`
    }
    ```
    In PostgreSQL grammar, `LIMIT 1` must precede `FOR UPDATE SKIP LOCKED`. Putting `LIMIT 1` after `FOR UPDATE SKIP LOCKED` raises `ERROR: syntax error at or near "LIMIT"` on every `ClaimWork` call against Postgres.
  - `internal/store/strict.go:310-320` (`CompleteWork`), `345-352` (`FailWork`), `387-394` (`DeadLetterWork`), `532-542` (`RenewLease`): Each reads `fencing_token` without `FOR UPDATE` and executes `UPDATE work_queue ... WHERE id = ? AND COALESCE(tenant_id, '') = ?` without `AND fencing_token = ?`. Under PostgreSQL `ReadCommitted` (`store.go:985`), if a lease expires and another worker claims the job between the `SELECT` and `UPDATE`, the stale worker overwrites the new worker's active job state.
- **Why not already covered:** Prior worker-pool issue `#898` (round 5) covers context detachment, dead worker restart, and default-tenant polling; `#906` (round 7) covers `scheduler_leases` in `leases.go`. Neither cites the PostgreSQL SQL syntax error in `ClaimWork` or the unfenced `UPDATE` queries in `strict.go`.
- **Proposed Issue Title:** `Fix PostgreSQL syntax error in Store.ClaimWork and enforce atomic fencing checks on work_queue updates`
- **Proposed Issue Body & Acceptance Criteria:**
  - Fix `ClaimWork` in `internal/store/strict.go` to emit `LIMIT 1 FOR UPDATE SKIP LOCKED` on PostgreSQL.
  - Add `AND fencing_token = ?` (and `FOR UPDATE` on Postgres or check `RowsAffected() == 1`) to `CompleteWork`, `FailWork`, `DeadLetterWork`, and `RenewLease` in `internal/store/strict.go`.
  - **Acceptance criteria:**
    - Unit test asserting the generated Postgres SQL for `ClaimWork` places `LIMIT 1` before `FOR UPDATE SKIP LOCKED` (and Postgres integration test claiming/completing work succeeds).
    - Concurrency test proving a stale worker's `CompleteWork` / `FailWork` / `DeadLetterWork` / `RenewLease` cannot mutate a row whose `fencing_token` changed concurrently.

---

### Gap 2 (HIGH): Ground-truth `"truth"` label leaked directly into LLM prompt snapshot in `eval.RunLiveComparison` + hardcoded `too_wide` verdict in `eval.RunPlanted`

- **Severity:** High (evaluation integrity / direct label leakage)
- **Evidence:**
  - `internal/eval/eval.go:121, 140, 159`: Every generated case map includes `"truth": truth`.
  - `internal/eval/eval.go:562-569` (`runLiveAnswers`):
    ```go
    resp, err := provider.Complete(context.Background(), providers.Request{
        Purpose: "evaluate", Instructions: label + ": " + joinNotes(notes),
        Snapshot: caze, Lessons: notes, AllowedAnswers: allowedFor(domain),
    })
    ```
    Passing `Snapshot: caze` sends the ground-truth `"truth"` key verbatim to the LLM being evaluated. Moreover, both `runLiveBaseline` (line 554) and `runLiveFactory` (line 558) invoke the same `runLiveAnswers` helper without running Agent Factory's engine.
  - `internal/eval/eval.go:348, 409-412` (`RunPlanted` / `gate`):
    ```go
    if kind == "too_wide" {
        _, _ = f.HoldLesson(lesson.ID, "scope too wide")
        return "held", nil
    }
    ```
    Hardcodes the `"held"` outcome for `too_wide` while reporting `"hardcoded_scores": false` and `"assessment_source": "replay"` on line 348.
- **Why not already covered:** Earlier reviews noted `eval.go` uses synthetic generators, but no prior review or issue flagged the direct `"truth"` leakage in `RunLiveComparison` or the hardcoded `too_wide` return in `RunPlanted`.
- **Proposed Issue Title:** `Strip ground-truth labels from eval.RunLiveComparison snapshots and remove hardcoded too_wide outcome in eval.RunPlanted`
- **Proposed Issue Body & Acceptance Criteria:**
  - Strip `truth` (and `split`) from the snapshot passed to `provider.Complete` in `runLiveAnswers`, and route `runLiveFactory` through the real `engine.Factory` pipeline rather than a single prompt.
  - Remove the hardcoded `if kind == "too_wide"` short-circuit in `gate()` so `too_wide` is judged strictly by replay/scope assessment evidence.
  - **Acceptance criteria:**
    - Test using a recording provider verifying that `Request.Snapshot` never contains `"truth"` (or any sealed label key) during `RunLiveComparison`.
    - Test verifying `RunPlanted` evaluates `too_wide` through the actual lesson-gating path without special-casing on `kind == "too_wide"`.

---

### Gap 3 (HIGH): Cross-tenant webhook secret corruption in `Store.RotateSecrets`

- **Severity:** High (multi-tenant security / data corruption)
- **Evidence:**
  - `internal/store/lifecycle.go:325-351`:
    ```go
    rows, err := s.db.Query(`SELECT id, secret FROM inbound_triggers WHERE secret IS NOT NULL AND secret <> ''`)
    ...
    if _, err := s.db.Exec(s.q(`UPDATE inbound_triggers SET secret = ? WHERE id = ?`), rotated, item.id); err != nil {
    ```
    `inbound_triggers` has composite primary key `(tenant_id, id)`. Selecting without `tenant_id` and updating `WHERE id = ?` without `AND tenant_id = ?` overwrites Tenant A's webhook secret with Tenant B's rotated secret whenever two tenants share a trigger ID. (Compare `rotateConnectorSecrets()` in `internal/store/connector_secrets.go:84-119`, which properly selects and filters by `tenant_id`.)
- **Why not already covered:** Round 4 cited `lifecycle.go:75-155` for archive retention mixing (`#886`), and round 6 added an S3 upload timeout to `#886`. `RotateSecrets()` at lines 325-351 was never cited.
- **Proposed Issue Title:** `Scope inbound_triggers secret rotation by tenant_id in Store.RotateSecrets`
- **Proposed Issue Body & Acceptance Criteria:**
  - Select `tenant_id, id, secret` from `inbound_triggers` and update with `WHERE tenant_id = ? AND id = ?`.
  - Check `rows.Err()` after iterating `rows.Next()`.
  - **Acceptance criteria:**
    - Multi-tenant test creating two triggers with the same `id` under `tenant-a` and `tenant-b` with distinct secrets, calling `RotateSecrets()`, and verifying both tenants decrypt their own distinct secrets afterward.

---

### Gap 4 (HIGH): Anti-tampering bypass in `evaluator.ProtectedPath` for relative paths

- **Severity:** High (evaluation security / holdout & grader write protection bypass)
- **Evidence:**
  - `internal/evaluator/manifest.go:20-24, 115-137`:
    `NormalizePath` replaces backslashes and strips leading `"./"` (and does not call `path.Clean`), while `ProtectedPath` matches markers with leading slashes: `"/holdout"`, `"/heldout"`, `"/sealed"`, `"/grader"`, `"/graders/"`, `"/checks/"`.
  - Reproduced on `origin/main` (`1852ee1`):
    - `evaluator.ProtectedPath("holdout/answers.json") == false`
    - `evaluator.ProtectedPath("./holdout/answers.json") == false`
    - `evaluator.ProtectedPath("sealed/labels.csv") == false`
    - `evaluator.ProtectedPath("grader/eval.go") == false`
    - `evaluator.ProtectedPath("checks/rubric.yaml") == false`
- **Why not already covered:** `round5-B-verification-eval.md` marked `internal/evaluator/manifest.go` "Clean fail-closed", missing that relative paths (and `./`-prefixed paths) completely bypass `ProtectedPath`.
- **Proposed Issue Title:** `Fix evaluator.ProtectedPath to clean paths and match relative holdout, sealed, grader, and checks paths`
- **Proposed Issue Body & Acceptance Criteria:**
  - Normalize paths with `path.Clean` (after slash normalization), prefix with `"/"` before matching directory-segment markers (or match path segments directly), and reject `..` traversal segments.
  - **Acceptance criteria:**
    - Table-driven unit tests proving `ProtectedPath` returns `true` for `"holdout/answers.json"`, `"./holdout/answers.json"`, `"sealed/labels.csv"`, `"grader/eval.go"`, `"checks/rubric.yaml"`, `"a/../holdout/x"`, and Windows-style `"holdout\answers.json"`, while returning `false` for ordinary workspace paths.

---

### Gap 5 (HIGH): Fabricated N=3 worst-of-N replication summary in Prove It scorecard

- **Severity:** High (honest evaluations / fabricated benchmark claim)
- **Evidence:**
  - `internal/scorecard/scorecard.go:592-605`:
    ```go
    func ReplicationSummary(rows []map[string]any) map[string]any {
        ...
        metrics = append(metrics, map[string]any{
            "dataset_id": row["dataset_id"], "metric": row["metric"],
            "n": 3, "mean": score, "worst": score,
        })
    }
    ```
  - `internal/engine/scorecard.go:65-68`:
    ```go
    if recorded["replication"] == nil {
        tablesPreview := scorecard.CSVTables(recorded)
        recorded["replication"] = scorecard.ReplicationSummary(tablesPreview["datasets.csv"])
    }
    ```
    Whenever `recorded["replication"]` is absent, `GenerateProveItScorecard` synthesizes an `N=3` worst-of-N replication table from a single run's `datasets.csv` rows with `mean == worst == single_run_score`, misrepresenting single-run results as 3-way replicated in `SCORECARD.md` and `scorecard.json`.
- **Why not already covered:** Round 5 flagged fake learning curves (`#892`) and earlier rounds flagged Generality Index; `scorecard.ReplicationSummary` fabricating `n: 3` from single-run rows was never cited.
- **Proposed Issue Title:** `Stop fabricating N=3 replication summaries from single-run scorecard rows in scorecard.ReplicationSummary`
- **Proposed Issue Body & Acceptance Criteria:**
  - Remove the synthetic `n: 3` fabrication from `scorecard.ReplicationSummary` and `GenerateProveItScorecard`. Only emit a replication section when real multi-run `replication` records exist (with actual `n`, `mean`, and `worst` from `internal/replication`); otherwise omit it or mark replication as `not_run` (`n: 1`).
  - **Acceptance criteria:**
    - `GenerateProveItScorecard` with `recorded["replication"] == nil` never emits `n: 3` or claims worst-of-3 replication in `scorecard.json` or `SCORECARD.md`.
    - Test verifying that real multi-run replication data with differing scores renders the true `n`, `mean`, and `worst`.

---

### Gap 6 (HIGH): Path traversal in `scorecard.Load` / `scorecardDir` reachable via `/api/reports/scorecard/{version}`

- **Severity:** High (security / arbitrary directory read & walk)
- **Evidence:**
  - `internal/scorecard/scorecard.go:607-616, 773-789`: `scorecardDir(version)` computes `filepath.Join(repoRootGuess(), "benchmarks", "proveit", "scorecards", "v"+strings.TrimPrefix(version, "v"))` without validating `version` or confining the resulting path to `benchmarks/proveit/scorecards`. `Load` then reads `scorecard.json`, `SCORECARD.md`, `manifest.json`, and calls `Verify(dir, ...)` (which walks `dir` with `ScanPublication`).
  - `internal/api/reports.go:111-125`: `scorecardReportByVersion` passes `r.PathValue("version")` directly to `engine.LoadProveItScorecard(version)` without `confine.SafeSegment` (unlike `internal/api/proveit.go:222`, which does call `confine.SafeSegment`).
- **Why not already covered:** No prior review or issue cited path traversal in `scorecard.Load` / `scorecardDir` or the missing `confine.SafeSegment` check in `internal/api/reports.go:111-125`.
- **Proposed Issue Title:** `Validate scorecard version segment in scorecard.Load and /api/reports/scorecard/{version} to prevent path traversal`
- **Proposed Issue Body & Acceptance Criteria:**
  - Enforce `confine.SafeSegment` (or strict semver/alphanumeric segment validation + root containment check) inside `scorecard.Load` / `scorecardDir` AND in `internal/api/reports.go:scorecardReportByVersion`.
  - **Acceptance criteria:**
    - Unit test proving `scorecard.Load("../..")`, `scorecard.Load("v/../../../tmp")`, and HTTP `GET /api/reports/scorecard/..%2F..%2Ftmp` fail closed with 400/error and never escape `benchmarks/proveit/scorecards`.

---

### Gap 7 (HIGH): Double-counted and phase-scrambled seasonal forecasts in `forecast.MSTL`

- **Severity:** High (wrong forecasting math on multi-season and non-divisible-length series)
- **Evidence:**
  - `internal/forecast/models.go:371-401`: `MSTL` sums every period's seasonal component into one combined `season` slice (`season[i] += comp[i]`), then in the forecast loop (lines 392-397) iterates `for _, p := range periods` and adds `seasonalAt(history, season, p, n+h)` once per period — multiplying the combined seasonal amplitude by `len(periods)` and scrambling phases across periods.
  - `internal/forecast/models.go:423-428`: `seasonalAt` returns `season[(idx-period)%len(season)]` (wrapping modulo `len(season)` instead of modulo `period`). Whenever `len(history) % period != 0`, every forecast step at horizon `h >= period` pulls from the wrong seasonal phase.
  - Reproduced on `origin/main` (`1852ee1`):
    - 1-season sine (`n=24, period=7`): at `h=7`, true value is `104.34` (phase `(24+7)%7 = 3`), `forecast.MSTL` returns `100.00` (phase `0`).
    - 2-season sine (`n=30, periods=[7,10]`): at `h=0`, true value is `109.75`, `forecast.MSTL` returns `107.16` and diverges further across the horizon.
- **Why not already covered:** No prior review or issue cited `internal/forecast/models.go:371-428` (`MSTL` / `seasonalAt`).
- **Proposed Issue Title:** `Fix seasonal component double-counting and phase wraparound in forecast.MSTL`
- **Proposed Issue Body & Acceptance Criteria:**
  - Keep each period's seasonal profile `comp[p]` (length `p`) separate during decomposition, and for forecast step `h` add `comp[p][(n+h)%p]` once per period `p`.
  - **Acceptance criteria:**
    - Unit tests on a pure 1-season series with `len(history) % period != 0` and `horizon > 2*period`, and a pure 2-season series (`periods=[7, 10]`), verifying `MSTL` forecasts match true seasonal values within tight tolerance (`< 1e-2`).

---

### Gap 8 (HIGH): Scale-broken `changepoint.PELT` default penalty blinds detection on all retail rate/ratio metrics, plus phase-misaligned `seasonalCorr` in `ClassifyChange`

- **Severity:** High (silent failure of change-point detection on rates/ratios + false seasonality classifications)
- **Evidence:**
  - `internal/changepoint/pelt.go:96-107`:
    ```go
    return math.Max(3*math.Log(n)*v, 2*math.Log(n))
    ```
    The unscaled floor `2*math.Log(n)` (`9.21` for `n=100`) exceeds the entire series SSE `n*v` for any bounded rate/ratio metric (return rate, conversion rate, shrink rate, stockout rate, margin).
    Reproduced on `origin/main` (`1852ee1`): a 10x return-rate jump from `0.02` to `0.20` at `t=50` (`n=100`) yields `ChangePoints: []` (`penalty=9.2103`, total SSE `0.81`).
  - `internal/changepoint/classify.go:205-238`: `seasonalCorr(left, right, period)` calls `seasonalProfile(left, period)` and `seasonalProfile(right, period)`, both indexing `i % period` from `i = 0`. Whenever `len(left) % period != 0`, `left` and `right` are phase-misaligned.
    Reproduced on `origin/main` (`1852ee1`): `ClassifyChange` on a completely stationary weekly sine wave at `index=10, period=7` reports `kind="seasonality", effect=-0.9010, confidence=1.9010`.
  - `internal/changepoint/classify.go:64, 148`: `slope` shift thresholds (`0.45` and `0.2`) are unscaled absolute slopes, blinding small-scale series and over-triggering on large-scale series (e.g. revenue in dollars).
- **Why not already covered:** Issue `#904` (round 7) covers only `bocpd.go`. `pelt.go` and `classify.go` have never been cited in any prior review or issue.
- **Proposed Issue Title:** `Make changepoint.PELT penalty and ClassifyChange slope scale-invariant, and fix seasonalCorr phase alignment`
- **Proposed Issue Body & Acceptance Criteria:**
  - Remove the unscaled `2*math.Log(n)` floor from `defaultPenalty` (scale strictly by series variance / noise variance, with a quiet-series guard based on relative variance or near-constant check).
  - Align `seasonalProfile` phase using original series indices (`(offset + i) % period`) in `seasonalCorr`.
  - Normalize `slope` shift thresholds by series scale (e.g. `stdev` or `MAD` per step).
  - **Acceptance criteria:**
    - Unit test proving `PELT` detects a `0.02 -> 0.20` rate shift with default options while staying quiet on a constant series.
    - Unit test proving `ClassifyChange` does not report `"seasonality"` on a stationary periodic series when `index % period != 0`.
    - Unit test proving `DetectRegimes` detects a slope change consistently whether the series is scaled by `1e-3` or `1e6`.

---

### Gap 9 (MEDIUM): `timeseries.ScoreSubsequences` flags normal repeated motifs as top discords due to two-sided `RobustZ`

- **Severity:** Medium (inverted anomaly ranking in subsequence discord detection)
- **Evidence:**
  - `internal/timeseries/subseq.go:30-35`:
    `scores[i] = round6(math.Max(RobustZ(pointMP[i], medMP, madMP), RobustZ(pointPCA[i], medPCA, madPCA)))`
    Both Matrix Profile distance (`pointMP`) and Sub-PCA reconstruction error (`pointPCA`) are one-sided: only values **above** the median are anomalous; values far **below** the median are the most normal/repeated motifs. Because `RobustZ` uses `math.Abs(value - med)` (`robust.go:71`), clean motifs with low MP distance receive high positive anomaly scores and can be returned as `Discords`.
  - Reproduced on `origin/main` (`1852ee1`): a clean repeated motif at `index=14` with `pointMP=0.218` (well below the median) gets `score=1.682`.
- **Why not already covered:** `internal/timeseries/subseq.go` was never cited in any prior review or issue.
- **Proposed Issue Title:** `Use one-sided upper robust z-score in timeseries.ScoreSubsequences so normal motifs are not flagged as discords`
- **Proposed Issue Body & Acceptance Criteria:**
  - Replace two-sided `RobustZ` in `ScoreSubsequences` with a one-sided upper score `max(0, (value - med) / (1.4826 * mad))`.
  - **Acceptance criteria:**
    - Unit test with a noisy background series containing two identical repeated motifs and one planted discord, asserting the motifs receive score `0` and are excluded from `Discords` while the discord is ranked top.

---

### Gap 10 (MEDIUM): `eval.RunSIFT` ignores `Evaluate` scores when `Judge` is nil, ignores `BudgetUSD`, and only checks leaf symlinks in `GuardCandidatePatch`

- **Severity:** Medium (prompt/skill optimizer selects wrong winner + symlink guard gap)
- **Evidence:**
  - `internal/eval/sift.go:155-183`: When `hooks.Judge == nil`, `comparisons` is empty, so `BradleyTerryMM` assigns identical uniform strengths to every candidate and `RunSIFT` always returns `kept[0]` (the seed), completely ignoring `kept[i].Score` computed by `hooks.Evaluate`.
  - `internal/eval/sift.go:27, 99-184`: `cfg.BudgetUSD` is accepted in `SIFTConfig` but never checked anywhere in `RunSIFT`.
  - `internal/eval/sift.go:81-93`: `GuardCandidatePatch` only calls `os.Lstat(full)` on the leaf path, not on existing parent directories, so a symlinked subdirectory pointing outside `root` bypasses the containment check.
- **Why not already covered:** `internal/eval/sift.go` was never cited in any prior review or issue.
- **Proposed Issue Title:** `Fix eval.RunSIFT ranking without pairwise judge and harden GuardCandidatePatch against parent-dir symlinks`
- **Proposed Issue Body & Acceptance Criteria:**
  - When `hooks.Judge == nil`, rank `kept` by `Score` descending (breaking ties deterministically) rather than feeding an empty comparison list to `BradleyTerryMM`.
  - Resolve existing ancestor directories with `filepath.EvalSymlinks` in `GuardCandidatePatch` and verify the resolved path stays inside `root`.
  - **Acceptance criteria:**
    - Unit test for `RunSIFT` with `Judge: nil` and a candidate scoring higher than the seed, asserting the higher-scoring candidate wins.
    - Unit test for `GuardCandidatePatch` rejecting a write through a symlinked parent directory escaping `root`.

---

### Gap 11 (MEDIUM): `publicbench.AUPRC` mishandles tied scores (can report `1.0` for constant all-zero detector)

- **Severity:** Medium (inflated public benchmark metric)
- **Evidence:**
  - `internal/publicbench/metrics.go:55-86`: `AUPRC` sorts by `rows[i].s > rows[j].s` with unstable `sort.Slice` and accumulates precision point-by-point without grouping equal scores (unlike `internal/timeseries/vus.go:95-114`, which groups ties).
  - Reproduced on `origin/main` (`1852ee1`): `publicbench.AUPRC([]float64{0, 0, 0, 0}, []int{1, 1, 0, 0}) == 1.0000` instead of the `0.5` base rate.
- **Why not already covered:** `internal/publicbench/metrics.go` was never cited in any prior review or issue.
- **Proposed Issue Title:** `Group tied scores in publicbench.AUPRC so constant or tied detectors cannot score above base rate`
- **Proposed Issue Body & Acceptance Criteria:**
  - Group equal scores together (matching `timeseries.VUS`'s `rankGroups` + group-level average precision) in `publicbench.AUPRC`.
  - **Acceptance criteria:**
    - Unit test asserting `AUPRC([]float64{0, 0, 0, 0}, []int{1, 1, 0, 0}) == 0.5` and `AUPRC([]float64{0, 0, 0, 0}, []int{0, 0, 1, 1}) == 0.5`.

---

### Gap 12 (MEDIUM): `streams.Local.Wait` lost-wakeup race on PostgreSQL and `streams.HTTP.Wait` swallows HTTP error statuses

- **Severity:** Medium (long-poll hangs on Postgres / silent error swallowing on remote streams)
- **Evidence:**
  - `internal/streams/local.go:118-142`: `Wait` calls `l.Read()` BEFORE `l.Subscribe(id)`. Any append between `Read()` and `Subscribe()` is missed; on PostgreSQL where `poll == nil` (line 139), `Wait` hangs for the entire `timeout` duration even though the message is already committed. (Also subscribes to `Store.SubscribeNotify("stream")` twice — once in `Subscribe` and once directly in `Wait`.)
  - `internal/streams/http.go:176-183`: `HTTP.Wait` never checks `resp.StatusCode >= 300`, silently returning an empty/error-body `ReadResult` with `err == nil` on 401/403/404/500 responses.
- **Why not already covered:** Issue `#902` (round 7) covers tenant rebinding and subscriber tenant isolation in `streams.Local`, not the `Read`-before-`Subscribe` lost-wakeup race or `HTTP.Wait` swallowing HTTP error codes.
- **Proposed Issue Title:** `Fix lost-wakeup race in streams.Local.Wait on Postgres and check HTTP status codes in streams.HTTP.Wait`
- **Proposed Issue Body & Acceptance Criteria:**
  - In `streams.Local.Wait`, subscribe before calling `Read()` (and remove the redundant second `SubscribeNotify` subscription).
  - In `streams.HTTP.Wait`, return an error when `resp.StatusCode >= 300` (and bound `io.ReadAll` with `io.LimitReader`).
  - **Acceptance criteria:**
    - Test verifying `HTTP.Wait` returns a non-nil error on HTTP 401/404/500.
    - Test verifying `Local.Wait` subscribes before reading and does not double-subscribe to store notifications.

---

### Gap 13 (MEDIUM): `forecast.CRPSFromQuantiles` off by 2x and `forecast.ReconcileMinT` stack-overflows on cyclic hierarchies

- **Severity:** Medium (50% underreported probabilistic error + DoS/panic on invalid input)
- **Evidence:**
  - `internal/forecast/metrics.go:96-105`: `CRPSFromQuantiles` returns `mean(Pinball)` instead of `2 * mean(Pinball)` (unlike `WQL` on line 92, which correctly includes the factor of `2`). Reproduced on `origin/main` (`1852ee1`): for point mass `q=8, y=10`, true CRPS is `|10-8| = 2.0`, `CRPSFromQuantiles` returns `1.0`.
  - `internal/forecast/hierarchy.go:71-93`: Recursive `fill(id)` has no cycle detection; a cyclic `Parent` graph (e.g. `A -> B -> A`) causes unbounded recursion and a stack-overflow crash.
- **Why not already covered:** `round6-B-verification-eval.md` marked `metrics.go` clean without noticing the missing 2x factor; `hierarchy.go` cycle panic has never been cited.
- **Proposed Issue Title:** `Fix 2x factor in forecast.CRPSFromQuantiles and reject cyclic hierarchies in forecast.ReconcileMinT`
- **Proposed Issue Body & Acceptance Criteria:**
  - Multiply average pinball loss by `2` in `CRPSFromQuantiles`.
  - Track visiting nodes in `ReconcileMinT`'s `fill` traversal and return a clean error on cycles (and reject duplicate node IDs).
  - **Acceptance criteria:**
    - Unit test asserting `CRPSFromQuantiles` on a point mass equals MAE (`|y - q|`).
    - Unit test asserting `ReconcileMinT` returns an error (no panic) on self-parent and 2-node cycles.
