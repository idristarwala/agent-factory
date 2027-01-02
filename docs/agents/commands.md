# Commands and release checks

Read this when you need a CLI command that is not in `AGENTS.md`, or you are preparing or checking a release. `docs/RELEASING.md` has the full release steps.

## All commands

```bash
make build
make test
make check-docs
make precheck
bash scripts/precheck.sh
bash scripts/precheck.sh --postgres
python3 scripts/attest.py post --pr 123
python3 scripts/attest.py verify --pr 123
python3 scripts/guard.py check
python3 scripts/guard.py list
cd web && npm ci && npm run typecheck && npm run build
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
gofmt -l .
go vet ./...
go test -race ./...
./agent-factory version
./agent-factory quickstart
./agent-factory build --goal TEXT [--cases FILE] [--mode investigation] [--datasets FILE] [--min-skill N] [--spending-limit USD | --unlimited] [--max-tokens N] [--team-limits LIST] [--ask-me]
./agent-factory build --resume BUILD_ID --spending-limit USD
./agent-factory serve --addr 127.0.0.1:8765
./agent-factory serve --addr 127.0.0.1:8765 --no-workers
./agent-factory worker
./agent-factory queue list
./agent-factory queue dlq
./agent-factory queue retry --id <id>
./agent-factory serve --targets-config .agent-factory/targets.yaml
AGENT_FACTORY_EGRESS_ALLOWLIST=127.0.0.1 ./agent-factory serve --http-target warehouse=http://127.0.0.1:9090/apply
./agent-factory answer-question <id> --choice 0
./agent-factory feedback --case <id> --answer <answer> --words "why"
./agent-factory past-answers --domain <id>
./agent-factory past-answers --domain <id> --restore <case>
./agent-factory spending --domain <id>
./agent-factory spending --domain <id> --limit <usd>
./agent-factory spending --domain <id> --unlimited
./agent-factory rules --domain <id>
./agent-factory rules --domain <id> --add "a rule in plain words"
./agent-factory rules --domain <id> --approve <rule>
./agent-factory rules --domain <id> --pause <rule>
./agent-factory rules --domain <id> --choose <rule>
./agent-factory rules --domain <id> --learn
./agent-factory decide --proposal <id> --verdict accept
./agent-factory set-mode --domain <id> --mode practice
./agent-factory shadow-summary --domain <id>
./agent-factory baseline-gate --domain <id>
./agent-factory promote-specialists --domain <id>
./agent-factory addon install --path examples/addons/price-checks
./agent-factory addon list
./agent-factory addon inspect --name price-checks --version 1.0.0
./agent-factory addon review --name price-checks --version 1.0.0
./agent-factory addon pin --domain <id> --name price-checks --version 1.0.0
./agent-factory addon remove --name price-checks --version 1.0.0
./agent-factory diagnose --domain <id> --window 24h
./agent-factory drift --domain <id>
./agent-factory drift --domain <id> --attribution
./agent-factory outcome-loop --domain <id>
./agent-factory backtest-check --draft <id>
./agent-factory investigate --domain <id> --question "what patterns explain late deliveries?" --records records.json
./agent-factory investigate --domain <id> --question "what patterns explain late deliveries?" --records sales.csv,promotions.jsonl
`POST /api/investigations` accepts `records`, named `tables`, registered `sources`, or `paths` confined to `AGENT_FACTORY_ALLOWED_ROOT`.
./agent-factory investigation --id <id> --results
./agent-factory investigation-cancel --id <id>
./agent-factory reassess-lessons --domain <id>
./agent-factory generality --root benchmarks/phase13/domains
./agent-factory learning-curve --dataset online-retail --scenario stable --months 6
./agent-factory triage --domain <id> --items items.json
./agent-factory intake-confirm --id <id> --restatement "corrected goal"
python3 benchmarks/phase13/harness/generality.py
python3 benchmarks/phase13/harness/pack_guard.py --binary ./agent-factory
./agent-factory mcp oauth --domain <id> --server <name>
./agent-factory mcp tools --domain <id>
./agent-factory mcp approve --domain <id> --server <name> --digest <sha256>
./agent-factory mcp undo --domain <id> --server <name> --tool <tool>
./agent-factory db backup --out .agent-factory/backup.db
./agent-factory db retain
./agent-factory db rotate-keys
./agent-factory db migrate
./agent-factory db status
./agent-factory db rollback
./agent-factory issue-token --actor owner-1
./agent-factory evaluate
./agent-factory evaluate --live
./agent-factory eval --domain <id> --cases <file.jsonl>
./agent-factory load-domain examples/product-grouping
./agent-factory domain resolve examples/product-grouping --json
./agent-factory domain test examples/product-grouping
./agent-factory domain waits product-grouping   # what can still wait for a person
./agent-factory --help
python3 scripts/check_agent_docs.py
python3 scripts/check_precheck.py
python3 scripts/check_webui_placeholder.py
python3 scripts/check_embedded_ui.py --binary ./agent-factory --dist web/dist
python3 benchmarks/phase13/harness/smoke.py
python3 benchmarks/integrity/fixtures.py
python3 benchmarks/exception-sensing/heizen/prepare.py --offline
python3 benchmarks/exception-sensing/heizen/score.py --offline
python3 benchmarks/exception-sensing/dataco/prepare.py --offline
python3 benchmarks/exception-sensing/dataco/score.py --offline
python3 benchmarks/exception-sensing/inventory/prepare.py --offline
python3 benchmarks/exception-sensing/inventory/score.py --offline
python3 benchmarks/exception-sensing/perpetual/generate.py --offline
python3 benchmarks/exception-sensing/perpetual/score.py --offline
python3 benchmarks/exception-sensing/eval/run.py --offline
python3 benchmarks/proveit/smoke.py
python3 benchmarks/proveit/reproduce.py --offline
python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/v1.9.0 --commit "$(git rev-parse HEAD)"
make release-prep VERSION=1.9.0
python3 scripts/check_prepared_scorecard.py
./agent-factory proveit catalog
./agent-factory proveit discover --domain ID --records FILE --holdout FILE [--seed N] [--temperature T]
./agent-factory proveit scorecard
./agent-factory stats binomial --k 10 --n 10
./agent-factory pattern eval
./agent-factory business-value --input score.json
./agent-factory benchmark-submit --input submission.json
./agent-factory challenge-intake --path benchmarks/challenges/example-late-delivery
./agent-factory replication
./agent-factory evaluator-lock
./agent-factory report finding --input finding.json
./agent-factory forecast --tool forecast_series --input forecast.json
python3 benchmarks/proveit/forecast_excellence.py
python3 scripts/trace_smoke.py --binary ./agent-factory
make forecast-test
python3 benchmarks/live-domain-proof/harness/run.py --offline
python3 benchmarks/live-domain-proof/harness/run.py --spend-cap-usd 5
python3 benchmarks/live-domain-proof/harness/run.py --resume RESULTS_DIR --spend-cap-usd 10
make live-domain-proof
make live-domain-proof-offline
make check
```

## Merge queue checks

Required checks for `main` are `go`, `postgres`, `web`, `binary-quickstart`, and `agent-docs`. `.github/workflows/ci.yml` runs those jobs on `pull_request`, on `push` to `main`, and on `merge_group` (`checks_requested`). Check names stay the same in a merge-queue run. GitHub merge queues are not available for this personal-account repository, so the merge-queue rule is not enabled and authors still merge directly after required CI is green and the other agent has approved the latest commit.

## What the build, test, and release commands do

The documented web command used by CI and the drift check is:

```bash
npm ci && npm run typecheck && npm run build
```

`make build` runs that web build, copies `web/dist` into `internal/webui/dist`, and compiles `./cmd/agent-factory`. Git does not store the hashed bundles; it stores `internal/webui/dist/placeholder.html` so `go build` and `go install` work without Node. `make clean` removes the generated UI files and keeps that placeholder. `python3 scripts/check_webui_placeholder.py` fails if a hashed bundle is tracked. `python3 scripts/check_embedded_ui.py --binary ./agent-factory --dist web/dist` fails unless the binary serves the UI built from current `web/` source. `make test` runs `go test -race ./...`. `make precheck` and `bash scripts/precheck.sh` run the same checks as the required CI jobs `go`, `postgres`, `web`, `binary-quickstart`, and `agent-docs`, using Go 1.26.12 for gofmt and the race tests. They print a pass or fail summary and save it for `scripts/attest.py`. Post it to the pull request before `Ready for review`; `docs/agents/review-gate.md` explains the gate. PostgreSQL tests run only with `--postgres` or `make precheck POSTGRES=1` when `DATABASE_URL` is set. That URL is used only to reach the server: precheck creates two temporary databases and drops only those. The trace smoke needs Docker, and the summary says so when it is skipped. Serve smoke and quickstart use a temporary directory, so they do not open the developer's `.agent-factory` data or replace the owner token. `GOOS=windows go vet ./...` is part of the `go` check and finds code that does not compile on Windows. The Windows tests are optional and live in `.github/workflows/windows.yml`: they run on `main`, once a day, by hand, and on pull requests that change Windows-specific files. The race detector covers everything except SQLite's translated C code (`-race=false` for `modernc.org/sqlite/lib` in `GOFLAGS`). `python3 scripts/check_precheck.py` fails when a required CI `run` step in `.github/workflows/ci.yml` has no `# ci-step:` marker in `scripts/precheck.sh`, or when a required check could pass without running. `make check-docs` runs `python3 scripts/check_agent_docs.py`, which also refuses Go files named after waves or versions. CI runs `python3 scripts/check_coverage_floor.py coverage.out` against the aggregate floor and `tools/coverage_package_floors.txt`. A measured package with no floor fails. A package with no tests fails unless it is `cmd/openapi-gen`, `examples`, or `pkg/source`. `internal/engine` is outside the coverage profile because its shards record no coverage. CI packs those shards by recorded duration in `tools/engine_test_durations.txt`; `scripts/ci_engine_shard.sh` keeps every engine test on exactly one shard, and `go run scripts/engine_shard.go check-workflow 5 2` checks that the Linux matrix lists shards `0` through `4` and the Windows matrix `0` and `1`. `internal/lessons`, `internal/api`, and `internal/store` run in the `go-slow-packages` job, and the required `go` job merges the coverage profiles before `scripts/check_coverage_floor.py`. Phase 13 offline discovery is `python3 benchmarks/phase13/harness/smoke.py`. Prove It offline smoke is `python3 benchmarks/proveit/smoke.py`. The Evaluation workflow builds the whole scorecard, with its false-discovery gate, on every pull request. It builds a second copy and compares the two on `main`, once a week, and on pull requests that change `benchmarks/`. `./agent-factory evaluate` also writes `eval-results/reviewer.json` with planted-answer reviewer catch rate and false-rejection rate. Phase 13 tests parse pack vocabularies without PyYAML. Prove It binary lookup accepts `agent-factory.exe`. Scorecard verification hashes LF-normalized CSV bytes. Prove It scorecard reproduction is `python3 benchmarks/proveit/reproduce.py --offline`. Generate the versioned scorecard before tagging with `make release-prep VERSION=x.y.z`. Release preparation and tagged releases verify the committed scorecard with `python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/vX.Y.Z --commit "$(git rev-parse HEAD)"` from a full clone. After `vX.Y.Z` is tagged, ordinary evaluate runs add `--released` so later workflow, documentation, dependency, and benchmark-result commits still check scorecard integrity without requiring the release inputs digest to match HEAD. Evaluate and agent-docs fail when the prepared version has no scorecard (`python3 scripts/check_prepared_scorecard.py`). The release workflow checks out the tag with full history and tags. `workflow_dispatch` on `.github/workflows/release.yml` publishes an existing `vX.Y.Z` tag without moving it. If that tag tree lacks `scorecards/vX.Y.Z`, dispatch copies the directory from the dispatching ref (`main`) and still requires the manifest commit to equal the tag commit, be an ancestor of it, or match the tag tree's scorecard inputs digest. Every other gate runs against the tag's code. Live Phase 13 and Prove It runs need `PHASE13_SPEND_CAP_USD`.

The live-domain proof is `python3 benchmarks/live-domain-proof/harness/run.py --spend-cap-usd 5` and needs `OPENROUTER_API_KEY`. Its default spend cap is $5. `python3 benchmarks/live-domain-proof/harness/run.py --offline` runs the same harness with a fake provider. `make live-domain-proof` and `make live-domain-proof-offline` call those commands when `make` is installed.
