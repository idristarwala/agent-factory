# Handover

## State

The Python implementation has been replaced by the Go core, declarative domains, MCP bridge, and embedded TypeScript UI. `main` includes v1.6.0 Failure Dossier escalation, observation recall, tool-output pruning, injection guardrails, TokenBroker leases, and schema v23 `observation_archive` / `model_facts`, plus remaining v1.5.0 composite tenant keys, sealed connector secrets, specialist discovery agents, role-gated workspaces, and typed OpenAPI/SDK streaming. Schema v24 stores composite `(tenant_id, ...)` primary keys. `main` also includes v1.5.0 declarative route security, post-tool proposal schema enforcement, SQL pushdown, bounded OTLP export, and `worker`/`queue` CLI commands, plus v1.4.0 worst-of-N replication and hash-locked evaluators, plus v1.4.0 done-criteria contracts, plus v1.3.0 Wave 4 reproducible Prove It scorecard publication, plus v1.3.0 Wave 2 cross-field generality and learning-curve replay, plus v1.3.0 Wave 3 retail business-value scoring, public submission files, and the adversarial domain-pack challenge, plus v1.3.0 Wave 1 Prove It baselines, sealed holdouts, and the FDR release gate, plus v1.2.0 Wave 5 finding submission, pattern review, confirmed-pattern monitoring, provider message normalization, and governance-mode deferrals, plus v1.2.0 Wave 4 collaborative discovery swarm, plus v1.2.0 Wave 1 statistically sound discovery, plus v1.2.0 Wave 2 dataset comparison, paginated SQL reads, CodeMode statistics, and dataset investigations, plus v1.2.0 Wave 3 numeric forecast scoring, live outcome learning, point-in-time backtests, and relative numeric lesson adjustments, plus v1.1.0 Wave 1 domain rehydration and Starlark `pipeline_links` transforms, plus v1.1.0 Wave 3 check backtesting, leave-one-out drift attribution, interactive MCP OAuth 2.1, dynamic MCP resources, private Git extends auth, and Fulcio/Rekor verification, plus v1.1.0 Wave 4 enterprise admin UI and complete OpenAPI/SDK coverage, plus v1.1.0 Wave 2 multi-node leases, versioned migrations, and strict tenant scope, plus v1.0.1 Wave A storage, secrets, streams, and metrics hardening, plus v1.0.1 Wave D identity, confinement, SDK, and UI hardening, plus v1.0.1 Wave B engine/Starlark/predicate hardening and v1.0.1 Wave C source, provider, supply-chain, and egress hardening, on top of v1.0.0 Wave A strict `json_schema` outputs, token streaming, fallback chains, USD pricing, the cold skeptical verifier, and sandboxed CodeMode, plus Wave B MCP resources/prompts/OAuth 2.1, signed outbound HTTP targets, schema v13 hot-column storage, envelope encryption, retention archival, online `db backup`, and optional tenant isolation, plus Wave C observability, OpenAPI/SDKs, domain-pack CI tests, and signed supply chain, plus v0.13.0 Wave A human review operations and first-class identity/RBAC, plus Wave B Durable Streams, deferred tool pause/resume, per-turn StepPersistence, and the URL-routed operator workbench, plus v0.12.0 declarative evidence sources, unified predicate algebra, source/authority provenance, live drift monitoring, `MineGaps` diagnose drafts, policy-aware split-half replay, field-weighted precedent memory, the virtual `/memories` tool, and memory hygiene, plus v0.11.0 swarm coordination and harness primitives, v0.10.0 `extends`, and the earlier image-evidence, lineage, add-on, practice-mode, and review-governance work.
The Python implementation has been replaced by the Go core, declarative domains, MCP bridge, and embedded TypeScript UI. `main` includes v1.4.0 wiki memory over immutable cited raw sources, plus v1.4.0 done-criteria contracts, plus v1.3.0 Wave 4 reproducible Prove It scorecard publication, plus v1.3.0 Wave 2 cross-field generality and learning-curve replay, plus v1.3.0 Wave 3 retail business-value scoring, public submission files, and the adversarial domain-pack challenge, plus v1.3.0 Wave 1 Prove It baselines, sealed holdouts, and the FDR release gate, plus v1.2.0 Wave 5 finding submission, pattern review, confirmed-pattern monitoring, provider message normalization, and governance-mode deferrals, plus v1.2.0 Wave 4 collaborative discovery swarm, plus v1.2.0 Wave 1 statistically sound discovery, plus v1.2.0 Wave 2 dataset comparison, paginated SQL reads, CodeMode statistics, and dataset investigations, plus v1.2.0 Wave 3 numeric forecast scoring, live outcome learning, point-in-time backtests, and relative numeric lesson adjustments, plus v1.1.0 Wave 1 domain rehydration and Starlark `pipeline_links` transforms, plus v1.1.0 Wave 3 check backtesting, leave-one-out drift attribution, interactive MCP OAuth 2.1, dynamic MCP resources, private Git extends auth, and Fulcio/Rekor verification, plus v1.1.0 Wave 4 enterprise admin UI and complete OpenAPI/SDK coverage, plus v1.1.0 Wave 2 multi-node leases, versioned migrations, and strict tenant scope, plus v1.0.1 Wave A storage, secrets, streams, and metrics hardening, plus v1.0.1 Wave D identity, confinement, SDK, and UI hardening, plus v1.0.1 Wave B engine/Starlark/predicate hardening and v1.0.1 Wave C source, provider, supply-chain, and egress hardening, on top of v1.0.0 Wave A strict `json_schema` outputs, token streaming, fallback chains, USD pricing, the cold skeptical verifier, and sandboxed CodeMode, plus Wave B MCP resources/prompts/OAuth 2.1, signed outbound HTTP targets, schema v13 hot-column storage, envelope encryption, retention archival, online `db backup`, and optional tenant isolation, plus Wave C observability, OpenAPI/SDKs, domain-pack CI tests, and signed supply chain, plus v0.13.0 Wave A human review operations and first-class identity/RBAC, plus Wave B Durable Streams, deferred tool pause/resume, per-turn StepPersistence, and the URL-routed operator workbench, plus v0.12.0 declarative evidence sources, unified predicate algebra, source/authority provenance, live drift monitoring, `MineGaps` diagnose drafts, policy-aware split-half replay, field-weighted precedent memory, the virtual `/memories` tool, and memory hygiene, plus v0.11.0 swarm coordination and harness primitives, v0.10.0 `extends`, and the earlier image-evidence, lineage, add-on, practice-mode, and review-governance work.

Architecture diagrams, request flows, the storage ER model, and state machines are in [ARCHITECTURE.md](ARCHITECTURE.md). Builder rationale is in [DESIGN.md](../DESIGN.md).

Unreleased forecasting tools let agents orchestrate labeled Go fallbacks or the optional Python MCP sidecar. `forecast_tsfm` fails when weights are missing. Offline metrics: `python3 benchmarks/proveit/forecast_excellence.py`.

## Run everything

```bash
make build
cd web && npm ci && npm run typecheck && npm run build
mkdir -p internal/webui/dist && cp -a web/dist/. internal/webui/dist/
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
go vet ./...
go test -race ./...
make test
make check-docs
./agent-factory version
./agent-factory quickstart
./agent-factory load-domain examples/product-grouping
./agent-factory evaluate
./agent-factory evaluate --live
python3 scripts/check_agent_docs.py
make check
```

Serve the API and UI:

```bash
./agent-factory serve --addr 127.0.0.1:8765
./agent-factory serve --addr 127.0.0.1:8765 --no-workers
./agent-factory answer-question <id> --choice 0
```

PostgreSQL:

```bash
DATABASE_URL=postgres://agent:agent@127.0.0.1:5432/agent_factory?sslmode=disable go test -p 1 ./internal/store ./internal/engine
```

## Supported statements

- The keyless quickstart produces a first result. Offline `later_answer` is `split`. Offline output is labelled `scripted_demo`, and assessment scores come from replayed cases. Unattended runs skip clarify-first intake so they finish without a person; attended hybrid and human-governed jobs, including `POST /api/cases`, still wait for confirmation unless the job passes `intake: false`.
- The 24 property tests run on SQLite, and on PostgreSQL when `DATABASE_URL` is set.
- Four starter domains load through the same loader.
- `load-domain` and `POST /api/domains/load` register a declarative folder. HTTP path loads stay inside `AGENT_FACTORY_ALLOWED_ROOT`. The HTTP API refuses a stdio MCP `command`.
- HTTP callers authenticate with a bearer token or session cookie. Claimed `actor_id` values are ignored.
- `POST /api/observe` accepts inline evidence with `present`, `absent`, `unknown`, and `failed`.
- `POST /api/cases` and `POST /api/admit` accept inline evidence and `auto_advance: false`. Reopen and correction keep that submitted evidence when live sources cannot collect it again.
- Lesson confirm, classify, prepare-activation, assess, preview-activation, activate, pause, and withdraw are on the HTTP API. Assess accepts optional `held_out_case_ids` and `include_proposed` and rejects caller-supplied scores. Cases with missing evidence are left out of replay and reported. `POST /api/lessons/assess-estimate` reports expected replay cost before a test starts. Replay retries failed answers, keeps finished cases, resumes a stopped test, and reports missing cases. Preview figures come from the persisted replay assessment and list only cases whose answer differs with and without the lesson, with before/after values. The operator UI requires the owner to accept each shown change. Activate returns 409 for a missing, stale, failed, or inconclusive assessment unless `force: true` with `override_reason` from an owner or policy actor. A held-out non-regression verdict `passed_no_regressions` can activate without force. Significance uses a stable binomial tail; 53/47 is chance. Reassess stored lessons with `agent-factory reassess-lessons`. Judgment lessons default to bounded harm tolerance; policy and high-risk domains stay strict. Discovery promotion uses adjusted p-values, holdout partitions, and matched controls.
- `POST /api/questions/{id}/answer` and `agent-factory answer-question` resolve `asked` feedback.
- Worker, steward, and judge roles can use distinct models and fall back to the global provider.
- Release binaries inject version and commit with `-ldflags`. See [RELEASING.md](RELEASING.md).

## Outstanding

- People-testing with non-engineers is still outstanding.
- Live provider calls are not required in CI; adapters are covered with mock HTTP.
- `quickstart` embeds the starter domain and runs from any working directory.
- Loading a domain connects declared MCP servers and the worker can execute live LLM `tool_calls` through those sessions. Stdio servers speak MCP `2024-11-05` newline-delimited JSON-RPC.
- Action targets can be HTTP webhooks, MCP tools, or a custom `pkg/target.Target` registered through `pkg/factory`. A missing target refuses Execute without consuming the approval.
- Evidence sources can be declarative `sources:` connectors or a custom `pkg/source.Source` registered through `pkg/factory.RegisterSource`. Observe keeps the four evidence states distinct.
- Context segments carry source and authority provenance. Authority below operator cannot enter system instructions. External data taints the run.
- The embedded UI is a business-user review screen: sign-in, readable proposal cards, per-field accept/correct/reject, custom exact check results, corrections, feedback, and lesson approve/reject. Multi-field Propose keeps each field's reason and cited evidence unless a verifier or lesson changes that field.
- Practice mode records shadow deliveries without sending. Specialist teams stay behind hard cost caps and a single-agent baseline gate.
- Reviewers can bulk-preview similar pending cases, pin a human decision until they release it, and approve or hold a related proposal set atomically.
- Reviewers can verify a delivered change by reading target state back, and can undo a confirmed change when the target supports reversal.
- Domain authors can score a domain against labeled past-case files before going live.
- Decision memory of similar settled cases is toggleable per domain and records citations on the proposal.
- Domains can start cases from schedules or signed webhooks. Repeated idempotency keys do not create duplicate cases.
- Cases can carry validated image evidence into the worker context and the reviewer UI.
- Linked domains spawn at most one downstream case per pipeline edge and expose `GET /api/cases/{id}/lineage`. A transform may `return` a dict. Dynamic `route` values require `allowed_routes`. CodeMode rejects huge Starlark repeats and `range` bounds before execution and charges analytics rows as `n * 64` bytes. Point-in-time backtests carry the as-of cutoff on the call context.
- Versioned add-ons package declarative checks and safe HTTP tools. Install, review, pin, and remove them without changing the core engine.
- Domain packs may `extends` a local folder or a pinned `git+https://` base. `agent-factory domain resolve` prints the merged pack and provenance. Content hashes use slash-separated paths and skip `extends.lock.json`.
- Schema version 14 adds advisory-locked migrations, `scheduler_leases`, and tenant columns on tenant-scoped tables. `serve` handles SIGINT/SIGTERM with HTTP shutdown, scheduler wait, worker-pool stop, and factory close. `agent-factory db migrate|status|rollback|backup|retain|rotate-keys` operate the store lifecycle.
- List routes accept SQL `status`/`domain_id` filters. The operator UI pages pending proposals, answers clarification questions, and settles lesson conflicts.
- Labeled evaluation runs in a scratch SQLite database and writes only the scorecard to the live store.

## Known limits

The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory. Those artifacts remain superseded. The v1.3.3 scorecard is generated by the offline pipeline that invokes the `agent-factory` binary. The current offline pipeline invokes `agent-factory eval`. Discovery confirmation uses pack-declared generic detectors and does not read oracle labels. Live specialist discovery runs a bounded tool-using hypothesis loop over registered scan tools, including labeled forecasting and regime tools when the domain enables them. Empty, nested, truncated, or summary-only plans continue the loop or fall back to the pack detector, and every fallback is recorded. Swarm runs that never execute successfully finish as `failed`, not `no_pattern`. MCP circuit breakers ignore unimplemented optional methods such as `resources/list`. Propose recovers a truncated completion with one doubled-token retry and then one compact recovery call; a still-truncated answer is refused.

Synthetic evaluation shows the mechanism. It does not prove value on real operational data.

Evidence `unknown` and `failed` stay distinct from `absent`. An outside action with no proof is `Unknown`. Recovery never resends blindly.
