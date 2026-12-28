# Agent Factory

Agent Factory learns from corrections given in plain language, while people keep control of real changes.

This repository is the Go + TypeScript rebuild: one static `agent-factory` binary, SQLite for a keyless local start, PostgreSQL for multi-node production, declarative domains, MCP tools, and an embedded operator UI.

## 15-minute keyless quickstart

No account, API key, or database server is required.

```bash
cd web && npm ci && npm run typecheck && npm run build
cd ..
mkdir -p internal/webui/dist && cp -a web/dist/. internal/webui/dist/
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
./agent-factory quickstart
```

The demo loads the embedded `examples/product-grouping` domain, so `./agent-factory quickstart` works from any working directory. Set `AGENT_FACTORY_EXAMPLES` to load a different examples folder. The demo proposes a grouping, records a correction, activates a lesson, and shows a later case answered as `split`.

To open the UI after the demo:

```bash
./agent-factory serve --addr 127.0.0.1:8765
```

Then visit `http://127.0.0.1:8765`.

## Model providers

With no provider configured, the offline deterministic provider is used. `quickstart` stays offline unless a provider environment variable is set.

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
- `AGENT_FACTORY_REASONING_EFFORT` or `OPENAI_COMPATIBLE_REASONING_EFFORT` (`low`, `medium`, `high`). The field is omitted when unset.
- `AGENT_FACTORY_HTTP_TIMEOUT` or `OPENAI_COMPATIBLE_TIMEOUT` (default `90s`; seconds or a duration such as `2m`).

OpenRouter example:

```bash
export AGENT_FACTORY_PROVIDER=openai-compatible
export OPENAI_COMPATIBLE_BASE_URL=https://openrouter.ai/api/v1
export OPENAI_COMPATIBLE_API_KEY=...
export OPENAI_COMPATIBLE_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_MAX_TOKENS=4096
```

Per-role routing keeps a fast worker model for proposals and stronger models for steward and judge work. Unset roles fall back to the global provider.

```bash
export AGENT_FACTORY_WORKER_MODEL=google/gemini-2.5-flash-lite
export AGENT_FACTORY_STEWARD_MODEL=anthropic/claude-haiku-5.5
export AGENT_FACTORY_JUDGE_MODEL=anthropic/claude-haiku-5.5
# optional per role: AGENT_FACTORY_<ROLE>_PROVIDER, _BASE_URL, _API_KEY, _MAX_TOKENS, _REASONING_EFFORT
```

Load a declarative domain and serve the API:

```bash
./agent-factory load-domain examples/product-grouping
./agent-factory serve --addr 127.0.0.1:8765
```

## Storage

Default: SQLite file `.agent-factory/factory.db`.

Production: `DATABASE_URL=postgres://...`

## Domains and MCP

Starter templates live in `examples/`. Each folder has `domain.yaml`, `schema.json`, `policies.yaml`, and `SKILL.md`. External tools connect through the MCP client over stdio or Streamable HTTP. See `docs/DOMAIN_AUTHORING.md`.

## Verify

```bash
make check
```

## License

MIT. See `LICENSE`.
