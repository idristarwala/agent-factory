# Second-Pass Deep Architecture & Goal Review: Agent Factory

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `040ce45ee98f5bfa4037e635e96568ca7ef5c5e7` (`origin/main`, detached HEAD at `/workspace/benchmarks/v765-live-domain-proof/repo`)  
**Scope:** Independent verification of the first review (`/workspace/reviews/agent-factory-goal-review-2027-01-01.md`), full-loop gap audit (goal → data → discovery → verification → causal/impact → action/experimentation → learning), drift audit of open epics (#858, #830, #848, #757, #786, #704, #681) and all 8 open PRs (#829, #841, #843–#847, #852), critique of Epic #858 (#859–#865), and outside research on autonomous discovery systems.

---

## Executive Verdict: **NO — and the first review underestimated four structural blind spots**

The first review's **NO** verdict is **confirmed**. Agent Factory at `040ce45` (119,312 prod Go LOC + 58,531 test Go LOC = 177,843 Go LOC under `internal/`) is still built as a human-governed single-case classification and routing platform bolted onto a siloed, pack-detector-propped analytics package.

However, **fixing only the first review's 7 items (Epic #858, issues #859–#865) will still fall short of Idris's goal** ("a group of agents, given the right primitives, tools and liberty, should find all the problems that exist and help improve different segments of retail" with full autonomy in production discovery and forecasting). Why? Because Epic #858 fixes *access to data and tools* and *removes the pack-detector crutch*, but leaves four critical parts of the autonomous loop broken or absent:

1. **Verification is leaky and anti-novel:** Temporal holdout uses interleaved `i%10 >= 7` splitting (time-series leakage), the discovery critic hard-drops any mechanism outside `PatternVocab` (blocking novel discoveries), and verification checks only univariate slice-vs-rest shifts without confounder, seasonality, or data-quality falsification.
2. **Multi-agent collaboration is theater:** `internal/engine/discovery_swarm.go` discards `findingContext` (`L90`) and implements "critic" and "arbiter" as hardcoded strings and a 4-line `if/else` (`L155-178`). There is no real inter-agent debate, hypothesis tree, or adversarial falsification.
3. **Finding ≠ Improving (no causal, counterfactual, experimentation, or dollar-impact layer):** Discovery has no business-impact materiality ranker (`internal/bizvalue/score.go` is offline grader-only), no heterogeneous treatment-effect / counterfactual intervention layer, and no A/B or store-matched experimentation loop to verify that a discovered fix actually improves retail outcomes.
4. **No cost/token enforcement or cross-run discovery memory:** `MaxCostUSD` and `MaxTokens` in `internal/engine/discovery.go` are dead fields (parsed and logged, never enforced), and agents have no persistent cross-investigation hypothesis/failure knowledge graph, so an 8–15 turn swarm will both burn unbounded spend and repeat dead ends.

---

## 1. Confirmed and Corrected Findings from the First Review

### Confirmed (spot-checked against `040ce45`)
- **Codebase scale & investment skew:** Exact count under `internal/` is **119,312 prod Go LOC / 58,531 test Go LOC (177,843 total)**. `internal/engine` alone is 22,592 prod / 20,026 test LOC with **9 `*_compat.go` files** (`runtime_compat.go`, `steward_compat.go`, `observe_compat.go`, `governance_compat.go`, `lessons_compat.go`, `loop_compat.go`, `actions_compat.go`, `decide_compat.go`, `discovery_compat.go`).
- **Steward tool starvation & case-classifier lock-in:** `internal/engine/forecast_tools.go:257-272` (`stewardGrants`) grants only 7 forecast tools (+ `web_search` for Gemini); `internal/steward/build.go:1024-1055` silently drops other tools; `internal/engine/steward.go:38-40` refuses designs without `allowed_answers`/`answer_fields`; `internal/domains/loader.go:969-972` rejects non-forecast `pattern_vocab.tools`.
- **Single flat `TEXT` table capped at 20k rows:** `internal/discovery/agent.go:227-238, 576-605` (`executeDiscoverySQLSchema`) creates one in-memory SQLite table `records` with every column typed `TEXT` and caps at 20,000 rows.
- **Discovery loop exits on turn 1 and is propped up by pack detectors:** `internal/discovery/loop.go:18` (`discoveryLoopMaxTurns = 4`), `L172-175` (breaks on first error-free turn), `L183-187` (`AddPackDetectorFindings` runs *after* `criticDiscoveryFindings`), `L305-330` (pack detector hits overwrite overlapping model findings), `L331` (`fallbackPackDetector`), and `L530-544` (prompt discourages SQL/Starlark except as last resort).
- **Human-decision gate on `ImproveSwarm`:** `internal/engine/steward_cases.go:9-23` and `internal/lessons/replay.go:762-790` read only `c.DecisionID`.

### Corrections & Oversights in the First Review
1. **Missed existing SQL warehouse connector (`internal/source/sql.go`, 12 KB):** The first review implied typed/scalable SQL must be built from scratch. In reality, `internal/source/sql.go` *already* imports `pgx/v5/stdlib` (PostgreSQL) and `modernc.org/sqlite` with `ReadOnlySQL`, pagination (`DefaultSQLPageSize=500`, `hardSQLMaxRows=100000`), and 8 MB byte caps—yet `internal/discovery` bypasses it completely.
2. **Missed `internal/bizvalue/score.go` (423 LOC):** The repo already has a retail unit-economics model (`LostMarginPerUnit`, `StockoutPenaltyEvent`, `AnnualCarryingRate`, `HoldingDays`, `FalseDiscoveryMinutes`), but it is strictly an offline grader-side struct, never wired into runtime discovery prioritization.
3. **Overstated rigor of `VerifyDiscoveryFindings` and `criticDiscoveryFindings`:** The first review credited discovery's statistical gates (BY/e-BH FDR) without catching three major flaws:
   - `internal/engine/discovery.go:458-473` (`splitHoldout`) splits records by `i%10 >= 7`—an **interleaved modulo split** that leaks adjacent/future time-series points into discovery and invalidates temporal holdout for retail data.
   - `internal/discovery/loop.go:1236-1246` (`DiscoveryEffectPasses`) unconditionally returns `true` when `hit.LevelShift` is set or when `len(in) < 2 || len(rest) < 2`.
   - `internal/discovery/loop.go:1257-1285` (`criticDiscoveryFindings`) **hard-drops any mechanism not listed in `d.PatternVocab`** (except `"slice_difference"`) and explicitly instructs the critic LLM *"do not judge [slice, effect, and p-value]... When unsure, keep it."*
4. **Missed that `discovery_swarm.go` multi-agent collaboration is fake:** `internal/engine/discovery_swarm.go:90` calls `_ = f.findingContext(...)` and discards the return value; `L155-178` implements "critic" as a hardcoded string and "arbiter" as a 4-line `if/else`.
5. **Missed dead budget fields in discovery:** `internal/engine/discovery.go:34-35, 100, 394-397` stores and reloads `MaxCostUSD` and `MaxTokens` but never enforces them—only `MaxWallMS` (`L206-207`) is enforced.
6. **Missed that `internal/discovery` never directly invokes `causal`, `rca`, or `timeseries`:** A grep of `internal/discovery/` shows it imports only `changepoint` (`detect.go:8`). `causal` and `rca` are reachable only if the LLM defies the prompt and writes Starlark calling `pattern.*` inside `codemode/pattern.go`.

---

## 2. New Gaps Ranked by Impact (Full Goal → Problem → Improvement Loop)

| Rank | Gap | Evidence in `040ce45` | Impact on Goal |
|---:|---|---|---|
| **1** | **Broken Verification, Temporal Leakage & Anti-Novel Critic** | `engine/discovery.go:458-473` (`i%10 >= 7` holdout); `discovery/loop.go:1197-1285` (univariate slice-vs-rest only, `LevelShift`/`len<2` bypass, critic drops mechanisms outside `PatternVocab`, no confounder/seasonality/data-quality check). | Agents will either hallucinate spurious "problems" (holidays, UOM errors, temporal leakage) or have genuinely novel problems silently dropped by the critic. |
| **2** | **No Real Inter-Agent Collaboration, Hypothesis Tree, or Adversarial Debate** | `engine/discovery_swarm.go:90` (`_ = f.findingContext`), `L155-178` (hardcoded string critic & `if/else` arbiter), sequential isolated partition loops (`L95-136`). | Agents cannot cross-examine each other's hypotheses, synthesize cross-partition/cross-table findings, or run adversarial falsification (trying to disprove a candidate before emitting it). |
| **3** | **No Business-Impact Materiality & Prioritization Engine** | `internal/bizvalue/score.go` is grader-only; `engine/discovery.go:475-496` (`rankPatterns`) ranks by raw statistical score on one scalar measure. | In real retail, thousands of slices are statistically significant. Without dollar/margin/stockout/shrink materiality, agents flood operators or downstream loops with trivial anomalies. |
| **4** | **No Causal/Counterfactual Intervention or Experimentation Layer ("Problem → Improvement")** | `internal/causal/causal.go` has only linear lagged partial-correlation (`DiscoverGraph`) + basic refutations; zero CATE/DML heterogeneous treatment effects, zero counterfactual simulator, zero A/B or matched-store experiment design/power/readout across `internal/`. | Finding a correlation ("markdowns correlate with low margin in Dept 4") does not safely tell retail *what to change*. Without counterfactual/interventional analysis and controlled experiments, agents cannot close the loop from discovery to measurable retail improvement. |
| **5** | **Unenforced Cost/Token Budgets & Weak Discovery Observability** | `engine/discovery.go:34-35, 100, 394-397` (`MaxCostUSD`/`MaxTokens` unenforced); no per-hypothesis cost/token lineage or diminishing-returns budget stop. | Raising discovery to 8–15 turns with multi-agent debate (#862) without hard token/cost enforcement will cause runaway OpenRouter bills and opaque failures. |
| **6** | **No Persistent Cross-Run Discovery Memory / Failure & Knowledge Graph** | `engine/memory_tools.go:16-19` (read-only `/memories/lessons` & `/memories/precedents`, case-scoped only; only 6 refs to findings/hypotheses). | Agents have amnesia across runs: they re-investigate already-explained seasonal/calendar quirks, repeat failed SQL/Starlark hypotheses, and never accumulate a living retail world model (known vendor quirks, store clusters, validated causal links). |
| **7** | **Narrow Retail Segment Coverage & Unwired Live Data Connectors** | `examples/` has only 3 retail-adjacent packs (`price-records`, `product-grouping`, `exception-sensing`); zero coverage of **labor/scheduling, returns/reverse logistics, e-commerce/omnichannel funnel, customer cohorts/loyalty, vendor/PO/ASN/WMS, planogram/store ops**. `internal/source/sql.go` (Postgres/SQLite) is unwired from discovery. | Platform risks overfitting to store-inventory/stockout fixtures instead of generalizing across all retail segments. |
| **8** | **Incomplete Autonomous Action Safety for Discovered Interventions** | Epic #757 / issue **#758 (P0, still open)**: autonomous destructive actions must call a real arbiter model and fail closed; `internal/actions/actions.go:252` gates `ColdVerifier` only on `standing_permission`. | Full production autonomy ("humans can't be trusted with this") requires fail-closed multi-model arbiter gates, reversibility tiers, and blast-radius/canary rollbacks on *discovered* retail actions (e.g., PO holds, price/markdown changes, reorder-point updates). |
| **9** | **Evaluation Rewards Known-Label Matching Over Novelty & Actionability** | No benchmark scores *novel* (unlabeled/cross-table) problem discovery with causal attribution + quantified dollar impact + false-discovery rate under realistic retail confounders (holidays, weather, promos, UOM bugs). | You get what you measure: if benchmarks only score matching fixed enums or planted univariate slices, steward improvements will optimize for label matching, not true discovery. |

---

## 3. Outside Research: Primitives We Lack from Comparable Systems

Reviewing recent 2025–2026 autonomous discovery and causal-retail systems highlights five concrete primitives Agent Factory currently lacks:

1. **Sakana AI — *The Agentic Scientist* (Oct 2026):** Distinguishes true autonomous discovery from mere code-space optimization via: (a) an **explicit idea/hypothesis tree** that compares competing variants fairly, (b) an **implementation-faithfulness verifier** that checks whether the generated script/SQL actually tests the stated hypothesis (not just that it ran without error), (c) **persistent failure memory** so agents remember dead ends across iterations, and (d) **grounded evidence synthesis** linking every claim to reproducible artifacts.
   - *Gap in Agent Factory:* `scriptIgnoresRecords` checks only that records were touched, not whether the SQL/Starlark faithfully tests the hypothesis; no failure memory across runs; no branching hypothesis tree.
2. **Causal-Agentic Retail Intervention (*From Predicting to Deciding*, arXiv:2612.15411, Dec 2026) & ADIF:** Shows that answering retail intervention questions (e.g., markdown levers across store-department-week panels) from historical correlation is unsafe. Pairs an **interventional inference layer** (Double Machine Learning / Causal Forests estimating heterogeneous treatment effects $hat{	au}(X)$ with backdoor confounder adjustment for holidays, CPI, weather, seasonality) with an **agentic governance & self-audit layer** that runs sensitivity/refutation tests and qualifies recommendations by confidence and segment heterogeneity.
   - *Gap in Agent Factory:* `internal/causal/causal.go` does only linear lagged partial correlation, cannot estimate segment-level CATE/HTE with confounders, and is not invoked in discovery.
3. **MetaGPT Data Interpreter & SELA (Tree-Search Data Science Agents) / DS-Agent (Case-Based Reasoning):** Use **hierarchical task/DAG decomposition with dynamic code-execution feedback**, **Monte Carlo / tree search over analytical paths** (avoiding greedy turn-1 local optima), and **case-based retrieval of past analytical templates** without locking into fixed label enums.
   - *Gap in Agent Factory:* Discovery runs a flat, greedy loop (`loop.go`) with no tree search or analytical template retrieval.
4. **Multi-Agent RCA & Falsification (2026 Microservice/Data RCA Benchmarks):** High-precision (>90%) autonomous diagnosis systems separate **Hypothesis Generator**, **Evidence Gatherer (SQL/code)**, and **Adversarial Falsifier** (explicitly tasked with finding confounders, data-quality bugs, or alternative explanations that kill the hypothesis) before an **Arbiter** promotes a finding.
   - *Gap in Agent Factory:* `discovery_swarm.go`'s critic and arbiter are hardcoded strings, and `criticDiscoveryFindings` is told *"When unsure, keep it."*

---

## 4. Drift Audit: Keep / Change / Pause / Drop

| Item | Status | Decision | Reason |
|---|---|---|---|
| **Epic #858** (Autonomous retail discovery, #859–#865) | Open | **KEEP + EXPAND** | Right core direction, but needs the 5 new issues below (temporal/confounder verification + adversarial falsification, real multi-agent debate + cross-run memory, business-impact materiality, causal/counterfactual & experimentation, and hard discovery cost/token enforcement). |
| **Epic #830** (Retail exception sensing) & `examples/exception-sensing/domain.yaml` (merged PR #839) | Open | **CHANGE (repurpose data, freeze classifier shape)** | **Active drift risk:** `examples/exception-sensing/domain.yaml` is a classic single-record enum classifier (25 `exception_code`s, 8 `root_cause`s, `person_required` gates, `hybrid` mode). Keep the *datasets/scenarios* (#832–#835) as raw multi-table inputs for #865, but **stop investing in single-record enum routing** for #830. |
| **PRs #844, #845, #846, #847** (Heizen, DataCo, Store Inventory, Perpetual Inventory/Shrink adapters for #830) | Open | **KEEP + REUSE FOR #865** | Valuable real/seeded retail datasets and anti-leakage fixes. Merge once clean, then expose their raw relational tables (stripped of exception-code labels) to #860/#865 for label-free multi-table discovery. |
| **Issue #837** (Roboflow visual shelf/checkout exceptions) | Open | **PAUSE** | Premature modality expansion while core tabular/relational autonomous discovery is unproven. |
| **Epic #848** (Builders catch their own mistakes, #849–#857) & **PR #852** (`make precheck`) | Open | **KEEP** | High leverage, directly prevents benchmark leakage and CI churn. #849 (integrity checklist) and #857 (sealed runs & transcript audits) are mandatory foundations for #865. |
| **PR #843** (Route arbiter to its own model, #842) | Open | **KEEP** | Directly enforces Idris's Jan 1 rule (steward, judge, arbiter must be 3 distinct frontier models). |
| **PR #841** (BuildSwarm resume, #840) & **PR #829** (Live-domain proof, #765) | Open | **CHANGE / FINISH FAST, DO NOT OVER-INVEST** | Useful for proving current goal-to-agent and budget caps, but #765 tests the *old* labeled single-case classifier path. Land cleanly to close #765/#840, then shift all benchmark effort to #865 (label-free multi-table discovery). |
| **Epic #757** (Dec 31 engineering review), specifically **#758 (P0 arbiter fail-closed)** & **#759 (P0 MCP env)** & **#794 (budget holds)** | Open | **KEEP (P0s MANDATORY)** | Security and autonomous-action safety prerequisites. You cannot make `autonomous` the default (#863) while #758 (autonomous destructive actions calling a real arbiter and failing closed) is open. |
| **Epic #786** (Close forecasting gaps from v1.9.0 field test) | Open | **KEEP (scoped to real backends)** | Forecasting is explicitly part of Idris's autonomous production goal; verifying/replacing labeled Go fallbacks (`internal/forecast/dispatch.go:29-30`) with real backends matters once discovery & forecasting unify. |
| **Epic #681** (v2.1 Warp-inspired platform: #682–#689 — Open Factory Spec, shared components, GitHub event automations, run debugger) | Open | **PAUSE** (except #685 run debugger) | Platform/packaging chrome that does not prove autonomous retail discovery. Keep #685 (run/subagent debugger with model, cost, latency, handoffs) because discovery observability needs it; pause #682, #683, #684, #688, #689. |
| **#672** (Autonomous self-verification of findings) & **#690** (Autonomous production default) | Open | **MERGE INTO #858** | Fold #690 into #863 (already noted) and fold #672 into the new verification/falsification issue under #858 so work isn't duplicated. |
| **New features in `governance`, `decide`, `lessons` (human queues/pins/quorums)** | Ongoing | **DROP / FREEZE** | Already 28,588 prod LOC (24% of `internal/`). Freeze immediately per #863; bug/safety fixes only. |

---

## 5. Critique of New Epic #858 (#859–#865)

### What #858 Gets Right
- Exact, evidence-backed diagnosis of the 7 first-pass issues.
- Strong benchmark integrity discipline in #865 (sealed mode, canaries, transcript audit, 3 distinct frontier models, separate fixed-detector and no-model baselines).
- Clear separation of pack detectors into a benchmark baseline (#862) rather than silent injection.

### Specific Edits Needed on Existing Issues (#859–#865)
1. **#860 (Typed multi-table ingestion):** Explicitly reuse/extend `internal/source/sql.go` (which already has `pgx/v5` Postgres + SQLite + `ReadOnlySQL` + pagination) instead of building a parallel SQL layer. Also require **chronological / entity-grouped schema metadata** (identifying primary timestamp and entity keys like `store_id`, `sku_id`, `supplier_id`) so downstream temporal holdout works without leakage.
2. **#861 (Outcome learning):**
   - Fix typo in **Depends on**: currently reads *"Can run in parallel with #861 and #864"* (self-reference; should be **#862 and #864**).
   - Add an acceptance criterion that **realized outcomes from discovered problems** (e.g., confirmed stockout reduction, shrink recovery, forecast MAE improvement on subsequent periods) feed back into *both* `ImproveSwarm` and discovery hypothesis ranking—not just case-level classification outcomes.
3. **#862 (Remove pack detectors + 8–15 turn loop):**
   - Add **explicit acceptance criteria** removing the anti-novelty filter in `criticDiscoveryFindings` (`discovery/loop.go:1265-1267` dropping mechanisms outside `PatternVocab`) and fixing `DiscoveryEffectPasses` (`L1236-1246`).
   - Require **hard enforcement of `MaxCostUSD` and `MaxTokens`** before raising the loop to 8–15 turns (or explicitly depend on the new budget-enforcement issue).
4. **#863 (Autonomous default + freeze + shrink `engine`):**
   - Add **Depends on #758 (P0)**: do not flip the global default to `autonomous` until destructive actions fail closed through a real arbiter model (#758).
5. **#864 (Steward writes/backtests detectors):**
   - Require **chronological/entity-block holdout** (not interleaved `i%10 >= 7`) and an **implementation-faithfulness check** (verifying the generated SQL/Starlark matches its stated retail mechanism) so the steward doesn't overfit or emit brittle threshold hacks.
6. **#865 (Sealed multi-table retail benchmark):**
   - Expand retail segments beyond inventory/delivery to include at least **pricing/promotions + returns/shrink + labor or e-commerce** tables so cross-segment discovery is actually tested.
   - Score **four** dimensions, not just recall/FPR: (1) novel problem recall, (2) false discovery rate on null + seasonal/holiday distractor scenarios, (3) **causal root-cause & dollar-impact ranking accuracy**, and (4) cost per confirmed true finding.

### Proposed New Issues to Add to Epic #858

1. **`Fix temporal holdout leakage, confounder falsification, and anti-novelty filtering in discovery verification`**
   - Replaces interleaved `i%10 >= 7` splitting (`internal/engine/discovery.go:458-473`) with chronological and entity-grouped (store/SKU) holdout splits, and fixes `DiscoveryEffectPasses` (`discovery/loop.go:1236-1246`) so `LevelShift` and small slices cannot bypass effect-size checks.
   - Removes the `PatternVocab` allowlist drop in `criticDiscoveryFindings` (`loop.go:1257-1267`) so novel, unlabeled mechanisms are never silently discarded.
   - Adds a multi-dimensional verifier + implementation-faithfulness check that tests candidate findings against calendar/holiday/promo confounders, data-quality artifacts (UOM mismatches, missingness, duplicates), and out-of-sample stability before emission (subsuming #672).

2. **`Replace fake discovery swarm critic/arbiter with real multi-agent hypothesis tree, debate, and adversarial falsification`**
   - Fixes `internal/engine/discovery_swarm.go` where `findingContext` is discarded (`L90`) and "critic"/"arbiter" are hardcoded strings (`L155-178`).
   - Implements a shared hypothesis tree across specialist agents (e.g., explorer, SQL/code investigator, adversarial falsifier, arbiter on a distinct frontier model) so agents can cross-examine hypotheses, join findings across partitions/tables, and try to disprove candidates before promotion.
   - Tracks hypothesis lineage (proposed → tested → falsified/confirmed) and prevents duplicate work across rounds.

3. **`Runtime business-impact materiality scoring and prioritization for discovered retail problems`**
   - Moves retail unit-economics modeling beyond the grader-only `internal/bizvalue/score.go` into a runtime materiality engine used by discovery and the steward.
   - Estimates expected dollar/margin/stockout/shrink/labor impact (with uncertainty intervals) from the underlying multi-table data (unit price, margin, volume, holding cost, affected stores/SKUs) rather than ranking solely by raw univariate p-value.
   - Drops or deprioritizes statistically significant but commercially immaterial anomalies, and surfaces top findings ordered by risk-adjusted business impact.

4. **`Causal/counterfactual intervention analysis and controlled retail experimentation primitives`**
   - Extends `internal/causal` beyond linear lagged partial-correlation (`DiscoverGraph`) to support heterogeneous treatment-effect (CATE/DML) estimation with confounder adjustment (holidays, promos, seasonality, store tier) and sensitivity/refutation audits (e.g., placebo treatment, subset stability, unobserved confounder bounds).
   - Adds an experiment-design and readout primitive (matched-store / geo-split / switchback design, power calculation, diff-in-diff readout) so autonomous agents can turn a discovered problem into a safe, measurable retail intervention and feed verified lift back into #861.

5. **`Enforce discovery cost/token budgets, cross-run discovery memory graph, and hypothesis-level observability`**
   - Enforces the currently dead `MaxCostUSD` and `MaxTokens` fields in `internal/engine/discovery.go:34-35, 394-397` with hard pre-call reservations and diminishing-returns stopping rules so 8–15 turn swarms cannot run away on spend.
   - Adds a persistent cross-run discovery knowledge & failure memory store (separating validated findings, known benign quirks like seasonal spikes, and failed hypotheses) so agents compound retail knowledge across runs instead of starting from zero.
   - Emits structured hypothesis-tree traces (cost, tokens, latency, SQL/Starlark executed, verification outcome per finding) aligned with #685.

---

## 6. Prioritized Roadmap

- **Phase 0 — Safety & Integrity Gate (Immediate, parallel):**
  - Land **#758 (P0)** (fail-closed arbiter on autonomous destructive actions), **#759 (P0)**, **PR #843** (distinct arbiter model), **PR #852** (`make precheck`), and **#857/#849** (sealed benchmarks & integrity checklist).
  - Merge **PRs #844–#847** (retail dataset adapters) and **PR #841/#829** cleanly; freeze new features in `governance`, `decide`, `lessons`.
- **Phase 1 — Data, Tools & Honest Verification (Foundation):**
  - **#860** (typed multi-table SQL/Starlark extending `internal/source/sql.go`, no 20k cap) + **#859** (open-ended investigation mode & steward tool grants).
  - **New Issue 1** (fix `i%10 >= 7` temporal holdout leakage, confounder/data-quality verifier, remove anti-novelty `PatternVocab` drop) + **New Issue 5** (hard `MaxCostUSD`/`MaxTokens` enforcement & cross-run memory).
- **Phase 2 — True Multi-Agent Exploration & Prioritization:**
  - **#862** (remove pack detectors from discovery, 8–15 turn evidence-based loop) + **New Issue 2** (real multi-agent hypothesis tree, shared context, adversarial falsifier & distinct-model arbiter).
  - **New Issue 3** (runtime business-impact materiality scoring).
  - **#863** (autonomous default, once #758 is merged; shrink `internal/engine` & retire `*_compat.go`).
- **Phase 3 — Self-Improvement & Problem-to-Improvement Loop:**
  - **#861** (autonomous outcome-grounded learning) + **#864** (steward-written, chronologically backtested, versioned detectors).
  - **New Issue 4** (causal/counterfactual CATE estimation + matched-store experimentation primitives).
- **Phase 4 — Sealed Live Multi-Table Proof:**
  - **#865** (sealed live multi-table retail benchmark across inventory, supply chain, pricing/promo, shrink/returns, with 0 pack detectors, 3 distinct frontier models, fixed-detector & no-model baselines, scoring novelty recall, FPR, causal/dollar-impact ranking, cost, and transcript audit).
