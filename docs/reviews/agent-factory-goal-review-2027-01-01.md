# Deep Architecture & Code Review: Agent Factory vs. Goal

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `040ce45` (`origin/main`, detached HEAD at `/workspace/benchmarks/v765-live-domain-proof/repo`)  
**Scale:** 119,312 lines of production Go + 58,531 lines of test Go under `internal/` (177,843 Go LOC total), plus 12,555 TS/JS LOC in `web/`, 3,678 Go LOC in `cmd/`, and 25,959 YAML/JSON LOC in `internal/`.

---

## Executive Verdict: **NO** (with a partial foundation in isolated analytics packages)

At face value, **Agent Factory has not been built the way it should be built to achieve Idris's goal.**

The stated goal is an autonomous swarm of agents that, given a high-level goal and raw retail data—without humans writing prompts, rules, schemas, or column lists—explores the data, discovers unknown complex problems humans have missed for decades, and continuously improves itself from real outcomes.

What the repository actually is today is **two disconnected systems bolted into one 119k-LOC Go monolith**:
1. **The primary system (Steward + Runtime + Governance + Lessons):** A heavily governed, **single-case classification and routing platform** where humans define schemas/enums/policies, humans settle cases in review queues, and `ImproveSwarm` can only improve from human-settled labeled cases.
2. **A secondary, siloed analytics engine (`internal/discovery`, `forecast`, `timeseries`, `changepoint`, `rca`, `causal`, `codemode`):** A genuine, non-trivial set of statistical primitives and a 4-turn hypothesis loop—but it is **completely disconnected from the Steward**, heavily propped up by deterministic pack detectors that overwrite/rescue the LLM, restricted to a single flat table of `TEXT` columns in SQL, and proven in live benchmarks to add only **+4–5% recall** over the no-LLM deterministic detector (at the cost of 5–8 false positives).

In short: the codebase is engineered like a **human-in-the-loop enterprise case-triage workflow engine**, not an **autonomous open-ended retail problem-discovery swarm**.

---

## 1. Autonomy

### Codebase Investment Breakdown (`internal/`, production `.go` only)

| Functional Area | Packages | Prod Go LOC | Share |
| --- | --- | ---: | ---: |
| **Plumbing & Monolith Wiring** | `engine` (22.6k), `store` (10.0k), `api` (6.8k), `model` (3.7k), `reports`, `obs`, etc. | 46,415 | **38.9%** |
| **Human Governance & Case Routing** | `lessons` (8.5k), `learning` (3.8k), `governance` (3.6k), `decide` (3.0k), `observe` (2.2k), `predicate` (1.4k), `supply` (1.3k), `actions` (1.1k), `secrets`, `checks`, `redact`, `confine`, `auth`, `done`, `egress` | 28,588 | **24.0%** |
| **Runtime & Providers** | `runtime` (9.4k), `providers` (5.9k), `domains` (2.9k), `mcp` (2.4k), `source` (1.8k), `streams`, `target`, `images`, `addons`, `llm`, `worker` | 24,013 | **20.1%** |
| **Autonomous Discovery & Analytics** | `discovery` (5.2k), `forecast` (2.9k), `codemode` (2.0k), `timeseries` (1.1k), `changepoint` (0.6k), `rca` (0.6k), `causal` (0.6k) | 12,953 | **10.9%** |
| **Steward & Evaluation** | `steward` (3.7k), `eval` (1.3k), `scorecard` (0.9k), `publicbench` (0.6k), `bizvalue` (0.4k), `domaintest`, `evaluator` | 7,343 | **6.2%** |
| **Total** | | **119,312** | **100.0%** |

Human-governance, review queues, trust ladders, and lesson-from-correction machinery account for **2.2x more production code** than all discovery, forecasting, causal, RCA, and Starlark analytics combined (28.6k vs. 13.0k LOC).

### Where Autonomy Breaks in Code

1. **The Steward cannot grant discovery, analytics, code-execution, SQL, or memory tools:**
   - `internal/engine/forecast_tools.go:257-272` defines `stewardGrants` as **only 7 forecasting tools** (`forecast_series`, `backtest_forecast`, `select_forecast_model`, `classify_demand_pattern`, `forecast_intermittent`, `impute_stockouts`, `detect_regime_shifts`), plus `web_search` *only* when the worker provider is Gemini.
   - `internal/steward/build.go:1024-1055` (`parseStewardDraft`) silently drops any other tool via `grantable(spec.Tools, grants)`, and ignores model tiers, permissions, and limits.
   - `internal/engine/steward.go:71-74` hardcodes `def.PatternVocab.Tasks = []string{"forecasting"}` whenever tools are granted.
   - `internal/domains/loader.go:969-972` even rejects any `pattern_vocab.tools` entry that is not in `forecast.ToolNames()`.
2. **The Steward cannot explore raw datasets—it requires labeled `Cases` with `Expected` answers:**
   - `internal/steward/case.go:15-27`: `Case` is explicitly `"one past case with a known ground-truth answer"` (`Expected any`).
   - `internal/steward/build.go:930-976` (`askSteward`) passes `goal`, `past_cases` (input + expected answer), `known_answers`, `answer_fields`, and `known_rules` to the steward LLM and asks for a single JSON `Draft` (`case_definition`, `skill`, `allowed_answers`, `agents[]`).
   - `internal/engine/steward.go:38-40` refuses any design that lacks `allowed_answers` or `answer_fields`.
   - New domains always start in `model.ModePractice` with `Authorities: {"owner": {"decide", "policy"}}` and no agent authority (`internal/engine/steward.go:57-60`).
3. **Zero connection between Steward and Discovery:**
   - A repo-wide grep confirms `StartInvestigation` and `RunDiscoverySpecialist` are called only from CLI (`cmd/agent-factory/main.go:902`), HTTP API (`internal/api/investigations.go:25`), `proveit.go:202`, and `pattern_ops.go:168`—**never from `internal/steward` or `internal/runtime`**.

---

## 2. Discovery Primitives

The analytics packages themselves are **real Go implementations, not empty stubs**, which is a genuine strength of the repo:
- `internal/timeseries/` (1,079 LOC): MSTL decomposition, rolling residual anomaly scoring, subsequence scoring, VUS metrics.
- `internal/changepoint/` (595 LOC): BOCPD and PELT changepoint detectors.
- `internal/rca/localize.go` (588 LOC): Multi-dimensional KPI root-cause cuboid localization (up to 8 dims, 50k rows, 85% explain target).
- `internal/causal/causal.go` (571 LOC): Lagged directed graph discovery (up to 24 vars, 20k rows) and DoWhy-style effect estimation with refutations.
- `internal/codemode/` (1,998 LOC): Sandboxed in-process Starlark evaluator with step/memory budgets (20M steps, 64MB, 20k rows) and a `pattern` module wrapping anomaly, changepoint, RCA, and causal tools (`internal/codemode/pattern.go`).
- `internal/discovery/` (5,228 LOC): Table profiling (`profile.go`), slice comparison (`compare.go`), and a bounded 4-turn hypothesis loop (`loop.go`, `agent.go`).

**However, five severe architectural limits prevent these primitives from powering open-ended discovery:**

1. **Deterministic detectors do most of the work and overwrite the LLM:**
   - In `internal/discovery/loop.go:47-219` (`runDiscoveryHypothesisLoop`), before the LLM even runs turn 1, the engine runs `scanDiscoveryTools`, `profileDiscoveryTables`, and `scanDiscoverySignals`.
   - The LLM gets at most `discoveryLoopMaxTurns = 4` (`loop.go:18`), and breaks immediately after the first turn with no error (`loop.go:172-175`: *"Every part of the answer ran. Asking again only invites weaker guesses."*).
   - After the LLM finishes, `loop.go:183-187` runs `AddPackDetectorFindings` *"as the safety net for what the model missed"*—and lines 315–326 **replace overlapping model findings with deterministic pack detector hits**. If the loop finds nothing, `fallbackPackDetector` (`loop.go:216, 331`) runs the fixed pack detector anyway.
   - The prompt (`loop.go:530-544`) explicitly steers the LLM to emit simple JSON `findings`/`tests` lists and use `starlark` or `sql` *"only when the two lists above cannot express the check."*
2. **No cross-dataset joins or typed relational schemas:**
   - `internal/discovery/agent.go:576-660` (`executeDiscoverySQLSchema`) loads all records into a **single flat in-memory SQLite table named `records` where every column is typed `TEXT`** (`quoteSQLIdent(name) + " TEXT"`, line 601). Real retail discovery requires joining POS sales, inventory snapshots, POs, shipments, promotions, price histories, and store attributes across tables.
3. **Hard-capped data scale:**
   - Starlark and SQL discovery hard-cap at **20,000 rows** (`discovery/agent.go:227-238, 581`). Real retail stores/SKUs generate millions of rows per week.
4. **Go forecasting tools are labeled fallbacks:**
   - `internal/forecast/dispatch.go:29-30`: *"Handle runs one forecasting tool on the labeled Go fallback unless a stricter backend is requested. Real library backends are served by the Python sidecar."* (Python sidecar availability was not verified live.)
5. **Memory is case-scoped and read-only for lessons/precedents:**
   - `internal/engine/memory_tools.go:16-19` exposes `/memories/lessons` and `/memories/precedents` as read-only and restricts agent writes to `/memories/proposals`. Discovery runs do not share an autonomous cross-investigation hypothesis/knowledge graph.

---

## 3. Open-Ended vs. Task-Shaped

The system is overwhelmingly **task-shaped**, not open-ended:
- **Steward & Runtime** require a `case_definition`, `allowed_answers` or `answer_fields`, and labeled `Cases`. Every runtime `Propose` processes one discrete `Case` and outputs a structured answer checked against static rules.
- Even the brand-new `examples/exception-sensing/domain.yaml` (merged in PR #839) is shaped as a **single-record classifier** (`case_definition: exception_record`, `governance_mode: hybrid`) with a 25-value hardcoded `exception_code` enum, an 8-value `root_cause` enum, `person_required` gates for severity 1 or `judgment`, and hardcoded `offline_rules`.
- Only `internal/discovery` attempts open-ended dataset exploration—and even there, when run without a human-authored domain pack (`benchmarks/results/pattern-discovery-live.md:30`), DeepSeek found the right slice 64% of the time but named the cause for only **22%** because without a pack's mechanism list it falls back to generic labels like `slice_difference`.

---

## 4. The Self-Improvement Loop

`BuildSwarm` and `ImproveSwarm` have **good anti-overfitting discipline** (train/unseen split within practice via `HideCases` in `internal/steward/unseen.go`, held-out final test in `build.go:660-700`, single-agent vs. team gate, and `SameAsToday` numeric baseline in `baseline.go`), **but the loop cannot autonomously self-improve from outcomes**:

1. **`ImproveSwarm` is strictly gated on human-decided cases:**
   - `internal/engine/steward_cases.go:9-23` (`settledCases`) calls `f.groundTruth(c, AssessOptions{IncludeProposed: false})`.
   - `internal/lessons/replay.go:762-790` (`GroundTruth`) reads **only `c.DecisionID`** (`dec.ConfirmedAnswer` or `dec.Verdict == "accept"`). It never reads outcome records.
   - Without human decisions, `ImproveSwarm` exits unchanged (`internal/steward/improve.go:140-142, 156-158`).
2. **Outcome autonomy exists in `internal/lessons/outcome_autonomy.go` (1,506 LOC),** implementing canary blast-radius/cost gates and drift rollback for *actions*, but it does **not** feed outcomes back into `Steward` design search or `Discovery` hypothesis generation.
3. **Steward design search is narrow:**
   - `BuildSwarm` runs at most `defaultBuildRounds = 3` (`build.go:24`), editing only a text `skill` prompt and up to 4 specialist prompts/DAG edges (`after`). It cannot write new detectors, synthesize code tools, add data joins, or change model routing.
   - The Jan 1 live `incident-triage` proof (11/24 practice, 4/8 unseen vs. 12/24 hand-written baseline; killed at 30-min timeout) shows that prompt-only swarm synthesis over 3 rounds does not yet beat a simple baseline.

---

## 5. Retail Fit

- **What exists:**
  - Demand & inventory forecasting primitives in `internal/forecast/`: intermittent demand (`intermittent.go`), stockout imputation (`ToolImputeStockouts`), hierarchical reconciliation (`hierarchy.go`), conformal intervals (`conformal.go`), regime shifts (`ToolDetectRegimes`).
  - Retail-adjacent example packs: `price-records`, `product-grouping`, `exception-sensing` (`examples/`).
- **What is missing for real retail complexity:**
  - **Multi-table relational model:** Retail problems live across joins (POS × promo calendar × store inventory × DC shipments × supplier lead times × price changes). Single-table flat `records` SQL (`discovery/agent.go:601`) cannot express this.
  - **Retail-native analytical primitives:** No price elasticity / promo lift / cannibalization decomposition, no perpetual-inventory-vs-POS shrink reconciliation, no supplier OTIF / lead-time variance attribution, no markdown/clearance optimization, no assortment/store-clustering primitives.
  - **Scale & streaming:** 20k-row hard cap in Starlark/SQL discovery vs. real retail SKU-store-day panels.

---

## 6. Evaluation Honesty

The repo has **real statistical rigor** (FDR gates, holdout checks, `scriptIgnoresRecords` anti-cheating check at `discovery/agent.go:251`), **but the headline benchmarks currently flatter the system rather than proving the goal**:

1. **Live pattern discovery shows the LLM barely beats the fixed detector:**
   - In `benchmarks/results/pattern-discovery-live.md` (Dec 31, 2026, 36 runs, 180 synthetic planted patterns):
     - Built-in detector, **no model**: **126/180 (70%)**, 0 wrong findings.
     - Qwen4 35B + detector: **134/180 (74%)**, 5 wrong findings.
     - DeepSeek V4.1 Flash + detector: **135/180 (75%)**, 8 wrong findings.
   - Because `AddPackDetectorFindings` (`discovery/loop.go:183-187`) runs the deterministic detector *inside* the LLM pipeline, the headline 75% recall is mostly the hardcoded detector carrying the score.
2. **Release scorecard is offline-only and loses to seasonal naive:**
   - `benchmarks/proveit/scorecards/v1.9.0/SCORECARD.md` ran in `offline` mode only (no live models). On `offline-forecast-fixture`, Agent Factory MAE `0.4357` **lost** to `seasonal_naive` (`0.0000`).
3. **Synthetic benchmarks vs. real retail data:**
   - `internal/eval/eval.go` and `benchmarks/phase13/` rely on synthetic generators. As seen in PRs #844–#847 (Epic #830, currently in review and not yet merged to `main`), retail exception-sensing benchmarks are the right direction, though recent reviews caught benchmark leakage (planted markers in agent input, self-compared scoring) that Epic #848 is now addressing.

---

## 7. Engineering Quality

- **God-object monolith in `internal/engine`:** 69 production files, **22,592 prod LOC** (+ 20,026 test LOC = 42.6k LOC in one package). `Factory` (`internal/engine/factory.go`) wires almost every subsystem directly.
- **2,971 LOC of compatibility shims:** Nine `internal/engine/*_compat.go` files (`runtime_compat.go` 650 LOC, `lessons_compat.go` 632 LOC, `governance_compat.go` 415 LOC, etc.) exist purely to bridge half-extracted packages back to `Factory`.
- **Two parallel "swarm" concepts:** `internal/runtime/swarm.go` (case-level specialist roster/board) and `internal/engine/discovery_swarm.go` (partitioned dataset investigation rounds) share terminology ("swarm", "critic", "arbiter") but share no orchestration, state, or learning loop.
- **Large monolithic files:** `internal/lessons/outcome_autonomy.go` (1,506 LOC), `internal/discovery/loop.go` (1,417 LOC), `internal/engine/discovery.go` (1,398 LOC), `internal/steward/build.go` (1,207 LOC), `internal/engine/memory_tools.go` (1,043 LOC).
- **Not verified in this pass:** Full `go test ./...` suite, Python forecasting sidecar, `web/` frontend, and unmerged PRs #841–#852.

---

## Top 7 Structural Changes to Achieve the Goal (Ranked by Impact)

1. **Unify Steward and Discovery: Make Open-Ended Investigation a First-Class Swarm Mode**
   - *Why:* Today `BuildSwarm` only builds single-case classifiers with 7 forecast tools; `discovery` is a separate silo.
   - *First step:* Add a `DatasetInvestigation` target mode to `internal/steward/build.go` and expand `stewardGrants` (`internal/engine/forecast_tools.go:259`) so the steward can grant `codemode`, `compare_records`, `patternBuiltinTools` (anomaly, changepoint, RCA, causal), and SQL query tools—and remove the `allowed_answers` requirement (`internal/engine/steward.go:38`) for discovery domains.

2. **Replace Single-Table `TEXT` SQL with a Multi-Table Typed Analytical Engine (DuckDB / Typed SQLite)**
   - *Why:* Retail problem-finding requires joining POS, inventory, PO, shipment, promo, and price tables at >20k rows with numeric/date types.
   - *First step:* Replace `executeDiscoverySQLSchema` (`internal/discovery/agent.go:576`) with multi-table typed schema ingestion (inferring `REAL`/`INTEGER`/`TEXT`/`TIMESTAMP` per table from dataset snapshots, supporting `JOIN` across named tables, and raising the row cap via streaming/columnar queries).

3. **Turn the Discovery Loop into a True Multi-Agent Hypothesis-Driven Swarm (and Remove the Pack-Detector Crutch)**
   - *Why:* A 4-turn single-LLM loop that exits after turn 1 and gets rescued/overwritten by `AddPackDetectorFindings` (`discovery/loop.go:172, 183`) will never find problems humans didn't already code detectors for.
   - *First step:* Separate deterministic pack detectors into an *explicit baseline* for benchmarking rather than silently injecting/replacing LLM findings in `runDiscoveryHypothesisLoop`. Give discovery agents an iterative explore → hypothesize → write code/SQL → test on holdout → critique loop (8–15 turns) with shared investigation memory.

4. **Close the Autonomous Outcome-to-Steward Learning Loop (Remove Human-Decision Gate)**
   - *Why:* `ImproveSwarm` cannot learn without human `DecisionID`s (`internal/engine/steward_cases.go:10`, `internal/lessons/replay.go:762`).
   - *First step:* Extend `GroundTruth` / `settledCases` to accept verified objective `Outcome` records (realized demand, actual stockouts, confirmed shrink/late-delivery metrics, holdout validation scores) in `autonomous` governance mode so `ImproveSwarm` optimizes against reality, not human opinions.

5. **Prove Autonomous Discovery on Sealed, Multi-Table Retail Benchmarks Before Adding More Governance**
   - *Why:* No live benchmark yet proves the agent swarm beats simple baselines on real retail problems; the latest release scorecard is offline-only.
   - *First step:* Freeze new features in `governance`, `decide`, and `lessons` (already 28.6k LOC). Merge Epic #830 + #848's sealed benchmark harness and run a live head-to-head on multi-table retail datasets where the metric is **novel planted/real problems discovered with 0 pack detectors vs. statistical + rule baselines**.

6. **Allow Steward-Synthesized Code Tools & Detectors (Not Just Prompt Edits)**
   - *Why:* Editing system prompts across 3 rounds cannot discover complex quantitative retail patterns (promo cannibalization, phantom inventory, supplier lead-time drift).
   - *First step:* Let `BuildSwarm` and `ImproveSwarm` synthesize, backtest, and version reusable Starlark/SQL analytical modules stored in the domain definition, gated by holdout lift and anti-leakage checks.

7. **De-Blote `internal/engine` and Demote Human-Governance to an Optional Policy Plugin**
   - *Why:* 22.6k prod LOC in `engine` + 2.97k LOC of `*_compat.go` shims + 28.6k LOC of human-review machinery create high friction and Windows/resume fragility on every change.
   - *First step:* Make `GovernanceAutonomous` the true zero-overhead default execution path (bypassing review queues/pins/quorums when autonomous), and retire the `*_compat.go` wrappers by inverting dependencies onto clean interfaces.
