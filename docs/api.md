# HTTP API

`agent-factory serve` exposes a JSON API on `127.0.0.1:8765` by default. The full contract is an OpenAPI 3.1 document at `GET /api/v1/openapi.json`, and typed clients live in [`sdk/go`](../sdk/go), [`sdk/ts`](../sdk/ts), and [`sdk/python`](../sdk/python).

- **Versioning.** Every `/api/...` route is also available as `/api/v1/...`.
- **Authentication.** Send `Authorization: Bearer <token>`, or sign in with `POST /api/auth/login` and use the session cookie. See [Security](security.md).
- **Public routes.** `/healthz`, `/readyz`, the OpenAPI document, the sign-in routes, and signed webhook ingestion. Every other route needs a credential.
- **Streaming.** `POST /api/cases/{id}/turns?stream=1` returns server-sent events.

## Auth and sessions

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/healthz` | Liveness |
| GET | `/readyz` | Deep readiness: database, schema version, MCP health |
| GET | `/metrics` | Prometheus scrape (`text/plain; version=0.0.4`); operator auth when credentials exist, and owner scope |
| GET | `/api/v1/openapi.json` | Embedded OpenAPI 3.1 document covering every registered HTTP route |
| GET | `/api/auth/oidc` | Public OIDC SSO configuration without secrets |
| POST | `/api/auth/login` | Exchange an API token for an `HttpOnly` `SameSite=Strict` session cookie bound to that token's tenant and scopes |
| GET | `/api/auth/me` | Authenticated principal and role |
| POST | `/api/auth/logout` | End the session |
| GET | `/api/auth/oidc/login` `/api/auth/oidc/callback` | Optional OIDC/SSO browser login mapped onto domain authorities |
| GET/POST | `/api/actors` `/api/actors/{id}` | List, create, or inspect named actors |
| GET/POST | `/api/tokens` | List or issue named, scoped, expiring tokens. Secrets are shown once |
| DELETE/POST | `/api/tokens/{id}` | Revoke a named token |
| GET | `/api/sessions` | List live browser sessions |
| DELETE/POST | `/api/sessions/{id}` | Revoke a session |
| GET/POST | `/api/standing-permissions` | List or grant standing permissions |
| GET | `/api/standing-permissions/{id}` `/budget` | Inspect a standing permission and its earned-autonomy error budget |
| POST | `/api/standing-permissions/{id}/withdraw` `/extend` | Withdraw a standing permission or extend freedom after random review |
| GET | `/api/review/queue` | Authority- and skill-filtered review queue sorted by risk, doubt, and age |
| GET | `/api/review/calibration` | Inter-reviewer raw agreement, Cohen's kappa, and ambiguous cases |
| POST | `/api/review/tick` | Expire leases, track expert time, and escalate SLA breaches |
| GET | `/api/overrides` | Pending two-person force overrides |
| POST | `/api/overrides/{id}/cosign` | Second distinct actor/session signs a force override |

## Domains and add-ons

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/api/domains/load` | Load a folder path under `AGENT_FACTORY_ALLOWED_ROOT` or an inline domain definition. Resolves `extends` for a folder path. Inline `extends` is refused. |
| GET/POST | `/api/swarms/builds` `/api/swarms/builds/{id}` | Start, list, or read a build: the steward designs, tests, and corrects the agents a goal needs. POST accepts `min_skill` for numeric goals, `time_field` and `split_by` to choose how cases are held back, and may send `spending_limit` (USD, greater than zero) and `max_tokens` (a whole number greater than zero). Omitted spending uses `AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD`, or $25. `unlimited_spending: true` means no spending limit; the token limit still applies. Omitted tokens use `AGENT_FACTORY_DEFAULT_BUILD_TOKENS`, or 3,000,000, scaled up when the spending limit is above the factory default. The spending limit remains the hard stop on money. `team_limits` sets limits for the team, such as `{"agents": 6, "turns": 10}`; [the configuration page](configuration.md#goal-builds) lists the names. The build record shows `design_rate`, `baseline_rate`, `skill`, `spending_limit`, `unlimited_spending`, and `max_tokens` |
| GET/POST | `/api/domains/{id}/past-answers` | List past answers the evidence contradicts, including `suspected` ones on held-back cases (`held_out`), or settle one with `case_id` and `choice`: `restore`, `accept`, or `set` with an `answer` |
| GET/POST | `/api/domains/{id}/spending` | Read what a domain has spent, or let an owner set `spending_limit` or `unlimited_spending: true` |
| GET/POST | `/api/domains/{id}/rules` | List the rules that govern a domain, with source, state, and score, or add one |
| POST | `/api/domains/{id}/rules/learn` | Read new feedback, look for new rules, and test them |
| POST | `/api/rules/{id}/approve` `/pause` | Switch a waiting rule on, or pause one |
| POST | `/api/define` | Define a domain from a `DefineInput` JSON body. Same owner gate and HTTP stdio refusal as load; not a path-load alias. |
| GET | `/api/domains` `/api/domains/{id}` | Loaded domains, including `extends` and `provenance` when present |
| POST | `/api/domains/{id}/mode` | Set `live` or `practice` (`shadow` maps to `practice`) |
| POST | `/api/domains/{id}/evaluate` | Score labeled past cases and persist the run |
| GET/POST | `/api/evaluations` | List evaluation runs or start one |
| GET | `/api/domains/{id}/evaluations` | List evaluation runs for one domain |
| GET/POST | `/api/domains/{id}/decision-memory` | Read or toggle similar-case decision memory |
| GET/POST | `/api/domains/{id}/memory` | Read or set virtual `/memories` and `governance_mode` |
| GET | `/api/memories` `/api/memories/{id}` | List or inspect governed memory records |
| POST | `/api/memories/{id}/promote` `/api/memories/{id}/quarantine` | Promote a memory, or quarantine it with a reason |
| POST | `/api/domains/{id}/memory-curator` | Evaluate the domain's quarantined memories |
| GET/POST | `/api/wiki/sources` `/api/wiki/sources/{id}` | Ingest or read immutable content-hashed wiki raw sources; modify is refused |
| GET/POST | `/api/wiki/pages` `/api/wiki/pages/{id}` | Create, update, or read cited wiki summary pages |
| POST | `/api/wiki/pages/{id}/lint` | Re-run citation lint before a page is used as evidence |
| GET | `/api/wiki/pages/{id}/evidence` | Lint a wiki page and return the cited raw sources |
| POST | `/api/wiki/pages/{id}/review` | Record a reviewer verdict for a wiki page |
| GET | `/api/wiki/lint` | List persisted wiki citation lint results, including flagged claims |
| POST | `/api/wiki/answer` | Answer from wiki pages, pull cited sources, and mark flagged claims unverified |
| POST | `/api/mcp` | JSON-RPC `resources/list` and `resources/read` for `memory://` URIs |
| GET/POST | `/api/domains/{id}/triggers` | List or save schedule and webhook triggers. Responses show `has_secret`, never the secret |
| GET | `/api/trigger-runs` `/api/domains/{id}/triggers/runs` | List trigger runs |
| GET/POST | `/api/domains/{id}/pipelines` | Read or replace downstream pipeline links |
| GET/POST | `/api/addons` `/api/addons/{name}` | List, install, or inspect versioned add-ons |
| POST | `/api/addons/{name}/review` `/pin` `/remove` | Review, pin, or remove an add-on |
| DELETE | `/api/addons/{name}/remove` | Remove an add-on. Same owner or policy gate as POST |
| GET/POST | `/api/domains/{id}/addons` | List or pin/unpin add-ons for one domain |
| DELETE | `/api/domains/{id}/pins/{pin}` | Release a pin in one domain |

## Cases and evidence

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/api/admit` | Open a case; optional inline `evidence`/`observations`, `images`, `input`, `metadata`, and `auto_advance` |
| POST | `/api/cases` | Alias. Same admit handler as `POST /api/admit` |
| GET | `/api/cases` | List cases |
| GET | `/api/cases/{id}` | One case, including conversation messages, tool-call traces, and `trace_id`. `trace_url` is there when `AGENT_FACTORY_TRACE_URL_TEMPLATE` is set |
| GET | `/api/cases/{id}/lineage` | End-to-end case lineage across linked domains |
| GET/POST | `/api/cases/{id}/board` | Append-only case board with `@mentions`. POST requires decide, policy, or owner authority |
| GET | `/api/cases/{id}/board/stream` | Server-sent board updates |
| GET | `/api/cases/{id}/roster` `/trajectory` | Specialist roster and convergence replay |
| POST | `/api/cases/{id}/turns` | Append a user message and run the MCP tool loop |
| POST | `/api/cases/{id}/claim` `/claim/renew` `/claim/release` | Acquire, renew, or release a reviewer lease |
| PUT/POST/GET | `/api/streams/events` `/api/streams/domains/{id}/events` `/api/streams/cases/{id}` | Durable Streams catch-up, long-poll, and SSE with producer idempotency |
| GET | `/api/events/stream` | Alias. SSE alias of the global events stream |
| GET | `/api/deferred` | List pending deferred tool requests |
| GET | `/api/deferred/{id}` | Read one deferred tool request |
| POST | `/api/deferred/{id}/resolve` | Resume a paused tool call with a `DeferredToolResult` |
| POST | `/api/deferred/{id}` `/api/deferred/{id}/webhook` | Alias. Same handler as `/resolve` |
| GET | `/api/streams` | List durable streams |
| GET | `/api/intake` `/api/intake/{id}` `/api/cases/{id}/intake` | List or read intake records, with the restated goal and questions |
| POST | `/api/intake/{id}/confirm` | Confirm the goal so that work can start |
| GET/POST | `/api/triage` | List triage runs or start one |
| GET | `/api/triage/{id}` | Read one triage run |
| POST | `/api/done-criteria/validate` | Check that success criteria are valid |
| POST | `/api/cases/{id}/done-criteria/evaluate` | Evaluate the success criteria for a case |
| GET | `/api/done-evaluations` `/api/done-evaluations/{id}` | List or read success-check results |
| POST | `/api/observe` | Registered sources, or inline evidence with `present` `absent` `unknown` `failed` |
| GET | `/api/explain/{id}` | Record-backed explanation |

## Decisions and pins

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/api/propose` `/api/check` `/api/decide` | Answer, check, decide. Multi-field proposals accept `field_decisions`. `pin: true` keeps the human value pinned |
| GET | `/api/proposals` `/api/conflicts` | Lists |
| POST | `/api/conflicts/{id}/settle` | Settle a lesson conflict with a `winner` and `reason` |
| GET/POST | `/api/pins` `/api/domains/{id}/pins` | List or create human-decision pins |
| DELETE | `/api/pins/{id}` | Release a pin |
| POST | `/api/pins/{id}/release` | Alias. Release a pin |
| GET | `/api/approvals/groups` | Group similar pending proposals |
| POST | `/api/approvals/bulk-preview` `/api/approvals/bulk-decide` | Preview every change, then settle the group |
| GET/POST | `/api/proposal-sets` | List or create a coherent multi-item set |
| GET | `/api/proposal-sets/{id}` | Read one set |
| POST | `/api/proposal-sets/{id}/decide` | Approve, reject, or hold the set atomically |
| POST | `/api/feedback` | Record feedback. `domain_id` is enough when `case_id` is omitted. An authorized `correction` becomes the accepted answer. |
| POST | `/api/corrections` | Dedicated correction route. Requires `correction`. Defaults empty `words` to `authorized correction`. |

## Outside actions and webhooks

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/api/preview` `/api/authorize` `/api/execute` `/api/settle` | Outside-action lifecycle. Authorize accepts `standing_permission_id` and `expires_hours`. High-risk two-person domains leave the first authorization `pending_second_approval` until `POST /api/authorizations/{id}/cosign` by a distinct actor and session. Force overrides on those domains also wait for a second distinct actor/session. Settle accepts `outcome` `confirmed` or `did_not_happen` and requires `act` or `decide`. |
| POST | `/api/authorizations/{id}/cosign` | Second-person approval for a pending high-risk authorization |
| GET | `/api/actions` | List actions |
| GET | `/api/deliveries` | Alias. Same list handler as `GET /api/actions` |
| GET | `/api/actions/{id}` `/api/deliveries/{id}` | Read one action |
| POST | `/api/deliveries/{id}/verify` `/undo` | Read back a delivered change or reverse it when the target supports undo |
| POST | `/api/actions/{id}/verify` `/undo` | Alias. Rewritten to the matching `/api/deliveries/{id}/...` handler |
| POST | `/api/domains/{id}/triggers/webhook/{trigger_id}` | Signed webhook ingestion with idempotency |

## Lessons and replay

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/api/lessons/confirm-understanding` | Confirm the captured lesson statement and scope |
| POST | `/api/feedback/confirm` | Alias. Same handler as `/api/lessons/confirm-understanding` |
| POST | `/api/lessons/classify` `/prepare-activation` `/assess` `/preview-activation` `/activate` `/pause` `/withdraw` | Lesson lifecycle. Assess accepts `held_out_case_ids` and `include_proposed` and rejects caller-supplied scores. Cases with missing evidence are left out of replay and reported in `excluded_missing_evidence`. Judgment replay uses a log-space binomial sign test, split-half noise floors, field diffs, recorded tool traces, images, and decision memory. Replay retries a failed or truncated answer, keeps finished cases, resumes a stopped test, charges tokens actually used, and reports missing cases. Judgment lessons may pass with bounded harm; policy lessons fail any out-of-scope regression. Preview figures come from the system assessment and list only cases whose answer differs with and without the lesson, with before/after values and an `improved` or `worsened` label. Activate checks consent, authority, and harm limits before replication repeats, requires consent for every listed change, and returns 409 unless a fresh replay assessment and judge verdict pass, or `force: true` with `override_reason` from an owner or policy actor |
| POST | `/api/lessons/assess-estimate` | Expected replay cost, call count, and worker count before a lesson test starts |
| POST | `/api/lessons/reassess` | Reassess stored lessons with the stable significance test |
| GET/POST | `/api/domains/{id}/holdout-split` | Immutable discovery, validation, and final test partitions |
| GET | `/api/domains/{id}/discovery-cases` | Discovery-partition cases only; validation and test records stay hidden |
| GET | `/api/domains/{id}/discovery-cases/{case}` | Read one discovery-partition case |
| POST | `/api/discovery-runs` | Start a hypothesis family for multiple-comparison control |
| POST | `/api/discovery-runs/{id}/hypotheses` | Record a hypothesis in the family |
| POST | `/api/discovery-runs/{id}/close` | Close the family |
| GET | `/api/discovery-runs/{id}` | Raw and adjusted p-values for every recorded hypothesis |
| POST | `/api/patterns/validate` | Holdout, harm, FDR, and matched-control validation for a candidate pattern |
| GET | `/api/patterns` | List discovered and submitted patterns for review |
| GET | `/api/patterns/{id}` | Read a pattern validation or review record |
| POST | `/api/patterns/{id}/review` | Approve, reject, annotate, investigate, pause, or withdraw a pattern. Approval captures a field-scoped lesson and does not activate it |
| GET | `/api/patterns/{id}/audit` | Pattern review audit trail |
| POST | `/api/patterns/monitor` | Revalidate confirmed patterns and emit expiry alerts |
| GET/POST | `/api/findings` | List or submit an untrusted finding with evidence |
| GET | `/api/findings/{id}` | Read a finding and its validation status |
| GET | `/api/findings/{id}/report` `/api/patterns/{id}/report` | Self-contained HTML finding or pattern report |
| POST | `/api/reports/render` | Render a finding, scorecard, or run HTML report from structured JSON |
| GET | `/api/proveit/scorecard/report` `/api/reports/scorecard` `/api/reports/scorecard/{version}` | Self-contained HTML release scorecard, latest by default |
| GET | `/api/evaluations/{id}/report` `/api/investigations/{id}/report` | Self-contained HTML run report |
| GET | `/api/pattern-alerts` | List pattern weakening and expiry alerts |
| POST | `/api/pattern-alerts/{id}/ack` | Acknowledge a pattern alert |
| GET | `/api/lessons/replay-progress` | Held-out replay progress for `lesson_id` |
| POST | `/api/questions/{id}/answer` | Resolve an `asked` clarification and resume lesson capture |
| GET | `/api/lessons` | List lessons |
| GET | `/api/questions` | List clarifying questions |
| POST | `/api/domains/{id}/diagnose` | On-demand `MineGaps` for a lookback `window`, or `Diagnose` when `failed` case ids are supplied |
| GET | `/api/gaps` `/api/gaps/{id}` | Persisted mined gaps |
| POST | `/api/gaps/{id}/draft` | Steward draft of a captured lesson or declarative check from a gap |
| GET | `/api/check-drafts` | Steward check drafts awaiting confirmation |
| GET | `/api/check-drafts/{id}` | Read one check draft |
| POST | `/api/check-drafts/{id}/confirm` | Backtest the draft against historical decisions, then confirm it into a new domain configuration |
| GET | `/api/check-drafts/{id}/backtest` | Alias. Same handler as the POST route |
| POST | `/api/check-drafts/{id}/backtest` `/api/checks/backtest` | Score a candidate check: precision, recall, false-positive/false-negative rates, and decision flips. These reports set `historical_cutoff_enforced: false` |
| GET/POST | `/api/outcomes` `/api/outcomes/batch` `/api/outcomes/pull` | Ingest realized actuals, batches, or a scheduled source pull and join them to live predictions. An action outcome may carry `control_pre` and `control_post`, `counterfactual`, and `guardrails`. `loop_errors` in the reply lists learning steps that failed after the outcome was saved. `source` and `method` (`observed`, `backtest`, `holdout_validation`, `experiment`), with optional `window_start`, `window_end`, and `verification_ids`, make an outcome verified. In an autonomous domain the swarm learns from verified outcomes. `reserved: true` keeps one for final scoring |
| GET/POST | `/api/outcomes/experiments` | List experiment readouts, or measure the lift of a finished test from its rows. A conclusive readout is recorded as an outcome |
| GET | `/api/predictions` `/api/calibration` | List persisted live predictions and forecast calibration, including censored and unmatched counts |
| GET | `/api/outcome-autonomy` `/trust` `/audit` | Finding-type trust, live calibration policy, open rollback alerts, and the tamper-evident outcome audit trail |
| POST | `/api/outcome-autonomy/tick` `/confirm` | Run the closed outcome loop, or confirm a pending trust promotion in hybrid or human-governed mode |
| GET/POST | `/api/backtests` `/api/backtests/{id}` `/api/backtests/rolling` | Point-in-time and rolling-origin forecast backtests with an as-of cutoff |
| GET/POST | `/api/generality` `/api/generality/{id}` | Cross-field generality index and per-pack results |
| GET/POST | `/api/learning-curves` `/api/learning-curves/{id}` `/api/learning-curves/{id}/resume` | Chronological learning-curve replay against a frozen copy |
| GET | `/api/drift` `/api/domains/{id}/drift` | Rolling live harm per lesson and standing permission. Pass `attribution=1` for leave-one-out marginal harm |
| GET | `/api/drift/attribution` | Leave-one-out drift attribution across active lessons, checks, and rules |
| POST | `/api/mcp/oauth/start` | Start interactive OAuth 2.1 authorization-code + PKCE for a domain MCP server |
| GET | `/api/mcp/oauth/callback` | Finish the MCP OAuth callback and store tokens |
| GET | `/api/circuit-breakers` | Automatic pause events after live harm breached `h_max` |
| POST | `/api/investigations` | Start a dataset-level discovery run without creating per-item cases. An `Idempotency-Key` header or `idempotency_key` field returns the first run when a start is repeated, and a 409 when the request differs. A full queue answers 429 |
| GET | `/api/investigations` `/api/investigations/{id}` `/api/investigations/{id}/results` | List investigations, read status, and fetch ranked patterns, `no_pattern`, or a discovery execution failure |
| POST | `/api/investigations/{id}/cancel` | Cancel a queued or running investigation |
| GET/POST | `/api/investigations/{id}/findings` | Read or challenge the shared discovery blackboard |
| GET | `/api/investigations/{id}/hypotheses` `/rounds` `/partitions` `/traces` | Read the tried-hypothesis ledger, coordinator rounds, search partitions, and per-hypothesis traces |
| GET/POST | `/api/domains/{id}/discovery-memory` | Read or write cross-run discovery memory. Validated writes need verification |
| GET | `/api/hypotheses` | List durable hypotheses for a domain or investigation |
| GET/POST | `/api/rollouts` | List rollouts, or propose a change that fixes a verified finding |
| POST | `/api/rollouts/{id}/start` | Approve a rollout that waits for a person, and send its next stage |
| POST | `/api/rollouts/{id}/observe` | Measure a rollout from `rows`, then expand, finish, or undo it |
| POST | `/api/rollouts/{id}/stop` | Undo a rollout |
| GET | `/api/data-requests` | List the data that investigations asked for to settle a hypothesis. Nothing is fetched. Filter by `domain_id` and `investigation_id` |
| GET | `/api/proveit/catalog` | List Prove It domains and sealed-holdout commitments |
| GET/POST | `/api/proveit/baselines` | List or record baseline comparison runs |
| GET | `/api/proveit/baselines/{id}` | Read one baseline comparison run |
| GET/POST | `/api/proveit/holdouts` | List sealed holdouts, freeze a release, or request access |
| GET | `/api/proveit/holdouts/{id}` | Read one domain holdout commitment and access log |
| GET/POST | `/api/proveit/fdr-gate` | Read or score the 5% false-discovery gate |
| POST | `/api/proveit/release-gate` | Evaluate sealed holdouts and the FDR gate for a release. CLI: `agent-factory proveit release-gate --input FILE` |
| POST | `/api/proveit/discover` | Run Agent Factory discovery and holdout confirmation |
| GET | `/api/proveit/scorecards` `/api/proveit/scorecard` `/api/proveit/scorecard/{version}` | List or read a published Prove It scorecard |
| POST | `/api/proveit/scorecard` | Generate a Prove It scorecard from recorded results |
| GET | `/api/replications` `/api/replications/{id}` | List or read worst-of-N replication gates |
| GET | `/api/evaluator-locks` `/api/evaluator-locks/{id}` | List or read hash-locked evaluator manifests |
| POST | `/api/stats/binomial` | Compute `learning.BinomialTail` |
| POST | `/api/stats/adjust` | Adjust a p-value family with the shared FDR correction |
| POST | `/api/stats/slice-search` | Run the SQL `GROUP BY` slice-search baseline |
| GET/POST | `/api/business-value` `/api/business-value/{id}` | Score or read modeled retail dollars and analyst hours |
| GET/POST | `/api/benchmarks/submissions` `/api/benchmarks/submissions/{id}` | Write or read local public-benchmark upload files |
| POST | `/api/benchmarks/submissions/{id}/status` `/api/benchmarks/status/refresh` | Record or refresh submission status without uploading |
| GET/POST | `/api/challenges/packs` `/api/challenges/packs/{id}` | Intake or read an adversarial domain pack |
| POST | `/api/challenges/packs/{id}/evaluate` | Evaluate an accepted pack in an isolated environment |
| GET | `/api/challenges/plan` | List accepted packs for generality and false-discovery evaluation |
| GET | `/api/tool-trust` `/api/tool-tier-changes` `/api/domains/{id}/tool-tiers` | Trust-ladder track records, tier changes, and per-domain tiers |
| POST | `/api/tool-trust/record` | Record a tool success, failure, violation, or secret finding |
| GET | `/api/critic-reviews` `/api/critic-reviews/{id}` | List or read fresh-context critic reviews |
| POST | `/api/critic-reviews/{id}/approve` `/api/critic/review` | Approve a routed critic review or run the critic on a proposed action |
| GET | `/api/notifications` | Owner notification events |

## Admin and health

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/status` | Case counts, provider name, and token usage totals. Requires authentication |
| GET | `/api/metrics` | Alias. Same payload as `GET /api/status` |
| GET | `/metrics` | Prometheus process metrics |
| GET | `/api/shadow` `/api/shadow/{id}` `/api/shadow/summary` | Practice-mode records and comparison summary |
| POST | `/api/shadow` `/api/shadow/{id}` | Alias. Same handler as `/api/shadow/outcomes` |
| POST | `/api/shadow/outcomes` | Record real outcomes for shadow comparison |
| GET | `/api/specialists` | Specialist-team status |
| POST | `/api/specialists/baseline` | Replay recorded cases against the single-agent baseline |
| POST | `/api/specialists/gate` | Alias. Same handler as `/api/specialists/baseline` |
| POST | `/api/specialists/promote` `/disable` | Promote or disable specialist teams |

## Example: record evidence inline

```bash
curl -sS http://127.0.0.1:8765/api/observe -H "Authorization: Bearer $AGENT_FACTORY_BOOTSTRAP_TOKEN" -H 'Content-Type: application/json' -d '{
  "case_id": "case_...",
  "evidence": [
    {"name": "listings", "status": "present", "value": [{"id": "a"}]},
    {"name": "barcode", "status": "failed"}
  ]
}'
```

`unknown` and `failed` stay distinct from `absent`. A non-present status must not carry a substituted value.
