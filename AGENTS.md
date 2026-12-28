# Agent Factory

Canonical instructions for humans and coding agents. Other instruction files point here. v1.1.0 Wave 4 adds the enterprise admin UI for identity, quorum, standing permissions, check drafts, memory hygiene, and OIDC SSO, plus a complete OpenAPI 3.1 route catalog and typed Go/TypeScript/Python SDKs. v1.1.0 Wave 2 adds multi-node scheduler leases, Postgres LISTEN/NOTIFY, versioned `db migrate|status|rollback`, context-threaded tenant scope, and blocking Windows CI. v1.0.1 Wave A hardens Postgres atomicity, Durable Stream redaction, KMS DEK caching, tenant isolation, retention/backup, and metrics auth. v1.0.1 Wave B hardens the engine: Starlark CodeMode, predicate overlap, swarm verification order, memory hygiene, and residual learning, compaction, review, and authorization fixes. v1.0.1 Wave C hardens source env expansion, provider schemas/streaming, supply-chain digests, restart rehydration, and egress. v1.0.1 Wave D hardens token scopes, OIDC, path confinement, rate limits, SDKs, and the operator UI.

## What this repository is

Agent Factory learns from plain-language corrections while people keep control of real changes. The core is a Go binary. Domains are declarative folders. The operator UI is TypeScript embedded in the binary.

Architecture diagrams, request flows, the storage ER model, and state machines are in `docs/ARCHITECTURE.md`. Builder decisions are in `DESIGN.md`.

## Repo map

- `cmd/agent-factory` — CLI and process entry
- `internal/engine` — 16 operations, authority, learning, actions, capability bundles, compaction, loop self-healing, live drift monitoring, gap mining, deferred tool calls, step checkpoints, cold verifier, and sandboxed CodeMode
- `internal/codemode` — in-process Starlark CodeMode evaluator with gas, allocation, and timeout caps
- `internal/streams` — Durable Streams backend (local SQLite/PostgreSQL by default, optional HTTP adapter)
- `internal/store` — SQLite WAL and PostgreSQL
- `internal/providers` — OpenAI, Anthropic, Gemini, xAI, OpenAI-compatible, offline; strict `json_schema`, token streaming, fallback chains, and the USD pricing catalog
- `internal/domains` — YAML/JSON + `SKILL.md` loader
- `internal/mcp` — stdio and Streamable HTTP MCP client (`2024-11-05` newline-delimited JSON-RPC on stdio) with resources, prompts, list_changed refresh, crash restart, Bearer headers, and OAuth 2.1; domain `mcp` servers are connected on load and used by the worker tool loop
- `internal/source`, `internal/predicate`, `internal/llm` — declarative evidence connectors, shared predicate algebra, and source/authority provenance
- `internal/eval` — baselines A–F, planted-lesson gate, synthetic generator
- `internal/obs`, `internal/openapi`, `internal/supply`, `internal/domaintest` — slog/metrics/traces, embedded OpenAPI, signature verification, and domain-pack CI tests
- `web/` — React operator UI
- `pkg/target`, `pkg/source`, `pkg/factory` — public action-target and evidence-source APIs for custom binaries
- `sdk/go`, `sdk/ts`, `sdk/python` — typed HTTP clients
- `examples/` — starter domains
- `docs/` — architecture, domain authoring, customizing, releasing, handover

## Setup

```bash
go version
node --version
```

Need Go 1.26+ and Node 22+. PostgreSQL is optional. Set `DATABASE_URL` for Postgres.

## Exact commands

```bash
make build
make test
make check-docs
cd web && npm ci && npm run typecheck && npm run build
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
gofmt -l .
go vet ./...
go test -race ./...
./agent-factory version
./agent-factory quickstart
./agent-factory serve --addr 127.0.0.1:8765
./agent-factory serve --addr 127.0.0.1:8765 --no-workers
./agent-factory serve --targets-config .agent-factory/targets.yaml
./agent-factory serve --http-target warehouse=http://127.0.0.1:9090/apply
./agent-factory answer-question <id> --choice 0
./agent-factory decide --proposal <id> --verdict accept
./agent-factory set-mode --domain <id> --mode practice
./agent-factory shadow-summary --domain <id>
./agent-factory baseline-gate --domain <id>
./agent-factory promote-specialists --domain <id>
./agent-factory addon install --path examples/addons/price-checks
./agent-factory addon list
./agent-factory addon inspect --name price-checks --version 1.0.0
./agent-factory addon pin --domain <id> --name price-checks --version 1.0.0
./agent-factory addon remove --name price-checks --version 1.0.0
./agent-factory diagnose --domain <id> --window 24h
./agent-factory drift --domain <id>
./agent-factory db backup --out .agent-factory/backup.db
./agent-factory db retain
./agent-factory db rotate-keys
./agent-factory db migrate
./agent-factory db status
./agent-factory db rollback
./agent-factory issue-token --actor owner-1
./agent-factory evaluate
./agent-factory evaluate --live
./agent-factory eval --domain <id> --cases <file.jsonl>
./agent-factory load-domain examples/product-grouping
./agent-factory domain resolve examples/product-grouping --json
./agent-factory domain test examples/product-grouping
./agent-factory --help
python3 scripts/check_agent_docs.py
make check
```

## Providers

With no provider environment set, the offline provider is used. OpenAI-compatible gateways such as OpenRouter use `OPENAI_COMPATIBLE_BASE_URL`, `OPENAI_COMPATIBLE_API_KEY`, and `OPENAI_COMPATIBLE_MODEL`. Cap output with `AGENT_FACTORY_MAX_TOKENS` (default 8192, or 16384 for reasoning models / when reasoning effort is set) or a provider-specific override. A domain may also set `max_tokens`. On `finish_reason=length` or truncated JSON, Propose retries once with a doubled completion budget (capped at 16384, or 32768 when reasoning tokens are observed) if the case still has budget. Optional `AGENT_FACTORY_REASONING_EFFORT` is omitted when unset. HTTP timeout defaults to 90s via `AGENT_FACTORY_HTTP_TIMEOUT`. Provider HTTP 429/503 retries honor `Retry-After` (delta-seconds and HTTP-date) with capped jittered backoff. Exhausted provider rate limits map to HTTP 429. Invalid evidence citations trigger one repair retry that lists the missing and valid evidence IDs.

Per-role routing: `AGENT_FACTORY_WORKER_MODEL`, `AGENT_FACTORY_STEWARD_MODEL`, `AGENT_FACTORY_JUDGE_MODEL`, plus optional `AGENT_FACTORY_<ROLE>_PROVIDER`, `_BASE_URL`, `_API_KEY`, `_MAX_TOKENS`, and `_REASONING_EFFORT`. Unset roles fall back to the global provider. Optional refusal fallback uses `AGENT_FACTORY_FALLBACK_PROVIDER`, `AGENT_FACTORY_FALLBACK_MODEL`, `AGENT_FACTORY_FALLBACK_BASE_URL`, and `AGENT_FACTORY_FALLBACK_API_KEY`.

Propose compiles `allowed_answers` / `answer_fields` into a strict provider-native `json_schema` (`strict: true`). Schemas always permit `cannot_answer` through `answer_kind` and a nullable `answer`. Multi-field `fields[].value` uses a typed `anyOf` union. OpenAI-style calls send `response_format.json_schema`; Anthropic sends `output_config`; Gemini sends a sanitized `responseSchema` (no `additionalProperties`, no type unions, no untyped objects). If a gateway rejects the schema, OpenAI retries with `json_object` and then without `response_format`; Gemini and Anthropic retry without the native schema. `POST /api/cases/{id}/turns?stream=1` or `Accept: text/event-stream` returns SSE token events and also appends token deltas to `/api/v1/streams/cases/{id}`. Streamed tool-call deltas are assembled, OpenAI streams request `stream_options.include_usage`, and Anthropic usage is merged without zeroing prompt tokens. Role prompts in `prompts/<role>.md` are appended for worker, steward, judge, verifier, and arbiter. `fallback_chain` and `AGENT_FACTORY_FALLBACK_CHAIN` try the next gateway on outage, timeout, 429, or 5xx. HTTP-loaded domains cannot set `fallback_chain[].base_url`, and a custom `base_url` never receives default process API keys. Token cost uses `Domain.UnitCosts` when set, otherwise the built-in USD catalog.

The documented web command used by CI and the drift check is:

```bash
npm ci && npm run typecheck && npm run build
```

`make build` runs that web build, copies `web/dist` into `internal/webui/dist`, and compiles `./cmd/agent-factory`. `make test` runs `go test -race ./...`. `make check-docs` runs `python3 scripts/check_agent_docs.py`.

## HTTP surface agents should know

- Callers authenticate with `Authorization: Bearer <token>` or an `HttpOnly` `SameSite=Strict` session cookie from `POST /api/auth/login`. `GET /api/auth/me` returns the principal. `POST /api/auth/logout` ends the session. Unauthenticated data routes return `401`. Untrusted cross-origin requests return `403`. The acting principal comes from the credential; a claimed `actor_id` is ignored. Optional OIDC/SSO uses `GET /api/auth/oidc` for public non-secret configuration, `GET /api/auth/oidc/login`, and `GET /api/auth/oidc/callback`. The operator UI exposes Identity, Quorum, Standing, Check drafts, Memory, and SSO tabs plus a Sign in with SSO button. OIDC requires `AGENT_FACTORY_OIDC_AUTHORITY_MAP`, binds `state` to an HttpOnly cookie, preserves manually granted roles, and redirects the callback to `/`. Token scopes are enforced centrally in `s.protect`. A scoped token cannot mint a wider token. `POST /api/auth/login` accepts named tokens from `POST /api/tokens`.
- On first `serve`, the process issues an owner token unless `AGENT_FACTORY_BOOTSTRAP_TOKEN` is set. `issue-token` rotates a stored actor token. Tokens are stored hashed. `/api/v1/actors`, `/api/v1/tokens`, and `/api/v1/sessions` manage named actors, multiple scoped expiring revocable tokens, and sessions.
- `POST /api/domains/load` loads a folder path or an inline domain definition. HTTP `path` and eval `cases_path` values must stay inside `AGENT_FACTORY_ALLOWED_ROOT`; when that root is unset, HTTP callers must send inline payloads. HTTP domain loads pass that root into `extends` resolution so a child cannot walk above the allowed root. Reloading a domain preserves active lessons in the new configuration so displayed lesson state matches runtime use. The HTTP API refuses any stdio MCP `command`; only the local operator may start stdio tool servers. Domain folders may declare `extends` as a local relative path or an ordered list of bases. The loader merges base → child, detects cycles, caps depth at 8, and records provenance on the domain. Remote `git+https://` bases stay pinned in `extends.lock.json`; unpinned HTTP fetches are refused. Outbound add-on, MCP HTTP, git, and image-snapshot calls use an SSRF-safe client; private hosts need `AGENT_FACTORY_EGRESS_ALLOWLIST`.
- During Propose and multi-turn tool loops, workers may call only tools the operator marked `read_only: true`. Unmarked tools are mutating and blocked.
- `POST /api/admit` and `POST /api/cases` open a case. Both accept inline `evidence` or `observations` so the snapshot is stored before any worker can claim the case. Optional `input` and `metadata` objects are stored on the case for scoped lesson matching. Optional `images` attachments accept safe `https://` URLs or `data:image/(png|jpeg|webp|gif);base64,...` payloads. `file://`, `javascript:`, SVG, private hosts, and oversized data URLs are refused. `auto_advance: false` skips the background queue.
- `GET /api/cases`, `/api/proposals`, `/api/lessons`, `/api/actions`, `/api/conflicts`, and `/api/questions` return the full list by default. Pass `limit`, `offset`, or `cursor` to receive `{items, next_cursor, limit, offset, total}`. Optional `status`, `domain_id`, `condition`, and `state` filters are applied in SQL. `GET /api/proposals?status=pending` returns proposals that still need a decision.
- `GET /api/cases/{id}` returns the case record, including conversation `messages`, `turns`, and `tool_traces` when a tool loop has run.
- `POST /api/cases/{id}/turns` accepts `{"message":"..."}` or `{"content":"..."}`, appends the user turn, runs the MCP tool loop with active lessons and policies, and returns the assistant reply, tool calls, cumulative token usage, and case status. Pass `?stream=1` or `Accept: text/event-stream` to receive SSE `token` events, then a final `done` payload.
- `POST /api/observe` accepts registered source names or inline evidence. Status is `present`, `absent`, `unknown`, or `failed`. Domain `sources:` may bind a fact to a read-only MCP tool, an MCP resource URI, an MCP prompt, an HTTPS REST/GraphQL endpoint, or a parameterized read-only SQL query. Mapping is deterministic: `200`/row → `present`, `404`/no-row → `absent`, timeout/`5xx`/schema mismatch → `failed`, unconfigured or skipped → `unknown`. HTTP domain loads refuse SQL sources and stdio MCP source commands. Source header `${}` expansion runs only on static config and only for `AGENT_FACTORY_SOURCE_SECRET_*` / `AGENT_FACTORY_SOURCE_DSN_*`; `Render` output is never expanded. URL templates escape rendered values. GraphQL `query` strings cannot contain `{{...}}`. SQL `dsn_env` must use `AGENT_FACTORY_SOURCE_DSN_*` (never `DATABASE_URL` or `AGENT_FACTORY_DB`), queries run in a read-only transaction with a timeout, and multi-row results return up to 100 rows. Custom binaries call `pkg/factory.RegisterSource`. Streamable HTTP MCP servers accept Bearer/`token_env` headers and OAuth 2.1. The MCP client handles `resources/list`, `resources/read`, `prompts/get`, `notifications/tools/list_changed`, and crashed stdio restart.
- Lesson lifecycle: `/api/lessons/confirm-understanding`, `/classify`, `/prepare-activation`, `/assess`, `/preview-activation`, `/activate`, `/pause`, `/withdraw`. `POST /api/lessons/assess` accepts optional `held_out_case_ids` and `include_proposed`. Assess and preview-activation reject caller-supplied scores or figures; the system replays held-out cases with and without the candidate lesson and scores both runs against human-confirmed answers, excluding the origin case. Judgment replay computes a split-half noise floor, field-level structural diffs, and includes recorded tool traces, images, and decision memory under budget-reserved bounded worker concurrency. `GET /api/lessons/replay-progress?lesson_id=` reports that run. Policy replay fails any out-of-scope regression and lists in-scope intentional flips for policy-owner sign-off. Activation requires a fresh replay assessment whose lesson and domain fingerprints still match. Held-out assessment that evaluates enough cases with 0 regressions returns `passed_no_regressions`. Activation returns HTTP 409 when assessment is missing, stale, `inconclusive`/`failed`, or the judge verdict is `reject`/`needs_revision`/`undetermined`, unless `force: true` with a non-empty `override_reason` from an owner or policy actor. Every activation records `activated_by` from the authenticated actor.
- Live drift: after activation, ordinary code attributes rejections, field corrections, shadow mismatches, and delivery undos to the lessons and standing permissions that fired. `GET /api/drift` and `GET /api/circuit-breakers` expose rolling harm. When rolling harm exceeds `h_max` past five samples, the lesson is paused into a new configuration, in-flight proposals and unsent actions are flagged, and an owner notification is stored. CLI: `agent-factory drift --domain <id>`.
- Diagnose: `MineGaps(domainID, window)` clusters repeated rejects, field corrections, `retry`/`block` check failures, unknown/failed evidence, and shadow disagreements. On-demand: `POST /api/domains/{id}/diagnose` or `POST /api/v1/domains/{id}/diagnose`, and `agent-factory diagnose --domain <id> --window 24h`. The scheduler also mines every domain. `POST /api/gaps/{id}/draft` lets the steward draft a captured lesson or a declarative check; confirmation and replay assessment still apply.
- `GET /api/questions` lists clarification questions. `POST /api/questions/{id}/answer` resolves an `asked` clarification and resumes lesson capture. `POST /api/conflicts/{id}/settle` records the winning lesson.
- `POST /api/feedback` accepts `domain_id` when `case_id` is omitted. An authorized `correction` is recorded as the accepted answer; `POST /api/corrections` is the dedicated correction route. Callers without `decide` authority cannot apply a correction.
- `POST /api/decide` accepts the verdicts `accept` and `reject`. Multi-field proposals may also send `field_decisions` with per-field `accepted`, `corrected`, or `rejected` verdicts, corrected values, and rationales. The authenticated actor is stored as the reviewer. Optional `pin: true` keeps the human-chosen value pinned for each case member and field until a person releases it.
- Human review operations: `GET /api/review/queue` filters by authority and skill and sorts by risk, doubt, and age. `POST /api/cases/{id}/claim`, `/claim/renew`, and `/claim/release` manage reviewer leases (`claimed_by`, `claimed_until`). Active review time is tracked against `expert_time_limit`. Per-risk SLA timers escalate `clerk -> expert -> owner`. Consequential cases emit webhook, Slack, or email notifications when they hit `waiting_for_person`. `review_ops.calibration_rate` routes a sample to two independent reviewers; `GET /api/review/calibration` reports raw agreement, Cohen's kappa, and ambiguous cases.
- Pins: `GET/POST /api/pins`, `GET/POST /api/domains/{id}/pins`, `DELETE /api/pins/{id}`, and `POST /api/pins/{id}/release`. Later automated proposals or delivery cannot overwrite a pinned value. The same routes are available under `/api/v1/`.
- Bulk review: `GET /api/approvals/groups`, `POST /api/approvals/bulk-preview`, and `POST /api/approvals/bulk-decide`. A bulk decision must cite a fresh per-change preview hash and the expected version of every previewed proposal.
- Proposal sets: `GET/POST /api/proposal-sets`, `GET /api/proposal-sets/{id}`, and `POST /api/proposal-sets/{id}/decide` with `accept`, `reject`, or `hold`. A set is settled atomically; a pin conflict or failed check holds the whole set.
- Delivery readback: `POST /api/deliveries/{id}/verify` records `matched`, `not_matched`, or `still_waiting`. `POST /api/deliveries/{id}/undo` reverses a confirmed change when the target supports undo; unsupported targets refuse with a clear explanation. Double undo returns 409.
- Pre-launch eval: `agent-factory eval --domain <id> --cases <file>` and `POST /api/domains/{id}/evaluate` score labeled past cases in an ephemeral scratch database cloned from the current domain, configuration, and active lessons, then persist only the `EvalRun` scorecard. Scorecards include exact-match, field-level accuracy, intervention precision/recall, false-positive rate, check pass rate, per-case diffs, and latency/cost.
- Decision memory: `decision_memory.enabled` defaults off. `POST /api/domains/{id}/decision-memory` toggles retrieval of similar settled cases. Retrieval uses per-domain `field_weights`, `min_similarity`, optional embeddings with configuration-version decay, and anti-precedents from rejected or corrected values. Enabled proposals record `cited_case_ids` and `memory_citations`. The built-in `case_citations` check verifies those ids. Disabled domains skip retrieval and record empty citations.
- Virtual memory: `memory.enabled` or decision memory exposes a Claude-compatible `memory` tool and `memory_search`. Anthropic calls advertise `{"type":"memory_20250818","name":"memory"}`. Other providers get the same tool with a flat JSON schema (`view`, `create`, `str_replace`, `insert`, `delete`, `rename`) scoped to `/memories`. Paths are SQLite/PostgreSQL-backed. `/memories/lessons` and `/memories/precedents` are read-only; writes belong under `/memories/proposals` and start quarantined. `memory.governance_mode` is `autonomous`, `hybrid` (default), or `human_governed`. Read-only MCP resources use `memory://lessons/{domain}`, `memory://precedents/{domain}/{case_id}`, and `memory://cases/{case_id}` via `POST /api/mcp` `resources/list` and `resources/read`.
- Memory hygiene: candidates carry `trust_tier`, `source_case_id`, `evidence_hash`, `created_by`, and `created_at`. Prompt-injection and authority-amplification text is refused. The Steward curator replays held-out cases, promotes non-negative lift within rate and blast-radius caps, attributes recall outcomes, quarantines harmful memories (`MemoryQuarantined`), and archives entries that miss TTL or budget limits.
- Triggers: domains may declare schedule or webhook `triggers`. `POST /api/domains/{id}/triggers` manages them. `POST /api/domains/{id}/triggers/webhook/{trigger_id}` verifies HMAC-SHA256 (`X-AgentFactory-Signature`) bound to `X-AgentFactory-Timestamp` unless the trigger sets `raw_hmac_compat: true`. Repeated `Idempotency-Key` values return the existing case.
- Domains may declare `answer_fields` for structured multi-field answers and custom exact `checks` with `id`, `assert`, `when`, `action` (`block` or `retry`), and `message`. Single-choice `allowed_answers` domains stay compatible. Checks and lesson scopes share one predicate algebra with `all`/`any`/`not`, `every`/`some`/`count`/`distinct`, numeric and date tolerances, and strict `evidence.*` / `input.*` / `proposal.*` namespaces. Existing check and scope YAML stays valid.
- Every prompt, message, and tool-result segment carries `Source` and `Authority` (`operator` | `user` | `none`). Authority below `operator` cannot enter system instructions. HTTP-loaded skills cap at `user`. External evidence and MCP tool results have authority `none` and taint the run. Tainted runs block write tools; `taint_policy.require_approval` forces person review. Case records and events persist the provenance graph.
- Outside actions: `/api/preview`, `/api/authorize`, `/api/execute`, `/api/settle`. Configure HTTP, webhook, or MCP action targets with `--targets-config`, `--http-target`, `AGENT_FACTORY_TARGETS_CONFIG`, or `pkg/factory.RegisterTarget`. HTTP targets may set `hmac_secret` or `hmac_secret_env`; Send and Undo then attach HMAC-SHA256 signatures, `X-AgentFactory-Timestamp`, and `Idempotency-Key`, and retry `429/502/503/504` before marking `LostReply`. Evidence sources register with `pkg/factory.RegisterSource`. A missing target at execute time refuses without consuming the approval. Preview, authorization, and execution require a current accepted decision whose answer matches the proposed action. `POST /api/authorize` accepts `standing_permission_id` and `expires_hours`. When `high_risk_requires_two_people` is set, the first authorize stays `pending_second_approval` until a distinct actor and session call `POST /api/authorizations/{id}/cosign`. Force overrides on those domains also wait for `POST /api/overrides/{id}/cosign`. `/api/v1/standing-permissions` grants, withdraws, extends, and reports earned-autonomy error budgets. `POST /api/settle` accepts `outcome` (`confirmed` or `did_not_happen`) and requires authenticated `act` or `decide` authority. Wrong methods return `405`.
- Domain execution mode defaults to `live`. `practice` or `shadow` runs the same proposal, read-only tool, exact-check, and approval pipeline, then records `shadow_records` and a receipt marked `shadow: true` with the exact payload that would have been sent. Execute never calls the target in practice mode. Toggle with `POST /api/domains/{id}/mode`, `agent-factory set-mode`, or the Practice UI. Compare recorded shadow proposals with real outcomes through `POST /api/shadow/outcomes` and `GET /api/shadow/summary`.
- Specialist teams are declared with `team_mode`, `specialists`, and `specialist_policy` (`max_specialists`, `max_total_tokens`, `max_cost_usd`, `max_turns_per_specialist`, `max_wall_time_seconds`). Runtime spawning uses only operator-marked `read_only` tools. Hitting a cap records `budget_exhausted` and degrades without overrunning. `POST /api/specialists/baseline` replays recorded cases against the single-agent baseline. Promotion needs a passing gate or an owner `force` override with `override_reason`.
- Swarm coordination (v0.11.0 Wave A): each case has an append-only `case_board_messages` board with monotonic `seq`, `@mentions`, evidence refs, and kinds `finding`, `challenge`, `revision`, `steer`, `verdict`, `handoff`. Idle specialists park at zero token cost and wake only when `@mentioned` or handed off. Caps: `swarm_policy.max_board_rounds` and `swarm_policy.max_case_tokens`. HTTP: `GET/POST /api/cases/{id}/board`, `GET /api/cases/{id}/board/stream`, `GET /api/cases/{id}/roster`, `GET /api/cases/{id}/trajectory`. POST requires decide, policy, or owner authority.
- Optional `adversarial_verifier` runs between Propose and Decide. Verifiers report structured defects; authors revise for `max_verifier_rounds` (default 2) before human review. Configure an independent `provider`/`model`, `risk_tiers`, or `confidence_threshold`.
- Optional `arbiter.cold_verifier` runs a cold skeptical second pass. The independent verifier sees raw evidence, active policy, and the proposed decision without the worker chain-of-thought, then confirms, corrects, or rejects every cited claim. Bounded contest/re-verify rounds let the worker contest a block with snapshot evidence. Standing-permission decisions and autonomous Execute refuse until the cold verifier confirms or corrects.
- Optional `code_mode.enabled` advertises a `code_mode` tool. The model may emit a short Starlark script that batches registered read-only tools through `call(tool_name, args_dict)`, or a JSON batch of the same calls. The evaluator runs in-process with step/gas, allocation, and timeout caps, a hard `DefaultMaxCallCount` of 32, and zero ambient I/O globals.
- Multi-specialist definitions may declare disjoint `owns`, `must_not_touch`, and `done_criteria`. Overlapping or out-of-scope writes are refused and posted as Case Board challenges.
- Optional `escalation` hot-swaps `target_model` after conflicting evidence, repeated tool errors, low confidence, or verifier rejection. `max_escalations` defaults to 1. Completed read-only tool traces are reused. Telemetry records trigger, model transition, and per-model tokens/cost.
- Image evidence is stored on the case and `case_images`. Propose sends OpenAI-compatible multimodal `content` with `text` and `image_url` parts when images are present, and keeps plain-string `content` otherwise. Reviewers see the same images inline with a lightbox.
- Linked domains: declare `downstream_domains` or `pipeline_links` with `domain_id`, optional `when` (`approved` or `delivered`), `field_map`, `condition`, and `max_hop_depth`. Approving a case creates at most one downstream case per link. Cycles and hop-depth overruns are refused. `GET /api/cases/{id}/lineage` returns the end-to-end graph. Practice mode still records lineage and marks the edge `shadow: true`.
- Add-ons: `addon.yaml` / `addon.json` packages declare `name`, semver `version`, `checksum`, declarative `checks`, and safe HTTP or MCP HTTP `tools`. Stdio commands are refused. CLI: `agent-factory addon install|list|inspect|pin|remove`. HTTP: `GET/POST /api/addons`, review/pin/remove, and `GET/POST /api/domains/{id}/addons`. Pinning `name@version` merges checks and read-only tools into that domain; unpinning detaches them. Install, review, pin, and remove require owner or policy authority.
- Domain inheritance: `extends` composes packs. `SKILL.md` uses `append`, `prepend`, or `replace`. `GET /api/domains` and `GET /api/domains/{id}` include `extends` and `provenance`. CLI: `agent-factory domain resolve <dir> [--json]` and `agent-factory domain test <dir>`. Remote fetch requires `AGENT_FACTORY_EXTENDS_REMOTE=1` and writes a SHA lockfile. Remote packs and third-party add-ons verify Ed25519, RSA, or Sigstore cosign signatures when a signature file is present; signatures must cover the canonical directory digest, not a raw `domain.yaml` or `addon.yaml` fallback. `AGENT_FACTORY_REQUIRE_SIGNATURES=1` refuses unsigned packages. Trusted keys come from `AGENT_FACTORY_TRUSTED_KEYS` or `AGENT_FACTORY_TRUSTED_ED25519`. `Factory.Open` rehydrates declarative sources, MCP sessions, and role prompts from persisted domain records. Domain `addons:` pins land in `addon_pins` on load.
- Capabilities: domains may declare composable `capabilities` with tools, instructions, `defer_loading`, withdrawal rules, and `compaction_survival`. Deferred tools stay hidden until `search_capabilities` or `load_capability`. Withdrawn tools emit `ToolAvailabilityDelta` and later calls are refused, including after compaction. Survival keys such as the active plan, ownership brief, and case constraints are re-injected after every compaction pass.
- Harness: optional `harness` settings control context tokens, compaction trigger/target, tool-output spill limits, loop window, and wrap-up remaining steps. Compaction escalates through clamp/clear, summarizing checkpoints, and a hard ceiling that keeps the system prompt, evidence IDs, and survival state. Oversized tool outputs spill to `artifact` records with `read_artifact` slice paging. The loop detects tool-call loops, repairs malformed arguments, falls back on refusals when a secondary model is configured, and injects a wrap-up turn near step or token limits.
- Durable Streams: `/api/v1/streams/events`, `/api/v1/streams/domains/{id}/events`, and `/api/v1/streams/cases/{id}` implement the ElectricSQL Durable Streams protocol (`PUT` create, `POST` append, `GET ?offset=`, `live=long-poll`, `live=sse`, `Stream-Next-Offset`, `Stream-Up-To-Date`, `Stream-Closed: true`, and idempotent `Producer-Id`/`Producer-Epoch`/`Producer-Seq`). `GET /api/v1/events/stream` is the SSE alias. The default backend is local SQLite/PostgreSQL. Set `AGENT_FACTORY_DURABLE_STREAMS_URL` for an optional remote adapter.
- Deferred tools: a tool may return a `DeferredToolRequest` (`human_approval`, `quorum`, or `async_webhook`). The worker persists run state, releases the goroutine, and resumes when `POST /api/deferred/{id}/resolve` or the webhook delivers a `DeferredToolResult`. Each completed LLM and tool step is checkpointed so a restart resumes without duplicate side effects. Pause/resume events are appended to `/api/v1/streams/cases/{id}`.
- Operator workbench: the embedded UI is URL-routed (`/domains/:id/proposals/:propId`, `/cases/:caseId`, `/lessons/:lessonId`) with filter/search, Durable Stream offsets, and keyboard triage (`j`/`k`/`a`/`r`/`e`/`p`/`?`).
- Explain: `GET /api/explain/{id}` reads the record.
- `GET /api/status` and `GET /api/metrics` include token usage totals.
- Observability: structured `log/slog` records carry `request_id`, `case_id`, and `work_id`. `GET /metrics` is Prometheus `text/plain; version=0.0.4` (queue depth, lease age, claim-to-proposal latency, check retry/block, provider error/429, token spend by domain/role, active lessons) and requires operator auth when credentials exist. OpenTelemetry spans propagate W3C `traceparent` from HTTP/webhook admission through `work_queue` into LLM, MCP, and target calls, using route templates for span names. Export is a no-op unless `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set; `OTEL_SDK_DISABLED=true` forces no-op. Shutdown flushes queued OTLP spans. `GET /readyz` checks DB connectivity, schema version 14, and MCP health. Multi-node `serve` processes share DB scheduler leases and Postgres `LISTEN/NOTIFY` wakeups; SQLite falls back to polling. `GET /api/v1/openapi.json` serves the embedded OpenAPI 3.1 document covering every registered HTTP route. Typed SDKs in `sdk/go`, `sdk/ts`, and `sdk/python` cover identity, standing permissions, quorum cosign, memory hygiene, deferred tools, streaming turns, and Durable Streams.
- `AGENT_FACTORY_MASTER_KEY` or `AGENT_FACTORY_KMS_KEY_ID` envelope-encrypts webhook secrets and the session secret at rest. AES-256-GCM binds ciphertext to `table:id:column` AAD. A KMS-wrapped process DEK is stored in `encryption_keys` and cached in memory so cookie-authenticated requests do not call KMS per request. `agent-factory db rotate-keys` re-wraps stored secrets. Tenant scope is threaded from the authenticated token or `AGENT_FACTORY_TENANT_ID` through request context and strictly filters `tenant_id` on store reads and writes. Retention TTLs (`AGENT_FACTORY_RETENTION_EVENTS`, `_WORK`, `_SESSIONS`, `_IDEMPOTENCY`) archive events, stream messages, work, checkpoints, sessions, and idempotency keys to `AGENT_FACTORY_ARCHIVE_DIR` or an S3-compatible bucket. `serve` also runs retention on a background timer. `agent-factory db backup` writes an online copy; Postgres backup requires `pg_dump` and passes `PGPASSWORD` via the environment. Login, webhook, and synchronous LLM routes are rate-limited. `X-Forwarded-Proto` is honored only from loopback or `AGENT_FACTORY_TRUSTED_PROXIES`.
- `serve --no-workers` or `AGENT_FACTORY_WORKERS=0` disables the background pool. Workers renew a 30-second lease with heartbeats while a job is running. A failed `RenewLease` cancels the job context. Transient model failures retry with backoff capped at `min(attempts, 6)` and a terminal dead-letter after repeated failures; after the domain attempt limit the case waits for a person. Reopened cases are enqueued again. `serve` shuts down on `SIGINT`/`SIGTERM`.
- Stored timestamps use fixed-width UTC `2006-01-02T15:04:05.000000000Z`. Schema version is `14`. Versioned migrations run under an advisory lock; `agent-factory db migrate|status|rollback` inspect and apply them. Hot filter keys `domain_id`, `state`, `case_id`, and `created_at` live on indexed `records` columns; Postgres stores `records.body` as `JSONB` and hot `created_at` as `TIMESTAMPTZ`.

Lesson states in code: `captured`, `understood`, `under_assessment`, `on_trial`, `held`, `active`, `paused`, `closed`. Withdrawal sets `closed`.

## Invariants

- Evidence states stay distinct: `present`, `absent`, `unknown`, `failed`. Never treat `unknown` or `failed` as `absent`.
- Snapshots and configurations are immutable versions. A proposal names exactly one configuration.
- Five strict boundaries are atomic: single-use authorizations, durable send intentions, config activation, one decision per proposal, budget reservation.
- PostgreSQL claims work with `FOR UPDATE SKIP LOCKED`. SQLite claims work under a write lock.
- An outside action with no proof is `Unknown`. Recovery never resends blindly.
- Feedback, lessons, and model output cannot widen authority.
- Explain reads the record. It never asks a model to invent a reason.
- The foundation contains no names from one field of work. New domains are folders under `examples/` or a copy of one.

## Contribution rules

- Keep `LICENSE` as MIT, Copyright (c) 2026 Idris Tarwala.
- Do not add a proprietary domain-pack API.
- Add tests for refusal rules and for both storage backends when you change a strict boundary.
- Run `python3 scripts/check_agent_docs.py` after editing instruction files.
- Keep Mermaid diagrams in `docs/ARCHITECTURE.md` aligned with `internal/store/schema.go`, `internal/model/model.go`, and `internal/learning/learning.go`.
