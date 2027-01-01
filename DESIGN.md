# Design decisions

This record explains the main choices in Agent Factory, why they were made, and what was rejected. For how the parts fit together, see [Architecture](docs/ARCHITECTURE.md).

- [Cases and evidence](#cases-and-evidence)
- [Answers and checks](#answers-and-checks)
- [People and authority](#people-and-authority)
- [Lessons](#lessons)
- [Outside changes](#outside-changes)
- [Tools and context](#tools-and-context)
- [Storage and recovery](#storage-and-recovery)
- [Discovery and forecasting](#discovery-and-forecasting)
- [Evaluation](#evaluation)
- [Security and interfaces](#security-and-interfaces)

## Cases and evidence

### The domain defines a case

**Decision:** A domain names its case type. A case can hold several related items, and an item can belong to only one open case of that type.

**Why:** Grouping, support, and claims work often needs several items in one decision. Two open cases for the same item could reach opposite answers.

### Evidence has four states

**Decision:** Every fact is `present`, `absent`, `unknown`, or `failed`. Facts are frozen in an immutable snapshot, and a proposal names the snapshot it used.

**Why:** A failed lookup is not proof that something is missing. Treating the two alike invites a model to fill in the gap.

### Submitted evidence stays with the case

**Decision:** Reopening or correcting a case keeps the evidence it was submitted with. Cases with missing evidence are left out of lesson tests and reported.

**Why:** Later lesson tests depend on the original record.

### A new case can start with questions

**Decision:** When a person is present, the system restates the goal and asks up to five questions before work starts. Unattended runs never wait.

**Why:** Starting before the goal is clear produces rework, but an unattended job must not stall.

## Answers and checks

### One proposal, one configuration

**Decision:** A proposal names exactly one immutable configuration, made up of the domain version and its active lessons.

**Why:** Any past answer can then be explained and replayed.

### Ordinary code checks the answer

**Decision:** Format, allowed values, citations, and domain rules run in deterministic code. A check that is skipped or fails to run is recorded as `could_not_tell`.

**Why:** A model cannot mark its own work as checked.

### Models return structured answers

**Decision:** The allowed answers compile to a strict JSON Schema that always permits `cannot_answer`. An answer cut off by the token limit is retried, then refused.

**Why:** An incomplete answer that looks complete is worse than no answer.

### Each field keeps its own reason

**Decision:** In a proposal with several fields, each field has its own reason and citations. Changing one field leaves the others alone.

**Why:** Reviewers need the justification for the field in front of them.

### Completion is checked outside the agent

**Decision:** A domain can declare done criteria. The engine evaluates them when the agent says it has finished.

**Why:** An agent that grades itself will eventually report success it did not earn.

### Models are chosen per role

**Decision:** The worker, steward, and judge can use different models. A cheap worker can escalate to a stronger model after repeated trouble, with a short record of what went wrong.

**Why:** Most items are easy. Strong models are worth their cost on the rest.

## People and authority

### Attention goes where it matters

**Decision:** People see a random sample, plus uncertain and high-risk cases. The review queue sorts by risk, doubt, and age. Independent double reviews measure how often reviewers agree.

**Why:** Reviewing everything does not scale. Reviewing only what looks doubtful hides confident mistakes.

### Freedom is granted, never assumed

**Decision:** Standing permissions are explicit, limited, and revocable. Feedback, lessons, and model output cannot widen them.

**Why:** A hostile record or a careless sentence must not become permission.

### Tools earn trust

**Decision:** Each tool is `allowed`, `not_yet`, or `never`. Clean use promotes a tool, and a violation demotes it. The engine refuses `never` tools before they run.

**Why:** Being listed does not make a tool safe.

### Destructive actions fail closed

**Decision:** In autonomous mode an unset `destructive_policy` is `deny`. `allow` and `approve` are explicit operator grants and do not call a model. `approve` means the owner already approved that class of action for autonomous running. `arbitrate` asks the configured arbiter model for a structured verdict (`approve` or `reject`, with a reason and confidence) using the case, the proposed action, the domain rules, and the evidence. Any model error, timeout, budget exhaustion, unparseable verdict, or missing arbiter configuration rejects the action. `offline_verdict` is honored only when the arbiter provider is offline, for tests and fixtures.

**Why:** An autonomous destructive action with no recorded decision is an unattended send, payment, or delete. A missing or failed arbiter must not become permission.

### Costly actions get a second look

**Decision:** Domains can turn on a critic that sees only the plan, the action, and the evidence. Its objections must cite a source, and the engine checks the most serious one.

**Why:** A model that shares the planner's conversation tends to share its conclusion.

## Lessons

### A lesson has a scope

**Decision:** A lesson is a plain statement with a structured scope. If the facts needed to decide whether it applies are missing, it does not apply.

**Why:** A rule that cannot tell whether it applies should not act.

### Lessons are tested before use

**Decision:** Held-out cases are replayed with and without the lesson and compared with confirmed answers. The case that prompted the lesson is excluded. A lesson about judgment needs repeated runs, a gain beyond chance, and limited harm. A policy lesson allows no regressions outside its scope.

**Why:** The case that produced a correction cannot be the only evidence for it.

### Owners see what will change

**Decision:** Before activation, the owner sees each settled decision that would change, before and after, and accepts them deliberately.

**Rejected:** One approval that covers changes nobody has seen.

### Conflicts go to people

**Decision:** Higher authority wins, then the narrower scope. If neither settles it, the people who own the lessons decide.

**Why:** Two active lessons must not give opposite answers to the same case.

### Lessons are watched after activation

**Decision:** Rejections, corrections, and reversals are traced to the lessons involved. A lesson that causes too much harm is paused automatically.

**Why:** A lesson that passed its test can still stop being right.

## Outside changes

### Save the intention, then send

**Decision:** Changes go through preview, authorize, execute, and settle. The intention is saved before anything leaves. An authorization works once and is void if its facts change.

**Why:** After a crash between sending and confirming, the record must show that the result is unknown.

### Never resend blindly

**Decision:** An action without proof of its result is `unknown` until the target or a person settles it.

**Why:** Sending twice can be worse than not sending at all.

## Tools and context

### Capabilities load when needed

**Decision:** Related tools and instructions can be bundled and loaded on request. Withdrawn tools stay refused.

**Why:** Long tool lists cost tokens and distract the model.

### Compaction loses nothing important

**Decision:** Large outputs move to stored artifacts, and long conversations are compacted in stages. Evidence ids, citations, and case constraints always survive.

**Why:** An answer has to remain traceable after a long run.

### Memory is not permission

**Decision:** Agent memory starts quarantined. Wiki pages cite immutable sources, and a claim that does not match its source is flagged.

**Why:** Summaries drift, and a reviewer needs the original.

## Storage and recovery

### Two databases, one behavior

**Decision:** SQLite runs on one machine without setup. PostgreSQL runs on many nodes. Both pass the same safety tests. Tenant filters are applied on every store read and write, and lesson withdrawal uses an indexed usage table rather than a full record scan.

**Why:** Trying the system should need nothing installed, and production should need no rewrite.

### Five strict boundaries

**Decision:** Using an authorization, saving a send intention, activating a configuration, deciding a proposal, and reserving budget are each atomic.

**Why:** These are the points where a race would cause a real mistake.

### Work is leased

**Decision:** Workers hold a job under a lease with a fencing token and renew it while they run.

**Why:** A slow or crashed worker must not finish a job that another has taken over.

### Budgets are reserved first

**Decision:** Cost is reserved before a model call and settled afterwards.

**Why:** Concurrent calls cannot overspend together.

## Discovery and forecasting

### Statistics come from the records

**Decision:** Agents propose patterns. The engine computes every p-value and effect size from the data, corrects for the number of ideas tried, and confirms on held-back records. Detectors, profiling, SQL and Starlark checks, and the bounded hypothesis loop live in `internal/discovery`. The engine keeps investigation storage, swarm coordination, and the model and tool host.

**Why:** Searching for long enough always finds something. Numbers reported by a model are not evidence.

### Governance stays ordinary code

**Decision:** The trust ladder, arbiter, approvals, rules, critic, quorum, and standing permissions live in `internal/governance`. The engine still runs cases, scores rules in throwaway factories, and supplies store, clock, and model routing. Lesson changes still go through `ruleMu`. Money is still compared with `Domain.LimitUSD()`. The arbiter still calls a model and fails closed.

**Why:** Authority checks should stay in one place, apart from case execution.

### Observe, decide, and execute live in their own packages

**Decision:** Admit, observe, intake, triage, and case images live in `internal/observe`. Checks, decisions, review queues, pins, proposal sets, and done criteria live in `internal/decide`. Preview, authorization, execute, settle, delivery readback, and undo live in `internal/actions`. The engine wires those packages, stores records, and supplies hosts. Each tenant copy builds the services from the calling factory. Recovery still marks an unproven sent action `Unknown` and never resends.

**Why:** After the earlier extractions, `internal/engine` still held the remaining case stages. Splitting those stages leaves the engine as the composition root.

### Lessons and outcomes live in their own package

**Decision:** Feedback, the lesson lifecycle, replay, drift, gaps, outcomes, outcome autonomy, and rule learning live in `internal/lessons`. The engine still runs cases and supplies store, clock, and throwaway scoring. Lesson changes still go through `ruleMu`. Money is still compared with `Domain.LimitUSD()`. Scoring, conflict settlement, and paired assessment stay in `internal/learning`.

**Why:** `internal/engine` held lesson and outcome orchestration together with case execution, which kept the package large. Lessons can change a rule without owning case runtime.

### Case advance and worker runtime live in their own package

**Decision:** Work-queue claim, lease, recover, case advance, propose, the tool loop, deferred tools, specialists, the case board, and verifiers live in `internal/runtime`, together with context compaction, loop healing, customer-reply checks, retry helpers, escalation detection, failure dossiers, and deferred-pause types. The engine wires packages, stores records, and supplies hosts. Recovery still marks an unproven sent action `Unknown` and never resends.

**Why:** `internal/engine` held worker scheduling and the tool-loop helpers together with learning and actions, which kept the package large. Runtime can claim and advance a case without owning rule or steward work.

### Specialists share findings

**Decision:** Specialists start independently, then read a shared board. Every tested idea is recorded, and the budget limit is enforced outside the agents.

**Why:** Without a shared record, a larger team repeats the same work.

### Statistical models make the forecasts

**Decision:** Agents choose and run forecasting tools. The built-in Go models are labeled `go-fallback`, and a missing library is an error. When the caller leaves the model unnamed, `auto` backtests those models on the series and reports the winner. Gemini workers receive those tool schemas rewritten into Gemini's accepted subset.

**Rejected:** Asking a language model for numbers, or substituting another method without saying so.

### One failure is not a pattern

**Decision:** Repeated failures are grouped into gaps with example cases. The steward can draft a lesson or check from a gap, which then goes through the normal tests.

**Why:** Reacting to single failures adds rules that do not generalize.

### Outcomes set autonomy per finding type

**Decision:** Realized outcomes score forecasts, findings, and actions. That track record sets trust and action scope for each finding type. New types start as canaries. Drift demotes them. A calibration, model, or verification change is kept only when holdout error does not worsen, and a kept change is applied to later forecasts and checks. Actions without a defined rollback are not executed, and a degrading action is rolled back automatically only in its own domain and only when the metric direction is known. The audit trail is a hash chain.

**Why:** Emission-time checks cannot see what happened afterwards. Autonomy that does not shrink when results worsen is not safe to leave unattended. Feedback still cannot widen authority: promotion expands only within configured caps, and demotion or rollback only narrows.

## Evaluation

### Keep coverage from sliding backward

**Decision:** CI records an aggregate Go coverage floor and a floor for each tested package. A package with no tests cannot hide behind the aggregate. Files are named after the topic they implement, so a later change can find the store, API, or engine code without knowing which build wave added it.

**Why:** A single repository-wide percentage can stay high while a worker, stream, or CLI package sits untested. Wave and version filenames hide that structure.

### Compare with independent baselines

**Decision:** Every release is compared with classical methods, SQL search, and a single model on the same data. Losses are published with wins. A numeric steward goal is also scored against repeating each case's latest known value, and "goal met" requires a configurable skill margin over that baseline.

**Why:** Beating an earlier version of itself does not show that a system is useful. Repeating today's value can already score high closeness, so that score alone is not enough.

### Steward builds live in their own package

**Decision:** `BuildSwarm`, `ImproveSwarm`, the build budget, unseen practice cases, and past-answer checks live in `internal/steward`. The engine still tries a design in throwaway factories, scores past cases, and adopts the result. Lesson changes still go through `ruleMu`, and money is still compared with `Domain.LimitUSD()`.

**Why:** `internal/engine` held the steward loop together with case execution, which made the package large and caused merge conflicts. The steward can change a design without owning case runtime.

### Scorecard rendering lives outside the engine

**Decision:** Prove It scorecard formatting, verification, and publication scans live in `internal/scorecard`. The engine still locks the evaluator, writes the run record, and exposes the same CLI and API methods.

**Why:** Scorecard rendering does not need factory state. Moving it out is the first step of splitting `internal/engine`, and published artifacts stay the same.

### Goal builds have a spending limit and a token cap

**Decision:** The owner can set both how much a goal build may spend and how many tokens it may use. A larger spending limit raises the default token cap in the same proportion. The spending limit remains the hard stop on money, and the build reports which limit stopped it.

**Why:** A fixed token cap stopped design work after a larger spending limit had been set, so the extra budget could not be used.

### Keep holdouts sealed

**Decision:** Release holdouts stay outside the repository, with only commitment hashes published. Scoring rules are locked when a run starts.

**Why:** Repeated use of public data overstates results, and an agent that can edit its grader can pass any test.

### Promote on the worst run

**Decision:** A lesson, pattern, or finding must reproduce in several fresh runs, and the worst run counts.

**Why:** A single lucky run is not a result.

### Reports can be regenerated

**Decision:** Scorecards are generated from recorded output, with a manifest of the evaluated code and data. A release fails if they do not match.

**Why:** A result that cannot be reproduced is not evidence.

## Security and interfaces

### Domains are files

**Decision:** A domain is a folder that can extend another. The engine contains no names from any field of work, and CI checks this.

**Why:** Adding a field of work should not need a code change.

### Untrusted content stays untrusted

**Decision:** Every part of a prompt records its source and authority. Content from evidence or tools cannot enter system instructions. Tool results are scanned for injected instructions.

**Why:** A hostile listing or document will try to give orders.

### Credentials are kept from subprocesses

**Decision:** Remote connector credentials are sealed in the store, and tool processes get short-lived leases in their place. Stdio MCP children receive a minimal OS environment allowlist plus only the variables the domain declares, including `${secret:NAME}` references. `inherit_env: true` is an explicit opt-in for a trusted local server. Streamed text is held back briefly so that a secret split across chunks is still removed.

**Why:** A compromised tool should not gain lasting access, and it should not see factory API keys, the master key, or database DSNs unless the operator named them.

### Unknown routes are refused

**Decision:** One generated table holds the permissions, limits, and path rules for every route. CI fails if a route is missing.

**Why:** A new route must not ship without protection.

### Explanations read the record

**Decision:** Events are append-only, and `Explain` reads them. It never asks a model for a reason.

**Why:** A plausible explanation invented afterwards is worse than none.

### The operator UI is built, not committed

**Decision:** Git stores the TypeScript source and a tiny placeholder page. `make build`, CI, and the release workflow compile `web/` and copy the result into `internal/webui/dist` before `go build`. Hashed JavaScript and CSS bundles stay out of git. A plain `go build` or `go install` still succeeds without Node. `serve` refuses to start until the real UI is embedded. CI and the release workflow check that the binary serves the UI built from the current source. The app shell lives in `web/src/App.tsx`; shared state is in hooks, and each screen is a route or view component.

**Why:** Committed hashed bundles conflict whenever two changes touch the UI. Building from source keeps the binary honest, and the placeholder keeps a Node-free Go toolchain able to compile.

## Agent-to-agent collaboration

Full architecture, prior-art citations, wave plan, and Jan 1, 2027 discussion log: [`docs/design/agent-collaboration.md`](docs/design/agent-collaboration.md) and Epic [#973](https://github.com/idristarwala/agent-factory/issues/973) (building on [#959](https://github.com/idristarwala/agent-factory/issues/959)).

### One durable log, with the case board as a projection

**Decision:** Durable Streams is the single durable append-only transport and log for agent-to-agent collaboration. The case board is not deprecated up front; it becomes a typed projection/view over `cases/<case_id>` with a dual-read migration path, replacing two parallel half-wired stores and eliminating the `_ = subs` no-op and 200 ms polling (#1004, #959, #902, #933, #956).

**Why:** Keeping the board and Streams as two separate stores causes split-brain and silent missed wakes, while prematurely deleting the board would throw away the blackboard collaboration model before we have evidence on which pattern performs best.

### Treat the collaboration pattern as an empirical per-domain setting

**Decision:** Add a domain-level `collaboration.pattern` setting supporting four patterns on the same Wave 1 plumbing: `single_agent`, `blackboard` (shared state and checkpoints), `directed` (typed asks, handoffs, challenges, and wake-on-mention), and `hybrid` (#1002). An ablation benchmark (#1007) evaluates all four on held-out data across standing domains (including retail discovery #865) using `google/gemini-3.8-flash` workers and three distinct frontier models—`x-ai/grok-4.7` steward, `anthropic/claude-sonnet-5.6` judge, and `openai/gpt-6.3-astra` arbiter—reporting quality, cost, latency, duplicated work, loops, and the MAST failure taxonomy. The platform default is selected from the empirical results, never by assumption.

**Why:** We do not know ahead of time whether a shared blackboard, directed messaging, hybrid coordination, or a single strong agent wins on a given retail domain. Choosing empirically avoids shipping coordination overhead that does not beat a simpler baseline.

### Optimize for collaboration quality over cost, with configurable runaway protection

**Decision:** Prefer the richer mechanism whenever collaboration quality depends on it: real push delivery, deterministic plus labeled-narrative checkpoints with source offsets, typed protocol state machines (`ask/answer`, `claim/handoff`, `propose/challenge/verdict`, `finding/replicate`), independent replication, and real frontier arbiter calls for conflict resolution (#1003, #1002). Budgets, round caps, mention fan-out caps, and cycle/stagnation detectors exist strictly as configurable runaway protection, never as a reason to skimp. The ablation benchmark reports both equal-budget fairness-controlled comparisons and quality-optimal runs for each pattern (#1007).

**Why:** Artificial cost throttling hides whether multi-agent collaboration can genuinely find harder retail problems. Generous, resumable circuit breakers prevent infinite loops without starving real investigation.

### Consumer offsets, checkpoint-first reads, watermark retention, and as-of safety

**Decision:** Every agent consumer tracks a durable committed offset keyed by `(tenant_id, stream_id, consumer_id)` committed only after processing (#959). New or lagging readers start from the latest deterministic checkpoint plus subsequent tail within a context-window budget; entity-bearing records undergo keyed compaction; retention honors the low watermark of active consumers and checkpoints and returns explicit truncation errors instead of silently skipping; and backtest reads enforce `created_at <= AsOf` (#959).

**Why:** Age-only deletion with no consumer offsets causes silent message loss and context overflow, and unguarded stream reads would leak future information into point-in-time backtests.

### Zero-trust peer messaging and a strict stream-to-memory boundary

**Decision:** Agents advertise capabilities via tenant-scoped Agent Identity Cards and cross-domain topics (#1000). Every peer message carries engine-signed provenance, is rendered as untrusted data with monotonic taint propagation, and restricts delegated execution tools to the intersection of caller and callee scopes (#1001). Only verified, replicated findings and verdicts graduate from streams into durable wiki, lessons, or memory, carrying stream provenance and `AsOf` timestamps (#1005).

**Why:** Peer-to-peer prompt infection can turn one tainted specialist into a confused-deputy attack across the team, and promoting unverified chatter into long-term memory degrades future runs.
