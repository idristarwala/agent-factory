# Round 4 Deep Review — Area D: Finding-to-Action Loop, Agent Liberty, Orchestration & Product Surface

**Date:** January 1, 2027 (America/Chicago)  
**Repository:** `idristarwala/agent-factory`  
**Commit reviewed:** `0a72c58914e3343bc0468560b68c16562652ee37` (`0a72c58`, detached `origin/main` at `/tmp/review-D`)  
**Prior artifacts reviewed:**
- `/workspace/reviews/agent-factory-goal-review-2027-01-01.md` (Pass 1)
- `/workspace/reviews/agent-factory-goal-review-2nd-pass-2027-01-01.md` (Pass 2)
- `/workspace/reviews/agent-factory-goal-review-3rd-pass-2027-01-01.md` (Pass 3)
- Epic `#858` and all 17 child issues (`#859`–`#875`), plus open Epics `#830` and `#848`.

---

## Verdict: **Material New Gaps — YES (4 new material gaps + 5 targeted edits to existing issues)**

Passes 1–3 and Epic `#858` (`#859`–`#875`) now cover the core analytical discovery engine, verification, budgets, security, continuous triggers, and basic finding-to-action/UI shells. However, auditing **Area D** against Idris's goal (*agents with the right primitives, tools, and liberty autonomously finding problems across retail segments and improving them, with autonomous/hybrid/human-governed modes supported*) uncovered **4 material gaps** not covered by any prior review or issue—plus concrete integration and contract bugs in `#858`'s planned build waves.

---

## 1. Material New Gaps (Not Covered by Passes 1–3 or `#859`–`#875`)

### Gap D1 (HIGH): External MCP Tool Bridge & Declarative Domain Packs (`domain.yaml` + `SKILL.md`) Are Disconnected from Autonomous Discovery

**Code evidence:**
- **0 MCP wiring in discovery or steward:** `internal/mcp` (~2.4k LOC; OAuth 2.1 PKCE, stdio/HTTP transports, egress policy, wired via `f.ensureMCP(d)` at `internal/engine/mcp.go:57-88`) is imported only by `internal/runtime/` and `internal/engine/` (for single-case triage and sources). There are **0 imports** of `internal/mcp` in `internal/discovery/`, `internal/engine/*discovery*`, `internal/steward/`, or `internal/codemode/`. Across all 18 issues (`#858`–`#875`), `mcp` is mentioned **0 times**.
- **Declarative `domain.yaml` rejects discovery domains:** `internal/domains/loader.go:463-471` hard-rejects any domain pack missing `case_definition`, `h_max > 0`, `expert_time_limit > 0`, or `allowed_answers`/`answer_fields`. (`#859` only cites `internal/engine/steward.go:38-40` and `loader.go:969-972`, missing `loader.go:463-471`.)
- **Discovery ignores `SKILL.md`:** `internal/domains/loader.go:508-519` mandates `SKILL.md` for every domain pack, yet `internal/discovery/` has **0 references** to `Domain.Skill` (`SKILL.md`).

**Why material:** Declarative `domain.yaml` + `SKILL.md` + `mcp:` servers are the platform's primary extension points for new retail segments (grocery perishables, apparel markdowns, omnichannel BOPIS, pharmacy) and live retail systems (ERP, WMS, POS, Shopify, Snowflake/Databricks). Today, a retail segment pack for autonomous discovery is rejected by the loader unless it invents fake case-classification enums, its `SKILL.md` guidance is ignored by discovery, and its MCP servers cannot be called by discovery agents or granted by the steward.

**Proposed issue:**
- **Title:** `Bridge domain MCP tools and declarative domain packs (domain.yaml + SKILL.md) into autonomous discovery and steward grants`
- **Body:**
  > Allow declarative `domain.yaml` packs to declare `mode: investigation` / autonomous discovery without requiring single-case `case_definition` or `allowed_answers`/`answer_fields` (`internal/domains/loader.go:463-471`).
  > Inject `Domain.Skill` (`SKILL.md`) into discovery agent context and wire domain-configured MCP servers (`internal/engine/mcp.go:57-88`) as grantable read-only exploration tools in `internal/discovery/` and `internal/steward/` (respecting trust-ladder tiers and #871 prompt fencing).
  > Gate mutating MCP tools behind the intervention arbiter (#873) so retailers can connect live ERP/WMS/POS/warehouse MCP servers without modifying Go code.
  > Add integration tests loading a declarative retail discovery pack with `SKILL.md` and a mock MCP server end to end.

---

### Gap D2 (HIGH): `internal/actions` & `ArbitrateDestructive` Case-Decision Lock-In + Missing Multi-Intervention Conflict & Experiment-Isolation Coordination

**Code evidence:**
- **Single-case lock-in blocks `#873`:** `internal/actions/actions.go` hard-requires a `CaseID` and an accepted `Decision` in `PreviewAction` (`L75`), `Authorize` (`L111, L119`), and `Execute` (`L230, L242`). Likewise, `DestructiveExecuteGate` (`internal/governance/trust.go:379`) and `ArbitrateDestructive` (`internal/governance/arbiter.go:134-280`) take `c model.Case` and build the arbiter prompt strictly from `c.ID`, `c.Members`, `c.Input`, `c.Condition`, and `c.PlanGoal`—with no finding, materiality, causal, or simulation context. Meanwhile, real action targets already exist in `pkg/target/http.go`, `pkg/target/mcp.go`, and `pkg/target/file.go` (with `ReadState`, `Lookup`, `Verify`, `Undo`), yet `#873` mentions neither `pkg/target/` nor decoupling `internal/actions`/`ArbitrateDestructive`.
- **Zero multi-intervention conflict resolution:** Across `internal/actions/`, `internal/governance/`, and `#858`–`#875`, there are **0 primitives** for cross-intervention conflict detection, shared-resource arbitration, or experiment isolation (the only "conflict" check in `internal/actions/` is double-undo at `delivery.go:139, 176`).

**Why material:** In real retail, autonomous agents across segments will propose coupled or contradictory interventions on overlapping entities (e.g., Pricing marking down SKU-42 at Store-7 while Replenishment raises safety stock on SKU-42 at Store-7; 10 stores competing for constrained DC inventory; or two overlapping store experiments contaminating each other's control groups). Without decoupling `actions`/`ArbitrateDestructive` from `CaseID` and adding an entity/resource conflict & experiment-isolation coordinator, `#873` will either duplicate the delivery/undo stack or ship self-contradictory retail actions that invalidate A/B readouts.

**Proposed issue:**
- **Title:** `Decouple actions/arbiter from single-case CaseID and add multi-intervention conflict & experiment-isolation coordination`
- **Body:**
  > Generalize `internal/actions/actions.go` (`L75, L111, L119, L230, L242`) and `internal/governance/arbiter.go:134-280` (`ArbitrateDestructive`) so finding-driven retail interventions can flow through `Preview -> Arbiter/Human Auth (autonomous/hybrid/human_governed) -> pkg/target Execute (HTTP/MCP/File) -> Readback/Undo` without fabricating a `CaseID`/`Decision`.
  > Add an intervention coordinator that detects entity/scope overlaps (store, SKU, DC, budget pool), resolves or flags contradictory policy changes (e.g., simultaneous markdown + safety-stock increase), and enforces experiment-isolation locks so concurrent store tests (#869) do not contaminate each other's treatment/control groups.
  > Verify with tests covering conflicting multi-agent retail proposals and overlapping matched-store experiments.

---

### Gap D3 (HIGH): Zero Cross-Domain / Cross-Segment Transfer Learning

**Code evidence:**
- Every memory, wiki, lesson, holdout, and swarm discovery record is hard-scoped to a single `DomainID`: `internal/engine/memory_tools.go:146,262,333,509,553`, `internal/engine/wiki.go:17,72-73`, `internal/learning/holdout.go:28,79`, `internal/store/swarm.go:33-35,75,96,130,149`.
- Across all 18 issues (`#858`–`#875`), there are **0 mentions** of `cross-domain` or `transfer`: `#861` (outcome learning), `#864` (steward-written detectors), and `#868` (cross-run memory) are all strictly single-domain.

**Why material:** Idris's goal is finding problems *across retail segments*. Core retail failure modes (phantom inventory, unposted transfers, case-vs-each UOM mistakes, vendor lead-time drift, promo pull-forward cannibalization, returns fraud rings) recur across grocery, apparel, electronics, pharmacy, and e-commerce. Without tenant-scoped cross-segment transfer, every new retail segment starts from cold-start zero instead of testing generalized detectors, causal templates, and confounder priors proven in sibling segments.

**Proposed issue:**
- **Title:** `Cross-domain transfer library: promote validated detectors, causal templates, and confounder priors across retail segments`
- **Body:**
  > Add a tenant-scoped, domain-generalized transfer catalog storing schema-agnostic detector templates (#864), causal/confounder priors (#867/#869), and verified intervention playbooks (#873) promoted from high-confidence outcomes (#861).
  > When discovery runs on a new retail segment, surface relevant transfer priors as *candidates only*—never auto-approved—requiring target-segment chronological holdout verification (#867) before adoption so spurious transfers fail closed.
  > Track cross-segment transfer lift and rejection rate in hypothesis observability (#868) and benchmark transfer acceleration from one retail segment to another.

---

### Gap D4 (MEDIUM-HIGH): Zero-Setup Retailer Onboarding, CLI Discovery UX, Plain-UI Front Door, and the 2 MiB Global HTTP Body Cap

**Code evidence:**
- **2 MiB global HTTP body cap:** `internal/api/server.go:318` wraps all HTTP routes with `http.MaxBytesReader(w, r.Body, 2<<20)`, including `POST /api/investigations` (`internal/api/investigations.go:15-26`). Even after `#860` lifts the 20k row cap, HTTP callers cannot submit >2 MiB of retail data.
- **Front-door Web UI is single-case classifier only:** `web/src/StartPage.tsx:10-86` hard-caps file uploads at 2 MB (`const largest = 2 * 1024 * 1024`), offers only 3 single-case classifier starters ("Sort incoming requests", "Check documents", "Match records"), and requires an `answer_column`. `InvestigationsPanel` is mounted only inside `web/src/views/AdvancedLayout.tsx:417` and absent from `web/src/views/PlainLayout.tsx`.
- **CLI `investigate` and onboarding cannot ingest raw multi-table retail data:** `cmd/agent-factory/main.go:870-915` (`investigate`) requires a pre-existing `--domain ID` and only accepts `--records FILE` (a single JSON array)—no `--csv`, `--dir`, `--db`/`--dsn`, `--source`, or `--max-cost-usd`. `quickstart` and `.agents/skills/onboarding/SKILL.md` / `.agents/skills/authoring-a-domain/SKILL.md` demo only single-case `product-grouping` classification (`later_answer == split`).

**Why material:** Tested against the product criterion (*"whether a retailer could point the system at their data and get autonomous, prioritized problems and improvements"*), even with all 17 issues in `#858` closed, a retailer still cannot point the CLI, API, or Plain UI at a folder of CSVs or a Postgres/SQLite database and receive prioritized problems and improvement proposals without manually authoring a fake classification domain and hitting the 2 MiB HTTP limit.

**Proposed issue:**
- **Title:** `Zero-setup retail discovery onboarding: CLI discover command, Plain-UI front door, >2 MiB dataset ingestion, and updated skills/docs`
- **Body:**
  > Add `agent-factory discover --data <csv-dir|sqlite|postgres-dsn> --goal TEXT [--max-cost-usd N] [--mode autonomous|hybrid|human_governed]` that auto-creates an autonomous discovery domain, ingests multi-table schemas (#860), runs discovery, and outputs dollar-ranked problems (#870) and proposed interventions (#873).
  > Lift or bypass `internal/api/server.go:318`'s 2 MiB `MaxBytesReader` cap for dataset ingestion via data-source/DSN references and streaming multipart upload.
  > Promote autonomous discovery from `AdvancedLayout.tsx:417` into `PlainLayout.tsx` and add an unlabeled multi-table discovery flow to `StartPage.tsx`; update `quickstart`, `.agents/skills/onboarding/SKILL.md`, `.agents/skills/authoring-a-domain/SKILL.md`, `README.md`, and `openapi.json`.

---

## 2. Proposed Edits to Existing Issues & Epic `#858` Integration / Ordering Fixes

1. **`#859` (Open-ended investigation mode):**
   - Extend scope to relax `internal/domains/loader.go:463-471` (not just `internal/engine/steward.go:38-40` and `loader.go:969-972`) for discovery domains.
   - Explicitly decide how `internal/runtime/swarm.go` (case swarm) and `internal/engine/discovery_swarm.go` (dataset swarm) converge—or define a shared roster/tool/budget interface—so `#859`, `#866`, and `#863` do not cement two incompatible swarm runtimes.
2. **`#860` (Typed multi-table data ingestion):**
   - Note `internal/api/server.go:318` (`http.MaxBytesReader(w, r.Body, 2<<20)`) so `InvestigationRequest` supports referencing registered multi-table data sources / DSNs / local paths without hitting the 2 MiB JSON body limit.
3. **`#873` (Closed-loop finding-to-action execution):**
   - Specify reusing `pkg/target/` (`HTTP`, `MCP`, `File` with `ReadState`/`Lookup`/`Verify`/`Undo`) rather than building a parallel target layer.
   - Specify behavior across all three governance modes (`autonomous` via fail-closed arbiter, `hybrid` via materiality-threshold human gate, `human_governed` via mandatory human sign-off), and require extending `ArbitrateDestructive` (`internal/governance/arbiter.go:134-280`) beyond `model.Case`.
4. **`#875` (Autonomous discovery UI and API):**
   - Include surfacing discovery in `PlainLayout.tsx` (not only `AdvancedLayout.tsx:417`) and regenerating `openapi.json` via `cmd/openapi-gen`.
5. **`#858` (Epic wave ordering & integration risk):**
   - **Verified on `main`:** `#758` IS merged on `main` at `025b847` and `normalizeTrustLadder` defaults `DestructivePolicy` to `deny` (`internal/governance/trust.go:45`). However, `#758` currently gates only case-bound actions/tools—`#873` must extend it to finding-driven interventions before autonomous canary rollout is enabled.
   - **Wave 3 -> Wave 4 contract gap (`#861` vs `#873`):** `#861` (Wave 3) consumes verified `Outcome` records, while `#873` (Wave 4) produces real intervention/canary outcomes. Define a shared `Outcome` contract in Wave 3 and add a mandatory Wave 4 end-to-end integration test verifying `finding -> #869 causal/experiment -> #873 canary/rollback -> #861 outcome -> ImproveSwarm`.
   - **Placement of new gaps:** Gap D1 (MCP + declarative packs) fits in **Wave 2** (after `#859`/`#860`); Gap D2 (actions/arbiter decoupling + conflict coordination) **blocks/joins Wave 4 (`#873`)**; Gap D3 (cross-domain transfer) fits in **Wave 4** (after `#861`/`#864`/`#868`); Gap D4 (zero-setup onboarding/CLI/Plain-UI) fits in **Wave 5** alongside `#875`.
