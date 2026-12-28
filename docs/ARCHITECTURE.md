# Architecture

## Processes

`agent-factory` is one static binary. It serves the CLI, the HTTP API, and the embedded UI.

## Packages

- `internal/engine` owns the 16 operations and refusal rules.
- `internal/store` persists records, events, and the five strict boundaries.
- `internal/providers` talks to model APIs or answers offline.
- `internal/domains` loads declarative domain folders.
- `internal/mcp` calls external MCP servers.
- `internal/worker` runs a bounded goroutine pool.
- `web/` is the TypeScript UI.

## Storage

SQLite WAL is the default. PostgreSQL is selected by `DATABASE_URL`.

Strict boundaries:

1. using an authorization
2. saving the intention to send
3. activating a configuration
4. one decision per proposal
5. reserving budget

PostgreSQL uses serializable transactions and retries serialization failures. Job claiming uses `FOR UPDATE SKIP LOCKED`.

## Domains

The foundation has no field-specific names. A domain folder supplies goal, schema, limits, skill text, and optional offline rules.

## UI

`make web` builds `web/` and copies assets into `internal/webui/dist` for `go:embed`. `agent-factory serve` fails if the embedded UI is still the placeholder.
