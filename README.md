# Agent Factory

Agent Factory learns from corrections given in plain language, while people keep control of real changes.

One static `agent-factory` binary serves the CLI, the HTTP API, a bounded worker pool, and an embedded operator UI. SQLite is the keyless local store. PostgreSQL is the multi-node store. Domains are folders of YAML, JSON Schema, and `SKILL.md`. A pack may `extends` a local folder or a pinned `git+https://` base. Models propose. Ordinary code checks. People decide.

Current tree: **v1.4.0** done-criteria contracts that refuse completion until declared checks pass — plus **v1.3.2** multi-turn reply guard that never forwards a bare `respond` label or empty content, plus paired tool-call/tool-result event logging, plus **v1.3.1** patch-release scorecard publication, plus **v1.3.0 Wave 4** reproducible Prove It scorecard for every release — plus **v1.3.0 Wave 2** cross-field generality, pack-declared `pattern_vocab`, a blocking domain-pack guard, and chronological learning-curve replay against a frozen copy — plus **v1.3.0 Wave 3** retail business-value scoring, public TSB-AD / M5-style / tau-bench submission files, and an adversarial domain-pack challenge — plus **v1.3.0 Wave 1** Prove It baselines, sealed holdouts, and a release-blocking 5% FDR gate — plus **v1.2.0 Wave 5** finding submission, pattern review, confirmed-pattern monitoring, provider message normalization, and governance-mode deferrals. Multi-turn provider history now keeps every assistant tool call paired with exactly one tool result, including after the assistant-prefill rewrite — plus **v1.2.0 Wave 4** collaborative discovery swarm with shared findings, a pre-flight Code Fixer, parallel specialists, iterative follow-up, a Critic stall-detector, a durable hypothesis ledger, partitioned search, and a hard budget guard — plus **v1.2.0 Wave 1** statistically sound discovery — a log-space binomial significance test shared by lesson assessment and CodeMode `stats.binomial` / `stats.sign_test`, Benjamini-Hochberg multiple-comparison control, immutable holdout splits, bounded harm tolerance, and matched-control pattern validation — plus **v1.2.0 Wave 2** dataset field comparison, paginated SQL reads with loud truncation, CodeMode statistics, and first-class dataset investigation runs, plus **v1.2.0 Wave 3** numeric forecast scoring, live outcome learning, point-in-time backtests, and relative numeric lesson adjustments, plus **v1.1.0 Wave 1** domain rehydration and Starlark `pipeline_links` transforms, plus **v1.1.0 Wave 3** governed check backtesting, leave-one-out drift attribution, interactive MCP OAuth 2.1, dynamic MCP resources, private Git `extends`, and Fulcio/Rekor verification, on top of **v1.1.0 Wave 4 enterprise admin UI and full OpenAPI/SDKs**, **v1.1.0 Wave 2** multi-node scheduler leases, Postgres `LISTEN/NOTIFY`, versioned `db migrate|status|rollback`, context-threaded tenant scope, blocking Windows CI, and in-tree benchmark fixtures, **v1.0.1 GA Hardening Waves A, B, C, and D**, **v1.0.0 Waves A, B, and C**, and v0.13.0. v1.1.0 Wave 1 rehydrates persisted domains, sources, MCP sessions, role prompts, add-on pins, and operator action targets on `Factory.Open` and on a second Postgres worker without disturbing live scheduler or work leases, and adds bounded Starlark transforms and routing on `pipeline_links`. v1.0.1 Wave A hardens Postgres atomicity, Durable Stream redaction, KMS DEK caching, tenant isolation, retention/backup, and metrics auth. v1.0.1 Wave B replaces the CodeMode subprocess with an in-process, gas- and allocation-capped Starlark evaluator, tightens predicate overlap and Unknown handling, runs escalation and verifiers before multi-field parsing, and hardens memory hygiene, gap mining, learning gates, compaction, review ops, and action authorization. v1.0.1 Wave C blocks env-secret exfiltration from declarative sources, MCP `*_env`, and `fallback_chain`; sanitizes Gemini/OpenAI strict schemas and streaming tool-call usage; and closes supply-chain digest, restart rehydration, OAuth PKCE, and egress gaps. v1.0.1 Wave D enforces token scopes in `s.protect`, refuses minting a wider named token, requires `AGENT_FACTORY_OIDC_AUTHORITY_MAP`, binds OIDC `state` to an HttpOnly cookie, preserves manually granted roles, confines HTTP `extends` to `AGENT_FACTORY_ALLOWED_ROOT`, evicts rate-limit buckets, URL-escapes SDK path ids, and repairs the operator UI contracts for SSE resume, conflict ids, action states, and case evidence. Wave A compiles domain `allowed_answers` and `answer_fields` into strict provider-native `json_schema`, streams tokens on `/turns` and long reasoning calls, wires `prompts/<role>.md` across roles, fails over through provider fallback chains, and prices tokens from a built-in USD catalog that `Domain.UnitCosts` can override. It also adds an optional cold skeptical verifier (`arbiter.cold_verifier`) and `code_mode` for batched read-only tool scripts. Wave B adds the full MCP client surface (`resources/list`, `resources/read`, `prompts/get`, `notifications/tools/list_changed`, crashed-stdio restart, Bearer/env headers, and OAuth 2.1), HMAC-signed outbound HTTP targets with `Idempotency-Key` and bounded `429/502/503/504` retries, relational hot-column storage (schema v13), envelope encryption with key rotation, retention archival, `agent-factory db backup`, and optional `tenant_id` isolation. Wave C adds production observability (`log/slog` correlated by `request_id` / `case_id` / `work_id`, OpenMetrics `/metrics`, OpenTelemetry traces with W3C `traceparent`, and deep `/readyz`), an embedded OpenAPI 3.1 document at `/api/v1/openapi.json`, typed Go/TypeScript/Python SDKs, `agent-factory domain test`, and Ed25519/cosign signature checks for add-ons and remote `git+https://` packs. v0.13.0 remains: human review operations, first-class identity, Durable Streams, deferred tools, and the operator workbench. v0.12.0 remains: declarative `sources:`, `pkg/source`, predicate algebra, provenance, live drift, `MineGaps`, split-half replay, precedent memory, virtual `/memories`, and memory hygiene. v0.11.0 remains: swarm coordination and harness primitives.

## Architecture

```mermaid
flowchart TB
  Operator["Operator"] --> UI["Embedded React UI"]
  Operator --> CLI["CLI"]
  UI --> API["HTTP API"]
  CLI --> Engine["Go engine"]
  API --> Engine
  Pool["Worker pool"] --> Engine
  Engine --> Roles["Role router worker steward judge"]
  Engine --> Domains["Declarative domain folders"]
  Engine --> MCP["MCP bridge"]
  Engine --> Store["SQLite WAL or PostgreSQL"]
  Roles --> Models["Offline or live model providers"]
```

Deep diagrams for request flow, learning, storage, and state machines live in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## 15-minute keyless quickstart

No account, API key, or database server is required. The standalone binary embeds the starter domain, so `quickstart` runs from any working directory. Set `AGENT_FACTORY_EXAMPLES` to load a different examples folder.

```bash
make build
./agent-factory quickstart
```

`make build` installs and builds `web/`, copies the UI into `internal/webui/dist`, then compiles the Go binary. CI copies a fresh `web/` build into `internal/webui/dist` and fails on `git diff --exit-code internal/webui/dist`. The same steps without Make:

```bash
cd web && npm ci && npm run typecheck && npm run build
cd ..
mkdir -p internal/webui/dist && cp -a web/dist/. internal/webui/dist/
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
./agent-factory quickstart
```

The demo loads `examples/product-grouping`, proposes a grouping, records a correction, replays held-out cases to assess the lesson, activates it, and shows a later case answered as `split`. Confirm `later_answer` is `split` and `within_fifteen_minutes` is true. Offline quickstart JSON sets `mode` to `scripted_demo`. A configured live provider sets `mode` to `live`.

Load a domain and open the UI:

```bash
./agent-factory load-domain examples/product-grouping
./agent-factory serve --addr 127.0.0.1:8765
```

Then visit `http://127.0.0.1:8765` and sign in with the bootstrap owner token printed by `serve`, or with `AGENT_FACTORY_BOOTSTRAP_TOKEN`. The operator workbench is URL-routed (`/domains/:id/proposals/:propId`, `/cases/:caseId`, `/lessons/:lessonId`, `/patterns`, `/patterns/:id`), tails Durable Streams with persisted offsets, and supports keyboard triage. The review screen shows proposed answers, evidence, checks, and lesson impact in plain language. `GET /healthz` returns `{"ok":true}`. `GET /readyz` checks database connectivity, schema version 18, and MCP health. `GET /metrics` is the Prometheus scrape and requires operator auth once credentials exist. Data routes require that credential.

Connect an approved-change target before Execute:

```bash
./agent-factory serve --addr 127.0.0.1:8765 --http-target warehouse=http://127.0.0.1:9090/apply
```

`quickstart --serve` runs the demo, then serves the UI against `.agent-factory/quickstart.db`. After sign-in, the operator UI includes Identity, Quorum, Standing, Check drafts, Memory, and SSO tabs. Typed clients live in `sdk/go`, `sdk/ts`, and `sdk/python`.

## Trust and failure boundaries

These are the guards the current binary actually enforces.

| Boundary | What the code does |
| --- | --- |
| Bind address | `serve` and `quickstart --serve` default to `127.0.0.1:8765`. Any other bind, including `0.0.0.0`, requires an explicit `--addr`. |
| Auth | Callers send `Authorization: Bearer <token>` or the `agent_factory_session` cookie from `POST /api/auth/login`. Tokens and session cookies are stored as SHA-256 hashes. Named tokens may be scoped, expiring, and revocable. Sessions last 12 hours. Unauthenticated `/api` data routes return `401`. Public paths are `/healthz`, `/readyz`, `/api/openapi.json`, `/api/auth/login`, `/api/auth/oidc`, `/api/auth/oidc/login`, `/api/auth/oidc/callback`, and webhook ingest. `/metrics` requires operator auth when credentials exist. A claimed `actor_id` is ignored. Optional OIDC uses `AGENT_FACTORY_OIDC_ISSUER`, `AGENT_FACTORY_OIDC_CLIENT_ID`, `AGENT_FACTORY_OIDC_CLIENT_SECRET`, `AGENT_FACTORY_OIDC_REDIRECT_URL`, and an explicit `AGENT_FACTORY_OIDC_AUTHORITY_MAP`. Unmapped IdP groups never become `owner` or `policy`. The callback binds `state` to an HttpOnly cookie and redirects to `/`. Named tokens from `POST /api/tokens` can sign in through `POST /api/auth/login`. Token scopes are enforced centrally; a scoped token cannot mint `*`. |
| Session cookie | `HttpOnly`, `SameSite=Strict`, `Path=/`. `Secure` is set when the request is TLS or a trusted proxy sends `X-Forwarded-Proto: https`. Loopback and `AGENT_FACTORY_TRUSTED_PROXIES` are trusted. |
| CSRF / Origin | State-changing `/api` requests with a disallowed `Origin`, or with `Sec-Fetch-Site: cross-site` unless that Origin is listed in `AGENT_FACTORY_ALLOWED_ORIGINS`, return `403`. An empty `Origin` is allowed so non-browser clients can call the API. Webhook ingest skips session auth and this Origin check; it relies on HMAC. |
| Roles | Ranked person authorities are `owner` and `policy` (rank 3), `expert` (2), and `clerk` (1). Domain maps grant actions such as `decide`, `act`, and `policy`. Loading or defining a domain over HTTP needs `owner` once an owner exists. Force-activating a lesson needs `owner` or `policy` plus a non-empty `override_reason`. Authorizing an outside action needs domain `act` or `decide`, or a standing `act` permission. `/api/execute` consumes that stored single-use authorization and does not re-check the caller’s role. Undo needs `act` or `decide`. Add-on install, review, pin, and remove need `owner` or `policy`; a domain-scoped pin also accepts the domain `policy` action. Mode, decision memory, triggers, evaluate, and specialist baseline/promote/disable need `owner` or `policy`. Overriding a failed specialist baseline gate needs `owner`. |
| Webhooks | `POST /api/domains/{id}/triggers/webhook/{trigger_id}` verifies HMAC-SHA256 from `X-AgentFactory-Signature` or `X-Hub-Signature-256`. `X-AgentFactory-Timestamp` is required by default and bound into the MAC. Set `raw_hmac_compat: true` on the trigger to accept a raw-body signature. A timestamped request never falls back to raw-body HMAC. Missing `Idempotency-Key` on raw-HMAC webhooks defaults to `sha256(signature + "." + body)`. Repeated keys return the existing trigger run. |
| Image evidence | Attachments must be `https://` or `data:image/(png\|jpeg\|webp\|gif);base64,...`. `file://`, `javascript:`, SVG, credentials in the URL, private/local hosts, and oversized data URLs are refused. HTTPS images are snapshotted at admit time through the SSRF-safe client so later DNS changes cannot swap the bytes. |
| HTTP path loads | `POST /api/domains/load`, `/api/addons`, and labeled-eval `cases_path` stay inside `AGENT_FACTORY_ALLOWED_ROOT`. When that root is unset, HTTP callers must send inline payloads. Path escape returns `403`. |
| Egress | Add-on HTTP, MCP HTTP, `git+https://` fetches, and image snapshots use one SSRF-safe client. Dial and every redirect hop refuse loopback, RFC1918, `0.0.0.0/8`, link-local `169.254.0.0/16`, CGNAT `100.64.0.0/10`, IPv6 ULA/link-local/mapped IPv4, NAT64 `64:ff9b::/96`, and 6to4 `2002::/16` unless the host is listed in `AGENT_FACTORY_EGRESS_ALLOWLIST`. Cross-origin redirects strip `Authorization` and `Cookie`. |
| Secrets | Tool traces and model snapshots are redacted. Webhook secrets stay out of trigger `spec` JSON. `AGENT_FACTORY_MASTER_KEY` or `AGENT_FACTORY_KMS_KEY_ID` envelope-encrypts `inbound_triggers.secret` and `session_secret` with AES-256-GCM (`enc:v2:`). Legacy `enc:v1:` and plaintext rows still read. `agent-factory db rotate-keys` re-wraps stored secrets. |
| Rate limits | Token buckets apply per IP on login and webhooks and per actor on synchronous LLM routes. Override with `AGENT_FACTORY_RATE_LIMIT_LOGIN`, `AGENT_FACTORY_RATE_LIMIT_WEBHOOK`, and `AGENT_FACTORY_RATE_LIMIT_LLM`. `0` disables a bucket. Wrong HTTP methods return `405`. |
| Outside-action HTTP targets | Operator-configured URLs must use `http` or `https` and include a host. Private and loopback hosts are allowed so local `--http-target` URLs work. The HTTP API cannot register action targets. Optional target `Authorization: Bearer` and extra headers come from operator config. When `hmac_secret` or `hmac_secret_env` is set, Send and Undo sign the body with HMAC-SHA256 (`X-AgentFactory-Signature` bound to `X-AgentFactory-Timestamp`) and send `Idempotency-Key`. `429/502/503/504` retry with bounded backoff before the result is marked `LostReply`. Targets are process-global by name. Default send timeout is 15s. A missing target at execute refuses without consuming the approval. Practice mode never calls the target. Undo runs only for a confirmed, non-shadow delivery whose target implements undo; a second undo returns `409`. |
| MCP | Propose and turn loops may call only tools marked read-only by the operator. A locally loaded domain can mark tools in `read_only_tools`. An HTTP-loaded domain marks a tool read-only only when it is listed in `AGENT_FACTORY_READ_ONLY_TOOLS`. Unmarked tools are blocked during proposal. HTTP domain load refuses a stdio `command` unless it is listed in `AGENT_FACTORY_MCP_COMMAND_ALLOWLIST`, and refuses inline MCP bearer or OAuth secrets. Local operator load may start stdio servers; those processes inherit the process environment. Streamable HTTP servers may set `token`, `token_env`, `headers`, `headers_env`, or `oauth` (OAuth 2.1 client-credentials, refresh-token, or interactive `authorization_code` + PKCE with RFC 9728 protected-resource discovery). HTTP-loaded domains may name only `AGENT_FACTORY_SOURCE_SECRET_*` env vars. The client lists, subscribes, and reads resources, fetches prompts, refreshes tools after `notifications/tools/list_changed`, refreshes resources after `notifications/resources/list_changed`, and restarts a crashed stdio subprocess. Propose advertises read-only `list_mcp_resources` and `read_mcp_resource` tools. Default tool timeout is 15s (`tool_timeout_seconds` or `AGENT_FACTORY_TOOL_TIMEOUT`). MCP HTTP uses the shared SSRF-safe client unless the host is on `AGENT_FACTORY_EGRESS_ALLOWLIST`. Add-on tools must be HTTPS, read-only, and pass the same host checks; add-on stdio is refused. Domain `sources:` may bind `mcp_resource` and `mcp_prompt` snapshots as governed evidence. Interactive login: `POST /api/mcp/oauth/start`, `GET /api/mcp/oauth/callback`, or `agent-factory mcp oauth --domain <id>`. |
| Provider labeling | With no provider configured, the offline provider is used. Offline `quickstart` JSON includes `"mode":"scripted_demo"`. A live provider sets `"mode":"live"`. `GET /api/status` reports the raw provider name, such as `offline`. |

## Live models and per-role routing

With no provider configured, the offline deterministic provider is used. `quickstart` stays offline unless a provider environment variable is set.

OpenRouter example: a fast worker for proposals, stronger models for steward and judge work.

```bash
export AGENT_FACTORY_PROVIDER=openai-compatible
export OPENAI_COMPATIBLE_BASE_URL=https://openrouter.ai/api/v1
export OPENAI_COMPATIBLE_API_KEY="$OPENROUTER_API_KEY"
export OPENAI_COMPATIBLE_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_WORKER_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_STEWARD_MODEL=anthropic/claude-haiku-5.5
export AGENT_FACTORY_JUDGE_MODEL=anthropic/claude-haiku-5.5
export AGENT_FACTORY_MAX_TOKENS=8192
./agent-factory serve --addr 127.0.0.1:8765
```

| Provider | Environment |
| --- | --- |
| OpenAI | `OPENAI_API_KEY`, optional `OPENAI_BASE_URL`, `OPENAI_MODEL`, `OPENAI_MAX_TOKENS` |
| Anthropic | `ANTHROPIC_API_KEY`, optional `ANTHROPIC_MODEL`, `ANTHROPIC_MAX_TOKENS` |
| Google Gemini | `GEMINI_API_KEY` or `GOOGLE_API_KEY`, optional `GEMINI_MODEL`, `GEMINI_MAX_TOKENS` |
| xAI Grok | `XAI_API_KEY`, optional `XAI_MODEL`, `XAI_MAX_TOKENS` |
| OpenAI-compatible | `OPENAI_COMPATIBLE_BASE_URL`, `OPENAI_COMPATIBLE_API_KEY`, `OPENAI_COMPATIBLE_MODEL` |
| Force one | `AGENT_FACTORY_PROVIDER=openai\|anthropic\|gemini\|xai\|openai-compatible\|offline` |

Shared request options:

- `AGENT_FACTORY_MAX_TOKENS` (default `8192`, or `16384` for reasoning models). Provider-specific values such as `OPENAI_COMPATIBLE_MAX_TOKENS` win over the global value. Domain `max_tokens` overrides the provider default for that pack. Truncated completions retry once with a doubled budget, capped at `16384` (`32768` when reasoning tokens are observed), if the case still has budget.
- `AGENT_FACTORY_REASONING_EFFORT` or a provider-specific override. Allowed values: `low`, `medium`, `high`, `minimal`, `none`, `xhigh`. The field is omitted when unset.
- `AGENT_FACTORY_HTTP_TIMEOUT` or `OPENAI_COMPATIBLE_TIMEOUT` (default `90s`; seconds or a duration such as `2m`).
- `AGENT_FACTORY_HTTP_READ_TIMEOUT` (default `180s` when the HTTP timeout is unset). This covers long response-body reads. Transient `unexpected EOF` and body-read deadline errors are retried.
- `AGENT_FACTORY_HTTP_RETRIES` (default `6`). Retryable statuses: 429, 502, 503, 504. Backoff honors `Retry-After` (delta-seconds and HTTP-date), otherwise jittered exponential delay from `AGENT_FACTORY_RETRY_BASE` and capped by `AGENT_FACTORY_RETRY_MAX` (default `60s`). Exhausted provider `429` responses map to HTTP `429`.
- `AGENT_FACTORY_WORKERS` sets `serve` pool size. `0` or `serve --no-workers` disables background workers.

Per-role overrides: `AGENT_FACTORY_WORKER_MODEL`, `AGENT_FACTORY_STEWARD_MODEL`, `AGENT_FACTORY_JUDGE_MODEL`, plus optional `AGENT_FACTORY_<ROLE>_PROVIDER`, `_BASE_URL`, `_API_KEY`, `_MAX_TOKENS`, and `_REASONING_EFFORT`. Unset roles fall back to the global provider.

Propose compiles domain answers into a strict provider `json_schema`. `POST /api/cases/{id}/turns?stream=1` streams SSE tokens. `AGENT_FACTORY_FALLBACK_CHAIN` lists secondary gateways for outage, 429, or 5xx. Token cost uses `unit_costs` when the domain sets them, otherwise the built-in USD catalog.

## Storage

Default: SQLite file `.agent-factory/factory.db`. Override with `AGENT_FACTORY_DB`.

Production: `DATABASE_URL=postgres://...`

| Concern | SQLite | PostgreSQL |
| --- | --- | --- |
| Isolation | WAL, `MaxOpenConns(1)`, process mutex around `Store.Tx`, `_txlock=immediate`, busy retry up to 12 times | `SERIALIZABLE` transactions, serialization retry up to 8 times, `MaxOpenConns(16)` |
| Work claim | `LIMIT 1` under the SQLite write lock | `FOR UPDATE SKIP LOCKED LIMIT 1` |
| Lease | Default 30s (`AGENT_FACTORY_LEASE_SECONDS`). Heartbeat every lease/3, default 10s (`AGENT_FACTORY_HEARTBEAT`). Expired leases return to `ready`. | Same lease and heartbeat settings |
| Schema | Versioned once-only migrations 4–15 under a lock, stamps `schema_version` `15`, promotes hot `records` columns, adds `scheduler_leases`, and stamps `tenant_id` on tenant-scoped tables | Same runner with Postgres advisory locks, `JSONB` bodies, and `LISTEN/NOTIFY` |
| Lifecycle | Request-context tenant scope stamps and strictly filters `tenant_id`. `agent-factory db migrate|status|rollback` manage schema versions. `agent-factory db backup` runs SQLite `VACUUM INTO`. `agent-factory db retain` archives expired rows. | `db backup` requires `pg_dump` and passes `PGPASSWORD` through the environment. Same retention, tenant, and migration commands. |
| Shutdown | `SIGINT`/`SIGTERM` stop HTTP, the scheduler, and the worker pool, then close the factory | Same |

Workers renew the lease while a job runs. Recovery never resends an outside action whose outcome is unknown.

### Partial-failure semantics

**Proposal sets** (`POST /api/proposal-sets/{id}/decide`) settle as one unit. `accept` or `reject` prepares every member first. A pin conflict, failed exact check, or other member refusal holds the whole set and writes no member decisions. The settle itself runs in one store transaction; if that transaction fails, the set is held and no member decision remains. `hold` records the hold without deciding members. One verdict applies to the whole set.

**Bulk decide** (`POST /api/approvals/bulk-decide`) is gated, then applied per proposal. A missing preview, hash mismatch, stale `expected_version`, or incomplete item list refuses the request and applies nothing. After those gates pass, each item is decided on its own. Earlier successes stay applied if a later item fails; the response lists `ok` or `error` per proposal. The preview is then marked used.

## CLI

```text
agent-factory version
agent-factory quickstart [--serve] [--addr 127.0.0.1:8765]
agent-factory serve [--addr 127.0.0.1:8765] [--no-workers] [--targets-config file] [--http-target name=url]
agent-factory status
agent-factory explain <id>
agent-factory lessons
agent-factory load-domain <dir>
agent-factory domain resolve <dir> [--json]
agent-factory domain test <dir> [--json] [--min-exact-match N] [--min-check-pass N] [--require-eval]
agent-factory answer-question <id> [--choice N] [--actor ID]
agent-factory issue-token [--actor ID]
agent-factory evaluate [--live]
agent-factory eval --domain <id> --cases <file.jsonl|json> [--live]
agent-factory addon install --path examples/addons/price-checks
agent-factory addon list
agent-factory addon inspect --name price-checks --version 1.0.0
agent-factory addon pin --domain <id> --name price-checks --version 1.0.0
agent-factory addon remove --name price-checks --version 1.0.0
agent-factory diagnose --domain <id> --window 24h
agent-factory drift --domain <id>
agent-factory drift --domain <id> --attribution
agent-factory backtest-check --draft <id>
agent-factory investigate --domain <id> --question "what patterns explain late deliveries?" --records records.json
agent-factory investigation --id <id> --results
agent-factory investigation-cancel --id <id>
agent-factory reassess-lessons --domain <id>
agent-factory business-value --input score.json
agent-factory benchmark-submit --input submission.json
agent-factory challenge-intake --path benchmarks/challenges/example-late-delivery
agent-factory mcp oauth --domain <id> --server <name>
agent-factory db backup [--out FILE]
agent-factory db retain
agent-factory db rotate-keys
agent-factory db migrate
agent-factory db status
agent-factory db rollback [--to VERSION]
agent-factory proveit catalog
agent-factory stats binomial --k 10 --n 10
python3 benchmarks/proveit/smoke.py
agent-factory --help
```

## HTTP API

Every `/api/...` route is also available as `/api/v1/...`. The tables mark true aliases separately from related routes that use different request bodies.

### Auth and sessions

| Method | Path | Kind | Purpose |
| --- | --- | --- | --- |
| GET | `/healthz` | canonical | Liveness |
| GET | `/readyz` | canonical | Deep readiness: database, schema version 18, MCP health |
| GET | `/metrics` | canonical | Prometheus scrape (`text/plain; version=0.0.4`); operator auth when credentials exist |
| GET | `/api/v1/openapi.json` | canonical | Embedded OpenAPI 3.1 document covering every registered HTTP route |
| GET | `/api/auth/oidc` | canonical | Public OIDC SSO configuration without secrets |
| POST | `/api/auth/login` | canonical | Exchange an API token for an `HttpOnly` `SameSite=Strict` session cookie |
| GET | `/api/auth/me` | canonical | Authenticated principal and role |
| POST | `/api/auth/logout` | canonical | End the session |
| GET | `/api/auth/oidc/login` `/api/auth/oidc/callback` | canonical | Optional OIDC/SSO browser login mapped onto domain authorities |
| GET/POST | `/api/actors` `/api/actors/{id}` | canonical | List, create, or inspect named actors |
| GET/POST | `/api/tokens` | canonical | List or issue named, scoped, expiring tokens. Secrets are shown once |
| DELETE | `/api/tokens/{id}` | canonical | Revoke a named token |
| GET | `/api/sessions` | canonical | List live browser sessions |
| DELETE | `/api/sessions/{id}` | canonical | Revoke a session |
| GET/POST | `/api/standing-permissions` | canonical | List or grant standing permissions |
| GET | `/api/standing-permissions/{id}` `/budget` | canonical | Inspect a standing permission and its earned-autonomy error budget |
| POST | `/api/standing-permissions/{id}/withdraw` `/extend` | canonical | Withdraw a standing permission or extend freedom after random review |
| GET | `/api/review/queue` | canonical | Authority- and skill-filtered review queue sorted by risk, doubt, and age |
| GET | `/api/review/calibration` | canonical | Inter-reviewer raw agreement, Cohen's kappa, and ambiguous cases |
| POST | `/api/review/tick` | canonical | Expire leases, track expert time, and escalate SLA breaches |
| GET | `/api/overrides` | canonical | Pending two-person force overrides |
| POST | `/api/overrides/{id}/cosign` | canonical | Second distinct actor/session signs a force override |

### Domains and add-ons

| Method | Path | Kind | Purpose |
| --- | --- | --- | --- |
| POST | `/api/domains/load` | canonical | Load a folder path under `AGENT_FACTORY_ALLOWED_ROOT` or an inline domain definition. Resolves `extends` for a folder path. Inline `extends` is refused. |
| POST | `/api/define` | related | Define a domain from a `DefineInput` JSON body. Same owner gate and HTTP stdio refusal as load; not a path-load alias. |
| GET | `/api/domains` `/api/domains/{id}` | canonical | Loaded domains, including `extends` and `provenance` when present |
| POST | `/api/domains/{id}/mode` | canonical | Set `live` or `practice` (`shadow` maps to `practice`) |
| POST | `/api/domains/{id}/evaluate` | canonical | Score labeled past cases and persist the run |
| POST | `/api/domains/{id}/decision-memory` | canonical | Toggle similar-case decision memory |
| GET/POST | `/api/domains/{id}/memory` | canonical | Read or set virtual `/memories` and `governance_mode` |
| GET | `/api/memories` `/api/memories/{id}` | canonical | List or inspect governed memory records |
| POST | `/api/mcp` | canonical | JSON-RPC `resources/list` and `resources/read` for `memory://` URIs |
| GET/POST | `/api/domains/{id}/triggers` | canonical | List or save schedule and webhook triggers |
| GET/POST | `/api/domains/{id}/pipelines` | canonical | Read or replace downstream pipeline links |
| GET/POST | `/api/addons` `/api/addons/{name}` | canonical | Install, inspect, review, pin, or remove versioned add-ons |
| GET/POST | `/api/domains/{id}/addons` | canonical | List or pin/unpin add-ons for one domain |

### Cases and evidence

| Method | Path | Kind | Purpose |
| --- | --- | --- | --- |
| POST | `/api/admit` | canonical | Open a case; optional inline `evidence`/`observations`, `images`, `input`, `metadata`, and `auto_advance` |
| POST | `/api/cases` | alias | Same admit handler as `POST /api/admit` |
| GET | `/api/cases` | canonical | List cases |
| GET | `/api/cases/{id}` | canonical | One case, including conversation messages and tool-call traces |
| GET | `/api/cases/{id}/lineage` | canonical | End-to-end case lineage across linked domains |
| GET/POST | `/api/cases/{id}/board` | canonical | Append-only case board with `@mentions`. POST requires decide, policy, or owner authority |
| GET | `/api/cases/{id}/board/stream` | canonical | Server-sent board updates |
| GET | `/api/cases/{id}/roster` `/trajectory` | canonical | Specialist roster and convergence replay |
| POST | `/api/cases/{id}/turns` | canonical | Append a user message and run the MCP tool loop |
| POST | `/api/cases/{id}/claim` `/claim/renew` `/claim/release` | canonical | Acquire, renew, or release a reviewer lease |
| PUT/POST/GET | `/api/v1/streams/events` `/domains/{id}/events` `/cases/{id}` | canonical | Durable Streams catch-up, long-poll, and SSE with producer idempotency |
| GET | `/api/v1/events/stream` | alias | SSE alias of the global events stream |
| GET | `/api/deferred` | canonical | List pending deferred tool requests |
| POST | `/api/deferred/{id}/resolve` | canonical | Resume a paused tool call with a `DeferredToolResult` |
| POST | `/api/observe` | canonical | Registered sources, or inline evidence with `present` `absent` `unknown` `failed` |
| GET | `/api/explain/{id}` | canonical | Record-backed explanation |

### Decisions and pins

| Method | Path | Kind | Purpose |
| --- | --- | --- | --- |
| POST | `/api/propose` `/api/check` `/api/decide` | canonical | Answer, check, decide. Multi-field proposals accept `field_decisions`. `pin: true` keeps the human value pinned |
| GET | `/api/proposals` `/api/conflicts` | canonical | Lists |
| GET/POST | `/api/pins` `/api/domains/{id}/pins` | canonical | List or create human-decision pins |
| DELETE | `/api/pins/{id}` | canonical | Release a pin |
| POST | `/api/pins/{id}/release` | alias | Release a pin |
| GET | `/api/approvals/groups` | canonical | Group similar pending proposals |
| POST | `/api/approvals/bulk-preview` `/api/approvals/bulk-decide` | canonical | Preview every change, then settle the group |
| GET/POST | `/api/proposal-sets` | canonical | List or create a coherent multi-item set |
| POST | `/api/proposal-sets/{id}/decide` | canonical | Approve, reject, or hold the set atomically |
| POST | `/api/feedback` | canonical | Record feedback. `domain_id` is enough when `case_id` is omitted. An authorized `correction` becomes the accepted answer. |
| POST | `/api/corrections` | related | Dedicated correction route. Requires `correction`. Defaults empty `words` to `authorized correction`. |

### Outside actions and webhooks

| Method | Path | Kind | Purpose |
| --- | --- | --- | --- |
| POST | `/api/preview` `/api/authorize` `/api/execute` `/api/settle` | canonical | Outside-action lifecycle. Authorize accepts `standing_permission_id` and `expires_hours`. High-risk two-person domains leave the first authorization `pending_second_approval` until `POST /api/authorizations/{id}/cosign` by a distinct actor and session. Force overrides on those domains also wait for a second distinct actor/session. Settle accepts `outcome` `confirmed` or `did_not_happen` and requires `act` or `decide`. |
| POST | `/api/authorizations/{id}/cosign` | canonical | Second-person approval for a pending high-risk authorization |
| GET | `/api/actions` | canonical | List actions |
| GET | `/api/deliveries` | alias | Same list handler as `GET /api/actions` |
| POST | `/api/deliveries/{id}/verify` `/undo` | canonical | Read back a delivered change or reverse it when the target supports undo |
| POST | `/api/actions/{id}/verify` `/undo` | alias | Rewritten to the matching `/api/deliveries/{id}/...` handler |
| POST | `/api/domains/{id}/triggers/webhook/{trigger_id}` | canonical | Signed webhook ingestion with idempotency |

### Lessons and replay

| Method | Path | Kind | Purpose |
| --- | --- | --- | --- |
| POST | `/api/lessons/confirm-understanding` | canonical | Confirm the captured lesson statement and scope |
| POST | `/api/feedback/confirm` | alias | Same handler as `/api/lessons/confirm-understanding` |
| POST | `/api/lessons/classify` `/prepare-activation` `/assess` `/preview-activation` `/activate` `/pause` `/withdraw` | canonical | Lesson lifecycle. Assess accepts `held_out_case_ids` and `include_proposed` and rejects caller-supplied scores. Judgment replay uses a log-space binomial sign test, split-half noise floors, field diffs, recorded tool traces, images, and decision memory. Judgment lessons may pass with bounded harm; policy lessons fail any out-of-scope regression. Preview figures come from the system assessment. Activate returns 409 unless a fresh replay assessment and judge verdict pass, or `force: true` with `override_reason` from an owner or policy actor |
| POST | `/api/lessons/reassess` | canonical | Reassess stored lessons with the stable significance test |
| GET/POST | `/api/domains/{id}/holdout-split` | canonical | Immutable discovery, validation, and final test partitions |
| GET | `/api/domains/{id}/discovery-cases` | canonical | Discovery-partition cases only; validation and test records stay hidden |
| POST | `/api/discovery-runs` | canonical | Start a hypothesis family for multiple-comparison control |
| GET | `/api/discovery-runs/{id}` | canonical | Raw and adjusted p-values for every recorded hypothesis |
| POST | `/api/patterns/validate` | canonical | Holdout, harm, FDR, and matched-control validation for a candidate pattern |
| GET | `/api/patterns` | canonical | List discovered and submitted patterns for review |
| GET | `/api/patterns/{id}` | canonical | Read a pattern validation or review record |
| POST | `/api/patterns/{id}/review` | canonical | Approve, reject, annotate, investigate, pause, or withdraw a pattern |
| GET | `/api/patterns/{id}/audit` | canonical | Pattern review audit trail |
| POST | `/api/patterns/monitor` | canonical | Revalidate confirmed patterns and emit expiry alerts |
| GET/POST | `/api/findings` | canonical | List or submit an untrusted finding with evidence |
| GET | `/api/findings/{id}` | canonical | Read a finding and its validation status |
| GET | `/api/pattern-alerts` | canonical | List pattern weakening and expiry alerts |
| POST | `/api/pattern-alerts/{id}/ack` | canonical | Acknowledge a pattern alert |
| GET | `/api/lessons/replay-progress` | canonical | Held-out replay progress for `lesson_id` |
| POST | `/api/questions/{id}/answer` | canonical | Resolve an `asked` clarification and resume lesson capture |
| GET | `/api/lessons` | canonical | List lessons |
| POST | `/api/domains/{id}/diagnose` | canonical | On-demand `MineGaps` for a lookback `window`, or `Diagnose` when `failed` case ids are supplied |
| GET | `/api/gaps` `/api/gaps/{id}` | canonical | Persisted mined gaps |
| POST | `/api/gaps/{id}/draft` | canonical | Steward draft of a captured lesson or declarative check from a gap |
| GET | `/api/check-drafts` | canonical | Steward check drafts awaiting confirmation |
| POST | `/api/check-drafts/{id}/confirm` | canonical | Backtest the draft against historical decisions, then confirm it into a new domain configuration |
| POST | `/api/check-drafts/{id}/backtest` `/api/checks/backtest` | canonical | Score a candidate check: precision, recall, false-positive/false-negative rates, and decision flips. These reports set `historical_cutoff_enforced: false` |
| GET/POST | `/api/outcomes` `/api/outcomes/batch` `/api/outcomes/pull` | canonical | Ingest realized actuals, batches, or a scheduled source pull and join them to live predictions |
| GET | `/api/predictions` `/api/calibration` | canonical | List persisted live predictions and forecast calibration, including censored and unmatched counts |
| GET/POST | `/api/backtests` `/api/backtests/{id}` `/api/backtests/rolling` | canonical | Point-in-time and rolling-origin forecast backtests with an as-of cutoff |
| GET/POST | `/api/generality` `/api/generality/{id}` | canonical | Cross-field generality index and per-pack results |
| GET/POST | `/api/learning-curves` `/api/learning-curves/{id}` `/api/learning-curves/{id}/resume` | canonical | Chronological learning-curve replay against a frozen copy |
| GET | `/api/drift` `/api/domains/{id}/drift` | canonical | Rolling live harm per lesson and standing permission. Pass `attribution=1` for leave-one-out marginal harm |
| GET | `/api/drift/attribution` | canonical | Leave-one-out drift attribution across active lessons, checks, and rules |
| POST | `/api/mcp/oauth/start` | canonical | Start interactive OAuth 2.1 authorization-code + PKCE for a domain MCP server |
| GET | `/api/mcp/oauth/callback` | canonical | Finish the MCP OAuth callback and store tokens |
| GET | `/api/circuit-breakers` | canonical | Automatic pause events after live harm breached `h_max` |
| POST | `/api/investigations` | canonical | Start a dataset-level discovery run without creating per-item cases |
| GET | `/api/investigations` `/api/investigations/{id}` `/api/investigations/{id}/results` | canonical | List investigations, read status, and fetch ranked patterns or `no_pattern` |
| POST | `/api/investigations/{id}/cancel` | canonical | Cancel a queued or running investigation |
| GET/POST | `/api/investigations/{id}/findings` | canonical | Read or challenge the shared discovery blackboard |
| GET | `/api/investigations/{id}/hypotheses` `/rounds` `/partitions` | canonical | Read the tried-hypothesis ledger, coordinator rounds, and search partitions |
| GET | `/api/hypotheses` | canonical | List durable hypotheses for a domain or investigation |
| GET | `/api/proveit/catalog` | canonical | List Prove It domains and sealed-holdout commitments |
| GET/POST | `/api/proveit/baselines` | canonical | List or record baseline comparison runs |
| GET | `/api/proveit/baselines/{id}` | canonical | Read one baseline comparison run |
| GET/POST | `/api/proveit/holdouts` | canonical | List sealed holdouts, freeze a release, or request access |
| GET | `/api/proveit/holdouts/{id}` | canonical | Read one domain holdout commitment and access log |
| GET/POST | `/api/proveit/fdr-gate` | canonical | Read or score the 5% false-discovery gate |
| POST | `/api/proveit/release-gate` | canonical | Evaluate sealed holdouts and the FDR gate for a release |
| POST | `/api/proveit/discover` | canonical | Run Agent Factory discovery and holdout confirmation |
| GET | `/api/proveit/scorecards` `/api/proveit/scorecard` `/api/proveit/scorecard/{version}` | canonical | List or read a published Prove It scorecard |
| POST | `/api/proveit/scorecard` | canonical | Generate a Prove It scorecard from recorded results |
| POST | `/api/stats/binomial` | canonical | Compute `learning.BinomialTail` |
| POST | `/api/stats/adjust` | canonical | Adjust a p-value family with the shared FDR correction |
| POST | `/api/stats/slice-search` | canonical | Run the SQL `GROUP BY` slice-search baseline |
| GET/POST | `/api/business-value` `/api/business-value/{id}` | canonical | Score or read modeled retail dollars and analyst hours |
| GET/POST | `/api/benchmarks/submissions` `/api/benchmarks/submissions/{id}` | canonical | Write or read local public-benchmark upload files |
| POST | `/api/benchmarks/submissions/{id}/status` `/api/benchmarks/status/refresh` | canonical | Record or refresh submission status without uploading |
| GET/POST | `/api/challenges/packs` `/api/challenges/packs/{id}` | canonical | Intake or read an adversarial domain pack |
| POST | `/api/challenges/packs/{id}/evaluate` | canonical | Evaluate an accepted pack in an isolated environment |
| GET | `/api/challenges/plan` | canonical | List accepted packs for generality and false-discovery evaluation |
| GET | `/api/notifications` | canonical | Owner notification events |

### Admin and health

| Method | Path | Kind | Purpose |
| --- | --- | --- | --- |
| GET | `/api/status` | canonical | Case counts, provider name, and token usage totals. Requires authentication |
| GET | `/api/metrics` | alias | Same payload as `GET /api/status` |
| GET | `/metrics` | canonical | Prometheus process metrics |
| GET | `/api/shadow` `/api/shadow/summary` | canonical | Practice-mode shadow records and comparison summary |
| POST | `/api/shadow/outcomes` | canonical | Record real outcomes for shadow comparison |
| GET | `/api/specialists` | canonical | Specialist-team status |
| POST | `/api/specialists/baseline` | canonical | Replay recorded cases against the single-agent baseline |
| POST | `/api/specialists/gate` | alias | Same handler as `/api/specialists/baseline` |
| POST | `/api/specialists/promote` `/disable` | canonical | Promote or disable specialist teams |

Inline observe example:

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

## Domains and MCP

Starter templates live in `examples/`. Each folder has `domain.yaml`, `schema.json`, `policies.yaml`, and `SKILL.md`. A pack may `extends` a local folder or a pinned `git+https://` base; `agent-factory domain resolve <dir>` prints the merged manifest, `SKILL.md`, and provenance. External tools connect through the MCP client over stdio (`2024-11-05` newline-delimited JSON-RPC) or Streamable HTTP. See [docs/DOMAIN_AUTHORING.md](docs/DOMAIN_AUTHORING.md).

Domains may declare composable `capabilities` that bundle tools, instructions, lifecycle hooks, and `compaction_survival` keys. Capabilities with `defer_loading: true` stay out of the first tool list until the worker calls `search_capabilities` or `load_capability`. Unloading a capability emits a `ToolAvailabilityDelta` and later calls to withdrawn tools are refused, including after compaction. After a compaction pass, `CompactionSurvival` re-injects the active plan, ownership brief, and case constraints.

The worker loop compacts context in three lossless tiers when fill crosses `harness.compaction_trigger` (default 0.8) toward `harness.compaction_target` (default 0.5): clamp and clear stale tool payloads, write a structured checkpoint that keeps evidence IDs and artifact handles, then enforce a hard ceiling that keeps the system prompt, citations, and survival state. Oversized tool outputs spill to durable `artifact` records; the prompt keeps a preview plus `artifact_id`, and `read_artifact` pages byte slices. Tool schemas stay sorted so the system prefix remains cache-stable; a changed prefix emits a `cache_bust` event.

Runtime self-healing stays inside the same read-only tool and budget boundaries. `DetectLoops` nudges identical, oscillating, or error loops and stops if the loop continues. `RepairToolArguments` fixes minor JSON and schema mismatches, then returns the exact validation error for one bounded retry. A configured `AGENT_FACTORY_FALLBACK_MODEL` (or `AGENT_FACTORY_FALLBACK_PROVIDER`) takes over after a refusal, empty output, or unrecoverable provider error when the case still has budget. Near `max_tool_steps` or token caps, `WrapUpAtLimits` asks the worker to synthesize the best evidence-backed answer.

## Real-World Benchmarks (`v0.9.0`)

The completed v0.9.0 baseline sweep scored 12 real-world phases on an 8-cell OpenRouter split-role matrix (worker vs steward/arbiter/judge). Single-shot phases 1–5 and 7–12: **4851/5360 = 90.5%**. Phase 6 τ-bench Retail multi-turn MCP: **78/80 = 97.5%**. Full methodology is in [benchmarks/README.md](benchmarks/README.md). Per-cell tables are in [benchmarks/V0.9.0_MASTER_SCORECARD.md](benchmarks/V0.9.0_MASTER_SCORECARD.md). Current-tree fixtures and the governed-learning scorecard are in [benchmarks/fixtures](benchmarks/fixtures) and [benchmarks/V1.1.0_POSTFIX_SCORECARD.md](benchmarks/V1.1.0_POSTFIX_SCORECARD.md).

Phase 13 adds pattern finding and root-cause discovery. The planted-pattern harness injects known failure modes from a seed and grades the exact slice and mechanism. A random-data null control expects no confirmed pattern. Ticketing, inventory, and forecasting dataset manifests live under [benchmarks/phase13](benchmarks/phase13/README.md). The offline oracle gate is in [benchmarks/PHASE13_OFFLINE_SCORECARD.md](benchmarks/PHASE13_OFFLINE_SCORECARD.md). CI runs `python3 benchmarks/phase13/harness/smoke.py` with no network or LLM calls.

| Phase | Domain | v0.9.0 | Accuracy |
| --- | --- | --- | --- |
| 1 | Retail & catalog (ESCI, OFF, WDC) | 546/640 | 85.3% |
| 2 | Health & wellness (DSLD, openFDA, PubMedQA) | 578/600 | 96.3% |
| 3 | Supply chain (FreshRetailNet, SupplyGraph) | 399/400 | 99.8% |
| 4 | Cybersecurity (AgentDojo, CTI, SOC) | 598/600 | 99.7% |
| 5 | Finance (FinQA, FinAgent) | 364/400 | 91.0% |
| 6 | τ-bench Retail multi-turn MCP (10 tasks × 8 cells) | 78/80 | 97.5% |
| 7 | Last-mile delivery (Amazon route, LaDe delivery, LaDe pickup) | 503/672 | 74.9% |
| 8 | Freight routing (MCP solver tools) | 238/240 | 99.2% |
| 9 | Ticketing & store ops (Bitext, store ops, ticket priority) | 572/672 | 85.1% |
| 10 | LIA & store availability | 218/224 | 97.3% |
| 11 | Assortment optimization (MCP solver tools) | 237/240 | 98.8% |
| 12 | CID dedup, feed repair, taxonomy | 598/672 | 89.0% |
| 13 | Pattern finding and root-cause discovery | offline oracle gate | planted recovery and null control |

## Documentation

| Doc | Contents |
| --- | --- |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | System, request-flow, learning, ER, and state-machine diagrams |
| [DESIGN.md](DESIGN.md) | Sixteen builder decisions and why they were chosen |
| [docs/DOMAIN_AUTHORING.md](docs/DOMAIN_AUTHORING.md) | Annotated domain files, `extends`, inline evidence, MCP |
| [docs/CUSTOMIZING.md](docs/CUSTOMIZING.md) | Providers, PostgreSQL, UI, per-role routing |
| [docs/PROPERTIES.md](docs/PROPERTIES.md) | P1–P13 property tests |
| [docs/evaluation.md](docs/evaluation.md) | Offline evaluation harness |
| [benchmarks/README.md](benchmarks/README.md) | Real-world benchmark methodology, including Phase 13 |
| [benchmarks/V0.9.0_MASTER_SCORECARD.md](benchmarks/V0.9.0_MASTER_SCORECARD.md) | v0.9.0 master scorecard |
| [benchmarks/V1.1.0_POSTFIX_SCORECARD.md](benchmarks/V1.1.0_POSTFIX_SCORECARD.md) | In-tree post-fix and governed-learning scorecard |
| [benchmarks/phase13/README.md](benchmarks/phase13/README.md) | Phase 13 planted-pattern harness and dataset manifests |
| [benchmarks/PHASE13_OFFLINE_SCORECARD.md](benchmarks/PHASE13_OFFLINE_SCORECARD.md) | Phase 13 offline oracle gate |
| [benchmarks/PROVEIT_SCORECARD.md](benchmarks/PROVEIT_SCORECARD.md) | Latest Prove It release scorecard |
| [docs/proveit.md](docs/proveit.md) | v1.3.0 Prove It overview for issues #492–#499 |
| [docs/HANDOVER.md](docs/HANDOVER.md) | Run, test, known limits |
| [docs/RELEASING.md](docs/RELEASING.md) | `make release-prep`; tag release with `-ldflags`; full-history scorecard verify; dispatch an existing tag |
| [AGENTS.md](AGENTS.md) | Canonical instructions for humans and coding agents |
| [llms.txt](llms.txt) | Short map for language models |

## Verify

```bash
make build
make test
make check-docs
make check
```

The documented web command used by CI is:

```bash
npm ci && npm run typecheck && npm run build
```

`python3 scripts/check_agent_docs.py` is the same check as `make check-docs`. `go test -race ./...` is the same suite as `make test`.

## License

MIT. See `LICENSE`.
