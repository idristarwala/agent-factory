# Architecture

Agent Factory is one static Go binary. The same process serves the CLI, the HTTP API, a bounded worker pool, and an embedded React operator UI. Domains are declarative folders. Models propose. Ordinary code checks. People keep authority over real changes.

This document is derived from the Go and TypeScript sources on `main`. Diagrams use GitHub-flavored Mermaid. Every entity, state, and transition named here exists in the code. v1.3.0 Wave 4 publishes a reproducible Prove It scorecard from recorded results and blocks a release when that artifact is missing or inconsistent. The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory; those artifacts are superseded until v1.3.3 regeneration. The offline pipeline invokes `agent-factory eval`. Discovery confirmation uses pack-declared generic detectors and does not read oracle labels. v1.3.0 Wave 2 adds pack-declared pattern vocabularies, cross-field generality, a domain-pack guard, and chronological learning-curve replay against a frozen copy. v1.3.0 Wave 3 adds retail business-value scoring, local public-benchmark submission records, and adversarial challenge-pack intake. v1.3.0 Wave 1 adds Prove It baselines, sealed holdouts, and a release-blocking FDR gate. v1.2.0 Wave 5 adds finding submission, pattern review, confirmed-pattern monitoring, provider message normalization, and governance-mode deferrals. v1.2.0 Wave 4 adds the collaborative discovery swarm. v1.2.0 Wave 3 adds numeric forecast scoring, live outcome ingestion, point-in-time backtests, and relative numeric lesson adjustments. v1.4.0 adds worst-of-N replication before promotion and hash-locked evaluators. Schema version 19 stores `replication_gates` and `evaluator_locks`. v1.4.0 adds triage cascades and clarify-first intake. Schema version 20 stores `triage_runs` and `intake_records`. v1.4.0 adds trust-ladder tool permissions and a fresh-context critic. Schema version 21 stores `tool_trust_records`, `tool_tier_changes`, and `critic_reviews`. v1.4.0 adds wiki memory over immutable cited raw sources. Schema version 22 stores `wiki_sources`, `wiki_pages`, and `wiki_lint_results`. v1.4.0 renders findings, scorecards, and run reports from HTML templates.

Related reading: [DESIGN.md](../DESIGN.md), [DOMAIN_AUTHORING.md](DOMAIN_AUTHORING.md), [CUSTOMIZING.md](CUSTOMIZING.md), [PROPERTIES.md](PROPERTIES.md), [HANDOVER.md](HANDOVER.md).

## What the binary contains

| Layer | Package | Role |
| --- | --- | --- |
| Process entry | `cmd/agent-factory` | CLI commands, `serve`, version flags |
| Engine | `internal/engine` | Sixteen operations, authority, learning, actions, recovery |
| Learning rules | `internal/learning` | Lesson transition table, conflict settlement, paired assessment |
| Storage | `internal/store` | SQLite WAL by default; PostgreSQL when `DATABASE_URL` is a Postgres DSN |
| Providers | `internal/providers` | Offline, OpenAI, Anthropic, Gemini, xAI, OpenAI-compatible; per-role routing, strict `json_schema`, streaming, fallback chains, USD catalog |
| CodeMode | `internal/codemode` | In-process Starlark evaluator for batched read-only tools and `pipeline_links` transforms; rejects huge repeats/`range` bounds before execution and charges analytics rows as `n * 64` bytes |
| Domains | `internal/domains` | Load `domain.yaml` / JSON, `schema.json`, `policies.yaml`, `SKILL.md` |
| MCP | `internal/mcp` | JSON-RPC client over stdio or Streamable HTTP, including OAuth 2.1 PKCE and dynamic resources |
| Sources and targets | `internal/source`, `internal/target`, `pkg/source`, `pkg/target` | Evidence lookup and outside-action send/lookup |
| Predicate algebra | `internal/predicate` | Shared checks and lesson-scope expressions |
| Context provenance | `internal/llm` | Source and authority on every prompt segment |
| Public embedding | `pkg/factory` | Open a factory and register custom sources and action targets |
| Workers | `internal/worker` | Four goroutines by default; claim, advance, complete or fail |
| HTTP | `internal/api` | JSON API plus SPA fallback |
| UI | `web/` copied into `internal/webui/dist` | `go:embed` of the built operator UI |
| Reports | `internal/reports` | Embedded HTML templates for findings, scorecards, and run reports |
| Eval | `internal/eval` | Synthetic baselines A–F, the planted-lesson gate, and optional live comparison |
| Observability | `internal/obs` | slog, Prometheus `/metrics`, OpenTelemetry, and `/readyz` |
| OpenAPI and SDKs | `internal/openapi`, `sdk/go`, `sdk/ts`, `sdk/python` | Embedded OpenAPI 3.1 covering every registered route, plus typed HTTP clients |
| Supply chain | `internal/supply`, `internal/domaintest` | Signature checks and `agent-factory domain test` |
| Quickstart | `internal/quickstart`, `examples/` | Keyless demo; starter domains embedded for any working directory |

`engine.Open` binds the selected provider, then `providers.BindRoles` so `worker`, `steward`, and `judge` can each use a distinct model. `Factory.Recover` runs at open: actions left in `sent` become `unknown`, and expired work leases return to `ready`. Running workers heartbeat the lease so a long model call is not claimed twice.

## Diagram 1 — System architecture

```mermaid
flowchart TB
  subgraph process ["agent-factory process"]
    CLI["CLI commands"]
    HTTP["HTTP API internal/api"]
    UI["Embedded React SPA go:embed"]
    Engine["Engine 16 operations"]
    Pool["Worker pool 4 goroutines"]
    Roles["Role router worker steward judge"]
    Loader["Domain loader YAML JSON SKILL.md"]
    MCP["MCP client stdio or Streamable HTTP"]
    Sources["Registered sources"]
    Targets["Registered targets"]
  end

  Operator["Operator browser"] --> UI
  UI --> HTTP
  CLI --> Engine
  HTTP --> Engine
  Pool --> Engine
  Engine --> Roles
  Engine --> Loader
  Engine --> Sources
  Engine --> Targets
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

SQLite opens with `journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout=5000`, and `MaxOpenConns=1`. Transactions read and write through the same `sql.Tx` so standing-permission checks cannot deadlock the single SQLite connection. PostgreSQL uses a pool of 16 connections, serializable transactions, and up to eight retries on serialization failure. Job claiming on PostgreSQL appends `FOR UPDATE SKIP LOCKED`. SQLite claims under the store write lock. Hot-path lookups use indexes on `records` JSON fields, `work_queue` claim columns, and `events.kind`.

The HTTP server caps request bodies at 1 MiB. `serve` starts the worker pool, then listens. `--no-workers` or `AGENT_FACTORY_WORKERS=0` skips the pool. Live LLM workers receive applicable lessons as scoped prompt guidance and keep their own answers. The SPA is served from the embedded filesystem; unknown paths fall back to `index.html`.

## Sixteen operations

The engine exposes these operations. HTTP names match the CLI/API surface where a route exists.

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

Public routes: `GET /healthz`, `GET /readyz`, `GET /api/v1/openapi.json`, static UI assets, `POST /api/auth/login`, and webhook ingest at `POST /api/domains/{id}/triggers/webhook/{trigger_id}`. `GET /metrics` requires operator auth when credentials exist. Every other `/api` route requires a bearer token or session cookie. Read routes include `/api/status`, `/api/metrics`, `/api/cases`, `/api/cases/{id}`, `/api/cases/{id}/board`, `/api/cases/{id}/roster`, `/api/cases/{id}/trajectory`, `/api/proposals`, `/api/lessons`, `/api/actions`, `/api/conflicts`, `/api/domains`, `/api/shadow`, `/api/specialists`, `/api/pins`, `/api/proposal-sets`, `/api/approvals/groups`, `/api/drift`, `/api/gaps`, `/api/circuit-breakers`, `/api/notifications`, and `/api/auth/me`. Every `/api/...` route is also available under `/api/v1/`. `POST /api/cases` admits a case and may attach inline evidence in the same transaction. `POST /api/cases/{id}/turns` appends a user message and runs the MCP tool loop. The HTTP API refuses a stdio MCP `command` unless it is listed in `AGENT_FACTORY_MCP_COMMAND_ALLOWLIST`. Propose and turn loops call only operator-marked `read_only` tools. `serve --no-workers` or `AGENT_FACTORY_WORKERS=0` leaves advancement to the API. Grouped route tables live in [README.md](../README.md).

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

## Diagram 2 — Case execution request flow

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
  Engine->>Person: authority P1 to P13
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

Authority properties P1–P13 are the refusal rules exercised by `docs/PROPERTIES.md`. Decide refuses when checks have not run, the proposal is flagged, the snapshot is stale, or the actor lacks `decide`. Execute refuses a reused, void, or expired authorization, and voids the action when relied-on facts changed. Execute also refuses when the named action target is missing, and that refusal leaves the approval unused. Budget reservation is atomic: committed plus reserved never exceeds the domain spending limit.

Propose pins exactly one configuration. If the caller omits `configuration_id`, the domain's current configuration is used. The worker role answers. Offline domains may answer from `offline_rules` when the worker provider is offline. Active lessons and on-trial lessons scoped to the case can change the answer. Multi-field proposals keep each field's reason and cited evidence unless a verifier or lesson changes that field's value. Live providers keep `cannot_answer` when critical evidence is incomplete.

## Diagram 3a — Learning-curve replay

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

## Diagram 3 — Governed learning loop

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
  Engine->>Engine: score both runs against human-confirmed answers
  Engine->>Engine: paired AssessPairs at least 5 repeats
  Engine->>Judge: purpose assess
  Judge-->>Engine: notes
  Engine->>Store: evidence on the lesson

  Person->>Engine: preview-activation
  Engine->>Store: activation_preview changed decisions and harm

  Person->>Engine: activate consented_case_ids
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

`PrepareActivation` is a convenience: from `captured` it confirms the current statement and scope, then classifies. Assessment replays held-out cases through the configured worker with and without the candidate lesson, compares both answers with human-confirmed ground truth, and ignores caller-supplied scores. Replay includes recorded tool traces, images, and decision memory, stores field-level structural diffs, and reports progress while bounded workers run under reserved budget. Judgment lessons need paired runs, at least five repeats, a split-half noise floor, a log-space binomial gain beyond chance, and harm within the declared tolerance. 53 better / 47 worse is chance. Held-out assessment that evaluates enough cases outside the origin returns `passed_no_regressions` when the judge does not reject the lesson and harm is zero or within the bounded judgment policy. Policy lessons fail any out-of-scope regression and list in-scope flips for policy-owner sign-off. Discovery runs adjust p-values across the full hypothesis family. Multi-record patterns confirm only on a holdout partition disjoint from discovery, and slice claims report matched controls. Activation refuses without a fresh replay assessment, without an activation preview computed from that assessment, when harm exceeds `h_max`, when lesson or domain fingerprints are stale, or when the lesson conflicts with an active lesson. Plain-language opposites such as "always split" and "never split" conflict even without attached answer pairs. Every activation records `activated_by`. Override activation needs `force: true`, a non-empty `override_reason`, and owner or policy authority. Field, `field_equals`, and `condition` scopes match top-level case input and metadata, observation keys, dotted JSON paths, and nested JSON keys.

Conflict settlement order is higher authority, then more specific scope, then ask the people involved. Diagnose refuses a single failure. A gap names example cases and a suspected missing piece. After activation, rolling live harm above `h_max` pauses the lesson automatically.

## Storage model

Physical tables live in `internal/store/schema.go`. Logical entities are JSON documents in `records`, keyed by `(kind, id)`. Schema v14 stores indexed hot columns `domain_id`, `state`, `case_id`, `created_at`, and `tenant_id` beside the body, plus `scheduler_leases` for multi-node background jobs. Postgres keeps `records.body` as `JSONB` and hot `created_at` as `TIMESTAMPTZ`. Snapshots and configurations are immutable versions. A proposal names exactly one configuration.

### Physical tables

| Table | Key | Purpose |
| --- | --- | --- |
| `records` | `(kind, id)` | Current JSON body plus indexed `domain_id`, `state`, `case_id`, `created_at`, `tenant_id` |
| `events` | `seq` | Append-only history; bodies are redacted |
| `open_members` | `(domain_id, case_kind, member_id)` | Uniqueness of an open case membership |
| `decisions_by_proposal` | `proposal_id` | One decision per proposal |
| `budget` | `domain_id` | Spending limit, reserved, committed |
| `reservations` | `id` | Budget holds with status `reserved`, `settled`, or `released` |
| `idempotency` | `key` | Remembered results for repeated keys |
| `personal` | `id` | Personal payloads that can be deleted |
| `meta` | `key` | Store metadata such as `schema_version` |
| `work_queue` | `id` | Ready, leased, or done work with fencing tokens |
| `schema_migrations` | `version` | Applied schema versions |
| `credentials` | `actor_id` | Hashed API tokens for stored actors |
| `sessions` | `id` | Signed browser sessions |
| `model_usage` | `id` | Persisted prompt/completion tokens and computed cost per model call |
| `decision_pins` | `id` | Human-decision pins keyed by domain, subject, and field |
| `proposal_sets` | `id` | Coherent multi-item proposal sets and their atomic state |
| `proposal_set_members` | `(set_id, proposal_id)` | Membership of a proposal in exactly one set |
| `bulk_previews` | `id` | Per-change bulk review previews and content hashes |
| `eval_runs` | `id` | Persisted pre-launch labeled-case evaluation scorecards |
| `inbound_triggers` | `id` | Schedule and signed-webhook case starters |
| `trigger_runs` | `id` | Durable trigger fires keyed by idempotency |
| `case_images` | `id` | Validated image evidence references for a case or proposal |
| `lineage_edges` | `id` | Durable parent-to-child hops; unique `(parent_case_id, link_id)` |
| `addons` | `id` | Installed versioned add-on packages |
| `addon_pins` | `id` | Domain pins of `name@version` add-ons |
| `governance_state` | `key` | Persisted lesson families, final case ids, and assessment-use counts |
| `case_board_messages` | `id` | Append-only case board rows with monotonic `seq` per case |
| `memories` | `id` | Virtual `/memories` files with trust tier, quarantine, and utility counters |
| `anti_precedents` | `id` | Rejected proposed values and human correction rationales |
| `memory_embeddings` | `id` | Optional precedent vectors |
| `memory_recalls` | `id` | Recall-to-outcome attribution log |
| `api_tokens` | `id` | Named, scoped, hashed, expiring, revocable actor tokens |
| `review_claims` | `case_id` | Soft reviewer leases with `claimed_by` and `claimed_until` |
| `oidc_states` | `id` | One-time OIDC login state, nonce, and PKCE verifier |
| `force_overrides` | `id` | Two-person force-override quorum records |
| `durable_streams` | `id` | URL-addressable Durable Streams metadata and closure |
| `stream_messages` | `(stream_id, seq)` | Append-only stream payloads with lexicographic offsets |
| `stream_producers` | `(stream_id, producer_id)` | Idempotent producer epoch and sequence fencing |
| `deferred_tool_requests` | `id` | Paused tool calls waiting for a person, quorum, or webhook |
| `step_checkpoints` | `id` | Per-turn LLM and tool-step checkpoints for crash recovery |
| `encryption_keys` | `id` | Envelope key metadata for secret rotation |
| `archive_runs` | `id` | Retention archival destinations and row counts |
| `scheduler_leases` | `name` | Multi-node scheduler and retention leases with heartbeat and expiry |
| `proveit_runs` | `id` | Baseline, holdout, FDR, and release-gate reports |
| `sealed_holdout_access` | `id` | Append-only sealed-split access log |
| `release_freezes` | `id` | Frozen configuration hash for a release evaluation |
| `business_value_runs` | `id` | Tenant-scoped retail dollar and analyst-hour scoring reports |
| `public_submissions` | `id` | Local public-benchmark artifacts and recorded external status |
| `challenge_packs` | `id` | Adversarial domain-pack intake and isolated evaluation records |
| `done_evaluations` | `id` | Tenant-scoped done-criteria check results with expected and observed values |
| `replication_gates` | `id` | Worst-of-N replication results for pattern, lesson, and finding promotion |
| `evaluator_locks` | `id` | SHA-256 manifests of scoring rules and check files for a run |
| `triage_runs` | `id` | Tenant-scoped triage cascade reports, stage costs, and discarded-item audit samples |
| `intake_records` | `id` | Tenant-scoped clarify-first restatements, questions, answers, and confirmation |
| `tool_trust_records` | `id` | Per-agent, per-domain tool tier and track record |
| `tool_tier_changes` | `id` | Recorded promotions and demotions |
| `critic_reviews` | `id` | Fresh-context critic objections, sources, and verification |
| `wiki_sources` | `id` | Immutable content-hashed raw wiki sources |
| `wiki_pages` | `id` | Cited wiki summary pages over raw sources |
| `wiki_lint_results` | `id` | Citation lint findings for wiki pages |

### Logical `records.kind` values

`domain`, `person`, `case`, `evidence`, `snapshot`, `configuration`, `proposal`, `check`, `decision`, `feedback`, `question`, `lesson`, `conflict`, `activation_preview`, `gap`, `action`, `preview`, `authorization`, `receipt`, `permission`, `testset`, `work`, `work_result`, `shadow_record`, `specialist_trace`, `baseline_gate`, `proposal_set`, `swarm_state`, `drift_sample`, `drift_metric`, `circuit_breaker`, `owner_notification`, `check_draft`, `replay_progress`, `calibration_review`, `deferred_tool`.

Go structs for the core entities live in `internal/model/model.go`: `Domain`, `AnswerField`, `Person`, `Case`, `Evidence`, `ImageEvidence`, `Snapshot`, `Configuration`, `Proposal`, `FieldProposal`, `CheckResult`, `Decision`, `FieldDecision`, `Feedback`, `Lesson`, `Action`, `Preview`, `Authorization`, `Receipt`, `Gap`, `StandingPermission`, `WorkItem`, `Event`, `ChatMessage`, `ToolTrace`, `TurnRecord`, `TokenUsage`, `ShadowRecord`, `SpecialistTrace`, `BaselineGate`, `DecisionPin`, `ProposalSet`, `BulkPreview`, `PipelineLink`, `LineageEdge`, `AddonPackage`, `InstalledAddon`, `AddonPin`, `CaseBoardMessage`, `SwarmState`, `MemoryRecord`, `AntiPrecedent`, `MemoryRecall`, `MemoryEmbedding`, `APIToken`, `ReviewClaim`, `CalibrationReview`, `ForceOverride`, `DurableStream`, `StreamMessage`, `DeferredToolRequest`, `StepCheckpoint`.

## Diagram 4 — Storage entity-relationship diagram

Physical tables first, then the logical relationships stored as `records.kind` documents. `records.body` holds the JSON for each logical entity. There are no SQL foreign keys between logical kinds; the engine enforces the links.

```mermaid
erDiagram
  records {
    TEXT kind PK
    TEXT id PK
    TEXT body
    TEXT domain_id
    TEXT state
    TEXT case_id
    TEXT created_at
    TEXT tenant_id
  }
  events {
    INTEGER seq PK
    TEXT at
    TEXT kind
    TEXT body
  }
  open_members {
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
    TEXT id PK
    TEXT page_id
    TEXT status
    TEXT tenant_id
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
  ACTION ||--o| PREVIEW : shows
  ACTION ||--o| AUTHORIZATION : permits
  ACTION ||--o{ RECEIPT : records
  PREVIEW ||--o| AUTHORIZATION : hashes
  WORK_ITEM ||--o| CASE : advances
  EVENT }o--|| DOMAIN : logs
```

`CONFIGURATION` is immutable. Activating, pausing, or withdrawing a lesson writes a new configuration whose `parent_id` is the previous one and whose `active_lesson_ids` is the new set. `ActivateConfiguration` writes the lesson, configuration, and domain in one transaction.

## Five strict boundaries

These stay atomic on SQLite and PostgreSQL:

1. Using an authorization (`UseAuthorization` marks it used in the same transaction that records the send intention).
2. Saving the intention to send (`action.state = sent` before `Target.Send`).
3. Activating a configuration (`ActivateConfiguration`).
4. One decision per proposal (`decisions_by_proposal`).
5. Reserving budget (`ReserveBudget` under `FOR UPDATE` on PostgreSQL). Settlement records actual token cost from the model response, and an authorized spending-limit update takes effect on the next reservation.

## Diagram 5 — State machines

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

A late worker whose fencing token does not match is rejected. Fail backoff is `1 << attempts` seconds, capped at 60. The serve pool uses concurrency 4 and a 30-second lease. While `AdvanceCase` runs, the worker heartbeats `RenewLease` so a healthy long model call keeps the lease. If the worker dies, heartbeats stop, the lease expires, and another worker reclaims the job. Transient provider failures (HTTP 5xx, 429, timeouts, connection resets) retry with bounded exponential backoff; the engine then re-enqueues the case until the attempt limit, after which it waits for a person.

## Diagram 7 — Collaborative discovery swarm loop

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
  Search --> Board["Shared findings corroborate or challenge"]
  Board --> Follow["Lead follow-up next round"]
  Follow --> Critic{"Critic stall or near-duplicate?"}
  Critic -->|wake| Widen["Widen unexplored slices"]
  Critic -->|silent| Objective["Objective check vs holdout"]
  Widen --> Objective
  Objective --> Trust["FDR holdout harm tolerance"]
  Trust -->|pass| Confirmed["Report confirmed pattern"]
  Trust -->|fail| NoPattern["no_pattern or unconfirmed"]
  Follow --> Stop{"converge max rounds budget cancel"}
```

Round 1 specialists start independently. Later rounds read peer findings. Execution errors stay off the refuted-hypothesis ledger. The Arbiter resolves Critic versus lead disagreements.

## Diagram 8 — Retail scoring and public submission files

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

## Diagram 6 — Per-role model routing and domain loading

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
  Load --> Validate["id goal case_definition allowed_answers positive h_max B T"]
  Validate --> Define["Factory.Define configuration version 1"]
  Define --> Pin["Propose pins one configuration"]
```

Global selection order when `AGENT_FACTORY_PROVIDER` is unset: `OPENAI_API_KEY`, then Anthropic, then Gemini or Google, then xAI, then `OPENAI_COMPATIBLE_BASE_URL`, else offline.

A role override is created when any of `AGENT_FACTORY_<ROLE>_PROVIDER`, `_MODEL`, `_BASE_URL`, `_API_KEY`, `_MAX_TOKENS`, or `_REASONING_EFFORT` is set. Unset roles fall back to the global provider. `steward` also answers to `interpreter`. `judge` also answers to `assessor` and `arbiter`.

HTTP defaults: timeout 90s (`AGENT_FACTORY_HTTP_TIMEOUT`), read timeout 180s when the HTTP timeout is unset (`AGENT_FACTORY_HTTP_READ_TIMEOUT`), retries 6 (`AGENT_FACTORY_HTTP_RETRIES`), retry base 200ms (`AGENT_FACTORY_RETRY_BASE`) with jitter and a cap from `AGENT_FACTORY_RETRY_MAX` (default 60s). Transient body-read EOF and deadline errors are retried. Provider history is rewritten so every assistant tool call has exactly one matching tool result before the next assistant or user message. `Retry-After` is honored in delta-seconds and HTTP-date form. Exhausted provider 429s map to HTTP 429. Default `max_tokens` is 8192, or 16384 for reasoning models; truncated completions retry once with a doubled budget. OpenAI-compatible `usage` fields are stored on `model_call` events and totaled by `/api/status` and `/api/metrics`. Reasoning effort, when set, must be `low`, `medium`, `high`, `minimal`, `none`, or `xhigh`. OpenAI-style calls request `response_format: json_object` and retry once without it when the gateway rejects that field.

Example split: a fast OpenRouter worker such as `google/gemini-2.5-flash-lite`, with steward and judge on a stronger model such as `anthropic/claude-haiku-5.5`. See [CUSTOMIZING.md](CUSTOMIZING.md).

## Domains and MCP

A domain folder supplies goal, case definition, allowed answers and actions, authorities, risk, spending limit, `h_max`, expert time, sources, checks, optional `offline_rules`, optional MCP server declarations, JSON Schema, and `SKILL.md`. A pack may `extends` one or more bases; the loader merges them deterministically and stores provenance on the domain. The foundation contains no names from one field of work.

`internal/mcp` speaks JSON-RPC 2.0. Stdio uses MCP `2024-11-05` newline-delimited JSON objects, sends `notifications/initialized` after `initialize`, answers server `ping` requests, and drains stderr. Streamable HTTP accepts JSON or `text/event-stream`, keeps `Mcp-Session-Id`, reads SSE events until the matching JSON-RPC response arrives, and sends `HTTP DELETE` with that session id on close. Domain files may declare `mcp` servers with `transport`, `command`, or `url`. The local operator loads those files from disk. The HTTP API refuses a stdio MCP `command` unless it is listed in `AGENT_FACTORY_MCP_COMMAND_ALLOWLIST`. Loading a domain connects approved servers, lists tools, and converts `inputSchema` into OpenAI-compatible `tools`. When tools are present, the worker runs an iterative loop: assistant `tool_calls`, MCP `tools/call`, tool observation, until a final assistant message or `max_tool_steps` (default 15). Domains may declare composable capabilities with lazy loading and tool withdrawal. The loop spills oversized tool outputs to artifacts, compact context in lossless tiers, re-injects compaction-survival state, and applies loop detection, argument repair, refusal fallback, and wrap-up near limits. During that loop the worker may call only tools the operator marked `read_only: true`. Conversation messages and tool traces persist on the case. Token usage accumulates across every LLM call in the loop. Domains without MCP servers keep the single-turn Propose path. Outside actions against a registered target still go through Preview, Authorize, Execute, and Settle.

## Diagram 7 — Prove It release evaluation

```mermaid
flowchart TB
  Catalog["Domain catalog phases 1-13"] --> Splits["Public train and development splits"]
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
  Business --> Scorecard["Versioned Prove It scorecard"]
  Curves --> Scorecard
  Scorecard --> Release["Release publication"]
```

Baselines never read `labels/` or post-cutoff rows. Slice-search p-values test each slice against the rest rate with Fisher exact or a two-proportion test. Pull-request CI runs the offline smoke, regenerates the scorecard from recorded fixtures, and verifies it with `--commit` from a full clone. Sealed rows stay outside the public repository. The release workflow attaches the scorecard and CSVs and fails if publication checks fail.

## Operator UI

`web/` is a React 18 + TypeScript SPA. It signs in with an API token or OIDC SSO, lists proposals, cases, lessons, and actions, posts lesson activate/pause/withdraw, and renders `Explain` output including the four evidence statuses. Admin tabs cover named actors and tokens, sessions, quorum cosign, standing permissions, check drafts, memory hygiene, and OIDC configuration. Review cards show validated image evidence with a lightbox, and cases show the end-to-end lineage chain. The Add-ons panel lists installed packages, review state, checks, tools, and pinned domains. The Domains panel shows inheritance lineage and prompt provenance for packs that use `extends`. Multi-specialist case detail shows the Swarm / Case Board view with Board, Roster, and Graph tabs. `make web` builds the UI and copies assets into `internal/webui/dist`. `serve` refuses to start when the embed is still the placeholder.

## Invariants

- Evidence states stay distinct: `present`, `absent`, `unknown`, `failed`.
- Snapshots and configurations are immutable versions. A proposal names exactly one configuration.
- Five strict boundaries are atomic.
- PostgreSQL claims work with `FOR UPDATE SKIP LOCKED`. SQLite claims work under a write lock.
- An outside action with no proof is `Unknown`. Recovery never resends blindly.
- Feedback, lessons, and model output cannot widen authority.
- Explain reads the record. It never asks a model to invent a reason.
- The foundation contains no names from one field of work.

## HTTP and process map

```text
agent-factory version
agent-factory quickstart [--serve] [--addr]
agent-factory serve [--addr]
agent-factory status
agent-factory explain <id>
agent-factory lessons
agent-factory load-domain <dir>
agent-factory evaluate [--live]
```

Default listen address is `127.0.0.1:8765`. Default SQLite path is `.agent-factory/factory.db`, overridden by `AGENT_FACTORY_DB` or `DATABASE_URL`.
