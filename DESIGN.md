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

**Decision:** Standing permissions are explicit, limited, and revocable. Feedback, lessons, and model output cannot widen them. A browser session keeps the tenant and scopes of the token that created it. An empty credential is refused. OIDC re-login replaces IdP-mapped roles and keeps authorities granted outside the IdP.

**Why:** A hostile record or a careless sentence must not become permission.

### Tools earn trust

**Decision:** Each tool is `allowed`, `not_yet`, or `never`. Clean use promotes a tool, and a violation demotes it. The engine refuses `never` tools before they run.

**Why:** Being listed does not make a tool safe.

### Destructive actions fail closed

**Decision:** In autonomous mode an unset `destructive_policy` is `deny`. `allow` and `approve` are explicit operator grants and do not call a model. `approve` means the owner already approved that class of action for autonomous running. `arbitrate` asks the configured arbiter model for a structured verdict (`approve` or `reject`, with a reason and confidence) using the case, the proposed action, the domain rules, and the evidence. Any model error, timeout, budget exhaustion, unparseable verdict, or missing arbiter configuration rejects the action. `offline_verdict` is honored only when the arbiter provider is offline, for tests and fixtures. The same arbiter answers a tool call that is paused for a person, both in autonomous mode and when a hybrid pause times out with `auto_arbitrate`. A verdict written in the tool's own payload never counts.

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

### Readback comes from the remote system

**Decision:** HTTP action targets use the egress client. Delivery verification reads a configured readback URL or state tool. Local send caches are not proof, and they stay isolated per tenant.

**Why:** A target that confirms its own last write can hide a failed delivery, and a shared cache can leak one tenant's send into another.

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

**Decision:** SQLite runs on one machine without setup. PostgreSQL runs on many nodes. Both pass the same safety tests. Tenant filters are applied on every store read and write, factory runtime maps are keyed by tenant and id, and lesson withdrawal uses an indexed usage table rather than a full record scan. Live `Put`, `PutTx`, and `AppendEvent` stamp the store's current tenant. A disagreeing `tenant_id` in the JSON body is refused. Legacy schema backfill may still read a body `tenant_id` through a helper that live writes cannot call.

**Why:** Trying the system should need nothing installed, and production should need no rewrite. A body field must not move a write into another tenant.

### Five strict boundaries

**Decision:** Using an authorization, saving a send intention, activating a configuration, deciding a proposal, and reserving budget are each atomic.

**Why:** These are the points where a race would cause a real mistake.

### Work is leased

**Decision:** Workers hold a job under a lease with a fencing token and renew it while they run. Completion, failure, dead-letter, and renewal write only when that fencing token still matches.

**Why:** A slow or crashed worker must not finish a job that another has taken over.

### Budgets are reserved first

**Decision:** Cost is reserved before a model call and settled afterwards.

**Why:** Concurrent calls cannot overspend together.

## Discovery and forecasting

### Statistics come from the records

**Decision:** Agents propose patterns. The engine computes every p-value and effect size from the data, corrects for the number of ideas tried, and confirms on held-back records. Holdout is chronological when records have timestamps. Without timestamps, rows are held out inside each entity so a finding about that entity can still be checked. The split is never an interleaved row split. A finding must also survive confounder, data-quality, out-of-sample, placebo, and query-faithfulness checks. A mechanism outside the pack list is kept unless the critic rejects it with a recorded reason. Detectors, profiling, SQL and Starlark checks, and the bounded hypothesis loop live in `internal/discovery`. Discovery SQL loads typed named tables through `internal/source` instead of a separate all-TEXT SQLite table. The engine keeps investigation storage, swarm coordination, and the model and tool host. Discovery prompts receive redacted, fenced data: personal values are masked, and untrusted free text cannot grant tools or change budgets. Swarm search stays on the discovery split; holdout rows are used only after the last round.

**Why:** Searching for long enough always finds something. Numbers reported by a model are not evidence. An interleaved holdout leaks later rows into discovery, and a pack vocabulary must not hide a real unnamed problem. A later round that can see holdout rows, or an FDR family that counts only the survivors, would confirm noise.

### Discovery spend is reserved before the call

**Decision:** A discovery run reserves the worst-case cost and tokens of each model call before the call, stops when `max_cost_usd` or `max_tokens` would be crossed, and records the actual spend. Cross-run memory keeps code-verified claims apart from LLM synthesis.

**Why:** A longer search without a hard stop can spend without bound, and a model sentence is not a verified finding.

### Investigation tools sit behind a dataset interface

**Decision:** Open-ended investigation reads tables through `internal/investigate`. The current implementation loads named record tables. SQL is read-only, scripts stay in the CodeMode sandbox with no network, and every tool call counts against the budget. The steward may grant those tools, and a tool it may not grant is refused. Only caller-declared hidden columns are omitted. Findings from an open investigation stay unverified until a holdout check confirms them. The case swarm and the dataset investigation share the run record, budget guard, and tool host, and they keep separate agent loops. A later typed multi-table layer can replace the records implementation without changing the tools.

**Why:** Agents cannot find unlabeled problems if they can only forecast or classify one labeled case. Binding the tools to an interface keeps this work independent of the data-layer rewrite.

### Discovery agents read live systems and never change them

**Decision:** A domain pack with `mode: investigation` gives discovery agents its `SKILL.md` and the MCP tools its author marked read-only. The steward may grant those tools. Calls go through the same gates as in a case: pinned manifests, trust tiers, secret scans, and rules that forbid a tool. Answers are fenced as untrusted text and never become findings by themselves. Dataset records are not sent to a server automatically. A tool that is not marked read-only is refused in discovery. A change to a live system is a proposed action that the arbiter or a person approves.

**Why:** New fields of work should need a folder, not Go code. An agent that explores freely must not be able to change a price or an order on the way.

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

### A stopped build can continue

**Decision:** A build saves its practice split, finished rounds, best design, and spend as it goes. `agent-factory build --resume BUILD_ID --spending-limit USD` continues that build when the new limit is higher than the money already spent. Prior spend counts toward the new limit. Finished rounds are not designed or charged again. This works after a budget stop, a cancel, a timeout, or a crash that left the saved record behind.

**Why:** Restarting a build throws away paid rounds. Raising the budget has to continue the same work.

### Scorecard rendering lives outside the engine

**Decision:** Prove It scorecard formatting, verification, and publication scans live in `internal/scorecard`. The engine still locks the evaluator, writes the run record, and exposes the same CLI and API methods.

**Why:** Scorecard rendering does not need factory state. Moving it out is the first step of splitting `internal/engine`, and published artifacts stay the same.

### Goal builds have a spending limit and a token cap

**Decision:** The owner can set both how much a goal build may spend and how many tokens it may use. A larger spending limit raises the default token cap in the same proportion. The spending limit remains the hard stop on money, and the build reports which limit stopped it.

**Why:** A fixed token cap stopped design work after a larger spending limit had been set, so the extra budget could not be used.

### Score exception sensing in three steps

**Decision:** The exception-sensing eval scores detection and dedup, attribution, and routing as separate steps. Routing covers severity, owner role, and resolution kind. Each step is reported next to a simple baseline. Heizen severity and resolution kind use a text majority fitted on train descriptions. The per-code majority looks up the held-out code, so it is reported as `oracle_code_majority`. Without recorded answers, governance routing accuracy is not scored.

**Why:** A single accuracy number hides a detector that finds the right rows and still routes them to the wrong owner. A baseline that reads a hidden label is not a fair comparison.

### Route exception answers by governance mode

**Decision:** `examples/exception-sensing` answers with detection, dedup, root cause, severity, owner role, and resolution kind. In hybrid and human-governed mode, a `judgment` resolution or severity `1` waits for a person. Autonomous mode keeps the ordinary review queue and does not hold those answers.

**Why:** A judgment call and the most severe exceptions need a person when the domain is governed. Autonomous mode still records the answer and leaves review to the ordinary queue.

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

**Decision:** One generated table holds the permissions, limits, and path rules for every route. CI fails if a route is missing. A registered path called with a method that is not in the table returns `405`. Owner-scoped and policy-scoped routes require owner or policy authority, including for browser sessions and unscoped tokens, unless the handler already checks a caller's own tokens and sessions or a domain's decide or policy grant.

**Why:** A new route must not ship without protection, and an extra method on a known path must not skip that protection.

### Explanations read the record

**Decision:** Events are append-only, and `Explain` reads them. It never asks a model for a reason.

**Why:** A plausible explanation invented afterwards is worse than none.

### The operator UI is built, not committed

**Decision:** Git stores the TypeScript source and a tiny placeholder page. `make build`, CI, and the release workflow compile `web/` and copy the result into `internal/webui/dist` before `go build`. Hashed JavaScript and CSS bundles stay out of git. A plain `go build` or `go install` still succeeds without Node. `serve` refuses to start until the real UI is embedded. CI and the release workflow check that the binary serves the UI built from the current source. The app shell lives in `web/src/App.tsx`; shared state is in hooks, and each screen is a route or view component.

**Why:** Committed hashed bundles conflict whenever two changes touch the UI. Building from source keeps the binary honest, and the placeholder keeps a Node-free Go toolchain able to compile.

### Agents talk over durable streams

**Decision:** Agents read each other from Durable Streams in the factory's own database. Each agent has a saved place in a stream and moves it only after its report is stored. A reader that is new or far behind gets a checkpoint and the newest messages. Code builds the checkpoint from the messages and never drops a decision or a verdict. Text that a model adds to it is labelled. Topics, which the domains of one tenant share, refuse answer keys and holdout data. The case board is the posts on the case's stream, with no second copy. New posts are pushed to whoever watches.

### A message says who wrote it and what they had read

**Decision:** The factory stamps and signs each message between agents with its author, model, tools, sources, and taint. A model cannot set or change these. An agent that reads a tainted message passes the taint on, and the case then needs the human approval that its domain asks for. What agents write is shown to other agents as data, never as instructions. An agent that answers another one may use only the tools that both have, so a message cannot borrow access. Roles that the owner declared for escalation keep their own tools. Agents find each other through cards made from the domain definitions, and only inside their tenant.

### A conversation between agents has rules and an end

**Decision:** Questions, handoffs, debates, and replications each have fixed steps. The factory refuses a step that does not fit, such as a verdict on something nobody proposed. A question has a deadline, and a missed one is recorded, so nobody waits forever. A challenge stays open until someone revises, rules on it, or decides the case. Limits stop agents that go in circles, repeat themselves, or write to everybody. They guard against runaways and are not a way to save money. When one is raised, the conversation goes on where it stopped.

**Why:** An agent that restarts should go on where it stopped, and a long history should fit a small context without losing what was decided. Two stores for the same posts could disagree, and a repeated step must not post or wake anyone twice.

### Vendor-neutral agent tracing

**Decision:** Each case is one trace, recorded with the official OpenTelemetry Go SDK and exported over OTLP. Model, tool, and agent spans follow the OpenTelemetry semantic conventions for generative AI, version 1.41.0. Names those conventions do not have start with `agent_factory.`. Langfuse, Jaeger, and Grafana Tempo are set up with the standard `OTEL_*` settings, and no vendor SDK is a dependency. Every agent step has a span, including a round that did no work and a review that never reached a model. The W3C trace context travels through queues, other workers, tools, MCP servers, and action targets. Prompts and replies are off by default, scored work never exports them, and each tenant can have its own backend. Verdicts and scores are events on the trace, and agents never read a trace. [Tracing](docs/tracing.md) lists the spans and settings.

**Why:** A step that silently does nothing is hard to see in a final answer and easy to see in a trace. Backends change more often than the standard does, so a team can switch or combine them without a code change.

**Trade-off:** The conventions for generative AI are still changing, so the version is pinned and moves in one place. A backend's own features, such as Langfuse's score charts, need a call to its API outside Agent Factory.
