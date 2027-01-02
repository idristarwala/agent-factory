# Contributing

Thank you for helping to improve Agent Factory. Bug reports, documentation fixes, new example domains, and code are all welcome.

## Report a problem or suggest a change

[Open an issue](https://github.com/idristarwala/agent-factory/issues/new/choose). For a bug, include the version from `agent-factory version`, what you ran, and what happened. Remove tokens and private data from logs first.

For a large change, open an issue before writing code so the approach can be agreed on.

## Set up

You need Go 1.26 or later and Node 22 or later.

```bash
git clone https://github.com/idristarwala/agent-factory
cd agent-factory
make build
./agent-factory quickstart
```

## Test

```bash
make check
make precheck
(cd web && npm ci && npm run typecheck && npm run build)
python3 scripts/check_webui_placeholder.py
```

`make precheck` runs the same checks as required CI and prints a summary to paste into the pull request. Use `bash scripts/precheck.sh` when `make` is unavailable. Add `--postgres` when `DATABASE_URL` is set.

Do not commit hashed files under `internal/webui/dist/`. `make build` writes them locally for `go:embed`. `make clean` keeps `placeholder.html`.

`make check` formats, vets, and tests the Go code and checks the documentation. CI splits that work: `internal/engine` tests run in four duration-balanced shards from `tools/engine_test_durations.txt`, and `internal/lessons`, `internal/api`, and `internal/store` run together in one job. The Windows tests (`.github/workflows/windows.yml`) run on `main`, once a day, and on pull requests that change Windows-specific files; start them by hand on any branch from the Actions tab. Each shard run fails if any engine test is missing or assigned twice. `go run scripts/engine_shard.go check-workflow 4 2` fails if the Linux matrix does not list shards `0` through `3` or the Windows matrix shards `0` and `1`. Refresh the duration file with `go test -race -json -count=1 ./internal/engine | python3 scripts/record_engine_durations.py`. PostgreSQL tests are optional locally and always run in CI:

```bash
DATABASE_URL="postgres://agent:agent@127.0.0.1:5432/agent_factory?sslmode=disable" \
  go test -p 1 ./internal/store ./internal/engine
```

## Open a pull request

1. Branch from the latest `main` and keep to one topic.
2. Add tests. Changes to permissions, approvals, or storage need tests for the refusal cases on both SQLite and PostgreSQL. Name Go files after the topic they implement, not a build wave or version.
3. Update the docs and the **Unreleased** section of `CHANGELOG.md`.
4. Run `make precheck` and paste its summary into the pull request template.

Branches in this repository are deleted after their pull request merges. A weekly job also removes branches whose pull request is closed, and branches without a pull request after 14 days without a commit.

## Project rules

- Add a field of work as a domain folder. The engine contains no domain-specific names.
- Keep the four evidence states distinct: `present`, `absent`, `unknown`, and `failed`.
- Keep the [five strict boundaries](docs/ARCHITECTURE.md#strict-boundaries) atomic.
- Contributions are released under the [MIT license](LICENSE).

[AGENTS.md](AGENTS.md) has more detail on invariants and the review process. Coding agents must follow it. Maintainers can find release steps in [Releasing](docs/RELEASING.md).

## Documentation style

Write for someone who is new to the project. Describe how it works now. Release history belongs in the changelog, benchmark findings in `benchmarks/results/`, and bugs in issues.
