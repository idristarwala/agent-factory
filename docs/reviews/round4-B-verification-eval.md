# Round 4 Deep Review — Area B: Verification, Leakage & Evaluation Validity

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `0a72c58914e3343bc0468560b68c16562652ee37` (`origin/main`, detached HEAD at `/tmp/review-B`), plus open PR #829 (`origin/grok/765-live-domain-proof`).  
**Scope:** Statistical and causal soundness, multiple-testing/FDR control, held-out and temporal leakage across discovery/steward/forecasting/learning/benchmarks, benchmark anti-gaming, reproducibility, baselines, and published benchmark claims vs. code.  
**Prior artifacts reviewed (no duplicates repeated):** Pass 1–3 reviews (`agent-factory-goal-review-*.md`), Epic #858 (#859–#875), Epics #830 and #848 (#849, #857), and PR #829.

---

## Verdict: **Material New Gaps: YES**

Five material gaps (1 Critical, 3 High, 1 Medium) were verified in the codebase and open PR #829 that are **not** covered by Passes 1–3 or by issues #858–#875, #830, #848, #849, or #857.

---

## Material New Gaps

### Gap 1 (CRITICAL): Holdout replication is silently bypassed by `hit.Support >= 2`, `EventOver`, and `len(out) < 1`

**Evidence:**
- `internal/discovery/agent.go:815-824` (`HoldoutSupportsQuery`):
  ```go
  if cand.Effect == 0 || hit.Effect == 0 || (cand.Effect > 0) == (hit.Effect > 0) {
      if hit.PValue <= learning.DefaultAlpha || hit.Support >= 2 {
          return true
      }
  }
  ```
  Any discovery SQL/Starlark query that returns $\ge 2$ rows for the candidate slice on holdout passes holdout replication **even when `hit.PValue == 1.0`** (and when `cand.Effect == 0 || hit.Effect == 0`, direction agreement is skipped too).
- `internal/discovery/detect.go:317-331` (`holdoutSupportsFound`): repeats the identical `return hit.PValue <= learning.DefaultAlpha || hit.Support >= 2` bypass.
- `internal/discovery/agent.go:800-802, 827-829` and `internal/discovery/event.go:135-143` (`sliceStillReports`): when `cand.EventOver` is true, holdout confirmation only checks that $\ge 2$ rows exist in holdout with a numeric value for the measure—zero statistical or effect-size verification.
- `internal/discovery/detect.go:391-393` (`HoldoutEffectAgrees`): when `len(out) < 1` (e.g., whole-series level shift with no comparison rows), returns `len(in) >= 8` with no significance or effect check.

**Why this matters:** Even after #867 fixes `splitHoldout` (`i%10 >= 7`) and `DiscoveryEffectPasses`, the actual holdout replication gate still auto-confirms non-significant findings on holdout whenever a slice has 2+ rows.

**Proposed issue (or amendment to #867 if still unmerged):**
- **Title:** `Remove statistical bypasses in discovery holdout replication (Support >= 2, EventOver, empty comparison slice)`
- **Body:**
  > `HoldoutSupportsQuery` (`internal/discovery/agent.go:815-824`) and `holdoutSupportsFound` (`internal/discovery/detect.go:317-331`) pass holdout confirmation whenever `hit.Support >= 2`, ignoring `hit.PValue`, and skip effect-direction checks when either effect is 0. Likewise, `sliceStillReports` (`internal/discovery/event.go:135-143`) passes `EventOver` findings on `n >= 2` rows, and `HoldoutEffectAgrees` (`internal/discovery/detect.go:391-393`) passes when `len(out) < 1 && len(in) >= 8`.
  > Require holdout confirmation to pass both statistical significance (with autocorrelation-aware p-value) and effect-size/direction agreement for slice queries, and require an actual change-point or sustained post-shift level test for `LevelShift` / `EventOver` findings. Add regression tests where a noisy slice with `Support >= 2` and `PValue > 0.05` on holdout is rejected.

---

### Gap 2 (HIGH): Post-selection FDR denominator failure and i.i.d. p-values on autocorrelated time series

**Evidence:**
- **Selective-inference FDR failure:** `internal/discovery/loop.go:1203-1215` (`VerifyDiscoveryFindings`) and `internal/engine/proveit.go:220-232` (`ConfirmDiscovery`) run `learning.AdjustPValues(raw, "benjamini_yekutieli")` and `learning.EBHFromP(raw, learning.DefaultAlpha)` **only over `len(found)` / `len(candidates)`**—the few surviving candidates emitted at the end—not over the total number of hypotheses/slices/queries tested across turns, SQL `GROUP BY` groups, or swarm partitions. In `internal/engine/proveit.go:225`, `f.ListHypotheses` counts `HypothesesTried` but never passes it as the multiplicity denominator $m$. Once #862 expands discovery to 8–15 turns and #866/#872 add multi-agent debate and concurrent partitions, screening 300 slices and emitting the top 3 will adjust for $m = 3$ instead of $m = 300$, invalidating FDR control.
- **Autocorrelation ignored in slice tests:** While `levelShiftTest` (`internal/discovery/loop.go:920-935`) uses block means to absorb lag-1 autocorrelation, `slicePValue` (`internal/discovery/agent.go:436-475`) and `HoldoutEffectAgrees` (`internal/discovery/detect.go:396`) apply i.i.d. `learning.WelchTTest` and `extremeSharePValue` directly to raw rows. On daily/weekly retail POS or inventory panels, serial correlation within store-SKU series severely deflates standard errors and inflates false positives.

**Proposed issue:**
- **Title:** `Track full hypothesis-search multiplicity for discovery FDR and use autocorrelation-aware slice p-values`
- **Body:**
  > `VerifyDiscoveryFindings` (`internal/discovery/loop.go:1203-1215`) and `ConfirmDiscovery` (`internal/engine/proveit.go:220-232`) compute Benjamini-Yekutieli and e-BH over only the surviving emitted candidates rather than all hypotheses/slices tested across turns, SQL groups, and partitions—creating classic post-selection FDR inflation as loops scale to 8–15 turns (#862, #866, #872). In addition, `slicePValue` (`internal/discovery/agent.go:436-475`) and `HoldoutEffectAgrees` (`internal/discovery/detect.go:396`) assume i.i.d. rows via raw Welch t-tests even on autocorrelated retail time-series panels.
  > Thread the cumulative hypothesis/slice test count (or online alpha-spending / e-value wealth across turns and partitions) into FDR adjustment, and apply block/cluster-adjusted variance (or entity-level aggregation / block permutation) in `slicePValue` and holdout tests when timestamp or entity-panel metadata is present. Add synthetic AR(1) null-control tests and multi-turn shotgun-screening tests proving FDR stays $\le 0.05$.

---

### Gap 3 (HIGH): Published `v1.9.0` Prove It scorecard (`SCORECARD.md`) misrepresents Generality and FDR/Recall — docs contradict code

**Evidence:**
- **Generality index never runs Agent Factory discovery and leaks labels:** `docs/evaluation.md:50` states Generality measures *"Domain packs from several fields, run on the same unmodified engine."* In code, `benchmarks/phase13/harness/generality.py:217-252` (`evaluate_pack`) **never invokes the `agent-factory` Go discovery engine**—it runs Python's `harness.detect.detect_rows()` after calling `vocab = vocab_from_labels(labels, vocab)` (`L219`, leaking ground-truth labels directly into the detector). Furthermore, `L242-246` (`if not holdout_preds or key in holdout_keys: confirmed.append(pred)`) confirms **every** development prediction whenever holdout returns zero predictions, and `_baseline_score` (`L139-140`) hardcodes `0.5` for anomaly baselines if they merely don't crash, without grading them against labels. This produces the published `Generality Index: 1.000000, Worst domain: 1.000000` in `benchmarks/proveit/scorecards/v1.9.0/SCORECARD.md:62-75` (even while all 3 retail packs are `Runnable: false, Score: 0.000000`).
- **False-discovery gate copies the same 2 retail seeds across all 10 domains and ignores false discoveries on planted trials:** `benchmarks/proveit/fdr.py:259-269` (`run_offline_trials`) runs `generate_scenario(seed, variety=True)` for `planted_seeds=[7, 13]` identically for all 10 domains (`energy-load`, `finance-anomaly`, `healthcare-ops`, `incident-rca`, etc.), which is why `v1.9.0/SCORECARD.md:45-58` prints identical `Recall: 0.750000` for every domain without ever testing non-retail planted recall. Moreover, both `benchmarks/proveit/fdr.py:160-175` and `internal/engine/proveit.go:552-565` compute FDR **only on null trials** (`kind != "planted"`), completely ignoring false discoveries emitted during planted trials.

**Proposed issue:**
- **Title:** `Fix Prove It scorecard validity: run real Agent Factory engine in generality.py without label leakage and score per-domain planted FDR/recall`
- **Body:**
  > `benchmarks/phase13/harness/generality.py:217-252` never runs the `agent-factory` discovery engine (it calls Python `detect_rows` after leaking `ground_truth.json` via `vocab_from_labels`), confirms all dev predictions if holdout returns empty, and hardcodes `0.5` for ungraded anomaly baselines—invalidating the published `1.000000` Generality Index in `v1.9.0/SCORECARD.md`. Meanwhile, `benchmarks/proveit/fdr.py:259-269` runs the exact same 2 synthetic retail seeds (`[7, 13]`) for all 10 domains' planted recall, and both `fdr.py:160-175` and `internal/engine/proveit.go:552-565` ignore false discoveries on planted trials.
  > Replace `detect_rows` in `generality.py` with the real `agent-factory` binary using only agent-visible vocab, fail closed on empty holdout confirmation, grade anomaly baselines against labels, generate domain-specific planted scenarios per domain in `fdr.py`, and enforce FDR on both null and planted trials. Update `docs/evaluation.md` and `benchmarks/proveit/METHODOLOGY.md` to match.

---

### Gap 4 (HIGH): Temporal, entity, and adaptive-holdout leakage in Steward (`BuildSwarm` / `ImproveSwarm`)

**Evidence:**
- `internal/steward/helpers.go:250-296` (`ExtendSplit` / `splitPastCases`): splits `practice` vs. `heldOut` by sorting `inputKey(item)` **alphabetically** (`sort.Strings(keys)`) and assigning the first `total/3` keys to `heldOut`. It is neither chronological nor entity-grouped, leaking future dates and same-store/SKU patterns between practice and held-out sets on retail time-series or panel data.
- `internal/steward/unseen.go:24-52` (`HideCases`): hides every 3rd practice case by index (`i%hideEvery != hideEvery-1`)—the same interleaved modulo leakage bug that #867 caught in `internal/engine/discovery.go:458-473`.
- `internal/steward/improve.go:192-215`: repeated `ImproveSwarm` calls repeatedly compare and select candidate designs on the **same** `heldOut` cases (`r.casesForFinalTest()`) without retiring consumed holdout cases or enforcing `learning.HoldoutUse` (`internal/learning/holdout.go:39-46`), allowing adaptive overfitting to `heldOut` across improvement cycles.

**Proposed issue:**
- **Title:** `Fix chronological/entity split leakage and adaptive holdout reuse in Steward BuildSwarm and ImproveSwarm`
- **Body:**
  > `internal/steward/helpers.go:250-296` (`ExtendSplit`) splits practice vs. held-out cases alphabetically by `inputKey`, and `internal/steward/unseen.go:24-52` (`HideCases`) interleaves unseen cases via `i%3 == 2`—leaking future timestamps and shared entities (store/SKU) across splits on retail panels. In addition, `internal/steward/improve.go:192-215` reuses the same `heldOut` set across repeated `ImproveSwarm` runs without retiring consumed partitions (`learning.HoldoutUse`), permitting adaptive overfitting.
  > Support chronological and entity-grouped splits in `ExtendSplit` and `HideCases` when case timestamps or entity keys are present, and track/retire consumed holdout partitions (or rotate fresh verified outcomes from #861) across `ImproveSwarm` cycles. Add unit tests verifying zero temporal/entity overlap and refusal to reuse exhausted holdouts.

---

### Gap 5 (MEDIUM): Evaluation-integrity and leakage flaws in open PR #829 (`live-domain-proof`) and merged Heizen adapter (`score.py`)

**Evidence:**
- **PR #829 (`origin/grok/765-live-domain-proof`):**
  - `benchmarks/live-domain-proof/harness/run.py:608, 629, 679`: passes `domain_dir / "holdout.jsonl"` (which contains `"expected"` answers and sits next to `train.jsonl`) directly to `agent-factory eval --cases`, with no sealed workspace, no canary strings, no transcript audit, and no temperature/seed recording—violating #857's sealed-mode standard for published live results.
  - `benchmarks/live-domain-proof/domains/retail-demand/{train,holdout}.jsonl` & `docs/benchmarks/live-domain-proof.md:31`: both train (36 SKUs) and holdout (24 SKUs) forecast the **exact same calendar week `2011-11-28`** (Cyber Monday week), leaking shared macro-week shocks rather than testing a future forecast origin.
  - `benchmarks/live-domain-proof/harness/metrics.py:72-76` (`wape`): returns `0.0` when `sum(abs(actual)) == 0` even if predictions are nonzero (should return `None`/`inf` when numerator > 0).
  - `benchmarks/live-domain-proof/harness/baselines.py:42-80`: weak baselines (8-keyword regex for Banking77, category-only majority for UCI incident triage ignoring impact/urgency, naive last-week only for retail demand with no ETS/moving-average baseline).
- **Merged Heizen adapter on `main` (`benchmarks/exception-sensing/heizen/score.py:150-175, 250-275`):**
  - `score_field(held, "severity", severity_base, "per_code_majority")` and `resolution_kind` join `held_agent` with `held_labels` and look up `baseline.get(row["code"])` using `row["code"]` from **`held_labels`**—a held-out ground-truth column stripped from `held_agent`. Thus `heldout_per_code_majority` is a label-leaking oracle baseline, yet `docs/evaluation.md:74` reports it as *"the per-code majority baseline"* without disclosing it uses held-out labels.

**Proposed edits (no new standalone issue needed if applied to PR #829, #857, and #836):**
- Fix PR #829 before its paid live run (or merge under #857): strip `expected` into a separate sealed answer file outside the agent workspace, add canary + transcript audit + seed/temperature logging, fix `wape()` zero-denominator handling, use a chronological later-week split for `retail-demand`, and strengthen baselines (e.g., TF-IDF/logistic or full-feature majority + ETS).
- Fix `benchmarks/exception-sensing/heizen/score.py` and `docs/evaluation.md:74` (in #836 or a quick PR): either relabel `heldout_per_code_majority` explicitly as `oracle_code_upper_bound` or replace it with a text-only baseline fitted solely on `train_agent`.

---

## Proposed Edits to Existing Issues

1. **#867 (Discovery verification):**
   - **Correction:** Acceptance criterion *"Existing FDR gates still apply; tests are not weakened"* overlooks two real bugs in the existing verification/holdout code: (a) `HoldoutSupportsQuery` (`agent.go:815-824`), `holdoutSupportsFound` (`detect.go:317-331`), `sliceStillReports` (`event.go:135-143`), and `HoldoutEffectAgrees` (`detect.go:391-393`) bypass statistical holdout confirmation on `Support >= 2` / `EventOver` / `len(out) < 1`; and (b) `VerifyDiscoveryFindings` / `ConfirmDiscovery` apply BY/e-BH only over surviving candidates, not total hypotheses tested. Either fold Gap 1 into #867 now or link the new issue as a hard follow-up.
2. **#865 (Sealed multi-table retail discovery benchmark):**
   - Explicitly require FDR to be enforced and reported on **both** null scenarios **and** planted scenarios (closing the `proveit/fdr.py` blind spot where false positives on planted trials aren't gated).
   - Link the `generality.py` / `fdr.py` cleanup (Gap 3) so published release scorecards don't contradict the new sealed benchmark's integrity standard.
3. **#857 (Sealed benchmark runs and transcript audits):**
   - Add `benchmarks/live-domain-proof` (PR #829) to the mandatory sealed-mode + transcript-audit list before any live paid run is published, and require scoring externally from a stripped predictions file keyed by ID (never passing `holdout.jsonl` with `expected` to `agent-factory eval`).
4. **#836 (Exception-sensing eval harness, under Epic #830):**
   - Fix or relabel `heldout_per_code_majority` in `benchmarks/exception-sensing/heizen/score.py:150-175, 250-275` and `docs/evaluation.md:74` so a label-leaking oracle baseline is not presented as an agent-input baseline.
