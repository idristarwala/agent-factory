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

The demo loads `examples/product-grouping`, proposes a grouping, records a correction, activates a lesson, and shows a later case answered as `split`.

To open the UI after the demo:

```bash
./agent-factory serve --addr 127.0.0.1:8765
```

Then visit `http://127.0.0.1:8765`.

## Model providers

With no provider configured, the offline deterministic provider is used.

| Provider | Environment |
| --- | --- |
| OpenAI | `OPENAI_API_KEY`, optional `OPENAI_BASE_URL`, `OPENAI_MODEL` |
| Anthropic | `ANTHROPIC_API_KEY` |
| Google Gemini | `GEMINI_API_KEY` or `GOOGLE_API_KEY` |
| xAI Grok | `XAI_API_KEY` |
| OpenAI-compatible | `OPENAI_COMPATIBLE_BASE_URL` |
| Force one | `AGENT_FACTORY_PROVIDER=openai\|anthropic\|gemini\|xai\|openai-compatible\|offline` |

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
