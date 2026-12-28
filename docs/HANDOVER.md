# Handover

## State

The Python implementation has been replaced by the Go core, declarative domains, MCP bridge, and embedded TypeScript UI.

## Run everything

```bash
cd web && npm ci && npm run typecheck && npm run build
go vet ./...
go test -race ./...
./agent-factory quickstart
./agent-factory evaluate
python3 scripts/check_agent_docs.py
```

PostgreSQL:

```bash
DATABASE_URL=postgres://agent:agent@127.0.0.1:5432/agent_factory?sslmode=disable go test ./internal/store ./internal/engine
```

## Supported statements

- The keyless quickstart produces a first result.
- The 24 property tests run on SQLite, and on PostgreSQL when `DATABASE_URL` is set.
- Three starter domains load through the same loader.

## Outstanding

- People-testing with non-engineers is still outstanding.
- Live provider calls are not required in CI; adapters are covered with mock HTTP.
- `quickstart` embeds the starter domain and runs from any working directory.

## Known limits

Synthetic evaluation shows the mechanism. It does not prove value on real operational data.
