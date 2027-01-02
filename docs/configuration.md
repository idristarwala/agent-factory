# Configuration

Agent Factory is configured with environment variables and command flags. With nothing set, it uses the offline provider, a local SQLite file, and `127.0.0.1:8765`.

- [Model providers](#model-providers)
- [Models per role](#models-per-role)
- [Request options](#request-options)
- [Storage](#storage)
- [Goal builds](#goal-builds)
- [Pattern tools](#pattern-tools)
- [Workers](#workers)
- [Server and network](#server-and-network)
- [Secrets and signatures](#secrets-and-signatures)
- [Retention and backup](#retention-and-backup)
- [Logs, metrics, and traces](#logs-metrics-and-traces)

## Model providers

Set the variables for one provider:

| Provider | Variables |
| --- | --- |
| OpenAI | `OPENAI_API_KEY`, optional `OPENAI_BASE_URL`, `OPENAI_MODEL`, `OPENAI_MAX_TOKENS` |
| Anthropic | `ANTHROPIC_API_KEY`, optional `ANTHROPIC_MODEL` (default `claude-haiku-5-5`), `ANTHROPIC_MAX_TOKENS` |
| Google Gemini | `GEMINI_API_KEY` or `GOOGLE_API_KEY`, optional `GEMINI_MODEL` (default `gemini-3.5-flash-lite`), `GEMINI_MAX_TOKENS` |
| xAI | `XAI_API_KEY`, optional `XAI_MODEL` (default `grok-4.3`), `XAI_MAX_TOKENS` |
| OpenAI-compatible gateway | `OPENAI_COMPATIBLE_BASE_URL`, `OPENAI_COMPATIBLE_API_KEY`, `OPENAI_COMPATIBLE_MODEL` |

If several are set, the first match wins in this order: OpenAI, Anthropic, Gemini, xAI, OpenAI-compatible. Set `AGENT_FACTORY_PROVIDER` to `openai`, `anthropic`, `gemini`, `xai`, `openai-compatible`, or `offline` to choose one yourself.

The offline provider is deterministic and makes no network calls. It answers from the `offline_rules` in a domain, which makes it useful for demos and tests.

## Models per role

Three roles call models. The **worker** proposes answers, the **steward** interprets feedback, and the **judge** comments on rule tests. Each can use its own model. This example uses a fast worker and stronger models for the other two through OpenRouter:

```bash
export AGENT_FACTORY_PROVIDER=openai-compatible
export OPENAI_COMPATIBLE_BASE_URL=https://openrouter.ai/api/v1
export OPENAI_COMPATIBLE_API_KEY="$OPENROUTER_API_KEY"
export OPENAI_COMPATIBLE_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_WORKER_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_STEWARD_MODEL=anthropic/claude-haiku-5.5
export AGENT_FACTORY_JUDGE_MODEL=anthropic/claude-haiku-5.5
export AGENT_FACTORY_ARBITER_MODEL=openai/gpt-6.3-astra
```

Gemini models need tool schemas in Gemini's accepted subset. Agent Factory rewrites those schemas for the native Gemini provider and for OpenAI-compatible Gemini model names such as `google/gemini-3.8-flash`. Other models on the same gateway keep the original JSON Schema.

Roles can also use different providers:

```bash
export AGENT_FACTORY_WORKER_PROVIDER=gemini
export AGENT_FACTORY_STEWARD_PROVIDER=anthropic
export AGENT_FACTORY_JUDGE_PROVIDER=openai
```

For each role, `AGENT_FACTORY_<ROLE>_` accepts the suffixes `PROVIDER`, `MODEL`, `BASE_URL`, `API_KEY`, `MAX_TOKENS`, `REASONING_EFFORT`, `HEADERS`, `MAX_TOKENS_FIELD`, and `USE_MAX_COMPLETION_TOKENS`. Anything unset falls back to the global provider.

## Request options

| Variable | Default | Purpose |
| --- | --- | --- |
| `AGENT_FACTORY_MAX_TOKENS` | `8192`, or `16384` for reasoning models | Completion budget. Provider values and a domain's `max_tokens` override it |
| `AGENT_FACTORY_REASONING_EFFORT` | unset | `none`, `minimal`, `low`, `medium`, `high`, or `xhigh`. Claude, Gemini and Grok get the nearest level the model accepts. Claude models before 4.6 and Gemini models before 2.5 ignore it |
| `AGENT_FACTORY_MAX_TOKENS_FIELD` | `max_tokens`, or `max_completion_tokens` for OpenAI reasoning models | Set to `max_completion_tokens` for gateways that require it |
| `AGENT_FACTORY_PROVIDER_HEADERS` | unset | Extra request headers, as a JSON object or `Name: Value` pairs. Values are treated as secrets |
| `AGENT_FACTORY_HTTP_TIMEOUT` | `90s` | Request timeout, in seconds or as a duration such as `2m` |
| `AGENT_FACTORY_HTTP_READ_TIMEOUT` | `180s` | Time to read a long response when the timeout above is unset |
| `AGENT_FACTORY_HTTP_RETRIES` | `6` | Retries for status 429, 502, 503, and 504, and for interrupted responses |
| `AGENT_FACTORY_RETRY_BASE` | `200ms`, or `1s` after status 429 | First retry delay. Later delays grow with jitter |
| `AGENT_FACTORY_RETRY_MAX` | `60s` | Longest retry delay |
| `AGENT_FACTORY_FALLBACK_CHAIN` | unset | Backup providers to try after an outage, timeout, 429, or 5xx, written as `kind` or `kind:model` |
| `AGENT_FACTORY_FALLBACK_MODEL` | unset | Model that takes over after a refusal, an empty answer, or an unrecoverable error |
| `AGENT_FACTORY_MAX_TOOL_STEPS` | `15` | Most tool steps in one worker loop |
| `AGENT_FACTORY_TOOL_TIMEOUT` | `15s` | Timeout for one tool call |

`Retry-After` is honored. If an answer is cut off, the request is retried once with twice the budget, then once more in a compact form. An answer that is still incomplete is refused, never stored.

A provider can bill a request even when its answer never arrives, for example after a timeout. Such a request counts toward the spending limit: with the tokens of the retry that was answered, or else with the estimated prompt and the full completion budget. Requests that were refused, or that never left, cost nothing.

Costs come from a built-in price list unless the domain sets `unit_costs`. The list includes lower prices for cached tokens and higher ones for cache writes and long prompts. `unit_costs` charge every prompt token the same.

## Storage

SQLite is the default and needs no setup. The file is `.agent-factory/factory.db`. Set `AGENT_FACTORY_DB` to move it.

Use PostgreSQL to run more than one node:

```bash
export DATABASE_URL="postgres://user:pass@host:5432/agent_factory?sslmode=require"
./agent-factory serve
```

| | SQLite | PostgreSQL |
| --- | --- | --- |
| Best for | One machine | Several nodes |
| Claiming work | Under the write lock | `LIMIT 1 FOR UPDATE SKIP LOCKED` |
| Backup | Built in | Needs `pg_dump` on the path |

Schema migrations run automatically and only once. `agent-factory db status` shows them, and `db rollback` reverts the latest.

Set `AGENT_FACTORY_TENANT_ID` to isolate one tenant's rows in a shared database. The default empty tenant is isolated the same way: a bound tenant never sees another tenant's rows.

## Goal builds

| Variable | Default | Purpose |
| --- | --- | --- |
| `AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD` | `25` | Spending limit in USD for a goal build that does not set one. Must be greater than zero. `agent-factory build --spending-limit`, `spending_limit` on `POST /api/swarms/builds`, and the web build form override it for one build |
| `AGENT_FACTORY_DEFAULT_BUILD_TOKENS` | `3000000` | Token cap for a goal build that does not set one. Must be a whole number greater than zero. `agent-factory build --max-tokens`, `max_tokens` on `POST /api/swarms/builds`, and the web build form override it for one build. When the token cap is omitted and the spending limit is above the factory default, the cap is scaled up in the same proportion so the larger budget can still be spent on design |

| `AGENT_FACTORY_TEAM_LIMITS` | unset | Limits for the teams the steward builds, as a list such as `agents=6,turns=10,tokens=300000,model_tiers=worker\|steward`. `agent-factory build --team-limits` and `team_limits` on `POST /api/swarms/builds` override each one for one build |

The names in `AGENT_FACTORY_TEAM_LIMITS` are:

| Name | Default | Most | Meaning |
| --- | --- | --- | --- |
| `designs` | 3 | 20 | Designs the steward may try. `--rounds` comes first |
| `agents` | 4 | 32 | Agents on a team. `--max-agents` comes first |
| `rounds` | 2 | 10 | Rounds on one case. Above 1, the coordinator can add agents |
| `replies` | 2 | 10 | Times agents may answer each other on one case |
| `turns` | 4, or 6 with tools | 50 | Turns one agent takes on a case. When unset, the steward may give one agent up to 12 |
| `tokens` | from the cases and the design | 2000000 | Tokens for the whole team on one case |
| `cost_usd` | 2 | 1000 | USD for the whole team on one case |
| `seconds` | from the cases and the design | 3600 | Seconds for the whole team on one case |
| `model_tiers` | `worker\|steward\|arbiter\|critic` | | Model roles the agents may use |

In an investigation build, `turns` and `seconds` hold for each agent, and `tokens` and `cost_usd` for the whole investigation. A limit that you set holds, whatever the steward plans. A value below zero or above the most is refused.

The chosen spending limit is stored on the build record and becomes the new domain's spending limit. The token cap is stored on the build record. The spending limit remains the hard stop on money.

## Pattern tools

These limits hold for the anomaly, change-point, root-cause, and causal tools. A call above a limit is refused with an error that names the variable, so data is never dropped without notice.

| Variable | Default | Purpose |
| --- | --- | --- |
| `AGENT_FACTORY_PATTERN_MAX_POINTS` | `4096` | Most points in one series |
| `AGENT_FACTORY_PATTERN_MAX_RECORDS` | `100000` | Most records in one call |
| `AGENT_FACTORY_PATTERN_MAX_OUTPUT_ROWS` | `64` | Most ranked rows in one result. The result says when more were left out |
| `AGENT_FACTORY_PATTERN_MAX_OPERATIONS` | `4000000000` | Most estimated work in one call. Raise it together with the other limits when a large input is refused for its cost |

## Workers

`serve` starts a pool of four workers. `agent-factory worker` runs workers without the HTTP API, which lets you scale them separately.

| Variable | Default | Purpose |
| --- | --- | --- |
| `AGENT_FACTORY_WORKERS` | `4` | Pool size. `0`, or `serve --no-workers`, turns workers off |
| `AGENT_FACTORY_MAX_INVESTIGATIONS` | `8` | Investigations that may run at once on every node together. With more than one worker, one always serves cases |
| `AGENT_FACTORY_MAX_INVESTIGATIONS_PER_TENANT` | `4` | The same limit for one tenant |
| `AGENT_FACTORY_MAX_QUEUED_INVESTIGATIONS` | `100` | Investigations one tenant may have waiting. More starts get a 429 |
| `AGENT_FACTORY_LEASE_SECONDS` | `30` | How long a job is held before another worker may take it |
| `AGENT_FACTORY_HEARTBEAT` | one third of the lease | How often a running job renews its lease |
| `AGENT_FACTORY_SCHEDULER` | on | `0` turns off scheduled triggers and monitoring on this node |

`agent-factory queue list|dlq|retry` inspects and recovers failed jobs. A restart never resends an outside action whose result is unknown.

## Server and network

| Variable | Purpose |
| --- | --- |
| `AGENT_FACTORY_BOOTSTRAP_TOKEN` | Owner token for the first start. It stays with the same owner across restarts |
| `AGENT_FACTORY_ARTIFACT_ROOT` | Folder that `artifact` done-criteria checks read from, one subfolder per case or investigation. Default `.agent-factory/artifacts` |
| `AGENT_FACTORY_ALLOWED_ROOT` | Folder that HTTP callers may load files from. Unset means inline payloads only |
| `AGENT_FACTORY_ALLOWED_ORIGINS` | Extra browser origins that may change data |
| `AGENT_FACTORY_EGRESS_ALLOWLIST` | Private hosts that tools, add-ons, and HTTP action targets may reach |
| `AGENT_FACTORY_MCP_COMMAND_ALLOWLIST` | Local MCP commands that HTTP-loaded domains may start |
| `AGENT_FACTORY_READ_ONLY_TOOLS` | Tools that HTTP-loaded domains may treat as read-only |
| `AGENT_FACTORY_TRUSTED_PROXIES` | Proxies allowed to set `X-Forwarded-Proto` |
| `AGENT_FACTORY_RATE_LIMIT_LOGIN`, `_WEBHOOK`, `_LLM` | Requests per minute. Defaults: 20, 120, and 180. `0` turns a limit off |
| `AGENT_FACTORY_TARGETS_CONFIG`, `AGENT_FACTORY_HTTP_TARGET` | Systems that approved changes are sent to. See [Customizing](CUSTOMIZING.md#connect-an-action-target) |

Single sign-on uses `AGENT_FACTORY_OIDC_ISSUER`, `_CLIENT_ID`, `_CLIENT_SECRET`, `_REDIRECT_URL`, and `_AUTHORITY_MAP`. The map from identity-provider groups to roles is required.

[Security](security.md) explains how these settings work together.

## Secrets and signatures

| Variable | Purpose |
| --- | --- |
| `AGENT_FACTORY_MASTER_KEY` or `AGENT_FACTORY_KMS_KEY_ID` | Encrypts stored webhook, session, and connector secrets |
| `AGENT_FACTORY_MASTER_KEY_PREVIOUS` | Previous key, used while rotating with `agent-factory db rotate-keys` |
| `AGENT_FACTORY_SOURCE_SECRET_*` | Header secrets for evidence sources and MCP servers |
| `AGENT_FACTORY_SOURCE_DSN_*` | Connection strings for SQL sources |
| `AGENT_FACTORY_TRUSTED_KEYS` | Keys trusted to sign add-ons and remote domains |
| `AGENT_FACTORY_REQUIRE_SIGNATURES` | Requires signatures on add-ons and remote domains |

## Retention and backup

`agent-factory db backup --out FILE` writes a copy while the server runs. `agent-factory db retain` archives expired rows.

Set how long to keep each kind of row with `AGENT_FACTORY_RETENTION_EVENTS`, `_WORK`, `_SESSIONS`, `_IDEMPOTENCY`, and `_DISCOVERY`. Archives are separated per tenant and have secrets redacted before writing to `AGENT_FACTORY_ARCHIVE_DIR` or `AGENT_FACTORY_ARCHIVE_S3_BUCKET` (personal data in records is not masked by retention; S3 uploads enforce the egress policy and a bounded timeout configurable via `AGENT_FACTORY_ARCHIVE_S3_TIMEOUT`, default `60s`).

## Logs, metrics, and traces

| Setting | Purpose |
| --- | --- |
| `AGENT_FACTORY_LOG_LEVEL`, `AGENT_FACTORY_LOG_FORMAT=json` | Log level and structured output |
| `GET /metrics` | Prometheus metrics for the work queue, model calls, investigations, sandbox limits, and redactions. Needs an operator credential |
| `GET /healthz`, `GET /readyz` | Liveness and readiness checks |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `_PROTOCOL`, `_HEADERS` | Sends OpenTelemetry traces to Langfuse, Jaeger, Grafana Tempo, or any OTLP backend |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | How many traces to keep |
| `OTEL_SDK_DISABLED=true` | Turns trace export off |
| `AGENT_FACTORY_ENVIRONMENT` | Environment name on traces, such as `production` |
| `AGENT_FACTORY_TRACE_CONTENT=true` | Includes prompts, replies, and tool arguments in traces. Off by default |
| `AGENT_FACTORY_TRACE_CONTENT_MAX_BYTES` | Longest prompt or reply on a span. Default 16384 |
| `AGENT_FACTORY_TRACE_KEEP_ERRORS=false` | Stops keeping unsampled traces that have an error |
| `AGENT_FACTORY_TRACE_ROUTES` | JSON file that gives a tenant its own trace backend and content setting |
| `AGENT_FACTORY_TRACE_URL_TEMPLATE` | Address of a trace in your viewer, with `{trace_id}`. Adds a link to each case |

[Tracing](tracing.md) has the setup for each backend and the list of spans.
