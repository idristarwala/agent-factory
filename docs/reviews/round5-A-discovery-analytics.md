# Round 5 Deep Review — Area A: Core Discovery Capability, Retail Problem Breadth, Primitives, Forecasting & Steward Liberty

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `1852ee1577669bc7adfd82747f546bfb53b1c4fd` (`1852ee1`, detached `origin/main`)  
**Prior artifacts cross-checked:** Goal reviews 1–3 (`/workspace/reviews/agent-factory-goal-review*-2027-01-01.md`), all four Round 4 reviews (`round4-A` through `round4-D`), Epic #858 (#859–#891), and standalone security issue #883.

## Executive Verdict: **YES — 3 Material New Gaps Remaining (2 High, 1 Medium) + 4 Targeted Edits to Existing Issues**

After four rounds of deep reviews (32 child issues under Epic #858 plus #883), Area A is **close to saturation**. The major structural gaps from Rounds 1–4 (slice-only ontology #876, retail domain primitives #877/#874, forecasting covariates/grants #879, steward liberty ceilings #878, MCP/domain-pack bridge #888, cross-segment transfer #890) are now tracked. However, a fresh code audit at `1852ee1` verified **three remaining material gaps** in Area A that no prior review or issue covers:

---

## 1. Material New Gaps

### Gap A5-1 (HIGH): Steward `BuildSwarm` / `ImproveSwarm` Has No Unlabeled Discovery Evaluation Loop (`len(r.practice) == 0` Exits After Round 1 Untested)

**Code evidence (`1852ee1`):**
- `internal/steward/build.go:405-409`:
  ```go
  if len(r.practice) == 0 {
      r.build.Rounds = append(r.build.Rounds, record)
      r.best, r.bestDraft = def, draft
      return
  }
  ```
  When the steward builds a swarm for an unlabeled retail discovery goal (no past labeled `practice` cases), `r.design()` immediately returns after Round 1 without ever running the team on the dataset, evaluating its findings, or iterating on team roles, prompts, tools, or topology.
- `internal/steward/build.go:410-420` & `internal/steward/score.go`: When `r.practice` is non-empty, `r.tryOut()` evaluates candidate teams exclusively by running `RunCase` on labeled `Case` objects and scoring `answer == ground_truth`.
- `grep` across `internal/steward/` confirms **0 references** to `discovery`, `investigation`, or `hypothesis`.
- **Why not covered by #859, #864, #878, or #882:** #859 adds a `DatasetInvestigation` target mode and drops the `allowed_answers` refusal so `BuildSwarm` can produce a discovery domain without labeled cases, and #864 lets `BuildSwarm` propose/backtest SQL or Starlark *detector modules*. None of #859–#891 replaces the `len(r.practice) == 0` early-return with an iterative unlabeled-discovery team-evaluation loop that runs candidate discovery teams on a dataset split and scores them on chronological holdout replication, risk-adjusted materiality, falsification survival, and cost per verified finding.

**Proposed Issue:**
- **Title:** Add iterative unlabeled-discovery evaluation loop to Steward BuildSwarm and ImproveSwarm
- **Body:**
  Replace the `len(r.practice) == 0` early-return in `internal/steward/build.go:405-409` so `BuildSwarm` and `ImproveSwarm` do not stop after a single untested draft when designing autonomous discovery teams. When targeting a dataset without labeled cases, execute each candidate discovery team on a training/chronological-holdout split and score it on holdout replication rate, risk-adjusted gross-margin materiality (#870), confounder/falsification survival (#867), finding diversity, and spend per verified finding (#868). Feed failure traces and dead-end hypotheses back to the steward across build rounds to refine team roles, prompts, tool grants, and topology before selecting the best team.

---

### Gap A5-2 (HIGH): Starlark Sandbox (`internal/codemode/interp.go`) Lacks `math`, Date/Time, `json`, and Regex Primitives and Suppresses `call()` Whenever `vars != nil`

**Code evidence (`1852ee1`):**
- `internal/codemode/interp.go:221-229`: `predeclared` registers only `stats`, `pattern`, `range`, `sum`, and conditionally `call`. Because `Load` is disabled (`interp.go:205-207`) and `go.starlark.net/starlark` does not include `math`, `json`, `time`, or `re` in `Universe`, agent-authored Starlark scripts (#859, #864) cannot call `math.log`/`exp`/`sqrt`/`pow` (needed for log-log elasticity, Poisson/newsvendor safety stock, exponential decay), cannot parse or diff timestamps (`receipt_date - ship_date`, `day_of_week`, rolling calendar windows), cannot parse JSON columns, and cannot run regexes on SKUs or return reasons.
- `internal/codemode/interp.go:227-229`:
  ```go
  if vars == nil {
      predeclared["call"] = starlark.NewBuiltin("call", state.builtinCall)
  }
  ```
  Whenever a Starlark script receives global variables (`vars != nil`, such as `records` or `tables` in discovery), `call(...)` is silently omitted from `predeclared`. Even after #878 upgrades `internal/discovery/agent.go:230-239` from `EvalPure` to `codemode.Run`, discovery scripts passed `vars` will still fail to call SQL, forecasting, causal, or detector tools unless this guard is fixed.

**Proposed Issue:**
- **Title:** Add pure math, date/time, JSON, and bounded regex modules to codemode Starlark and enable `call()` when `vars != nil`
- **Body:**
  Expand `predeclared` in `internal/codemode/interp.go:221-229` with sandbox-safe, pure-Go Starlark modules for `math` (`log`, `exp`, `sqrt`, `pow`, `floor`, `ceil`, `abs`, `round`), `time`/date parsing and calendar arithmetic (`parse_time`, `days_between`, `day_of_week`, `week_of_year`), `json` (`encode`/`decode`), and linear-time RE2 `re` matching, all respecting step and memory budgets (#871). Fix `interp.go:227-229` so `call(...)` is registered whenever `host != nil && len(allowed) > 0`, even when `vars != nil` (passing `records`/`tables` globals), unblocking #878's Starlark-to-tool bridge.

---

### Gap A5-3 (MEDIUM): Free-Text Retail Signal Analytics Missing (No Theme-Lift, N-Gram/TF-IDF, or Semantic-Clustering Primitives for Reviews, Return Reasons, Audit Notes, or Vendor Disputes)

**Code evidence (`1852ee1`):**
- Cross-checking all 34 issues (`#858`–`#891`): `#874` mentions *"Optionally expose text signals (reviews, return reasons) as analyzable features"* with **zero** Acceptance Criteria and no text-analytics primitives; no other issue covers unstructured text discovery.
- `internal/codemode/`, `internal/discovery/`, `internal/timeseries/`, and `internal/rca/` contain zero text-analytics primitives (no TF-IDF/n-gram lift comparing slices, no emerging defect-phrase change-point detector, no embedding-backed theme clustering).
- **Retail impact:** Across Returns & Fraud, Store Ops, Vendor/Supply Chain, and Fulfillment/E-commerce, root causes of chronic retail problems (sizing defects, counterfeit/resealed returns, carrier packaging damage, recurring store-audit failures) frequently exist only in free-text fields (`return_reason`, `customer_review`, `support_ticket`, `audit_note`, `asn_comment`).

**Proposed Issue:**
- **Title:** Add free-text retail signal primitives: TF-IDF/n-gram lift, theme clustering, and emerging defect-phrase detection
- **Body:**
  Add sandbox-safe text-analytics primitives to `internal/codemode` and steward-grantable discovery tools (#859, #874) so agents can uncover root causes hidden in retail free text (return reasons, customer reviews, support tickets, store audit notes, vendor dispute comments). Provide deterministic n-gram/TF-IDF lift comparing target vs. baseline slices, emerging-phrase change-point detection over time, and optional embedding-backed theme clustering (reusing `Factory.Embedder`), always running after PII redaction and untrusted-data fencing (#871).

---

## 2. Proposed Edits & Bug Fixes to Existing Issues

1. **#879 (Forecasting autonomy):** Add two concrete bugs verified in `internal/forecast/panel.go`:
   - `featuresAt` (`internal/forecast/panel.go:154-160`) encodes day-of-week as a single linear integer `dow = float64(series[i].Time % 7)` (implying monotonic linear growth from day 0 to day 6), and `ridgeFit` (`L166`) regularizes raw unstandardized features including the intercept `bias`. Replace with cyclical/one-hot day-of-week encoding and standardized features with an unpenalized intercept.
   - `FitGlobalPanel` (`panel.go:57-68, 127`) drops series with `< 8` observations and cannot forecast cold-start/new SKUs or new stores; add attribute/peer-based cold-start forecasting (coordinating with #877's peer clustering).
2. **#878 (Steward & discovery-agent liberty ceilings):** Explicitly call out `internal/codemode/interp.go:227-229` (`if vars == nil` suppressing `call(...)`), or depend on Gap A5-2, so switching `internal/discovery/agent.go` from `EvalPure` to `codemode.Run` actually exposes tools when `records`/`tables` globals are passed.
3. **#859 (Open-ended investigation mode) & #864 (Steward-written detectors):** Cross-link Gap A5-1 so `BuildSwarm` does not exit untested after Round 1 (`internal/steward/build.go:405-409`) when `len(r.practice) == 0`.
4. **#859 / #867 (Discovery preflight accuracy):** `internal/discovery/preflight.go:62-91` (`PreflightStarlark`) documents that it *"dry-runs a script on a tiny sample"* (`L62`), yet it only calls `codemode.Parse(candidate)` and never executes the script; either perform an actual bounded dry-run on the 3-row sample or fix the contract/comment.
