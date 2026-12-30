# Customizing

Fork the repository, keep the Go foundation free of field-specific names, and change domains, providers, storage, or the UI.

```bash
git clone https://github.com/idristarwala/agent-factory
cd agent-factory
```

## Change a domain

Copy a folder under `examples/`, edit `domain.yaml`, `schema.json`, `policies.yaml`, and `SKILL.md`, then load that folder:

```bash
./agent-factory load-domain path/to/my-domain
```

Or `POST /api/domains/load` with `{"path":"path/to/my-domain"}`. A child pack may set `extends: ../base-domain`. Inspect the merge with `agent-factory domain resolve path/to/my-domain`. Gate the pack with `agent-factory domain test path/to/my-domain`. Full field notes are in [DOMAIN_AUTHORING.md](DOMAIN_AUTHORING.md).

Do not add field names to `internal/engine`. Offline behavior belongs in `offline_rules`. Live behavior belongs in `SKILL.md` plus active lessons.

## Change a provider

Set the environment variables in [README.md](../README.md). To force the offline provider:

```bash
AGENT_FACTORY_PROVIDER=offline ./agent-factory quickstart
```

### OpenAI

```bash
export OPENAI_API_KEY=...
export OPENAI_MODEL=gpt-4o-mini
# optional: OPENAI_BASE_URL, OPENAI_MAX_TOKENS, OPENAI_REASONING_EFFORT
```

### Anthropic

```bash
export ANTHROPIC_API_KEY=...
export ANTHROPIC_MODEL=claude-3-5-haiku-latest
```

Native Anthropic calls send image evidence as base64 source blocks, lift `system` prompts to the top-level Messages field, and coalesce parallel tool results into one user message.

### Gemini

```bash
export GEMINI_API_KEY=...   # or GOOGLE_API_KEY
export GEMINI_MODEL=gemini-2.0-flash
```

Native Gemini calls send image evidence as `inlineData` parts, lift system prompts into `systemInstruction`, read token counts from `usageMetadata`, and send the API key in the `x-goog-api-key` header.

### xAI

```bash
export XAI_API_KEY=...
export XAI_MODEL=grok-2-latest
```

### OpenRouter and other OpenAI-compatible gateways

```bash
export AGENT_FACTORY_PROVIDER=openai-compatible
export OPENAI_COMPATIBLE_BASE_URL=https://openrouter.ai/api/v1
export OPENAI_COMPATIBLE_API_KEY=...
export OPENAI_COMPATIBLE_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_MAX_TOKENS=8192
export AGENT_FACTORY_HTTP_TIMEOUT=90s
```

OpenAI-style Propose calls send `max_tokens` and a strict `response_format.json_schema` compiled from the domain answers. Set `AGENT_FACTORY_MAX_TOKENS_FIELD=max_completion_tokens` or `AGENT_FACTORY_USE_MAX_COMPLETION_TOKENS=1` when a gateway requires `max_completion_tokens`; `OPENAI_MAX_TOKENS_FIELD`, `OPENAI_COMPATIBLE_MAX_TOKENS_FIELD`, and `AGENT_FACTORY_<ROLE>_MAX_TOKENS_FIELD` override the global field. Extra request headers come from `AGENT_FACTORY_PROVIDER_HEADERS`, `OPENAI_HEADERS`, `ANTHROPIC_HEADERS`, `GEMINI_HEADERS`, `XAI_HEADERS`, `OPENAI_COMPATIBLE_HEADERS`, or `AGENT_FACTORY_<ROLE>_HEADERS` as a JSON object or `Name: Value` pairs. Header values are treated as secrets and are never logged or returned by the API. Native Gemini contents always include `role`. If the gateway rejects the schema, the client retries with `json_object` and then without `response_format`. Optional `reasoning_effort` is sent only when configured. `AGENT_FACTORY_FALLBACK_CHAIN` lists secondary `kind` or `kind:model` hops used on outage, timeout, 429, or 5xx.

## Per-role providers

`worker` answers Propose. `steward` interprets feedback. `judge` adds notes during Assess. Each role can override model, provider, base URL, key, max tokens, reasoning effort, extra headers, and the completion-token field name.

Fast worker plus stronger steward and judge, all through OpenRouter:

```bash
export AGENT_FACTORY_PROVIDER=openai-compatible
export OPENAI_COMPATIBLE_BASE_URL=https://openrouter.ai/api/v1
export OPENAI_COMPATIBLE_API_KEY=...
export OPENAI_COMPATIBLE_MODEL=google/gemini-2.5-flash-lite

export AGENT_FACTORY_WORKER_PROVIDER=openai-compatible
export AGENT_FACTORY_WORKER_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_WORKER_MAX_TOKENS=2048

export AGENT_FACTORY_STEWARD_PROVIDER=openai-compatible
export AGENT_FACTORY_STEWARD_MODEL=anthropic/claude-haiku-5.5
export AGENT_FACTORY_STEWARD_MAX_TOKENS=8192

export AGENT_FACTORY_JUDGE_PROVIDER=openai-compatible
export AGENT_FACTORY_JUDGE_MODEL=anthropic/claude-haiku-5.5
export AGENT_FACTORY_JUDGE_REASONING_EFFORT=medium
```

A role can also point at a native provider:

```bash
export AGENT_FACTORY_WORKER_PROVIDER=gemini
export AGENT_FACTORY_WORKER_MODEL=gemini-2.0-flash
export AGENT_FACTORY_STEWARD_PROVIDER=anthropic
export AGENT_FACTORY_STEWARD_MODEL=claude-3-5-haiku-latest
export AGENT_FACTORY_JUDGE_PROVIDER=openai
export AGENT_FACTORY_JUDGE_MODEL=gpt-4o
```

Unset roles fall back to the global provider. `AGENT_FACTORY_MAX_TOKENS` defaults to 8192, or 16384 for reasoning models. Domain `max_tokens` can override that budget. A truncated completion retries once with a doubled budget, capped at 16384 or 32768 when reasoning tokens are observed, if the case still has budget. If that retry is still truncated, Propose makes one compact recovery call with reasoning effort `none` and refuses a still-incomplete answer. `AGENT_FACTORY_HTTP_TIMEOUT` defaults to 90s. When that timeout is unset, `AGENT_FACTORY_HTTP_READ_TIMEOUT` defaults to 180s so a long completion can finish reading the body. Transient body-read errors such as unexpected EOF are retried. `AGENT_FACTORY_HTTP_RETRIES` defaults to 6. Retryable statuses are 429, 502, 503, and 504. Backoff honors `Retry-After` (delta-seconds and HTTP-date), otherwise exponential delay from `AGENT_FACTORY_RETRY_BASE` (default 200ms) with jitter, capped by `AGENT_FACTORY_RETRY_MAX` (default 60s). HTTP 429 without `Retry-After` starts at one second unless `AGENT_FACTORY_RETRY_BASE` is set. Exhausted provider rate limits map to HTTP 429.

The configuration record stores the provider name and the three role model ids under `models.worker`, `models.steward`, and `models.judge`.

## Change storage

SQLite WAL is the default. The file is `.agent-factory/factory.db` unless `AGENT_FACTORY_DB` is set.

Security-related environment: `AGENT_FACTORY_ALLOWED_ROOT` confines HTTP filesystem loads, `AGENT_FACTORY_EGRESS_ALLOWLIST` permits named private MCP or add-on hosts, `AGENT_FACTORY_MASTER_KEY` or `AGENT_FACTORY_KMS_KEY_ID` envelope-encrypts webhook and session secrets, `AGENT_FACTORY_TENANT_ID` optionally isolates rows, `AGENT_FACTORY_TRUSTED_PROXIES` lists proxies allowed to set `X-Forwarded-Proto`, and `AGENT_FACTORY_RATE_LIMIT_LOGIN`, `AGENT_FACTORY_RATE_LIMIT_WEBHOOK`, and `AGENT_FACTORY_RATE_LIMIT_LLM` override token-bucket limits. Retention uses `AGENT_FACTORY_RETENTION_EVENTS`, `AGENT_FACTORY_RETENTION_WORK`, `AGENT_FACTORY_RETENTION_SESSIONS`, `AGENT_FACTORY_RETENTION_IDEMPOTENCY`, and `AGENT_FACTORY_ARCHIVE_DIR` or `AGENT_FACTORY_ARCHIVE_S3_BUCKET`.

PostgreSQL multi-node:

```bash
export DATABASE_URL=postgres://user:pass@host:5432/agent_factory?sslmode=disable
./agent-factory serve --addr 127.0.0.1:8765
```

Each node opens the same database. PostgreSQL transactions are serializable and retry serialization failures. Work claiming uses `FOR UPDATE SKIP LOCKED`, so two nodes do not lease the same ready row. Fencing tokens reject a late worker after a lease expires. `Recover` on process start marks in-flight `sent` actions `unknown` and returns expired leases to `ready`.

Run the storage tests against Postgres:

```bash
DATABASE_URL=postgres://agent:agent@127.0.0.1:5432/agent_factory?sslmode=disable \
  go test -p 1 ./internal/store ./internal/engine
```

Keep the five strict boundaries atomic when you change storage: single-use authorizations, durable send intentions, config activation, one decision per proposal, budget reservation.

## Change the UI

Edit `web/src`, then:

```bash
make web
```

`make web` copies the production bundle into `internal/webui/dist`. CI rebuilds `web/` and fails if that embed directory is stale.

The same steps without Make:

```bash
cd web && npm ci && npm run typecheck && npm run build
mkdir -p internal/webui/dist && cp -a web/dist/. internal/webui/dist/
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
```

`make build` rebuilds the UI and the Go binary. `serve` fails if the embedded UI is still the placeholder.

The SPA talks only to the HTTP API. Sign in with an API token or Sign in with SSO. Identity, Quorum, Standing, Check drafts, Memory, and SSO tabs manage governance APIs. Authority stays on the server. Review cards show the proposed answer, confidence, checks, and evidence in plain language. People can accept, reject, submit a corrected answer, leave feedback, inspect a candidate lesson, and approve or reject it. The Practice tab toggles shadow mode and compares recorded payloads with real outcomes. The Specialists tab shows traces, budget use, and the single-agent baseline gate. Explain reads stored evidence, including `present`, `absent`, `unknown`, and `failed`.

## Connect an action target

Approved changes reach a real system only through a registered target. Configure one without editing `internal/`:

```bash
./agent-factory serve --http-target warehouse=http://127.0.0.1:9090/apply
./agent-factory serve --targets-config .agent-factory/targets.yaml
```

`targets.yaml`:

```yaml
targets:
  - name: warehouse
    kind: http
    url: http://127.0.0.1:9090/apply
    state_url: http://127.0.0.1:9090/state
    lookup_url: http://127.0.0.1:9090/lookup
  - name: mcp-apply
    kind: mcp
    transport: http
    url: http://127.0.0.1:9091/mcp
    tool: apply_change
```

Environment: `AGENT_FACTORY_TARGETS_CONFIG`, `AGENT_FACTORY_HTTP_TARGET=name=url`, `AGENT_FACTORY_HTTP_TARGET_URL`. Operator-loaded domain folders may declare `action_targets`. The HTTP API refuses `action_targets` so a caller cannot point the process at an arbitrary URL.

Custom Go binaries import `github.com/idristarwala/agent-factory/pkg/factory`, `pkg/target`, and `pkg/source`, then call `RegisterTarget` and `RegisterSource`.

If execute runs with no target registered, the engine refuses and leaves the approval unused so the send can be retried after a target is configured.

## Swarm Case Board UI

On a multi-specialist case, open case detail to use the Swarm / Case Board view. Board shows the live ordered feed, `@mention` badges, verifier challenges, and operator steer. Roster shows specialists, model, ownership scope, tool status, and tokens. Graph replays brief → findings → verifier checks → proposal or decision. The UI reads `GET /api/cases/{id}/board` and `GET /api/cases/{id}/board/stream`.

## Change checks or sources in process

Default checks are `format`, `allowed`, and `citations`. A skipped check is `could_not_tell`, never `passed`. Register a `source.Source` with `Factory.RegisterSource` or `pkg/factory.RegisterSource`, and a `target.Target` with `Factory.RegisterTarget` or `pkg/factory.RegisterTarget`, when Observe or Execute must talk to a real system. Domain folders may also declare connector `sources:` without Go code. Domain `mcp` servers are connected on load. `AGENT_FACTORY_MAX_TOOL_STEPS` (default 15) and `AGENT_FACTORY_TOOL_TIMEOUT` bound the worker tool loop. Shared checks and read-only HTTP tools can also be installed as versioned add-ons and pinned to a domain. See [DOMAIN_AUTHORING.md](DOMAIN_AUTHORING.md).
