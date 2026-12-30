# Contributing

Read `AGENTS.md` first.

## Branch and pull request workflow

Open a pull request from a branch in this repository. After that pull request merges, `.github/workflows/branch-cleanup.yml` retargets any open pull request whose base is the merged head onto the merged pull request's base, then deletes the merged head branch. Fork heads, `main`, tags, and protected branches are never deleted.

A weekly sweep, and `workflow_dispatch` with `dry_run` defaulting to true, deletes leftover branches whose pull request was merged or closed and that have no remaining open pull request, plus branches with no pull request whose last commit is older than 14 days. The sweep keeps `main`, protected branches, `release/*`, any branch that is the head or base of an open pull request, and any branch with a commit in the last 6 hours. Every deletion or skip is logged with its reason.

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
DATABASE_URL=postgres://agent:agent@127.0.0.1:5432/agent_factory?sslmode=disable go test -p 1 ./internal/store ./internal/engine
```

## Rules

- Keep the MIT license.
- Keep evidence states distinct.
- Keep the five strict boundaries atomic.
- Add a domain as files, not as foundation code.
- Update `docs/agents/commands.md` and run the drift check when commands change. Update `AGENTS.md` too if the change affects its short list.
- Release from a tag. See `docs/RELEASING.md`. Generate the versioned scorecard with `make release-prep VERSION=x.y.z` and commit it before tagging. Evaluate and agent-docs fail when that prepared scorecard is missing. Evaluate and release checkouts need full git history so `python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/vX.Y.Z --commit "$(git rev-parse HEAD)"` can confirm the scorecard commit. If a tag already exists without its scorecard, leave the tag in place and publish it with `workflow_dispatch` from `main` after the scorecard is committed there.
