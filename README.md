# Agent Factory

Agent Factory learns from corrections given in plain language, while people keep control of real changes.

One static `agent-factory` binary serves the CLI, the HTTP API, a bounded worker pool, and an embedded operator UI. SQLite is the keyless local store. PostgreSQL is the multi-node store. Domains are folders of YAML, JSON Schema, and `SKILL.md`. Models propose. Ordinary code checks. People decide.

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
cd web && npm ci && npm run typecheck && npm run build
cd ..
mkdir -p internal/webui/dist && cp -a web/dist/. internal/webui/dist/
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
./agent-factory quickstart
```

The demo loads `examples/product-grouping`, proposes a grouping, records a correction, replays held-out cases to assess the lesson, activates it, and shows a later case answered as `split`. Confirm `later_answer` is `split` and `within_fifteen_minutes` is true. Offline runs are labelled `scripted_demo`.

Load a domain and open the UI:

```bash
./agent-factory load-domain examples/product-grouping
./agent-factory serve --addr 127.0.0.1:8765
```

Then visit `http://127.0.0.1:8765` and sign in with the bootstrap owner token printed by `serve`, or with `AGENT_FACTORY_BOOTSTRAP_TOKEN`. The review screen shows proposed answers, evidence, checks, and lesson impact in plain language. `GET /healthz` returns `{"ok":true}`. Data routes require that credential.

Connect an approved-change target before Execute:

```bash
./agent-factory serve --addr 127.0.0.1:8765 --http-target warehouse=http://127.0.0.1:9090/apply
```

`quickstart --serve` runs the demo, then serves the UI against `.agent-factory/quickstart.db`.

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
export AGENT_FACTORY_MAX_TOKENS=4096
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

- `AGENT_FACTORY_MAX_TOKENS` (default `4096`). Provider-specific values such as `OPENAI_COMPATIBLE_MAX_TOKENS` win over the global value.
- `AGENT_FACTORY_REASONING_EFFORT` or a provider-specific override. Allowed values: `low`, `medium`, `high`, `minimal`, `none`, `xhigh`. The field is omitted when unset.
- `AGENT_FACTORY_HTTP_TIMEOUT` or `OPENAI_COMPATIBLE_TIMEOUT` (default `90s`; seconds or a duration such as `2m`).
- `AGENT_FACTORY_HTTP_RETRIES` (default `3`). Retryable statuses: 429, 502, 503, 504. Backoff honors `Retry-After`, otherwise jittered exponential delay from `AGENT_FACTORY_RETRY_BASE` and capped by `AGENT_FACTORY_RETRY_MAX` (default `60s`).
- `AGENT_FACTORY_WORKERS` sets `serve` pool size. `0` or `serve --no-workers` disables background workers.

Per-role overrides: `AGENT_FACTORY_WORKER_MODEL`, `AGENT_FACTORY_STEWARD_MODEL`, `AGENT_FACTORY_JUDGE_MODEL`, plus optional `AGENT_FACTORY_<ROLE>_PROVIDER`, `_BASE_URL`, `_API_KEY`, `_MAX_TOKENS`, and `_REASONING_EFFORT`. Unset roles fall back to the global provider.

## Storage

Default: SQLite file `.agent-factory/factory.db`. Override with `AGENT_FACTORY_DB`.

Production: `DATABASE_URL=postgres://...`

PostgreSQL claims work with `FOR UPDATE SKIP LOCKED`. SQLite claims work under a write lock.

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
agent-factory answer-question <id> [--choice N] [--actor ID]
agent-factory issue-token [--actor ID]
agent-factory evaluate [--live]
agent-factory eval --domain <id> --cases <file.jsonl|json> [--live]
agent-factory addon install --path examples/addons/price-checks
agent-factory addon list
agent-factory addon inspect --name price-checks --version 1.0.0
agent-factory addon pin --domain <id> --name price-checks --version 1.0.0
agent-factory addon remove --name price-checks --version 1.0.0
agent-factory --help
```

## HTTP API

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/healthz` | Liveness |
| POST | `/api/auth/login` | Exchange an API token for an `HttpOnly` `SameSite=Strict` session cookie |
| GET | `/api/auth/me` | Authenticated principal and role |
| POST | `/api/auth/logout` | End the session |
| GET | `/api/status` `/api/metrics` | Case counts, provider name, and token usage totals. Requires authentication |
| GET | `/api/cases` `/api/proposals` `/api/lessons` `/api/actions` `/api/conflicts` | Lists |
| GET | `/api/cases/{id}` | One case, including conversation messages and tool-call traces |
| GET | `/api/explain/{id}` | Record-backed explanation |
| POST | `/api/define` | Define a domain from JSON |
| POST | `/api/domains/load` | Load a folder path or inline domain definition |
| GET | `/api/domains` `/api/domains/{id}` | Loaded domains, including `extends` provenance when present |
| POST | `/api/admit` `/api/cases` | Open a case; optional inline `evidence`/`observations`, `images`, `input`, `metadata`, and `auto_advance` |
| GET | `/api/cases/{id}/lineage` | End-to-end case lineage across linked domains |
| POST | `/api/cases/{id}/turns` | Append a user message and run the MCP tool loop |
| POST | `/api/observe` | Registered sources, or inline evidence with `present` `absent` `unknown` `failed` |
| POST | `/api/propose` `/api/check` `/api/decide` | Answer, check, decide. Multi-field proposals accept `field_decisions`. `pin: true` keeps the human value pinned |
| GET/POST | `/api/pins` `/api/domains/{id}/pins` | List or create human-decision pins |
| DELETE | `/api/pins/{id}` | Release a pin |
| GET | `/api/approvals/groups` | Group similar pending proposals |
| POST | `/api/approvals/bulk-preview` `/api/approvals/bulk-decide` | Preview every change, then settle the group |
| GET/POST | `/api/proposal-sets` | List or create a coherent multi-item set |
| POST | `/api/proposal-sets/{id}/decide` | Approve, reject, or hold the set atomically |
| POST | `/api/preview` `/api/authorize` `/api/execute` `/api/settle` | Outside-action lifecycle |
| POST | `/api/deliveries/{id}/verify` `/undo` | Read back a delivered change or reverse it when the target supports undo |
| POST | `/api/domains/{id}/evaluate` | Score labeled past cases and persist the run |
| POST | `/api/domains/{id}/decision-memory` | Toggle similar-case decision memory |
| GET/POST | `/api/domains/{id}/triggers` | List or save schedule and webhook triggers |
| POST | `/api/domains/{id}/triggers/webhook/{trigger_id}` | Signed webhook ingestion with idempotency |
| GET/POST | `/api/domains/{id}/pipelines` | Read or replace downstream pipeline links |
| GET/POST | `/api/addons` `/api/addons/{name}` | Install, inspect, review, pin, or remove versioned add-ons |
| GET/POST | `/api/domains/{id}/addons` | List or pin/unpin add-ons for one domain |
| POST | `/api/feedback` `/api/corrections` | Record feedback; an authorized `correction` becomes the accepted answer. `domain_id` is enough when `case_id` is omitted |
| POST | `/api/questions/{id}/answer` | Resolve an `asked` clarification and resume lesson capture |
| POST | `/api/lessons/confirm-understanding` `/classify` `/prepare-activation` `/assess` `/preview-activation` `/activate` `/pause` `/withdraw` | Lesson lifecycle. Assess accepts `held_out_case_ids` and `include_proposed` and rejects caller-supplied scores. Preview figures come from the system assessment. Activate returns 409 unless a fresh replay assessment and judge verdict pass, or `force: true` with `override_reason` from an owner or policy actor |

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

Starter templates live in `examples/`. Each folder has `domain.yaml`, `schema.json`, `policies.yaml`, and `SKILL.md`. A pack may `extends` a local folder or a pinned `git+https://` base; `agent-factory domain resolve <dir>` prints the merged manifest, `SKILL.md`, and provenance. External tools connect through the MCP client over stdio or Streamable HTTP. See [docs/DOMAIN_AUTHORING.md](docs/DOMAIN_AUTHORING.md).

## Documentation

| Doc | Contents |
| --- | --- |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | System, request-flow, learning, ER, and state-machine diagrams |
| [DESIGN.md](DESIGN.md) | Sixteen builder decisions and why they were chosen |
| [docs/DOMAIN_AUTHORING.md](docs/DOMAIN_AUTHORING.md) | Annotated domain files, inline evidence, MCP |
| [docs/CUSTOMIZING.md](docs/CUSTOMIZING.md) | Providers, PostgreSQL, UI, per-role routing |
| [docs/PROPERTIES.md](docs/PROPERTIES.md) | P1–P13 property tests |
| [docs/evaluation.md](docs/evaluation.md) | Offline evaluation harness |
| [docs/HANDOVER.md](docs/HANDOVER.md) | Run, test, known limits |
| [docs/RELEASING.md](docs/RELEASING.md) | Tag release with `-ldflags` |
| [AGENTS.md](AGENTS.md) | Canonical instructions for humans and coding agents |
| [llms.txt](llms.txt) | Short map for language models |

## Verify

```bash
make check
python3 scripts/check_agent_docs.py
go test -race ./...
```

The documented web command used by CI is:

```bash
npm ci && npm run typecheck && npm run build
```

## License

MIT. See `LICENSE`.
