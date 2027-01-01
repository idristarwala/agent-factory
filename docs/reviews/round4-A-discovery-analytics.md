# Round 4 Deep Review — Area A: Core Discovery Capability & Retail Problem Breadth

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `0a72c58914e3343bc0468560b68c16562652ee37` (`origin/main`, detached HEAD in `/tmp/review-A`)  
**Prior artifacts reviewed:** Pass 1–3 reviews (`/workspace/reviews/agent-factory-goal-review*-2027-01-01.md`), Epic #858 (#859–#875), Epic #830, Epic #848, and Epic #786.  
**Scope:** Retail problem-class coverage (all 14 segments), analytical primitives, agents' freedom to form/test hypotheses, and the steward's ability to design teams, roles, and tools.

---

## Executive Verdict: **Material new gaps: YES (4 material gaps + 6 concrete edits to existing issues)**

Even if all 17 issues currently under Epic #858 (#859–#875) and Epic #786 land as written, **four material, code-verified gaps** in Area A would still prevent agents from discovering and solving the full breadth of retail problems autonomously:

1. **CRITICAL — Univariate exact-equality `Slice` finding ontology & scoring pipeline drops non-slice retail problems** (regression slopes, cannibalization pairs, fraud rings, range predicates, optimization gaps, and systemic patterns cannot be represented or survive `filterDiscoveryFindings` / `scoreDiscoveryFindings` / `VerifyDiscoveryFindings`).
2. **HIGH — Four major retail problem classes still lack core analytical primitives** (inventory policy / phantom inventory / perishables; customer & loyalty survival / churn / CLV; space / planogram / case-pack mismatch; multivariate store/SKU peer-clustering).
3. **HIGH — Autonomous retail forecasting gaps untracked by #786 or #859** (5 of 12 implemented forecasting tools are omitted from `stewardGrants`; `FitGlobalPanel` hardcodes future `Promo: 0, Holiday: 0` and freezes `Price`; no asymmetric quantile/exogenous forecasting for retail service levels).
4. **MEDIUM-HIGH — Steward & runtime liberty ceilings** (`steward/build.go` and `runtime/specialists.go:550` strip `ModelTier`; discovery Starlark runs `EvalPure` with no tool bridge; `patternMaxPoints = 4096` and `patternMaxRecords = 20000` still cap pattern tools; hardcoded swarm/turn caps in `engine/steward.go`).

---

## 1. Material New Gaps (Not Covered by Passes 1–3 or #858–#875)

### Gap A1 (CRITICAL): Univariate Exact-Equality `Slice` Finding Ontology & Scoring Pipeline Drops Non-Slice Retail Problems

**Code evidence (`0a72c58`):**
- `internal/discovery/pattern.go:10-31`: `discovery.Pattern` forces every finding into a flat exact-equality `Slice map[string]any` + single scalar `Measure string` + single `PValue`/`Effect`.
- `internal/discovery/loop.go:1147-1163` (`filterDiscoveryFindings`): unconditionally drops any finding where `!sliceHasValues(hit.Slice)` (`L1151-1153`).
- `internal/discovery/agent.go:400-475` (`scoreDiscoveryFindings` and `slicePValue`): unconditionally overwrites every non-`LevelShift` finding's `PValue` and `Effect` by splitting flat `records []map[string]any` via exact key-value equality `SliceMatches(hit.Slice, rec)` on a single scalar column `measure`, then running univariate two-sample tests (`WelchTTest`, `FisherExactTwoSided`, `extremeSharePValue`).
- `internal/discovery/loop.go:20-21, 1165-1190` (`capDiscoveryFindings`): sorts by `len(hit.Slice)` and raw `abs(hit.Effect)` and hard-caps to `discoveryFindingCap = 8` per mechanism and `discoveryGenericCap = 3` for 1-column slices *before* materiality ranking (#870).
- `internal/engine/discovery.go:497-521` (`holdoutConsistent`): only checks sign-agreement of `mean(in) - mean(rest)` on a single scalar `measure` and `ScopeApplies(cand.Scope, rec)`.

**Why this blocks the goal:** Even after #860 (multi-table SQL), #867 (verification), #869 (causal/CATE), #870 (materiality), and #874 (elasticity, optimization, entity graphs) all land, the discovery pipeline cannot represent, score, or holdout-verify:
- **Relational / multi-entity findings** (SKU A cannibalizing SKU B during promos; vendor X late shipments driving store Y stockouts; 4-node returns fraud/shrink collusion rings).
- **Range / threshold / interaction predicates** (`price > 19.99`, `hour BETWEEN 17 AND 20`, `lead_time_std > 4d`).
- **Parametric / structural findings** (price elasticity slopes, CATE heterogeneity, safety-stock miscalibration, optimization infeasibility/gaps).
- **Global / systemic patterns** affecting all rows (`outN == 0`).
- Furthermore, `capDiscoveryFindings` evicts high-dollar findings on large store/SKU panels before #870's materiality ranker runs.

**Proposed Issue:**
- **Title:** `Generalize discovery finding ontology and verification beyond univariate equality slices`
- **Body:**
  Replace the flat exact-equality `Slice map[string]any` + single-scalar `Measure` assumption in `internal/discovery/pattern.go`, `agent.go:400-475`, `loop.go:1147-1230`, and `engine/discovery.go:497-521` with typed finding classes: slice/range predicates, relational/cross-entity pairs & subgraphs, parametric/causal/elasticity effects, and policy/optimization gaps.
  Route each finding class to an appropriate holdout verification & statistical test (e.g., out-of-sample regression/CATE fit, graph/co-occurrence replication, policy-simulation lift) instead of overwriting everything with univariate `slicePValue`.
  Remove the pre-materiality `discoveryFindingCap = 8` / `discoveryGenericCap = 3` truncation in `capDiscoveryFindings` (`loop.go:1165-1190`) so #870 ranks all verified findings by risk-adjusted gross-margin/dollar impact before capping.
  Keep full backward compatibility with existing slice findings and FDR controls.

---

### Gap A2 (HIGH): Retail Problem-Class Primitives Missing for Inventory Policy/Phantom Stock, Customer/Loyalty Survival & CLV, Space/Planogram, and Peer-Clustering

**Code evidence (`0a72c58`):**
- Repo-wide grep across `internal/` for `survival|kaplan|cox|hazard|clv|churn|planogram|facing|newsvendor|safety_stock|reorder_point|kmeans|mahalanobis|isolation_forest|quantile_regress` returns **zero analytical implementations** (only `changepoint.BOCPD` hazard rate and runtime compaction-survival strings).
- `internal/forecast/dispatch.go:90-97` (`pitSeries`) and `internal/forecast/intermittent.go` only impute stockouts when an explicit `inventory == 0` column is supplied. Real retail **phantom inventory** (inventory record inaccuracy: system on-hand > 0 while shelf is empty) cannot be detected from `inventory == 0`.

**Retail problem-class coverage matrix (post-#859–#875):**
- **Covered by #859–#875:** Demand (mostly, see Gap A3), Pricing/Elasticity (#874), Promo (#869/#874), Markdown (#874), Assortment (partial via #874), Labor scheduling (#874), Returns & Fraud rings (#874), Shrink collusion (#874), Vendor/Supply chain (#860/#874), Fulfillment/e-commerce (SQL + #874).
- **Still uncovered (4 major retail segments):**
  1. **Inventory Policy, Phantom Inventory & Perishables:** No Poisson/zero-inflated phantom-inventory (IRI) detector for long zero-sales runs when recorded on-hand > 0; no lead-time-demand / newsvendor / `(s, S)` safety-stock & reorder-point calculator; no perishable expiry/spoilage waste model.
  2. **Customer & Loyalty Dynamics:** No cohort retention, survival/hazard (Kaplan-Meier / Cox / Weibull), churn-propensity, or RFM/BG-NBD CLV primitives to discover silent customer attrition, loyalty-tier decay, or cross-channel migration.
  3. **Space / Planogram & Case-Pack Friction:** No shelf-capacity vs. case-pack / facing-allocation / space-elasticity primitive (a classic unsolved retail problem where case-pack > shelf capacity causes chronic backroom double-handling and out-of-shelf).
  4. **Store Ops & Peer Benchmarking:** No multivariate clustering / peer-store matching / multivariate outlier detection (k-means / k-NN store-cluster peers, Mahalanobis / Isolation Forest) for store-ops execution gaps, shrink/labor peer outliers, and assortment-by-cluster discovery.

**Proposed Issue:**
- **Title:** `Add retail domain primitives for phantom inventory/replenishment, customer survival/CLV, space/pack-size, and peer clustering`
- **Body:**
  Extend `internal/codemode` and steward-grantable discovery tools (#859, #874) with four missing retail analytical families: (1) inventory policy & phantom-inventory detection (zero-inflated/Poisson IRI detection when on-hand > 0, newsvendor / lead-time-demand safety-stock & reorder-point sizing, perishable spoilage/expiry modeling); (2) customer & loyalty analytics (cohort retention, Kaplan-Meier/Cox survival & hazard curves, RFM/CLV decay); (3) space & planogram analysis (shelf-capacity vs. case-pack mismatch, facing/space-elasticity diagnostics); and (4) multivariate peer-benchmarking & outlier detection (store/SKU clustering, k-NN peer residuals, Mahalanobis / Isolation Forest).
  Each primitive must operate on typed multi-table outputs (#860), respect sandbox time/memory budgets (#868, #871), and pass seeded recovery tests without label leakage.

---

### Gap A3 (HIGH): Autonomous Retail Forecasting Gaps Untracked by #786 or #859 (Missing Steward Grants, Zeroed Future Covariates, Symmetric Intervals)

**Code evidence (`0a72c58`):**
- **5 of 12 implemented forecast tools are unreachable by the Steward:** `internal/forecast/dispatch.go:79-85` (`ToolNames()`) exposes 12 tools, but `internal/engine/forecast_tools.go:257-261` (`stewardGrants`) grants only 7 — omitting `reconcile_hierarchy`, `calibrate_intervals`, `forecast_global_panel`, `forecast_tsfm`, and `residual_regime_critic`. Neither #859 nor #874 adds them.
- **`FitGlobalPanel` cannot forecast planned future promos, price changes, or holidays:** `internal/forecast/panel.go:88-98` and `internal/forecast/dispatch.go:618-640` (`parsePanel`) hardcode `Price: last.Price, Promo: 0, Holiday: 0` at every future horizon step (`panel.go:96`). In retail, promotional calendars, scheduled price changes, and holidays are known future covariates — zeroing them blinds multi-step demand forecasts to the largest drivers of retail demand.
- **Symmetric Gaussian intervals & univariate `forecast_series`:** `internal/forecast/panel.go:100-108` uses symmetric `fc[h] + z*sigma` from a single global residual stdev, and `internal/forecast/models.go` has no exogenous regressor support for `forecast_series`. Retail replenishment and markdowns require asymmetric quantile forecasts (e.g., p80/p95 for service-level targets) conditioned on known future promos/prices/holidays.
- *Checked against #786:* Open Epic #786 covers only (a) fixed build token cap, (b) `auto` picking Holt-Winters over ARIMA, and (c) 8-flow/9-stock length validation. None of the three items above are in #786.

**Proposed Issue:**
- **Title:** `Enable full retail forecasting autonomy: known future covariates, asymmetric quantiles, and all 12 steward forecast grants`
- **Body:**
  Grant all 12 `forecast.ToolNames()` tools in `stewardGrants` (`internal/engine/forecast_tools.go:257-261`), including `reconcile_hierarchy`, `calibrate_intervals`, `forecast_global_panel`, `forecast_tsfm`, and `residual_regime_critic`.
  Extend `FitGlobalPanel` (`internal/forecast/panel.go:88-98`) and `parsePanel` (`internal/forecast/dispatch.go:618-640`)—and `forecast_series` where applicable—to accept known future covariates (`future_price`, `future_promo`, `future_holiday`, plus arbitrary exogenous features) instead of hardcoding `Promo: 0, Holiday: 0`.
  Add asymmetric quantile / conformalized-quantile forecasting for heteroscedastic/intermittent retail demand so replenishment and markdown agents can target service-level quantiles directly.

---

### Gap A4 (MEDIUM-HIGH): Steward & Agent Liberty Ceilings (Model-Tier Stripping, Pure-Only Discovery Starlark, Pattern-Tool Caps, Hardcoded Swarm Limits)

**Code evidence (`0a72c58`):**
- **Both Steward and Coordinator strip `ModelTier`:** `internal/steward/build.go:1007-1055` (`stewardSchema` / `parseStewardDraft`) omits `model_tier`, `permissions`, and per-agent `limits`. Separately, `internal/runtime/specialists.go:548-551` explicitly wipes `created[i].ModelTier = ""` on dynamically added specialists even though `CoordinatePrompt` (`internal/providers/providers.go:1349`) asks the coordinator to assign `model_tier`.
- **Discovery Starlark runs `EvalPure` with zero tool bridge:** `internal/discovery/agent.go:230-239` runs Starlark via `codemode.EvalPure` instead of `codemode.Run` (contrast `internal/runtime/codemode.go:63`), so discovery scripts cannot call SQL, forecasting tools, causal/experimentation tools, or steward-written detectors inside a script.
- **Hidden 4,096-point / 20,000-row caps in pattern tools:** `internal/engine/pattern_tools.go:25-27` (`patternMaxPoints = 4096`, `patternMaxRecords = 20000`, `patternMaxOutputRows = 64`) and `internal/codemode/pattern.go:13` (`patternMaxPoints = 4096`) hard-cap every pattern tool even after #860 lifts the 20k SQL cap.
- **Hardcoded steward swarm & topology limits:** `internal/steward/build.go:24-33` hardcodes `defaultBuildRounds = 3`, `defaultBuildAgents = 4`, `teamReplies = 2`; `internal/engine/steward.go:62-75` hardcodes `MaxTotalTokens: 60000`, `MaxCostUSD: 2`, `MaxWallTimeSeconds: 180`, `MaxRounds: 2`, `MaxTurnsPerSpecialist: 6`; and `stewardSchema()` allows only static DAG `after` edges with `Reports: model.ReportsFinding` hardcoded (`build.go:1049`).

**Proposed Issue:**
- **Title:** `Lift steward and discovery-agent liberty ceilings: model-tier routing, Starlark tool bridge, and configurable swarm/pattern limits`
- **Body:**
  Allow `stewardSchema`/`parseStewardDraft` (`internal/steward/build.go:1007-1055`) and `runtime/specialists.go:548-551` to honor declared `model_tier` (within allowed frontier/worker policy), per-agent tool permissions, and turn/cost/wall-time limits instead of wiping `ModelTier` and hardcoding `engine/steward.go:62-75`.
  Upgrade discovery Starlark execution (`internal/discovery/agent.go:230-239`) from `codemode.EvalPure` to bounded `codemode.Run` with read-only access to SQL, forecasting, pattern, causal, and steward-written detector tools (under #868/#871 budgets).
  Replace the fixed `patternMaxPoints = 4096` / `patternMaxRecords = 20000` caps in `internal/engine/pattern_tools.go:25-27` and `internal/codemode/pattern.go:13` with configurable, budget-checked limits suitable for multi-store/multi-year retail panels.

---

## 2. Proposed Edits to Existing Issues (#858–#875)

1. **#874 (Expanded retail analytical primitives):** Evidence cites `internal/steward/build.go:1024-1055` dropping model tiers, permissions, and limits, but **neither Scope nor Acceptance Criteria covers it**. Remove that orphan bullet from #874's Evidence and track it cleanly in the new Steward liberty issue (Gap A4) / #859.
2. **#859 (Open-ended investigation mode):**
   - Explicitly add the 5 currently omitted `forecast.ToolNames()` tools (`reconcile_hierarchy`, `calibrate_intervals`, `forecast_global_panel`, `forecast_tsfm`, `residual_regime_critic`) to `stewardGrants`, or cross-link Gap A3.
   - Add an Acceptance Criterion for honoring declared permissions and limits (currently in Scope with no AC).
   - Fix `internal/runtime/codemode.go:63` passing `context.Background()` instead of caller `ctx` to `codemode.Run` (or track in #871).
3. **#864 (Steward-written detectors):** Add `internal/domains/loader.go:973-978` to Evidence and Scope—today `ValidateDefinition` rejects any `pattern_vocab.detectors` entry whose `Rule` is not one of 5 hardcoded strings (`mean_shift`, `zero_run`, `threshold_cross`, `cluster_count`, `residual_bias`), which will block versioned SQL/Starlark detector modules.
4. **#860 (Multi-table typed data):** Also reference `internal/engine/pattern_tools.go:25-27` (`patternMaxPoints = 4096`, `patternMaxRecords = 20000`) and `internal/codemode/pattern.go:13` (`patternMaxPoints = 4096`) alongside `causal.go` and `rca/localize.go`, so lifting the 20k SQL cap does not immediately hit a 4,096-point wall in pattern tools.
5. **#867 (Verification fixes) & #870 (Materiality scoring):** Coordinate with Gap A1: #867 must not cement univariate `Slice`-only verification in `VerifyDiscoveryFindings`/`DiscoveryEffectPasses`, and #870 must ensure `capDiscoveryFindings` (`internal/discovery/loop.go:1165-1190`) does not evict high-dollar findings before materiality scoring runs.
