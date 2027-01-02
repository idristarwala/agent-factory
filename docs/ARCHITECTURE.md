# Architecture

Agent Factory is one static Go binary. The same process serves the CLI, the HTTP API, a bounded worker pool, and an embedded React operator UI. Domains are declarative folders. Models propose. Ordinary code checks. People keep authority over real changes.

Every entity, state, and transition named here exists in the code. For the reasons behind the design, see [Design decisions](../DESIGN.md).

**Contents:** [Components](#components) · [System overview](#system-overview) · [Operations](#operations) · [Evidence states](#evidence-states) · [Case request flow](#case-request-flow) · [Learning loop](#learning-loop) · [Outcome autonomy](#outcome-autonomy) · [Storage model](#storage-model) · [Strict boundaries](#strict-boundaries) · [State machines](#state-machines) · [Model routing and domain loading](#model-routing-and-domain-loading) · [Domains and MCP](#domains-and-mcp) · [Pattern discovery](#pattern-discovery) · [Release evaluation](#release-evaluation) · [Web UI](#web-ui) · [Invariants](#invariants)

## Components

| Layer | Package | Role |
| --- | --- | --- |
| Process entry | `cmd/agent-factory` | CLI commands, `serve`, `worker`, `queue`, version flags |
| Engine | `internal/engine` | Factory wiring, records, and hosts |
| Observe | `internal/observe` | Admit, observe, intake, triage, and case images |
| Decide | `internal/decide` | Checks, decisions, review queues, pins, proposal sets, and done criteria |
| Actions | `internal/actions` | Preview, authorization, execute, settle, delivery readback, and undo |
| Lessons | `internal/lessons` | Feedback, lesson lifecycle, replay, drift, gaps, outcomes, and rule learning |
| Runtime | `internal/runtime` | Case advance, work leases, propose, the tool loop, deferred tools, and specialists |
| Governance | `internal/governance` | Trust ladder, arbiter, approvals, rules, critic, and standing permissions |
| Steward | `internal/steward` | BuildSwarm, ImproveSwarm, build budget, unseen cases |
| Discovery | `internal/discovery` | Dataset comparison, profiling, the exploration loop, and the detector baseline |
| Scorecard | `internal/scorecard` | Prove It scorecard build, verify, and publication checks |
| Learning rules | `internal/learning` | Lesson transition table, conflict settlement, paired assessment |
| Storage | `internal/store` | SQLite WAL by default; PostgreSQL when `DATABASE_URL` is a Postgres DSN |
| Providers | `internal/providers` | Offline, OpenAI, Anthropic, Gemini, xAI, OpenAI-compatible; per-role routing, strict `json_schema`, streaming, fallback chains, USD catalog |
| CodeMode | `internal/codemode` | In-process Starlark evaluator for batched read-only tools and `pipeline_links` transforms; rejects huge repeats/`range` bounds before execution, charges analytics rows as `n * 64` bytes, and caps analytics runs at 20,000,000 steps. The `pattern` module exposes anomaly, change-point, RCA, and causal tools |
| Time series | `internal/timeseries` | MSTL residuals, rolling residual MAD, Matrix Profile, Sub-PCA, VUS-PR, and VUS-ROC; change points call `internal/changepoint` |
| Root cause | `internal/rca`, `internal/causal` | Multi-dimensional KPI localization and lagged causal graphs with refuted effects |
| Domains | `internal/domains` | Load `domain.yaml` / JSON, `schema.json`, `policies.yaml`, `SKILL.md` |
| MCP | `internal/mcp` | JSON-RPC client over stdio or Streamable HTTP, including OAuth 2.1 PKCE and dynamic resources |
| Forecasting | `internal/forecast`, `internal/changepoint`, `tools/forecast_mcp` | Labeled Go fallbacks, shared PELT/BOCPD detectors, optional Python MCP sidecar for statsforecast, LightGBM, and TSFM adapters |
| Sources and targets | `internal/source`, `internal/target`, `pkg/source`, `pkg/target` | Evidence lookup and outside-action send/lookup |
| Predicate algebra | `internal/predicate` | Shared checks and lesson-scope expressions |
| Context provenance | `internal/llm` | Source and authority on every prompt segment |
| Public embedding | `pkg/factory` | Open a factory and register custom sources and action targets |
| Workers | `internal/worker` | Four goroutines by default; claim, advance, complete or fail |
| HTTP | `internal/api` | JSON API plus SPA fallback; declarative per-route security table |
| UI | `web/` built in CI, release, and `make build`, then copied into `internal/webui/dist` | `go:embed` of the built operator UI; git keeps only a placeholder so `go build` works without Node |
| Reports | `internal/reports` | Embedded HTML templates for findings, scorecards, and run reports |
| Eval | `internal/eval` | Synthetic baselines A–F, the planted-lesson gate, and optional live comparison |
| Observability | `internal/obs` | slog, Prometheus `/metrics`, OpenTelemetry, and `/readyz` |
| OpenAPI and SDKs | `internal/openapi`, `sdk/go`, `sdk/ts`, `sdk/python` | Embedded OpenAPI 3.1 covering every registered route, plus typed HTTP clients |
| Supply chain | `internal/supply`, `internal/domaintest` | Signature checks and `agent-factory domain test` |
| Quickstart | `internal/quickstart`, `examples/` | Keyless demo; starter domains embedded for any working directory; unattended, so clarify-first intake does not wait for a person |

`engine.Open` binds the selected provider, then `providers.BindRoles` so `worker`, `steward`, and `judge` can each use a distinct model. `Factory.Recover` runs at open: actions left in `sent` become `unknown`, and expired work leases return to `ready`. Running workers heartbeat the lease so a long model call is not claimed twice.

## System overview

```mermaid
flowchart TB
  subgraph process ["agent-factory process"]
    CLI["CLI commands"]
    HTTP["HTTP API internal/api"]
    UI["Embedded React SPA go:embed"]
    Engine["Engine"]
    Observe["Observe internal/observe"]
    Decide["Decide internal/decide"]
    Actions["Actions internal/actions"]
    Lessons["Lessons internal/lessons"]
    Runtime["Runtime internal/runtime"]
    Governance["Governance internal/governance"]
    Steward["Steward internal/steward"]
    Discovery["Discovery internal/discovery"]
    Scorecard["Scorecard internal/scorecard"]
    Pool["Worker pool 4 goroutines"]
    Roles["Role router worker steward judge"]
    Loader["Domain loader YAML JSON SKILL.md"]
    MCP["MCP client stdio or Streamable HTTP"]
    Forecast["Forecast tools go-fallback or Python sidecar"]
    Broker["TokenBroker loopback leases"]
    Redact["StreamRedactor holdback"]
    Sources["Registered sources"]
    Targets["Registered targets"]
  end

  Operator["Operator browser"] --> UI
  UI --> HTTP
  CLI --> Engine
  HTTP --> Engine
  Pool --> Engine
  Engine --> Runtime
  Engine --> Observe
  Engine --> Decide
  Engine --> Actions
  Engine --> Lessons
  Engine --> Governance
  Engine --> Steward
  Engine --> Discovery
  Engine --> Roles
  Engine --> Loader
  Engine --> Sources
  Engine --> Targets
  Engine --> MCP
  Engine --> Forecast
  MCP --> Forecast
  MCP --> Broker
  Engine --> Scorecard
  Engine --> Redact
  Engine --> Store

  subgraph storage ["Storage adapter"]
    Store["internal/store"]
    SQLite["SQLite WAL write lock"]
    Postgres["PostgreSQL serializable FOR UPDATE SKIP LOCKED"]
  end

  Store --> SQLite
  Store --> Postgres

  subgraph models ["Model providers"]
    Offline["offline"]
    OpenAI["OpenAI"]
    Anthropic["Anthropic"]
    Gemini["Gemini"]
    XAI["xAI"]
    Compat["OpenAI-compatible gateway"]
  end

  Roles --> Offline
  Roles --> OpenAI
  Roles --> Anthropic
  Roles --> Gemini
  Roles --> XAI
  Roles --> Compat

  MCP --> ExtMCP["External MCP servers"]
  Targets --> Outside["Outside systems"]
  Sources --> Facts["Evidence sources"]
```

SQLite opens with `journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout=5000`, and `MaxOpenConns=1`. Transactions read and write through the same `sql.Tx` so standing-permission checks cannot deadlock the single SQLite connection. PostgreSQL uses a pool of 16 connections, serializable transactions, and up to eight retries on serialization failure. Job claiming on PostgreSQL uses `LIMIT 1 FOR UPDATE SKIP LOCKED`. SQLite claims under the store write lock. Hot-path lookups use indexes on `records` JSON fields, `work_queue` claim columns, and `events.kind`.

The HTTP server caps request bodies at 1 MiB. `serve` starts the worker pool, then listens. `--no-workers` or `AGENT_FACTORY_WORKERS=0` skips the pool. Live LLM workers receive applicable lessons as scoped prompt guidance and keep their own answers. The SPA is served from the embedded filesystem; unknown paths fall back to `index.html`.

## Operations

The engine exposes these operations.

| Operation | Engine method | HTTP |
| --- | --- | --- |
| Define / load domain | `Define`, `LoadDomain`, `LoadDomainDefinition` | `POST /api/define`, `POST /api/domains/load` |
| Admit | `Admit`, `AdmitCase` | `POST /api/admit`, `POST /api/cases` |
| Observe | `Observe`, `ObserveRecords` | `POST /api/observe` |
| Propose | `Propose` | `POST /api/propose` |
| Check | `Check` | `POST /api/check` |
| Decide | `Decide` | `POST /api/decide` |
| Preview | `Preview` | `POST /api/preview` |
| Authorize | `Authorize` | `POST /api/authorize` |
| Execute | `Execute` | `POST /api/execute` |
| Settle | `Settle` | `POST /api/settle` |
| Feedback / interpret | `RecordFeedback`, `Interpret`, `AnswerQuestion` | `POST /api/feedback`, `POST /api/questions/{id}/answer` |
| Confirm understanding | `ConfirmUnderstanding` | `POST /api/lessons/confirm-understanding` |
| Classify | `ClassifyLesson` | `POST /api/lessons/classify` |
| Prepare activation | `PrepareActivation` | `POST /api/lessons/prepare-activation` |
| Assess | `AssessLesson` | `POST /api/lessons/assess` |
| Preview activation | `PreviewActivation` | `POST /api/lessons/preview-activation` |
| Activate / pause / withdraw | `ActivateLesson`, `PauseLesson`, `WithdrawLesson` | `POST /api/lessons/activate`, `/pause`, `/withdraw` |
| Explain | `Explain` | `GET /api/explain/{id}` |
| Diagnose gaps | `Diagnose`, `MineGaps` | `POST /api/domains/{id}/diagnose` |
| Dataset investigation | `StartInvestigation` | `POST /api/investigations` |
| Live drift | drift monitor, circuit-breaker | `GET /api/drift`, `GET /api/circuit-breakers` |
| Recover | `Recover` | runs on `engine.Open` |

Route authorization, rate limits, and path confinement come from one declarative security table. An unmapped `/api` path returns `403`. A registered path with an unlisted method returns `405`. Owner-scoped and policy-scoped routes require owner or policy authority, except documented routes whose handlers already check a caller's own tokens and sessions or a domain's decide or policy grant. The [HTTP API](api.md) reference lists every route.

A domain `execution_mode` of `practice` or `shadow` keeps the same proposal and approval path, then records the payload that would have been sent. Specialist-team Propose is used only after the single-agent baseline gate passes or an owner override is stored. Multi-specialist cases write an append-only Case Board. An optional adversarial verifier runs after Propose and before Decide.

## Evidence states

Every fact carries one of four statuses. They stay distinct.

| Status | Meaning | Value |
| --- | --- | --- |
| `present` | The source supplied a value | Required, unless the personal payload was deleted |
| `absent` | The source confirmed the fact is not there | Must be empty |
| `unknown` | The source did not know | Must be empty |
| `failed` | The lookup itself failed | Must be empty |

`Evidence.Known()` is true only for `present`. Inline observe with an empty status becomes `unknown`. Secret facts stay out of model input. `unknown` and `failed` are never rewritten as `absent`.

## Case request flow

A case starts at `admit`. The worker pool can advance open cases: observe if needed, propose, then check. A person or standing permission decides. Outside changes go through preview, authorize, durable execute, and settle. Restart recovery never resends.

```mermaid
sequenceDiagram
  participant Client as CLI HTTP or worker
  participant Engine as Engine
  participant Store as Store
  participant Source as Source or inline evidence
  participant Worker as Worker model
  participant Person as Person or standing permission
  participant Target as Outside target

  Client->>Engine: admit domain_id item_id
  Engine->>Store: insert case open_members work_queue ready
  Engine-->>Client: case in_progress

  Client->>Engine: observe case_id facts or evidence
  Engine->>Source: lookup or accept inline records
  Source-->>Engine: present absent unknown or failed
  Engine->>Store: save evidence and immutable snapshot
  Engine-->>Client: snapshot

  Client->>Engine: propose case_id
  Engine->>Store: reserve budget
  Engine->>Worker: snapshot active lessons allowed answers or answer fields
  Worker-->>Engine: answer reasons doubt cited_evidence and optional per-field values
  Engine->>Store: freeze snapshot save proposal settle budget
  Engine-->>Client: proposal

  Client->>Engine: check proposal_id
  Engine->>Engine: format allowed citations and declarative custom exact checks
  Note over Engine: skipped or unknown check is could_not_tell never passed
  Engine->>Store: save check results on the proposal route review or retry
  Engine-->>Client: check results

  Client->>Engine: decide proposal_id verdict as authenticated actor
  Engine->>Person: authority and refusal rules
  Engine->>Store: one decision per proposal
  Engine-->>Client: decision

  Client->>Engine: preview case_id target content
  Engine->>Engine: require current accepted decision matching the action
  Engine->>Target: read current state
  Engine->>Store: action proposed plus preview hash
  Engine-->>Client: action and preview

  Client->>Engine: authorize preview_id as authenticated actor
  Engine->>Engine: require current accepted decision matching the action
  Engine->>Store: authorization unused action authorized or pending_second_approval
  Engine-->>Client: authorization

  Client->>Engine: execute action_id
  Engine->>Engine: require current accepted decision matching the action
  Engine->>Store: use authorization save sent intention
  Engine->>Target: send key content relied_on
  Target-->>Engine: confirmed did_not_happen or unknown
  Engine->>Store: receipt and action state
  Note over Engine,Store: a save failure after dispatch records or recovers the action as unknown
  Engine-->>Client: receipt

  Client->>Engine: settle action_id
  Engine->>Target: key memory or lookup after longest delay
  Engine->>Store: correcting receipt
  Engine-->>Client: settled receipt

  Note over Engine,Store: Recover on restart moves sent to unknown and writes an unknown receipt
```

The refusal rules are listed in [Safety properties](PROPERTIES.md). Decide refuses when checks have not run, the proposal is flagged, the snapshot is stale, or the actor lacks `decide`. Execute refuses a reused, void, or expired authorization, and voids the action when relied-on facts changed. Execute also refuses when the named action target is missing, and that refusal leaves the approval unused. Budget reservation is atomic: committed plus reserved never exceeds the domain spending limit.

Propose pins exactly one configuration. If the caller omits `configuration_id`, the domain's current configuration is used. The worker role answers. Offline domains may answer from `offline_rules` when the worker provider is offline. Active lessons and on-trial lessons scoped to the case can change the answer. Multi-field proposals keep each field's reason and cited evidence unless a verifier or lesson changes that field's value. Live providers keep `cannot_answer` when critical evidence is incomplete.

## Learning loop

Feedback never widens authority. Vague words ask for a clearer statement. A live steward model interprets feedback; the offline path uses deterministic readings. A captured lesson stays inactive until a person confirms the statement and scope, classifies it, and activation evidence is shown.

```mermaid
sequenceDiagram
  participant Person as Person
  participant Engine as Engine
  participant Steward as Steward model
  participant Judge as Judge model
  participant Store as Store

  Person->>Engine: feedback words looking_at
  Engine->>Store: save feedback
  alt asks to widen power
    Engine-->>Person: declined
  else vague
    Engine-->>Person: asked for a clearer statement
  else interpret
    Engine->>Steward: purpose interpret
    Steward-->>Engine: readings statement scope effect
    alt several readings
      Engine-->>Person: question which reading is right
    else one-time correction
      Engine-->>Person: applied will not become a lesson
    else lesson candidate
      Engine->>Store: lesson captured
      Engine-->>Person: confirm statement and scope
    end
  end

  Person->>Engine: confirm-understanding
  Engine->>Store: captured to understood

  Person->>Engine: classify policy or judgment
  Engine->>Engine: FindConflicts against active lessons
  alt overlapping incompatible effect
    Engine->>Store: conflict record
    Engine-->>Person: people who own the lessons must settle
  else no conflict
    Engine->>Store: understood to under_assessment
  end

  opt trial or hold
    Person->>Engine: StartTrial or HoldLesson
    Engine->>Store: on_trial or held
    Person->>Engine: return to assessment
    Engine->>Store: under_assessment
  end

  Person->>Engine: assess held-out cases
  Engine->>Engine: replay each case with and without the lesson
  Engine->>Engine: exclude origin case family and final cases
  Engine->>Engine: skip and report cases with missing evidence
  Engine->>Engine: score both runs against human-confirmed answers
  Engine->>Engine: paired AssessPairs at least 5 repeats
  Engine->>Judge: purpose assess
  Judge-->>Engine: notes
  Engine->>Store: evidence on the lesson

  Person->>Engine: preview-activation
  Engine->>Store: activation_preview changed decisions with before and after

  Person->>Engine: activate consented_case_ids after reviewing each shown change
  Engine->>Store: atomic new configuration lesson active
  Engine-->>Person: configuration

  Person->>Engine: pause or withdraw
  Engine->>Store: paused or closed new configuration without the lesson
  Note over Engine,Store: WithdrawLesson flags unfinished proposals and unsent actions

  Person->>Engine: Diagnose failed cases
  Engine->>Store: gap with suspected missing piece
  Engine->>Engine: MineGaps clusters repeated live failures
  Engine->>Store: persisted Gap records
  Engine->>Engine: live harm attribution after decide, shadow compare, undo
  Engine->>Store: pause lesson when rolling harm exceeds h_max
```

`PrepareActivation` is a convenience. From `captured`, it confirms the current statement and scope, then classifies the lesson.

**Assessment.** Held-out cases are replayed through the configured worker with and without the lesson, and both answers are compared with the answers people confirmed. Scores supplied by a caller are ignored. Replay includes recorded tool traces, images, and decision memory. Failed answers are retried, a stopped test can resume, and too many missing cases make the verdict `inconclusive`.

**Passing.** A judgment lesson needs at least five paired repeats, a gain beyond chance, and harm within the declared tolerance. A policy lesson fails on any regression outside its scope and lists the changes inside it for the policy owner. The judge model adds notes, but the gate is statistical and runs in ordinary code.

**Activation.** The engine refuses to activate a lesson without a fresh assessment and a preview built from it, when harm exceeds `h_max`, when the lesson or domain has changed since the test, or when it conflicts with an active lesson. An override needs `force: true`, a written `override_reason`, and owner or policy authority. Every activation records `activated_by`.

Conflict settlement order is higher authority, then more specific scope, then ask the people involved. Diagnose refuses a single failure. A gap names example cases and a suspected missing piece. After activation, rolling live harm above `h_max` pauses the lesson automatically.

## Outcome autonomy

Realized outcomes close the loop in every `autonomous` domain unless it sets `outcome_autonomy.disabled`, and in other domains that set `outcome_autonomy.enabled`. Forecasts, findings, and actions are scored against what happened. Trust and action scope move per finding type. New types start as canaries. Drift demotes them. Caps stop expansion, and a scored action releases its slot. Learned calibration and model choice apply to later forecasts. A finding type below the verification floor stays at canary caps. Degrading actions roll back only inside their own domain, and only when the metric direction is known. An action is compared with a control group or a stated counterfactual when there is one. A failed rollback is retried and pauses its finding type, and an unknown one is settled by reading the target. The audit trail is append-only and hash-chained.

```mermaid
flowchart LR
  Outcome["Realized outcome"] --> Score["Score forecast, finding, action"]
  Score --> Trust["Per-type trust and caps"]
  Score --> Policy["Calibration, model, verification"]
  Policy --> Check{"Recent scores worsen?"}
  Check -->|yes| Discard["Discard the change"]
  Check -->|no| Keep["Keep the change"]
  Trust --> Canary["Canary execute with rollback"]
  Canary --> Metric{"Post-action metric degraded?"}
  Metric -->|yes| Rollback["Automatic rollback"]
  Score --> Audit["Hash-chained outcome_audit"]
  Trust --> Audit
  Rollback --> Audit
```

Autonomous domains promote trust with no person. Hybrid and human-governed domains still score, cap, and roll back automatically; a promotion waits for confirmation. Expanding autonomy under `destructive_policy: arbitrate` asks the arbiter and fails closed.

## Storage model

Physical tables are defined in `internal/store`, in `schema.go` and the migrations. Logical entities are JSON documents in `records`, keyed by `(kind, id)`. The store keeps indexed hot columns `domain_id`, `state`, `case_id`, `created_at`, and `tenant_id` beside the body, plus `scheduler_leases` for multi-node background jobs. Live writes stamp `tenant_id` from the current store tenant and refuse a disagreeing body `tenant_id`. `lesson_usage` records which proposals and actions used each lesson so withdrawal and pause do not scan every record. Tenant filters are bound with typed helpers rather than SQL keyword slicing. Postgres keeps `records.body` as `JSONB` and hot `created_at` as `TIMESTAMPTZ`. Snapshots and configurations are immutable versions. A proposal names exactly one configuration.

### Physical tables

| Table | Key | Purpose |
| --- | --- | --- |
| `records` | `(tenant_id, kind, id)` | Current JSON body plus indexed `domain_id`, `state`, `case_id`, `created_at`, `tenant_id` |
| `events` | `(tenant_id, seq)` | Append-only history; bodies are redacted |
| `open_members` | `(tenant_id, domain_id, case_kind, member_id)` | Uniqueness of an open case membership |
| `decisions_by_proposal` | `(tenant_id, proposal_id)` | One decision per proposal |
| `budget` | `(tenant_id, domain_id)` | Spending limit, reserved, committed |
| `reservations` | `(tenant_id, id)` | Budget holds with status `reserved`, `settled`, or `released` |
| `idempotency` | `(tenant_id, key)` | Remembered results for repeated keys |
| `personal` | `(tenant_id, id)` | Personal payloads that can be deleted |
| `meta` | `key` | Store metadata such as `schema_version` |
| `work_queue` | `(tenant_id, id)` | Ready, leased, or done work with fencing tokens |
| `schema_migrations` | `version` | Applied schema versions |
| `credentials` | `(tenant_id, actor_id)` | Hashed API tokens for stored actors |
| `sessions` | `(tenant_id, id)` | Signed browser sessions bound to a token's tenant and scopes |
| `model_usage` | `(tenant_id, id)` | Persisted prompt/completion tokens and computed cost per model call |
| `decision_pins` | `(tenant_id, id)` | Human-decision pins keyed by domain, subject, and field |
| `proposal_sets` | `(tenant_id, id)` | Coherent multi-item proposal sets and their atomic state |
| `proposal_set_members` | `(tenant_id, set_id, proposal_id)` | Membership of a proposal in exactly one set |
| `bulk_previews` | `(tenant_id, id)` | Per-change bulk review previews and content hashes |
| `eval_runs` | `(tenant_id, id)` | Persisted pre-launch labeled-case evaluation scorecards |
| `inbound_triggers` | `(tenant_id, id)` | Schedule and signed-webhook case starters |
| `trigger_runs` | `(tenant_id, id)` | Durable trigger fires keyed by idempotency |
| `case_images` | `(tenant_id, id)` | Validated image evidence references for a case or proposal |
| `lineage_edges` | `(tenant_id, id)` | Durable parent-to-child hops; unique `(parent_case_id, link_id)` |
| `addons` | `(tenant_id, id)` | Installed versioned add-on packages |
| `addon_pins` | `(tenant_id, id)` | Domain pins of `name@version` add-ons |
| `governance_state` | `(tenant_id, key)` | Persisted lesson families, final case ids, and assessment-use counts |
| `case_board_messages` | `(tenant_id, id)` | Append-only case board rows with monotonic `seq` per case |
| `memories` | `(tenant_id, id)` | Virtual `/memories` files with trust tier, quarantine, and utility counters |
| `anti_precedents` | `(tenant_id, id)` | Rejected proposed values and human correction rationales |
| `memory_embeddings` | `(tenant_id, id)` | Optional precedent vectors |
| `memory_recalls` | `(tenant_id, id)` | Recall-to-outcome attribution log |
| `api_tokens` | `(tenant_id, id)` | Named, scoped, hashed, expiring, revocable actor tokens |
| `review_claims` | `(tenant_id, case_id)` | Soft reviewer leases with `claimed_by` and `claimed_until` |
| `oidc_states` | `(tenant_id, id)` | One-time OIDC login state, nonce, and PKCE verifier |
| `force_overrides` | `(tenant_id, id)` | Two-person force-override quorum records |
| `durable_streams` | `(tenant_id, id)` | URL-addressable Durable Streams metadata and closure |
| `stream_messages` | `(tenant_id, stream_id, seq)` | Append-only stream payloads with lexicographic offsets |
| `stream_producers` | `(tenant_id, stream_id, producer_id)` | Idempotent producer epoch and sequence fencing |
| `deferred_tool_requests` | `(tenant_id, id)` | Paused tool calls waiting for a person, quorum, or webhook |
| `step_checkpoints` | `(tenant_id, id)` | Per-turn LLM and tool-step checkpoints for crash recovery |
| `encryption_keys` | `id` | Envelope key metadata for secret rotation |
| `archive_runs` | `(tenant_id, id)` | Retention archival destinations and row counts |
| `scheduler_leases` | `name` | Multi-node scheduler and retention leases with heartbeat and expiry |
| `proveit_runs` | `(tenant_id, id)` | Baseline, holdout, FDR, and release-gate reports |
| `sealed_holdout_access` | `(tenant_id, id)` | Append-only sealed-split access log |
| `release_freezes` | `(tenant_id, id)` | Frozen configuration hash for a release evaluation |
| `business_value_runs` | `(tenant_id, id)` | Tenant-scoped retail dollar and analyst-hour scoring reports |
| `public_submissions` | `(tenant_id, id)` | Local public-benchmark artifacts and recorded external status |
| `challenge_packs` | `(tenant_id, id)` | Adversarial domain-pack intake and isolated evaluation records |
| `done_evaluations` | `(tenant_id, id)` | Tenant-scoped done-criteria check results with expected and observed values |
| `replication_gates` | `(tenant_id, id)` | Worst-of-N replication results for pattern, lesson, and finding promotion |
| `evaluator_locks` | `(tenant_id, id)` | SHA-256 manifests of scoring rules and check files for a run |
| `triage_runs` | `(tenant_id, id)` | Tenant-scoped triage cascade reports, stage costs, and discarded-item audit samples |
| `intake_records` | `(tenant_id, id)` | Tenant-scoped clarify-first restatements, questions, answers, and confirmation |
| `tool_trust_records` | `(tenant_id, id)` | Per-agent, per-domain tool tier and track record |
| `tool_tier_changes` | `(tenant_id, id)` | Recorded promotions and demotions |
| `critic_reviews` | `(tenant_id, id)` | Fresh-context critic objections, sources, and verification |
| `wiki_sources` | `(tenant_id, id)` | Immutable content-hashed raw wiki sources |
| `wiki_pages` | `(tenant_id, id)` | Cited wiki summary pages over raw sources |
| `wiki_lint_results` | `(tenant_id, id)` | Citation lint findings for wiki pages |
| `connector_secrets` | `(tenant_id, kind, name, field)` | Sealed ActionTarget and MCP OAuth connector credentials |
| `hypothesis_ledger` | `(tenant_id, id)` | Every hypothesis an investigation tried, unique by data and fingerprint |
| `investigation_findings` | `(tenant_id, id)` | Findings that specialists share during an investigation |
| `investigation_rounds` | `(tenant_id, id)` | Coordinator rounds |
| `investigation_partitions` | `(tenant_id, id)` | Search partitions and their leases |
| `observation_archive` | `(tenant_id, case_id, content_hash)` | Full text of trimmed tool output, for later recall |
| `model_facts` | `(tenant_id, provider, model, capability)` | Request options that each model accepts or refuses |
| `lesson_usage` | `(tenant_id, lesson_id, subject_kind, subject_id)` | Indexed links from a lesson to the proposals and actions that used it |
| `outcome_audit` | `(tenant_id, seq)` | Append-only hash chain linking finding, verification, action, outcome, trust change, and rollback |
| `discovery_memory` | `(tenant_id, id)` | Cross-run discovery memory of code-verified claims, quirks, failed hypotheses, and LLM synthesis |
| `discovery_traces` | `(tenant_id, id)` | Per-hypothesis discovery traces: cost, tokens, latency, queries, and verdict |

### Logical `records.kind` values

`domain`, `person`, `case`, `evidence`, `snapshot`, `configuration`, `proposal`, `check`, `decision`, `feedback`, `question`, `lesson`, `conflict`, `activation_preview`, `gap`, `action`, `preview`, `authorization`, `receipt`, `permission`, `testset`, `work`, `work_result`, `shadow_record`, `specialist_trace`, `baseline_gate`, `proposal_set`, `swarm_state`, `drift_sample`, `drift_metric`, `circuit_breaker`, `owner_notification`, `check_draft`, `replay_progress`, `replay_checkpoint`, `calibration_review`, `deferred_tool`, `outcome_score`, `finding_type_trust`, `outcome_policy`, `outcome_rollback`, `canary_action`.

Go structs for the core entities live in `internal/model/model.go`: `Domain`, `AnswerField`, `Person`, `Case`, `Evidence`, `ImageEvidence`, `Snapshot`, `Configuration`, `Proposal`, `FieldProposal`, `CheckResult`, `Decision`, `FieldDecision`, `Feedback`, `Lesson`, `Action`, `Preview`, `Authorization`, `Receipt`, `Gap`, `StandingPermission`, `WorkItem`, `Event`, `ChatMessage`, `ToolTrace`, `TurnRecord`, `TokenUsage`, `ShadowRecord`, `SpecialistTrace`, `BaselineGate`, `DecisionPin`, `ProposalSet`, `BulkPreview`, `PipelineLink`, `LineageEdge`, `AddonPackage`, `InstalledAddon`, `AddonPin`, `CaseBoardMessage`, `SwarmState`, `MemoryRecord`, `AntiPrecedent`, `MemoryRecall`, `MemoryEmbedding`, `APIToken`, `ReviewClaim`, `CalibrationReview`, `ForceOverride`, `DurableStream`, `StreamMessage`, `DeferredToolRequest`, `StepCheckpoint`.

### Entity relationships

Physical tables first, then the logical relationships stored as `records.kind` documents. `records.body` holds the JSON for each logical entity. There are no SQL foreign keys between logical kinds; the engine enforces the links.

```mermaid
erDiagram
  records {
    TEXT tenant_id PK
    TEXT kind PK
    TEXT id PK
    TEXT body
    TEXT domain_id
    TEXT state
    TEXT case_id
    TEXT created_at
  }
  events {
    TEXT tenant_id PK
    INTEGER seq PK
    TEXT at
    TEXT kind
    TEXT body
  }
  open_members {
    TEXT tenant_id PK
    TEXT domain_id PK
    TEXT case_kind PK
    TEXT member_id PK
    TEXT case_id
  }
  decisions_by_proposal {
    TEXT proposal_id PK
    TEXT decision_id
  }
  budget {
    TEXT domain_id PK
    REAL spent_limit
    REAL reserved
    REAL committed
  }
  reservations {
    TEXT id PK
    TEXT domain_id
    REAL amount
    TEXT status
  }
  idempotency {
    TEXT key PK
    TEXT result
  }
  personal {
    TEXT id PK
    TEXT payload
    INTEGER removed
  }
  meta {
    TEXT key PK
    TEXT value
  }
  work_queue {
    TEXT id PK
    TEXT case_id
    TEXT kind
    TEXT status
    TEXT fencing_token
    TEXT worker_id
    TEXT lease_until
    INTEGER attempts
    TEXT next_attempt_at
    TEXT created_at
  }
  schema_migrations {
    INTEGER version PK
    TEXT applied_at
  }
  credentials {
    TEXT actor_id PK
    TEXT token_hash
    TEXT created_at
  }
  sessions {
    TEXT id PK
    TEXT actor_id
    TEXT token_hash
    TEXT expires_at
    TEXT created_at
    TEXT token_id
    TEXT scopes
    INTEGER full_authority
  }
  model_usage {
    TEXT id PK
    TEXT domain_id
    TEXT role
    INTEGER prompt_tokens
    INTEGER completion_tokens
    INTEGER total_tokens
    REAL cost
  }
  decision_pins {
    TEXT id PK
    TEXT domain_id
    TEXT subject_id
    TEXT field
    TEXT value
    INTEGER active
  }
  proposal_sets {
    TEXT id PK
    TEXT domain_id
    TEXT state
    INTEGER version
  }
  proposal_set_members {
    TEXT set_id PK
    TEXT proposal_id PK
    TEXT case_id
  }
  bulk_previews {
    TEXT id PK
    TEXT content_hash
    INTEGER used
  }
  case_images {
    TEXT id PK
    TEXT case_id
    TEXT proposal_id
  }
  lineage_edges {
    TEXT id PK
    TEXT parent_case_id
    TEXT child_case_id
    TEXT link_id
  }
  addons {
    TEXT id PK
    TEXT name
    TEXT version
  }
  addon_pins {
    TEXT id PK
    TEXT domain_id
    TEXT addon_name
  }
  governance_state {
    TEXT key PK
    TEXT value
  }
  case_board_messages {
    TEXT id PK
    TEXT case_id
    INTEGER seq
    TEXT kind
  }
  memories {
    TEXT id PK
    TEXT domain_id
    TEXT path
  }
  anti_precedents {
    TEXT id PK
    TEXT domain_id
    TEXT case_id
  }
  memory_embeddings {
    TEXT id PK
    TEXT domain_id
  }
  memory_recalls {
    TEXT id PK
    TEXT case_id
    TEXT memory_id
  }
  api_tokens {
    TEXT id PK
    TEXT actor_id
    TEXT token_hash
  }
  review_claims {
    TEXT case_id PK
    TEXT claimed_by
    TEXT claimed_until
  }
  oidc_states {
    TEXT id PK
    TEXT nonce
  }
  force_overrides {
    TEXT id PK
    TEXT status
  }
  business_value_runs {
    TEXT id PK
    TEXT dataset_id
    TEXT tenant_id
  }
  public_submissions {
    TEXT id PK
    TEXT benchmark
    TEXT status
    TEXT tenant_id
  }
  challenge_packs {
    TEXT id PK
    TEXT status
    TEXT tenant_id
  }
  done_evaluations {
    TEXT id PK
    TEXT subject_id
    TEXT status
    TEXT tenant_id
  }
  replication_gates {
    TEXT id PK
    TEXT subject_id
    TEXT status
    TEXT tenant_id
  }
  evaluator_locks {
    TEXT id PK
    TEXT run_id
    TEXT hash
    TEXT tenant_id
  }
  triage_runs {
    TEXT id PK
    TEXT domain_id
    TEXT status
    TEXT tenant_id
  }
  intake_records {
    TEXT id PK
    TEXT subject_id
    TEXT status
    TEXT tenant_id
  }
  tool_trust_records {
    TEXT id PK
    TEXT domain_id
    TEXT tool_name
    TEXT tier
    TEXT tenant_id
  }
  tool_tier_changes {
    TEXT id PK
    TEXT domain_id
    TEXT tool_name
    TEXT tenant_id
  }
  critic_reviews {
    TEXT id PK
    TEXT case_id
    TEXT decision
    TEXT tenant_id
  }
  wiki_sources {
    TEXT id PK
    TEXT content_hash
    TEXT tenant_id
  }
  wiki_pages {
    TEXT id PK
    TEXT path
    TEXT status
    TEXT tenant_id
  }
  wiki_lint_results {
    TEXT tenant_id PK
    TEXT id PK
    TEXT page_id
    TEXT status
  }
  connector_secrets {
    TEXT tenant_id PK
    TEXT kind PK
    TEXT name PK
    TEXT field PK
    TEXT ciphertext
    TEXT updated_at
  }
  lesson_usage {
    TEXT tenant_id PK
    TEXT lesson_id PK
    TEXT subject_kind PK
    TEXT subject_id PK
    TEXT case_id
  }
  outcome_audit {
    TEXT tenant_id PK
    INTEGER seq PK
    TEXT id
    TEXT domain_id
    TEXT hash
    TEXT prev_hash
  }
  discovery_memory {
    TEXT tenant_id PK
    TEXT id PK
    TEXT domain_id
    TEXT kind
    TEXT fingerprint
    TEXT scope
  }
  discovery_traces {
    TEXT tenant_id PK
    TEXT id PK
    TEXT domain_id
    TEXT investigation_id
  }

  proveit_runs {
    TEXT id PK
    TEXT kind
    TEXT domain_id
    TEXT status
  }
  sealed_holdout_access {
    TEXT id PK
    TEXT domain_id
    TEXT split_id
  }
  release_freezes {
    TEXT id PK
    TEXT release_id
    TEXT config_hash
  }

  budget ||--o{ reservations : holds
  proposal_sets ||--o{ proposal_set_members : contains
  work_queue ||--o| records : mirrors_work
  open_members }o--|| records : points_at_case
  decisions_by_proposal }o--|| records : points_at_decision
  lesson_usage }o--|| records : indexes_lesson_use
  outcome_audit }o--|| records : links_outcome_loop
```

```mermaid
erDiagram
  DOMAIN ||--o{ PERSON : registers
  DOMAIN ||--o{ CASE : admits
  DOMAIN ||--o{ CONFIGURATION : versions
  DOMAIN ||--o{ LESSON : owns
  DOMAIN ||--o{ GAP : diagnoses
  DOMAIN ||--o{ STANDING_PERMISSION : grants
  DOMAIN ||--|| BUDGET : limits
  CASE ||--o{ EVIDENCE : observes
  CASE ||--o{ SNAPSHOT : freezes
  CASE ||--o{ PROPOSAL : answers
  CASE ||--o{ ACTION : changes
  CASE ||--o{ WORK_ITEM : queues
  SNAPSHOT }o--o{ EVIDENCE : lists
  PROPOSAL }o--|| SNAPSHOT : names
  PROPOSAL }o--|| CONFIGURATION : pins
  PROPOSAL ||--o{ CHECK_RESULT : checked_by
  PROPOSAL ||--o| DECISION : decided_once
  FEEDBACK ||--o{ LESSON : originates
  LESSON }o--o{ CONFIGURATION : activated_in
  LESSON }o--o{ PROPOSAL : used_by
  LESSON }o--o{ ACTION : used_by
  ACTION ||--o| PREVIEW : shows
  ACTION ||--o| AUTHORIZATION : permits
  ACTION ||--o{ RECEIPT : records
  PREVIEW ||--o| AUTHORIZATION : hashes
  WORK_ITEM ||--o| CASE : advances
  EVENT }o--|| DOMAIN : logs
```

`CONFIGURATION` is immutable. Activating, pausing, or withdrawing a lesson writes a new configuration whose `parent_id` is the previous one and whose `active_lesson_ids` is the new set. `ActivateConfiguration` writes the lesson, configuration, and domain in one transaction.

## Strict boundaries

These stay atomic on SQLite and PostgreSQL:

1. Using an authorization (`UseAuthorization` marks it used in the same transaction that records the send intention).
2. Saving the intention to send (`action.state = sent` before `Target.Send`).
3. Activating a configuration (`ActivateConfiguration`).
4. One decision per proposal (`decisions_by_proposal`).
5. Reserving budget (`ReserveBudget` under `FOR UPDATE` on PostgreSQL). Settlement records actual token cost from the model response, and an authorized spending-limit update takes effect on the next reservation.

## State machines

### Lesson lifecycle

The transition table in `internal/learning/learning.go` is the source of truth. `CaptureLesson` starts at `captured`. `ConfirmUnderstanding` moves `captured` to `understood`. `ClassifyLesson` moves `understood` to `under_assessment`. `ActivateLesson` requires `under_assessment`, a fresh replay assessment, and a passing judge verdict unless `force` is set with an override reason, then sets `active`. `StartTrial` and `HoldLesson` leave `under_assessment`. `PauseLesson` moves `active` to `paused`. `WithdrawLesson` sets `closed` from the current lesson and writes a new configuration. There is no `draft` or `withdrawn` state.

```mermaid
stateDiagram-v2
  [*] --> captured: CaptureLesson
  captured --> understood: ConfirmUnderstanding
  captured --> closed: WithdrawLesson
  understood --> under_assessment: ClassifyLesson
  understood --> closed: WithdrawLesson
  under_assessment --> active: ActivateLesson
  under_assessment --> on_trial: StartTrial
  under_assessment --> held: HoldLesson
  under_assessment --> closed: WithdrawLesson
  on_trial --> under_assessment: return to assessment
  on_trial --> closed: WithdrawLesson
  held --> under_assessment: return to assessment
  held --> closed: WithdrawLesson
  active --> paused: PauseLesson
  active --> closed: WithdrawLesson
  paused --> active: resume allowed by table
  paused --> closed: WithdrawLesson
  closed --> [*]
```

`Learned` is true only while the lesson is `active`. On-trial lessons apply only to listed `trial_case_ids`. Pause and withdraw both publish a new configuration that omits the lesson.

### Durable outside-action lifecycle

`ActionState` values are `proposed`, `pending_second_approval`, `authorized`, `void`, `sent`, `confirmed`, `did_not_happen`, `unknown`, `shadowed`, and `undone`. After a confirmed delivery the engine can read target state back and record `matched`, `not_matched`, or `still_waiting`. Undo sets `undone` when the target supports reversal. Practice-mode Execute records `shadowed` and never sends. Receipts are `confirmed`, `did_not_happen`, or `unknown`. A practice-mode receipt is marked `shadow: true` and stores the exact payload.

```mermaid
stateDiagram-v2
  [*] --> proposed: Preview
  proposed --> authorized: Authorize
  proposed --> pending_second_approval: Authorize when two people are required
  pending_second_approval --> authorized: Cosign by a distinct actor
  pending_second_approval --> void: WithdrawAction or standing withdrawn
  proposed --> void: WithdrawAction or standing withdrawn
  authorized --> sent: Execute saves intention
  authorized --> shadowed: Execute in practice mode records payload and does not send
  authorized --> void: relied-on facts changed or withdraw
  sent --> confirmed: target applied
  sent --> did_not_happen: target refused
  sent --> unknown: lost reply or no proof
  sent --> unknown: Recover on restart
  unknown --> confirmed: Settle key memory or lookup
  unknown --> did_not_happen: Settle not found after longest delay
  unknown --> confirmed: Settle person
  unknown --> did_not_happen: Settle person
  unknown --> unknown: Settle still unproven
  confirmed --> undone: Undo when the target supports reversal
  confirmed --> [*]
  did_not_happen --> [*]
  shadowed --> [*]
  void --> [*]
  undone --> [*]
```

Settle has three resolution paths:

1. The target remembers the action key and a repeat send returns a proven outcome.
2. The target supports lookup. A found application confirms. `not found` counts as `did_not_happen` only after the target's longest possible delay.
3. Otherwise a person must supply the outcome.

`Recover` never resends. An action left in `sent` becomes `unknown` with proof `restart: left as being sent`. Withdrawal works until the moment of sending. After send, the engine offers undo only when the change is not irreversible.

### Case conditions

```mermaid
stateDiagram-v2
  [*] --> in_progress: Admit
  in_progress --> in_progress: custom exact check retry
  in_progress --> waiting_for_person: check failed or review routed to a person
  in_progress --> waiting_for_outside: model failed with attempts remaining or unknown receipt
  in_progress --> completed: Decide accept and done-criteria checks pass
  in_progress --> in_progress: done-criteria checks fail with attempts remaining
  in_progress --> incomplete: done-criteria checks fail at the attempt limit
  in_progress --> failed: attempt limit or model failed at max attempts
  in_progress --> cancelled: Cancel
  waiting_for_person --> in_progress: standing route after checks pass
  waiting_for_person --> completed: Decide accept and done-criteria checks pass
  waiting_for_outside --> in_progress: later observe or retry
  completed --> in_progress: Reopen
  completed --> [*]
  incomplete --> [*]
  failed --> [*]
  cancelled --> [*]
```

Open conditions are `in_progress`, `waiting_for_person`, and `waiting_for_outside`. Closing a case deletes its `open_members` rows. Reopen is allowed only from `completed`. A declared done-criteria contract is evaluated outside the agent loop before `completed`; failing checks retry within `max_attempts` or end the case as `incomplete`.

### Work queue

```mermaid
stateDiagram-v2
  [*] --> ready: Admit enqueues advance
  ready --> leased: ClaimWork writes fencing token and lease
  leased --> done: CompleteWork matching token
  leased --> ready: FailWork matching token with backoff
  leased --> ready: lease expired or RecoverLeases
  done --> [*]
```

A late worker whose fencing token does not match is rejected. Complete, fail, dead-letter, and renew update the row only when that token is still stored. Fail backoff is `1 << attempts` seconds, capped at 60. The serve pool uses concurrency 4 and a 30-second lease. Claim, lease, recover, and `AdvanceCase` run in `internal/runtime`. While `AdvanceCase` runs, the worker heartbeats `RenewLease` so a healthy long model call keeps the lease. If the worker dies, heartbeats stop, the lease expires, and another worker reclaims the job. Transient provider failures (HTTP 5xx, 429, timeouts, connection resets) retry with bounded exponential backoff; the engine then re-enqueues the case until the attempt limit, after which it waits for a person.

## Model routing and domain loading

```mermaid
flowchart LR
  Env["Environment"] --> Global["SelectFromEnv global provider"]
  Env --> RoleEnv["AGENT_FACTORY_WORKER STEWARD JUDGE overrides"]
  Global --> Bind["BindRoles"]
  RoleEnv --> Bind
  Bind --> WorkerRole["worker Propose"]
  Bind --> StewardRole["steward Interpret"]
  Bind --> JudgeRole["judge Assess"]
  WorkerRole --> Call["HTTP Complete"]
  StewardRole --> Call
  JudgeRole --> Call
  Call --> Tokens["max_tokens default 8192"]
  Call --> Effort["optional reasoning_effort"]
  Call --> Retry["retry 429 502 503 504 with backoff"]
  Call --> JSONFmt["response_format json_object"]
  JSONFmt --> Fallback["retry without response_format on reject"]
  Global --> Offline["offline when no provider is configured"]

  Folder["domain folder"] --> Manifest["domain.yaml or domain.json"]
  Folder --> Schema["schema.json"]
  Folder --> Policies["policies.yaml"]
  Folder --> Skill["SKILL.md"]
  Manifest --> Load["domains.Load"]
  Schema --> Load
  Policies --> Load
  Skill --> Load
  Load --> Validate["id goal case_definition allowed_answers positive h_max B T; mode investigation fills the case fields"]
  Validate --> Define["Factory.Define configuration version 1"]
  Define --> Pin["Propose pins one configuration"]
```

Global selection order when `AGENT_FACTORY_PROVIDER` is unset: `OPENAI_API_KEY`, then Anthropic, then Gemini or Google, then xAI, then `OPENAI_COMPATIBLE_BASE_URL`, else offline.

A role gets its own provider when any `AGENT_FACTORY_<ROLE>_*` variable is set. Unset roles use the global provider. `steward` also answers to `interpreter`, and `judge` also answers to `assessor` and `arbiter`.

Provider calls request structured output and retry without it when a gateway rejects the schema. Message history is rewritten so that every tool call has exactly one matching result. An answer that is still cut off after recovery is refused, never stored. Token usage is stored on `model_call` events and totaled by `/api/status`. Defaults for timeouts, retries, and token budgets are in [Configuration](configuration.md#request-options).

## Domains and MCP

A domain folder supplies goal, case definition, allowed answers and actions, authorities, risk, spending limit, `h_max`, expert time, sources, checks, optional `offline_rules`, optional MCP server declarations, JSON Schema, and `SKILL.md`. A pack may `extends` one or more bases; the loader merges them deterministically and stores provenance on the domain. The foundation contains no names from one field of work.

`internal/mcp` speaks JSON-RPC 2.0 over stdio or Streamable HTTP. Loading a domain connects its approved servers and offers their tools to the worker.

- **Tool loop.** The worker calls tools and reads results until it gives a final answer or reaches `max_tool_steps`, which defaults to 15. It may call only tools the operator marked `read_only`.
- **Context.** Large tool outputs are stored as artifacts and paged on demand. Long conversations are compacted without losing evidence ids or case constraints.
- **Recovery.** The loop detects repeated calls, repairs small argument errors, falls back to another model after a refusal, and wraps up near its limits.
- **Boundaries.** The HTTP API refuses a stdio `command` unless it is listed in `AGENT_FACTORY_MCP_COMMAND_ALLOWLIST`. Stdio children receive an OS environment allowlist plus declared `env` values, not the factory process environment. Changes to outside systems still go through preview, authorize, execute, and settle.

Domains without MCP servers use a single model call. Messages, tool traces, and token usage are stored on the case.

## Pattern discovery

Profiling and the exploration loop run in `internal/discovery`. An agent first looks around the data with its own queries and is told which parts it has not read. Then it turns what it suspects into tests, and the engine checks them. That takes up to 15 turns. Up to three more go to finding out why each confirmed problem happens. The checks a pack declares as `detectors` are not part of it: they run on their own as a baseline to compare the agents with. The engine stores the investigation, runs a swarm when asked, and supplies models and scan tools.

```mermaid
flowchart LR
  Records["Agent-visible records"] --> Tools["Pattern builtin tools"]
  Tools --> Anomaly["score_anomalies MSTL residual MAD"]
  Tools --> CP["detect_changepoints PELT BOCPD"]
  Tools --> Sub["score_subsequences Matrix Profile Sub-PCA"]
  Tools --> RCA["localize_multidim_rca"]
  Tools --> Causal["discover_causal_graph estimate_causal_effect"]
  Anomaly --> VUS["VUS-PR VUS-ROC"]
  CP --> Forecast["Shared with forecasting regime detection"]
```

### Discovery swarm

```mermaid
flowchart TB
  Start["POST /api/investigations swarm=true"] --> Snap["Freeze dataset snapshot and holdout"]
  Snap --> Ledger["Hypothesis ledger fingerprint"]
  Snap --> Parts["Partition by dimension time or hash"]
  Parts --> Rank["Rank by expected value per cost"]
  Rank --> Guard{"Hard budget guard"}
  Guard -->|cap reached| StopBudget["Stop budget_exhausted"]
  Guard -->|reserve ok| Preflight["Code Fixer pre-flight"]
  Preflight -->|execution_error| BoardErr["Blackboard execution_status error"]
  Preflight -->|ok| Search["Specialists search partition"]
  Search --> Tree["Shared hypothesis tree and board"]
  Tree --> Critic["Critic objects, joins, and adds ideas"]
  Critic --> Falsifier["Falsifier runs queries against each finding"]
  Falsifier -->|disproved| Gone["Falsified with its evidence"]
  Falsifier -->|survives| Arbiter{"Arbiter"}
  Arbiter -->|reject| Gone
  Arbiter -->|hold| Open["Reported as inconclusive"]
  Arbiter -->|promote| Stop{"converge max rounds budget cancel"}
  Gone --> Tree
  Stop -->|next round, closer or wider| Tree
  Stop -->|search ended| Trust["FDR holdout harm tolerance"]
  Trust -->|pass| Confirmed["Report confirmed pattern"]
  Trust -->|fail| NoPattern["no_pattern or unconfirmed"]
```

Round 1 specialists start independently. Later rounds read peer findings and search again on reopened partitions. Holdout records stay sealed until search ends. Execution errors stay off the refuted-hypothesis ledger. After each round the steward model criticizes the findings, the judge model tries to disprove them with queries of its own, and the arbiter model decides which ones go on to the last test and whether the next round looks closer or wider. That needs four different models. Without them the findings go through the statistical checks alone. Each specialist explores its partition with registered scan tools, including labeled forecasting and regime tools when the domain enables them, and with its own SQL or Starlark. Empty, nested, truncated, or summary-only answers go back to the specialist with the reason and record `discovery_plan_recovered`. Each finding keeps its source, its query, and the checks it passed. The false-discovery correction counts every comparison over all partitions and rounds. Swarm confirmation needs Benjamini-Yekutieli, e-BH, and the effect-size floor to agree. Statistics are measured on the records, never taken from the model's answer. A swarm run whose partitions all end in `execution_error` finishes as `failed` with `no_pattern: false`.

## Release evaluation

```mermaid
flowchart TB
  Catalog["Domain catalog"] --> Splits["Public train and development splits"]
  Catalog --> Sealed["Sealed holdout and fresh release test"]
  Splits --> Baselines["Classical SQL and single-LLM baselines"]
  Splits --> Factory["Agent Factory discovery path"]
  Factory --> Ledger["Hypothesis ledger"]
  Factory --> FDR["learning.AdjustPValues"]
  Factory --> Holdout["Holdout confirmation"]
  Baselines --> Lift["Lift latency and cost"]
  Factory --> Lift
  Sealed --> Freeze["Frozen config hash"]
  Freeze --> ReleaseHoldout["Release holdout gate"]
  Holdout --> FDRGate["Null-control FDR gate max 5 percent"]
  FDRGate --> Generality["Cross-field generality and pack guard"]
  ReleaseHoldout --> Generality
  Lift --> Business["Modeled retail business value"]
  Generality --> Curves["Learning-curve replay"]
  Business --> ScorecardPkg["internal/scorecard"]
  Curves --> ScorecardPkg
  ScorecardPkg --> Scorecard["Versioned Prove It scorecard"]
  Scorecard --> Release["Release publication"]
```

Baselines never read `labels/` or post-cutoff rows. Slice-search p-values test each slice against the rest rate with Fisher exact or a two-proportion test. Pull-request CI runs the offline smoke, regenerates the scorecard from recorded fixtures, and verifies it with `--commit` from a full clone. Sealed rows stay outside the public repository. The release workflow attaches the scorecard and CSVs and fails if publication checks fail.

### Learning-curve replay

```mermaid
flowchart LR
  Series["Chronological series"] --> Cutoff["Point-in-time cutoff"]
  Cutoff --> Learn["Learning copy"]
  Cutoff --> Frozen["Frozen copy"]
  Learn --> Outcomes["RecordOutcome"]
  Outcomes --> Assess["governed_assess"]
  Assess --> Monitor["Pattern monitor expiry"]
  Frozen --> Keep["Initial lessons only"]
  Learn --> Report["Monthly error and expiry metrics"]
  Frozen --> Report
```

### Business value and public submissions

```mermaid
flowchart TB
  Pred["Saved predictions"] --> Policy["Shared replenish and investigate policy"]
  Costs["Versioned cost assumptions"] --> Score["Business-value scorer"]
  Policy --> Score
  Labels["Grader-only labels"] --> Score
  Score --> Report["Modeled dollars hours net value sensitivity"]
  Public["TSB-AD M5-style tau-bench exporters"] --> Files["Local upload files"]
  Files --> Status["Record local submitted accepted or published"]
  Challenge["Declarative challenge pack"] --> Intake["Intake rejects secrets executables missing license"]
  Intake --> Isolated["Isolated evaluation no secrets"]
```

The scorer never writes labels into agent-visible files. Submission tooling never uploads to an external leaderboard.

## Web UI

`web/` is a React and TypeScript single-page app that uses only the HTTP API. `make build`, CI, and the release workflow compile it and copy the result into `internal/webui/dist` before `go build`. Git keeps a placeholder page so a Node-free `go build` still succeeds. Hashed bundles are not committed. `serve` refuses to start if the real UI was not built. The menu has Home, Needs you, Agents, Rules, and Advanced, which holds every other screen. Each role sees only the screens it can use. The app uses plain words for some technical names, which [Getting started](getting-started.md#names-in-the-app) lists. Multi-specialist cases have a case board that shows messages, the team, and a graph of findings, checks, and decisions.

## Invariants

- Evidence states stay distinct: `present`, `absent`, `unknown`, `failed`.
- Snapshots and configurations are immutable versions. A proposal names exactly one configuration.
- Five strict boundaries are atomic.
- PostgreSQL claims work with `FOR UPDATE SKIP LOCKED`. SQLite claims work under a write lock.
- An outside action with no proof is `Unknown`. Recovery never resends blindly.
- Feedback, lessons, and model output cannot widen authority.
- Explain reads the record. It never asks a model to invent a reason.
- The foundation contains no names from one field of work.
