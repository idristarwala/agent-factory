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
- Release from a tag. See `docs/RELEASING.md`. Generate the versioned scorecard with `make release-prep VERSION=x.y.z` and commit it before tagging. Evaluate and agent-docs fail when that prepared scorecard is missing. Evaluate and release checkouts need full git history so `python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/vX.Y.Z --commit "$(git rev-parse HEAD)"` can confirm the scorecard commit. If a tag already exists without its scorecard, leave the tag in place and publish it with `workflow_dispatch` from `main` after the scorecard is committed there.
