# Round 6 Deep Review — Area B: Verification, Leakage, Statistical Validity & Evaluation

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1577669bc7adfd82747f546bfb53b1c4fd` (`origin/main`, detached HEAD at `/tmp/review-B`), plus open PR `#829` at its latest commit `6bd019b3aa3556cf8243c1373fe6af54c7c04778` (`origin/grok/765-live-domain-proof`).  
**Prior artifacts reviewed (no duplicates repeated):** Passes 1–3 (`agent-factory-goal-review-*.md`), all Round 4 reports (`round4-{A,B,C,D}-*.md`), all Round 5 reports (`round5-{A,B,C,D}-*.md`), Epic `#858`, all 40 child issues (`#859`–`#899`), and standalone security issue `#883`.

---

## Verdict: **Material new gaps: NO**

Area B has reached saturation. All material verification, holdout/temporal leakage, statistical/causal soundness, scorecard-validity, and reproducibility gaps found across Rounds 1–5 are already filed and accurately specified in `#849`, `#857`, `#865`, `#867`, `#869`, `#879`, `#880`, `#881`, `#882`, `#895`, `#896`, and `#897`, and no material errors were found in those issues.

---

## Surfaces Audited in Round 6 and Verified Clean

1. **Open PR `#829` at latest commit `6bd019b` (`Seal live-domain holdout answers and score stripped predictions`):**
   - `benchmarks/live-domain-proof/harness/seal.py` & `run.py`: strips `expected` into `sealed/<domain>/answers.jsonl` with a per-run canary, passes only stripped `holdout-cases.jsonl` to `agent-factory run` in `cwd=agent_dir`, runs `audit_transcripts` over all proxy-recorded transcripts (checking canary, sealed paths, held-out IDs during build, and rare held-out answers during build), and fails closed if the audit does not pass.
   - `benchmarks/live-domain-proof/harness/metrics.py:72-83`: `wape()` now returns `0.0 if numer == 0 else None` on a zero denominator.
   - `benchmarks/live-domain-proof/harness/spend_proxy.py:155-185`: records `phase`, `model`, `temperature`, `seed`, `top_p`, and `messages` for reproducibility and auditing.
   - `retail-demand` holdout shifted to the week after training, and baselines in `baselines.py` were strengthened.
2. **Forecasting metrics, backtesting, intervals, and reconciliation (`internal/forecast/`):**
   - `metrics.go` (`MASE`, `WAPE`, `Pinball`, `WQL`, `CRPSFromQuantiles`, `Winkler`, `Coverage`), `auto.go` (rolling-origin backtest with zero leakage), `conformal.go` (finite-sample split conformal and causal online ACI), and `hierarchy.go` (OLS MinT) are sound. The `ImputeStockouts` two-pass flagging bug is already tracked in `#879`.
3. **Time-series anomaly, RCA, and benchmark graders:**
   - `internal/timeseries/vus.go` computes VUS-PR / VUS-ROC and explicitly omits inflated point-adjusted F1.
   - `benchmarks/proveit/lift.py` enforces paired bootstrap (`N >= 50`, fixed seed `13`) on per-case error vectors.
   - `benchmarks/proveit/pattern_eval.py` enforces null-series quietness and correlation-baseline lift.
   - `benchmarks/phase13/harness/grade.py:140-220` counts duplicates and timestamp-only hits honestly (`false_discoveries = max(0, n_pred - joint_hits)`).
4. **Already-tracked Area B issues verified accurate:** `#867` (temporal/entity holdout + holdout-bypass fixes), `#880` (full-multiplicity FDR + autocorrelation-aware slice p-values), `#881` (`generality.py`/`fdr.py` scorecard validity), `#882` (Steward split/adaptive-holdout leakage), `#895` (real learning-curve replay), `#896` (`outcome_autonomy.go` `UpdatePolicy` holdout leakage), and `#897` (`internal/causal` statistical soundness).
