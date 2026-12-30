# Decision record

## Domain-agnostic lesson conflicts, field-aware replay, and reviewer measurement

**Chosen:** detect lesson conflicts from numeric bounds, exact lengths, and always/never polarity; notify both speakers before either lesson is live; let domains mark unordered lists and report replay harm per field; give the lesson writer the domain field names and ask when a field is unknown; measure reviewer catch rate with planted wrong answers before changing reviewer design.

**Rejected:** hard-coding one example domain's group/split vocabulary, treating list order as harm, inventing lesson fields the domain does not declare, and redesigning the reviewer from one domain's live run.

**Why:** several people can give feedback in any field of work, harmless order differences should not block a useful lesson, and a reviewer change needs a measured catch rate first.


This record answers the 16 decisions every builder has to make for the Go + TypeScript + declarative/MCP architecture.

## Tool-orchestrated forecasting

**Chosen:** agents call labeled forecasting tools. Real statistical, LightGBM, and foundation-model backends run in an optional Python MCP sidecar. The Go core stays usable without Python through clearly named `go-fallback` models. Requesting `statsforecast`, `lightgbm`, `chronos`, or `timesfm` fails when that backend is absent. Foundation-model weights are optional and fail explicitly. Point-in-time cutoffs drop future observations.

**Rejected:** letting the language model invent numeric forecasts, silently substituting a Go or stdlib fallback while naming it AutoETS/Chronos/LightGBM, or downloading foundation-model weights in required CI.

**Why:** raw LLM numeric prediction underperforms seasonal naive, and a mislabeled fallback would make Prove It scores dishonest.

Diagrams that show how these choices run in the binary live in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md):

- System architecture: Diagram 1
- Case execution request flow: Diagram 2
- Governed learning loop: Diagram 3
- Storage entity relationships: Diagram 4
- Lesson, action, case, and work-queue state machines: Diagram 5
- Per-role routing and domain loading: Diagram 6

## Case evidence and deliberate lesson consent

**Chosen:** keep the evidence a case was submitted with across reopen and correction, reuse that evidence when live sources cannot collect it again, leave missing-evidence cases out of lesson tests and report them, list only decisions whose answer differs with and without the lesson, and require the owner to see and accept each shown before/after change.

**Rejected:** recollecting inline evidence from nowhere, treating a still-wrong answer as a changed decision, and letting one Approve click assess a lesson and consent every affected case.

**Why:** a correction that empties `sku` from `ABC-12` to unknown, or an activation that reopens unseen cases, destroys the record later lesson tests depend on.

## Anomaly scoring, multi-dimensional RCA, and causal graphs

**Chosen:** score anomalies on MSTL residuals with rolling residual MAD; detect change points with the shared `internal/changepoint` PELT and BOCPD detectors; localize KPI shifts with explanatory power and surprise; discover lagged causal edges and refute estimated effects. Report VUS-PR and VUS-ROC.

**Rejected:** one global MAD, a 64-row score cap, a single mean-scan change point, ranking overlapping slices by raw effect size, timestamp-only log alignment, and point-adjusted F1.

**Why:** residual scale, multi-change-point regimes, minimal root-cause cuboids, and lagged causes are what the v1.7.2 inventory and incident misses required.

## Streaming redaction, injection guardrails, and credential leases

**Chosen:** hold back a trailing window of streamed model tokens, including incomplete PEM blocks; scan tool results with a deterministic injection filter and an optional fail-closed judge; mint short-lived loopback bearer leases instead of handing MCP subprocesses refresh tokens.

**Rejected:** chunk-local redaction, trusting tool output as inert data, or copying long-lived connector secrets into child environments.

**Why:** secrets and injections often straddle SSE or tool-result boundaries, and a compromised subprocess should not inherit vault material.

## Circuit breakers, AST command policy, and pre-install secret scanning

**Chosen:** open a 3-state breaker after consecutive upstream failures, unpack shell command lines with a real AST before applying deny/ask/allow rules, and refuse domain-pack or add-on installs that contain live secrets. MCP breakers count transport and server failures. JSON-RPC `method not found` on optional capabilities such as `resources/list` is remembered and does not open the breaker.

**Rejected:** regex-only command allowlists, installing packs before scanning config files, and treating unimplemented optional MCP methods as availability failures.

**Why:** pipes, `bash -c`, and wrappers bypass naive allowlists, and flaky MCP or model endpoints otherwise cascade timeouts. Servers that implement tools but not resources must still serve ordinary tool calls.

## Failure dossiers, hermetic harnesses, and SIFT ranking

**Chosen:** escalate lower-tier workers through a bounded Failure Dossier, then hot-promote the live model if failure recurs; run hermetic scripted-provider trees in CI; rank prompt/skill candidates with regularized Bradley-Terry scores behind path allowlists.

**Rejected:** static model assignment, coverage that can silently fall, and optimizers that can edit their own eval suites.

**Why:** cheap models otherwise loop, CI otherwise misses orchestration regressions, and self-editing graders manufacture false gains.

## Declarative route security

**Chosen:** keep method, path, scopes, authority, rate-limit bucket, and confined path fields in one generated table, enforce it in middleware, and fail CI when a registered route is missing.

**Rejected:** ad-hoc string switches in `scopes.go` and `limit.go`, or leaving path confinement only inside individual handlers.

**Why:** a new route must not ship fail-open.

## Operator workspaces and typed OpenAPI

**Chosen:** group operator views into four role-gated workspaces, generate OpenAPI 3.1 schemas from Go structs, and yield SSE events incrementally from each SDK.

**Rejected:** a flat top bar of every operator view, or untyped `{"type":"object"}` OpenAPI stubs.

**Why:** clerks should not see admin controls, and clients need typed contracts plus real streaming.

## Specialist Starlark and SQL discovery

**Chosen:** specialist discovery agents run a bounded tool-using hypothesis loop. The worker reads registered scan tools, including labeled forecasting and PELT/BOCPD regime tools when the domain enables them, records hypotheses, tests them with Starlark or read-only SQL, and keeps the pack detector as a recorded safety net. Empty, nested, truncated, or summary-only plans continue the loop or fall back with a reason. Discovery scans the full partition up to 20,000 rows and uses the analytics hard step cap of 20,000,000 so multi-table Prove It snapshots finish without dropping later tables. Confirmation uses Welch, Fisher, Mann-Whitney, permutation tests, minimum effect size, holdout replication, Benjamini-Yekutieli, and anytime-valid e-BH. The FDR gate requires at least 60 null trials. Live OpenRouter scorecards stay separate from offline fixtures and refuse to start without `PHASE13_SPEND_CAP_USD`.

**Rejected:** hardcoded region/store column branches, silently aliasing missing `prophet`/`lightgbm` libraries as those methods, or publishing live metrics when the live sweep was not run.

**Why:** a discovery result is only honest when the agent writes and executes a bounded query, holdout replication uses that same query, and scorecards distinguish offline stand-ins from real classical libraries.

## Pattern-finding domains 13–15

**Chosen:** reuse the Phase 13 planted-pattern harness, hash-lock the slice/mechanism grader, and score domains 13–15 in the standing suite. Restricted datasets download at run time and never enter git.

**Rejected:** grading timestamp-only flags, committing non-commercial or login-only corpora, or using an LLM judge as the primary grader.

**Why:** a pattern is useful only when the agent names the affected slice and the mechanism, and a leaked label or vendored restricted file would invalidate the measurement.

## Replication and evaluator lock

**Chosen:** promote a pattern, lesson, or finding only when N fresh runs reproduce and the worst run meets the threshold. Hash-lock scoring rules and check files at run start and fail closed on tamper.

**Rejected:** promoting the best of N runs, or trusting the agent not to edit its own grader.

**Why:** a single lucky run is not a result, and an agent that can rewrite its evaluator can manufacture a pass.

## Multi-field Propose citations

**Chosen:** multi-field Propose stores each field's worker-emitted `reason` and `cited_evidence`. A verifier or active lesson that changes one field rewrites only that field's value and annotates its reason. Sibling fields keep their original reasons and citations.

**Rejected:** deleting `parsed["fields"]` before parse, which replaced every per-field reason with a generic placeholder.

**Why:** reviewers and later checks need the original per-field justification. A lesson that changes sale price should not erase the citation trail for SKU or category.

## Trust-ladder tool permissions

**Chosen:** each built-in, MCP, and HTTP tool sits on `allowed`, `not_yet`, or `never`. Domain packs declare the initial tier and promotion rules. The engine refuses `never` tools before dispatch in every governance mode, scans tool inputs and outputs for secrets, and promotes or demotes from the recorded track record. Destructive send, pay, and delete actions need a person in hybrid and human-governed modes. Autonomous mode follows the declared policy and never waits for a human.

**Rejected:** treating every advertised tool as equally trusted, or pausing autonomous runs until a person appears.

**Why:** a tool that leaked a secret or violated policy should lose trust, and a never-tier tool must stay unreachable even when the worker asks for it.

## Fresh-context adversarial critic

**Chosen:** before a costly or irreversible action, a critic with a fresh context receives only the plan, the proposed action, and evidence references. Objections are labeled fact-with-source or guess. Unsourced facts become guesses. The engine verifies the most damaging fact against its cited source. A failed verification or a standing verified objection blocks the action or routes it for approval according to governance mode.

**Rejected:** asking the same planner conversation to critique itself, or treating an unsourced claim as a verified fact.

**Why:** shared context copies the planner's conclusion. A sourced check can stop a costly or irreversible mistake without deadlocking autonomous mode.
## Wiki memory cites immutable raw sources

**Chosen:** agents keep wiki summary pages over immutable, content-hashed raw sources. Every number, date, and name on a wiki page carries a citation to a raw source. A validator flags uncited or mismatched claims on write and before a page is used as evidence. Answers that rely on flagged claims are marked unverified. Wiki files reuse virtual `/memories` paths rather than a second store.

**Rejected:** letting agents edit raw sources, or treating an uncited wiki sentence as verified evidence.

**Why:** summaries drift. Reviewers need the original document, record, tool output, or transcript behind every figure, date, and name.

## 0. When is a run done?

**Chosen:** a task or job may declare a short done-criteria contract of machine-checkable success checks. The engine evaluates those checks outside the agent loop when completion is claimed. A run is complete only when every declared check passes.

**Rejected:** treating the agent's own "done" claim as completion, or letting the agent edit the checks it is scored by.

**Why:** an agent that grades its own work will eventually report success it did not earn. Cases and investigations without a contract keep prior behavior and are marked `unchecked`.

## 1. What is one case?

**Chosen:** the domain file defines the case kind. `Admit` opens one case for an item and optional related members. Open membership is unique on `(domain, case kind, member)`.

**Rejected:** one item per case when items depend on each other.

**Why:** grouping, support, and claim work often need several members in one decision. The `open_members` table makes a second open case of the same kind for the same member a refusal. See Diagram 2 and Diagram 4.

## 2. Evidence

**Chosen:** facts are gathered into an immutable snapshot. Status is `present`, `absent`, `unknown`, or `failed`. A failed lookup never invents a value. Secret facts stay out of model input. Domain `sources:` may bind a named fact to a read-only MCP tool, an HTTPS REST/GraphQL endpoint, or a parameterized read-only SQL query. Header secrets expand only from `AGENT_FACTORY_SOURCE_SECRET_*` on static config. SQL DSNs come only from `AGENT_FACTORY_SOURCE_DSN_*`. Connectors map `200`/row to `present`, `404`/no-row to `absent`, timeout/`5xx`/schema mismatch to `failed`, and an unconfigured or skipped source to `unknown`. SQL reads page with configurable row, byte, and time budgets, fetch one extra row to detect truncation, and surface `truncated` plus a warning instead of silently stopping at 100 rows. Custom binaries register sources through `pkg/source` and `pkg/factory.RegisterSource`.

**Why:** catalog and label work fails in four different ways. Collapsing a failed barcode lookup into "absent" would let a model invent a missing fact. Inline `POST /api/observe` keeps the same four states. Declarative connectors keep Observe deterministic without putting field names in the Go engine. See the evidence table in ARCHITECTURE.md.

## 3. What produces an answer?

**Chosen:** one request with the snapshot, pinned configuration, and active lessons. The default provider is offline. Remote providers share one interface. Declarative `offline_rules` in a domain folder can answer without domain-specific Go code. The worker role produces the proposal. Steward and judge roles can use different models. Multi-field Propose keeps each field's reason and cited evidence unless a verifier or active lesson changes that field's value. Propose compiles `allowed_answers` and `answer_fields` into a strict provider-native `json_schema` that always permits `cannot_answer`. Gemini schemas are sanitized before send, and schema 400s fall back across OpenAI, Gemini, and Anthropic. `/turns` and long reasoning calls can stream tokens, including assembled tool-call deltas and usage. Role prompts in `prompts/<role>.md` apply to every role. Fallback chains try a secondary gateway on outage, 429, or 5xx. Token cost uses the built-in USD catalog unless `Domain.UnitCosts` overrides it. Default completion budget is 8192 tokens, or 16384 for reasoning models. Operators can attach extra provider request headers and send that budget as `max_completion_tokens` when a gateway requires it; header values stay secret. Gemini contents always include a role. The first-start owner token remains bound to the same person across restarts when more than one owner exists. A truncated completion retries once with a doubled budget when the case still has spending room. If reasoning still consumes that escalated budget, Propose makes one compact recovery call with reasoning effort `none` and refuses any answer that remains truncated. A hallucinated evidence citation gets one repair retry that names the missing and valid IDs. Provider HTTP 429 is retried with `Retry-After` backoff and, if it still fails, is returned as HTTP 429. Multi-specialist cases coordinate on an append-only Case Board. An optional adversarial verifier reports defects between Propose and Decide. An optional cold skeptical verifier re-checks cited claims without the worker chain-of-thought before autonomous actions. Optional CodeMode batches read-only tools in one gas-capped Starlark script with no ambient I/O. The same sandbox runs `pipeline_links` Starlark transforms for payload mapping, listing loops, skip, and route. Cheap workers may escalate mid-case to a frontier model after friction.

**Why:** a proposal must name exactly one configuration. Per-role routing lets a fast model propose while a stronger model interprets feedback or comments on assessment. The Case Board keeps specialist collaboration auditable. Verifiers report and authors fix. Escalation spends frontier tokens only after a recorded trigger. See Diagram 6.

## 4. Checking

**Chosen:** format, allowed values, citations, and `case_citations` run in ordinary code. A skipped or errored check is `could_not_tell`, never `passed`. Optional domain hooks that fail refuse rather than pass. Exact checks and lesson scopes share one deterministic predicate algebra: boolean composition (`all`, `any`, `not`), collection quantifiers (`every`, `some`, `count`, `distinct`), numeric and date tolerances, and strict `evidence.*` / `input.*` / `proposal.*` namespaces. Existing `assert`/`when`/`scope` YAML stays valid. `ScopesOverlap` uses predicate satisfiability so disjoint rules do not collide and overlapping rules still do. Decision memory retrieves field-weighted precedents and anti-precedents; optional embeddings decay across configuration versions. Before a steward check draft is confirmed, ordinary code backtests it against historical accepted and rejected decisions and reports precision, recall, false-positive/false-negative rates, and flips.

**Why:** a model cannot mark its own answer checked. Diagram 2 shows check before decide.

## 5. People's attention and the system's freedom

**Chosen:** review routing keeps a random sample, then sends uncertain and consequential cases to a person. Reviewers soft-claim a waiting case with a lease. The queue filters by authority and skill and sorts by risk, doubt, and age. Active review time is tracked against `expert_time_limit` (T). Per-risk SLA timers escalate `clerk -> expert -> owner`. A configurable calibration sample asks two independent reviewers before settlement and reports raw agreement plus Cohen's kappa. Standing permissions never widen by themselves.

**Why:** freedom is earned from random review. High or critical risk routes as consequential. Diagram 5 shows the case moving to `waiting_for_person`.

## 6. What a lesson is

**Chosen:** a plain statement plus a structured scope. Scope can apply, not apply, or be unknown when a needed fact is missing. Scopes use the same predicate algebra as exact checks, including composed `all`/`any`/`not` forms.

**Why:** a lesson that cannot tell whether it applies must not silently fire. Live providers also keep `cannot_answer` when critical evidence is incomplete.

## 7. Lessons that conflict

**Chosen:** overlapping scopes with incompatible effects are conflicts. Settlement order is higher authority, then more specific scope, then ask the people involved. Overlap is decided by predicate satisfiability, so `sku=A` and `sku=B` stay disjoint while `sku=A` and `price>0` still overlap.

**Why:** two active lessons must not give opposite answers for the same case. Classify and activate both run conflict detection. See Diagram 3.

## 8. When is a lesson good enough?

**Chosen:** judgment lessons need paired runs, at least 5 repeats, gain beyond chance, harm within `h_max`, and a true split-half noise floor from the baseline repeats. Replay is full fidelity: recorded tool traces, images, and decision memory travel with the held-out case. Field-level structural diffs are stored on each replay row. Replay charges the tokens actually used, runs under configurable worker concurrency with progress reporting, retries a failed or truncated answer, keeps finished cases, and can resume a stopped test. `POST /api/lessons/assess-estimate` shows expected cost before the run. Replay stops early once the paired result is statistically clear, and replication repeats reuse stored no-lesson baseline answers. Activation checks consent, authority, and harm limits before any replication repeat starts. The originating case is excluded. Policy lessons verify zero out-of-scope regressions and list in-scope intentional decision flips for policy-owner sign-off. When a domain enables numeric scoring, replay credits closeness (MAE/MAPE/sMAPE/pinball and tolerance bands) instead of exact match. Point-in-time backtests apply an as-of cutoff to sources, snapshots, memory, and lessons. That cutoff lives on the backtest call context, so concurrent live Observe, Propose, and RunTurn keep current sources, tools, and active lessons. Relative numeric lesson effects (`+15%`, `x1.1`, `-3`) apply in multiply/percent, then offset, then clamp order.

**Why:** the case that produced the correction cannot be the only evidence. The judge model may add notes; the statistical gate still runs in ordinary code.

## 9. Keeping the lessons healthy

**Chosen:** pause or withdraw creates a new configuration. Withdraw also flags unfinished proposals and unsent actions, and lists earlier decisions that used the lesson. After activation, ordinary code attributes human rejections, per-field corrections, shadow mismatches, and delivery undos to the lessons and standing permissions that fired. Leave-one-out attribution isolates each lesson's marginal harm so one bad newly activated lesson does not trip circuit-breakers on co-active healthy lessons, checks, or rules. When leave-one-out live harm exceeds `h_max` past a minimum sample size, the circuit-breaker pauses the lesson into a new configuration, flags in-flight work, and emits an owner notification.

**Why:** configurations are immutable. Removing a lesson is a new version, not an edit. `WithdrawLesson` sets the lesson `closed`. There is no `withdrawn` state. See Diagram 5.

## 10. Discovering what is missing

**Chosen:** Diagnose refuses a single failure. A gap names example cases and a suspected missing piece. `MineGaps(domainID, window)` clusters repeated rejects, field corrections, check failures, unknown or failed evidence, and shadow disagreements. Dataset investigations answer whole-dataset questions as a first-class run: they snapshot records, compare field values across slices, and return ranked patterns or an explicit no-pattern result. Predicates can compare fields within and across records, including `diff` and `ratio`. CodeMode exposes a bounded `stats` module for larger analytical scripts. The sandbox rejects huge sequence repeats and `range` bounds before execution and charges analytics rows as `n * 64` bytes against the memory cap. Pipeline transforms that set `route` must name the destination in `allowed_routes`. The steward may draft a captured lesson or a declarative check from a gap; both still enter the human confirmation and replay assessment gate. Confirming a check draft first backtests it against historical decisions. Live forecasts persist as predictions; realized actuals join idempotently, censored stockouts stay distinct, and sustained error creates a candidate lesson that still needs the normal validation and approval path.

**Why:** one failure is not a pattern. Repeated `unknown` evidence points at a missing source or permission.

## 11. Changing the outside world

**Chosen:** Preview, Authorize, Execute, Settle. The send intention is saved before anything leaves. Receipts are confirmed, did not happen, or Unknown. HTTP targets may HMAC-sign the payload, send `Idempotency-Key`, and retry `429/502/503/504` before a lost reply. MCP tool calls use the same lifecycle. High-risk domains that require two people keep the first authorization in `pending_second_approval` until a distinct actor and session cosign. Force overrides on those domains use the same two-session quorum.

**Why:** a crash between send and receipt must not look like success or failure. See Diagram 2 and the action state machine.

## 12. Surviving interruption

**Chosen:** SQLite WAL for one node; PostgreSQL with serializable transactions and `FOR UPDATE SKIP LOCKED` for many nodes. Schema migrations take `pg_advisory_lock` on one pinned connection. Workers use fencing tokens. Restart marks in-flight sends Unknown. `Factory.Open` rehydrates persisted domains: declarative HTTP/GraphQL/SQL/MCP sources, role prompts, MCP sessions, add-on pins, and operator action targets. A second Postgres worker that opened before the domain was loaded lazy-rehydrates on first Propose, Observe, or Act.

SQLite opens with WAL, one connection, a process mutex around each transaction, and `_txlock=immediate`. PostgreSQL uses `SERIALIZABLE` and retries serialization failures. Both backends stamp `schema_version` `23` with versioned once-only advisory-locked migrations, a v12→v13 hot-column promotion, and v14 scheduler leases plus tenant columns. `records` stores indexed `domain_id`, `state`, `case_id`, `created_at`, and optional `tenant_id`; Postgres keeps `body` as `JSONB` and `created_at` as `TIMESTAMPTZ`. Identity tokens, reviewer leases, OIDC state, force-override quorum rows, durable stream messages, producer fencing state, deferred tool requests, per-turn step checkpoints, encryption key metadata, and archive runs live in those same stores. Virtual `/memories` files live in SQLite or PostgreSQL, never on raw disk. Emitted timestamps use fixed-width UTC `RFC3339FixedNano`. Default worker leases last 30 seconds and heartbeat at one-third of the lease. `serve` handles `SIGINT`/`SIGTERM` by shutting down HTTP, waiting for the scheduler, stopping the worker pool, and closing the factory. `agent-factory db backup` writes an online copy; `db retain` archives expired rows.

Proposal-set decide is all-or-nothing: a pin conflict, failed check, or transaction error holds the set and writes no member decisions. Bulk decide refuses the whole request when the preview hash or expected versions fail, then applies each remaining item independently and reports per-item success or error.

**Why:** two nodes must not lease the same work row, and a late worker must not complete work after a new lease. Recover never resends. See Diagram 5 work-queue states.

## 13. Cost and speed

**Chosen:** budget is reserved before work. Committed plus reserved never exceeds the domain limit. Live token cost uses `Domain.UnitCosts` when the pack sets prompt, completion, or token rates; otherwise the maintained USD catalog prices the active model.

**Why:** concurrent Propose calls cannot overspend. Reservation is one of the five strict boundaries.

## 14. New domains and connections

**Chosen:** a domain is a folder of YAML/JSON, JSON Schema, and `SKILL.md`. A pack may `extends` a local folder or a pinned `git+https://` base. The loader merges base → child, detects cycles, caps depth at 8, and records provenance. MCP connects tools, resources, prompts, sources, and judges over stdio newline-delimited JSON-RPC (`2024-11-05`) or Streamable HTTP with optional Bearer headers or OAuth 2.1, including interactive authorization-code + PKCE and RFC 9728 discovery. Propose lists, subscribes to, and reads MCP resources dynamically, and `read_mcp_resource` accepts only advertised URIs. Interactive MCP OAuth binds the callback to a `SameSite=Lax` state cookie and validates discovered endpoints. Private `git+https://` bases authenticate with a host-scoped token env var or GitHub App credentials and stay confined to `AllowRoot` on HTTP loads. Domain `sources:` may also bind HTTPS, GraphQL, read-only SQL, MCP resources, or MCP prompts. Domains may also declare composable `capabilities` with lazy loading, tool withdrawal, and compaction survival. The worker loop uses tiered lossless compaction, spill-to-store tool outputs, and self-healing guards (`DetectLoops`, `RepairToolArguments`, refusal fallback, `WrapUpAtLimits`). `agent-factory domain test` validates the manifest, `SKILL.md`, schema, `offline_rules`, and `eval-cases.jsonl` in an ephemeral database. Updating a domain is a configuration change.

**Why:** the foundation contains no names from one field of work. `load-domain`, `domain resolve`, `domain test`, and `POST /api/domains/load` are the registration path. See [docs/DOMAIN_AUTHORING.md](docs/DOMAIN_AUTHORING.md). Phase 13 domain packs under `benchmarks/phase13/domains/` follow the same folder contract and keep dataset field names out of the Go engine.

## 15. Threats

**Chosen:** untrusted content may change a proposal. Permissions, checks, and recipients come from the domain record. Credentials are redacted. `serve` binds `127.0.0.1` unless `--addr` is set. HTTP callers authenticate with a hashed bearer token, a named scoped token, an `HttpOnly` `SameSite=Strict` session cookie, or optional OIDC/SSO mapped onto domain authorities. Token scopes are enforced in `s.protect`. Unmapped routes fail closed for scoped tokens, and privileged mutations require owner or policy authority. Tenant scope follows the request context rather than a goroutine ID. A scoped token cannot mint a wider token. OIDC requires `AGENT_FACTORY_OIDC_AUTHORITY_MAP`, binds `state` to an HttpOnly cookie, preserves manually granted roles, and redirects the callback to `/`. MCP OAuth callbacks likewise bind `state` to a short-lived `SameSite=Lax` cookie. Cross-origin state-changing API calls are refused unless the Origin is allowed. Webhooks verify HMAC-SHA256. Outbound HTTP targets may sign with HMAC-SHA256. Stored webhook and session secrets use AES-256-GCM envelope encryption under `AGENT_FACTORY_MASTER_KEY` or KMS, with AAD bound to `table:id:column` and a cached unwrapped DEK. Image evidence refuses private hosts and unsafe schemes. Action-target URLs are operator-configured and checked only for `http`/`https` plus a host. Every context segment carries `Source` and `Authority` (`operator` | `user` | `none`). Authority below operator cannot enter system instructions. External evidence and tool results taint the run. Third-party add-ons and remote `git+https://` packs verify Ed25519, RSA, or Sigstore cosign signatures against the canonical directory digest and `AGENT_FACTORY_TRUSTED_KEYS`. HTTP scorecard and public-benchmark writes require owner or policy authority and confine `out_dir` to the allowed root. Keyless Sigstore bundles bind the signed digest to the pack digest, verify Fulcio intermediates at the Rekor `integratedTime`, require a checkpoint signed by `AGENT_FACTORY_REKOR_PUBKEYS`, and enforce configured OIDC issuer and SAN policy. HTTP-loaded domains cannot point `fallback_chain` at a custom `base_url` or read arbitrary process env vars.

**Why:** a hostile listing or label can try to widen authority. Feedback that asks to skip approval is declined. Provenance and taint keep injected text from becoming policy.

## 16. The record

**Chosen:** current state plus append-only events, with immutable versions. Stateful tables use composite `(tenant_id, ...)` primary keys so two tenants can reuse the same domain, actor, and stream identifiers. Connector tokens live in sealed `connector_secrets` rather than domain JSON. Explain reads the record. Personal payloads can be deleted; history then shows removed. Durable Streams expose those events, plus per-case turn, tool, token, specialist, pause, and resume records, as offset-resumable HTTP/SSE tails. Production operations add correlated `log/slog` records, authenticated Prometheus `/metrics`, OpenTelemetry traces with W3C `traceparent`, deep `/readyz`, and an embedded OpenAPI 3.1 contract covering every registered HTTP route, with typed Go, TypeScript, and Python SDKs for identity, governance, streaming turns, and Durable Streams. StreamTurn delivers SSE chunks incrementally. The operator UI includes Identity, Quorum, Standing, Check drafts, Memory hygiene, and OIDC SSO screens. Standing grants use the current configuration version, and the first quorum approval returns HTTP 202.

**Why:** Explain never asks a model to invent a reason. Diagram 4 shows `records` plus `events`. Stored records use RFC 8785 canonical JSON so structs and maps hash identically. SQLite keeps one writer connection and a concurrent WAL read-only pool. PostgreSQL transactions default to `READ COMMITTED` and take `FOR UPDATE` row locks on single-use authorizations, standing permissions, budget reservations, stream sequence rows, and case board parents.

## 17. Statistical discovery

**Chosen:** lesson significance uses an exact one-sided binomial sign test computed in log space, so p-values stay inside `[0,1]` for tens of thousands of changed cases. Discovery comparison tests continuous slices with Welch's t-test or Mann-Whitney U, and binary rates with Fisher exact or a two-proportion test against the rest rate. SQL slice search uses that same rest-rate test. CodeMode `stats.sign_test` is two-sided. Discovery runs correct the whole hypothesis family with Benjamini-Hochberg by default. Multi-record patterns are confirmed only on an immutable holdout split, and slice claims need a matched-control comparison. Judgment lessons use bounded harm tolerance; policy and high-risk domains keep a strict veto unless the domain opts out.

**Why:** integer binomial coefficients overflow, uncorrected searches manufacture false patterns, and confirming a pattern on the records that suggested it rewards overfitting.

## 18. Pattern operations

**Chosen:** external tools submit findings through `POST /api/findings` or MCP `submit_finding`. The record stays untrusted, claimed statistics are never treated as verified, and the existing holdout, FDR, harm, and matched-control checks produce the validation status. Operators review patterns at `/patterns`, including evidence, adjusted statistics, hypotheses tried, monitoring history, and an audit trail. Approval captures a field predicate from the pattern slice. Consented policy activation uses out-of-scope harm. Confirmed patterns are revalidated on a scheduler lease; weakening or expiry emits a deduplicated event, webhook, and UI badge. Providers normalize message order so a request does not end on an assistant turn unless `supports_assistant_prefill` is set. The same rewrite keeps every assistant tool call next to exactly one matching tool result; a skipped or cancelled call gets an explicit error result. Domain `governance_mode` decides whether workers see human-approval deferrals; autonomous mode lets the Arbiter resolve them with an audit record, and a new turn on a paused case returns HTTP 409 with the deferred id and resolve route.

**Why:** findings discovered outside the factory still need the same trust checks, operators need one place to accept or reject a pattern, and a confirmed pattern can stop being true without causing live harm. Assistant-prefill 400s, unpaired tool-call history, and autonomous deadlocks on `human_approval` pauses drop whole benchmark episodes.

## 18a. Customer-facing turn replies

**Chosen:** a multi-turn worker reply is the customer-facing message. Conversational turns do not inject Propose `allowed_answers` enums into the worker prompt. If the model emits a `respond` tool call, a ReAct `respond` action, or only a bare action/decision label such as `respond`, the engine extracts any message content or re-prompts with a bounded retry. Empty content is treated the same way. The engine never forwards that label or empty text to the user. OpenAI-compatible array content and Gemini thought parts are parsed so the visible reply is the actual message text. Every completed tool observation writes both a `tool_call` event and a `tool_result` event, including resume and deferred-resume paths.

**Why:** τ-bench Retail names the speak-to-user action `respond`. Gemini Flash workers sometimes emit that label, or only that label, instead of the utterance. Forwarding it stalls the conversation until the turn cap. Resume previously logged a `tool_call` without the matching `tool_result` even when the transcript already had the result.

## 19. Collaborative discovery swarm

**Chosen:** discovery investigations may run a multi-round swarm. Specialists start independently, then read a tenant-scoped blackboard of redacted findings that carry `execution_status`. A Code Fixer pre-flights Starlark, SQL, and tool calls; execution errors never enter the tried-hypothesis ledger as refuted ideas. Independent specialists run with bounded concurrency and deterministic planned-order results. After each round the coordinator records follow-ups and stop reasons. A Critic stays silent while the metric improves and wakes on stall or near-duplicate hypotheses; disagreements go to the Arbiter. An objective check flags proxy metrics that diverge from holdout or the declared business objective. The hypothesis ledger fingerprints slice, mechanism, measure, and snapshot, deduplicates concurrent proposals, and supplies the FDR family size. Large searches partition by dimension, time, or hash, claim work with fenced leases, rank partitions by expected value per cost, and stop at a hard budget cap enforced outside the agent loop. A pattern is reported as confirmed only after FDR, holdout, and harm-tolerance checks.

**Why:** a larger swarm without shared evidence, a tried-idea record, and an external budget guard mostly repeats work and spends past the operator's limit.

## 20. Prove It evaluation

**Chosen:** every release sweep runs classical, SQL, and single-LLM baselines on the same agent-visible splits and graders, reports Agent Factory lift including negative lift, and marks inapplicable method/task pairs instead of scoring them. Each of the 12 phases and every Phase 13 pack has a sealed holdout whose rows, labels, and private seeds stay outside git; pull-request CI uses public development splits only. A release freezes prompts, packs, lessons, and thresholds, then scores a fresh test set. Pattern-finding domains must keep FDR at or below 5% on independent and structured-noise null controls, pooled and per domain, with a paired planted-recall floor so a silent detector cannot pass. Confirmation reuses `learning.BinomialTail`, the v1.2.0 FDR correction, holdout splits, and the hypothesis ledger.

**Why:** beating an earlier Agent Factory version does not show the system is better than seasonal naive, SQL `GROUP BY`, or a single strong model, and repeated use of public fixtures overstates held-out performance.

## 21. Prove It scoring and public submissions

**Chosen:** retail outcomes are scored in modeled dollars and analyst hours from versioned cost files. The baseline runner reports those modeled dollars next to forecast error. Public TSB-AD, M5-style, and tau-bench tooling writes local upload artifacts and records whether an entry is local, submitted, or accepted. The process never auto-submits. Adversarial domain packs pass a declarative intake, then run isolated without secrets.

**Why:** accuracy alone does not show retail value, and a local fixture score is not a public leaderboard result.

## 22. Cross-field generality and learning curves

**Chosen:** packs declare `pattern_vocab` so new fields add slice keys, mechanisms, time fields, and generic detectors without engine changes. The generality index is published before scoring: runnable non-retail packs over the non-retail count, times the macro-average of each pack's score relative to its baseline, capped at 1, with the worst domain reported separately. A blocking pack guard loads every pack into an unmodified engine and refuses pack-specific names in `internal/engine` or `internal/domains`. Learning-curve replay starts two isolated copies, predicts with the point-in-time cutoff on each copy's call context, reveals outcomes, and lets only the learning copy follow the documented `governed_assess` policy. Production lesson activation stays unchanged.

**Why:** retail-only scores do not show that a new field can run as a folder, and a single baseline pass does not show whether lessons improve later error or expire after a pattern stops holding.

## 23. Prove It scorecard

**Chosen:** every release publishes one versioned scorecard generated from recorded run output. The artifact includes machine-readable JSON, per-section CSVs, a run manifest, and Markdown. Offline fixture results stay separate from live results. Wins, ties, losses, and inconclusive differences are all reported. The release workflow fails if the scorecard is missing, incomplete, inconsistent with its CSVs, or fails a blocking gate. The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory; those artifacts remain superseded; the v1.3.3 scorecard is generated by the offline pipeline that invokes the `agent-factory` binary. The current offline pipeline invokes `agent-factory eval`, computes paired bootstrap intervals on at least 50 cases, and reports Clopper-Pearson FDR intervals over at least 60 null trials. Discovery confirmation uses pack-declared generic detectors and `discovery.Compare`; the engine does not read oracle labels. Scorecard verification hashes LF-normalized CSV and JSON bytes so Windows CRLF checkouts still match the manifest. The manifest records the evaluated commit and an inputs digest over code and data, excluding published scorecard outputs. Release preparation and tagged releases accept HEAD, an ancestor commit, or a rewritten squash commit only when that inputs digest still matches. After a version is tagged, ordinary evaluation still checks the published scorecard's integrity and fresh evaluation tests, and does not fail solely because later commits changed workflows, documentation, dependencies, or benchmark results.

**Why:** scattered historical scorecards cannot show whether a release beat independent baselines on sealed data, and a result that cannot be regenerated from recorded output is not evidence. A scorecard that never ran the binary is not evidence of Agent Factory performance.

## 24. Triage cascade and clarify-first intake

**Chosen:** packs may declare `triage_cascade` so code filters items before any model call, a cheap model labels the rest, and only unsettled items reach the strong model. Discarded items are sampled with a configurable rate and seed for audit. Per-stage counts and cost feed `BudgetGuard`. Attended hybrid and human-governed jobs restate the goal and ask up to five questions before planning unless intake is disabled. Autonomous jobs skip intake or use a Steward stand-in and never wait for a human. `POST /api/admit` and `POST /api/cases` stay attended; automated or unattended API clients that must not pause pass `intake: false`. Engine unattended paths include benchmarks, labeled eval, learning-curve replay, CLI batch commands, schedules, pipeline hops, proposal sets, and quickstart.

**Why:** sending every item to the frontier model wastes budget, and starting work before the goal is confirmed produces avoidable rework.
## 24. HTML report templates

**Chosen:** findings, scorecards, and run reports render from structured JSON through a small set of reusable Go `html/template` files with a shared layout, tables, status badges, and evidence lists. The same data produces the same HTML. Report data is escaped. Templates are embedded in the binary with the operator UI. CLI and HTTP expose rendering, and the web UI links the HTML reports. Existing Markdown scorecards stay available.

**Rejected:** letting agents emit report markup, or replacing the published Markdown scorecard.

**Why:** one-off report pages drift, and unescaped markup from findings or model output is an injection path. Structured data keeps reports consistent and cheap to produce.

## 25. v1.7.1 real-world benchmark

**Chosen:** publish the v1.7.1 15-domain OpenRouter sweep beside the earlier scorecards. Single-turn phases 1–5 and 7–12 scored 4271/4690 (91.07%), the same total as v1.4.0 on the same trimmed 7-cell matrix. Phase 6 τ-bench Retail scored 66/70 (94.29%). Pattern-finding domains 13–15 are reported separately: offline discovery recovered 3–4 of 5 planted patterns per seed, and live discovery errored on 95 of 147 runs. Failures are published as recorded. Those figures measured v1.7.1. v1.7.2 ships the truncation recovery from #635 and does not replace that live scorecard. See [benchmarks/V1.7.1_SCORECARD.md](benchmarks/V1.7.1_SCORECARD.md).

**Why:** a release comparison is only useful when the matrix, item sets, and grading stay the same, and when product failures are recorded instead of dropped.
