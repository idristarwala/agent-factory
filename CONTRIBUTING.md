# Contributing

Read `AGENTS.md` first.

## Build and test

```bash
make build
make test
make check-docs
cd web && npm ci && npm run typecheck && npm run build
go vet ./...
go test -race ./...
python3 scripts/check_agent_docs.py
```

PostgreSQL:

```bash
DATABASE_URL=postgres://agent:agent@127.0.0.1:5432/agent_factory?sslmode=disable go test ./internal/store ./internal/engine
```

## Rules

- Keep the MIT license.
- Keep evidence states distinct.
- Keep the five strict boundaries atomic.
- Add a domain as files, not as foundation code.
- Update `AGENTS.md` and run the drift check when commands change.
