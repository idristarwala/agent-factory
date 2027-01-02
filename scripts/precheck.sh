#!/usr/bin/env bash
# Run the same checks as required CI: go, postgres (optional), web,
# binary-quickstart, and agent-docs. Prints a pass or fail summary.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

POSTGRES=0
SELF_TEST=0
SAVED_DATABASE_URL="${DATABASE_URL:-}"
SAVED_AGENT_FACTORY_DB="${AGENT_FACTORY_DB:-}"
# Required CI runs the race suite without DATABASE_URL. Keep Postgres for the
# optional --postgres step only, matching the separate postgres CI job.
unset DATABASE_URL
PRECHECK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/agent-factory-precheck.XXXXXX")"
PRECHECK_PG_ADMIN=""
PRECHECK_PG_ENGINE=""
PRECHECK_PG_STORE=""
PRECHECK_PG_API=""
SERVE_PID=""
# Keep serve, smoke, and other local commands off the developer's own data.
export AGENT_FACTORY_DB="$PRECHECK_TMP/factory.db"
for arg in "$@"; do
  case "$arg" in
    --postgres) POSTGRES=1 ;;
    --self-test) SELF_TEST=1 ;;
    -h|--help)
      echo "Usage: scripts/precheck.sh [--postgres] [--self-test]"
      echo "  --postgres  also run the required PostgreSQL CI tests; needs DATABASE_URL"
      echo "  --self-test  check failure reporting and database isolation, then exit"
      exit 0
      ;;
    *)
      echo "unknown argument: $arg" >&2
      exit 2
      ;;
  esac
done

if [[ "${PRECHECK_POSTGRES:-}" == "1" ]]; then
  POSTGRES=1
fi

CI_GO_VERSION="1.26.12"
SUMMARY=()
FAILED=0

record() {
  SUMMARY+=("$1")
  # "PASS  name" becomes one row for scripts/attest.py.
  printf '%s\t%s\n' "${1%%  *}" "${1#*  }" >>"$PRECHECK_TMP/results.tsv"
}

run_step() {
  local name="$1"
  shift
  echo
  echo "==> $name"
  if "$@"; then
    record "PASS  $name"
  else
    record "FAIL  $name"
    FAILED=1
    return 1
  fi
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "missing command: $1" >&2
    return 1
  }
}

setup_ci_go() {
  need_cmd go || return 1
  local version
  version="$(go env GOVERSION 2>/dev/null || true)"
  if [[ "$version" != "go${CI_GO_VERSION}" ]]; then
    echo "using Go ${CI_GO_VERSION} to match CI (found ${version:-unknown})"
    export GOTOOLCHAIN="go${CI_GO_VERSION}"
  fi
  local goroot
  goroot="$(go env GOROOT)" || return 1
  GO_BIN="$goroot/bin/go"
  GOFMT_BIN="$goroot/bin/gofmt"
  if [[ ! -x "$GO_BIN" || ! -x "$GOFMT_BIN" ]]; then
    echo "Go ${CI_GO_VERSION} toolchain is missing go or gofmt" >&2
    return 1
  fi
  # Nested tools such as govulncheck and engine shards call `go` from PATH.
  # Keep that `go` on the same CI version, or govulncheck loads the 1.26 stdlib
  # with a 1.27 go list and fails.
  export GOROOT="$goroot"
  export PATH="$goroot/bin:$PATH"
  export GOTOOLCHAIN=local
  local got
  got="$("$GO_BIN" env GOVERSION)"
  if [[ "$got" != "go${CI_GO_VERSION}" ]]; then
    echo "precheck needs Go ${CI_GO_VERSION}, got ${got}" >&2
    return 1
  fi
  if [[ -z "${GOFLAGS:-}" ]]; then
    export GOFLAGS="'-gcflags=modernc.org/...=-d=checkptr=0' '-gcflags=modernc.org/sqlite/lib=-d=checkptr=0 -race=false'"
  fi
}

gofmt_check() {
  local dirty
  dirty="$("$GOFMT_BIN" -l . | grep -v '^web/' || true)"
  if [[ -n "$dirty" ]]; then
    echo "gofmt needed:"
    echo "$dirty"
    return 1
  fi
}

coverage_and_race_tests() {
  local pkgs
  mapfile -t pkgs < <("$GO_BIN" list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... | grep -Ev '/internal/(engine|lessons|api|store)$')
  "$GO_BIN" test -race -timeout 10m -covermode=atomic -coverprofile=coverage-packages.out "${pkgs[@]}" || return 1
  "$GO_BIN" test -race -timeout 10m -covermode=atomic -coverprofile=coverage-slow-packages.out ./internal/lessons ./internal/api ./internal/store || return 1
  local shard
  for shard in 0 1 2 3 4; do
    bash scripts/ci_engine_shard.sh "$shard" 5 || return 1
  done
}

coverage_floor() {
  python3 scripts/merge_coverage.py coverage.out \
    coverage-packages.out \
    coverage-slow-packages.out || return 1
  python3 scripts/check_coverage_floor.py coverage.out
}

plain_build() {
  python3 scripts/check_webui_placeholder.py || return 1
  CGO_ENABLED=0 "$GO_BIN" build -o /tmp/agent-factory-plain ./cmd/agent-factory || return 1
  /tmp/agent-factory-plain version
}

web_ci() {
  python3 scripts/check_webui_placeholder.py || return 1
  (cd web && npm ci && npm run typecheck && npm run lint && npm test && npm run build)
}

binary_quickstart() {
  (cd web && npm ci && npm run typecheck && npm run build) || return 1
  python3 scripts/sync_webui.py || return 1
  CGO_ENABLED=0 "$GO_BIN" build -o agent-factory ./cmd/agent-factory || return 1
  ./agent-factory version || return 1
  # quickstart writes .agent-factory/quickstart.db in the working directory.
  local qdir="$PRECHECK_TMP/quickstart"
  mkdir -p "$qdir" || return 1
  (
    cd "$qdir" || exit 1
    env -u DATABASE_URL AGENT_FACTORY_EXAMPLES="$ROOT/examples" "$ROOT/agent-factory" quickstart
  ) || return 1
  python3 scripts/check_embedded_ui.py --binary ./agent-factory --dist web/dist
}

trace_smoke() {
  python3 scripts/trace_smoke.py --binary ./agent-factory --protocol http/protobuf || return 1
  python3 scripts/trace_smoke.py --binary ./agent-factory --protocol grpc
}

stop_serve() {
  if [[ -n "${SERVE_PID:-}" ]]; then
    kill "$SERVE_PID" >/dev/null 2>&1 || true
    wait "$SERVE_PID" >/dev/null 2>&1 || true
    SERVE_PID=""
  fi
}

serve_smoke() {
  local port=8765
  if command -v python3 >/dev/null 2>&1; then
    port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
  fi
  local db="$PRECHECK_TMP/serve.db"
  env -u DATABASE_URL AGENT_FACTORY_DB="$db" AGENT_FACTORY_BOOTSTRAP_TOKEN=ci-bootstrap-token \
    ./agent-factory serve --addr "127.0.0.1:${port}" --no-workers &
  SERVE_PID=$!
  local i
  for i in $(seq 1 30); do
    if ! kill -0 "$SERVE_PID" >/dev/null 2>&1; then
      stop_serve
      echo "serve exited before becoming ready" >&2
      return 1
    fi
    if curl -fsS "http://127.0.0.1:${port}/healthz" >/dev/null; then
      break
    fi
    sleep 1
  done
  curl -fsS "http://127.0.0.1:${port}/" | grep -q "Agent Factory" || { stop_serve; return 1; }
  test "$(curl -sS -o /dev/null -w '%{http_code}' "http://127.0.0.1:${port}/api/status")" = "401" || { stop_serve; return 1; }
  curl -fsS -H "Authorization: Bearer ci-bootstrap-token" "http://127.0.0.1:${port}/api/status" >/dev/null || { stop_serve; return 1; }
  stop_serve
}

sdk_tests() {
  (cd sdk/ts && npm ci && npm run typecheck && npm run build && npm test) || return 1
  PYTHONPATH=sdk/python python3 -m unittest discover -s sdk/python/tests
}

live_sdk_tests() {
  local port
  port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')" || return 1
  env -u DATABASE_URL AGENT_FACTORY_DB="$PRECHECK_TMP/sdk-live.db" AGENT_FACTORY_BOOTSTRAP_TOKEN=sdk-live-token \
    ./agent-factory serve --addr "127.0.0.1:${port}" --no-workers &
  SERVE_PID=$!
  local i
  for i in $(seq 1 30); do
    if curl -fsS "http://127.0.0.1:${port}/healthz" >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  local status=0
  (
    export AGENT_FACTORY_LIVE_URL="http://127.0.0.1:${port}" AGENT_FACTORY_LIVE_TOKEN=sdk-live-token
    (cd sdk/ts && npm test) || exit 1
    PYTHONPATH=sdk/python python3 -m unittest discover -s sdk/python/tests
  ) || status=1
  stop_serve
  return "$status"
}

openapi_check() {
  "$GO_BIN" run ./cmd/openapi-gen || return 1
  git diff --exit-code internal/openapi/openapi.json || return 1
  python3 -c 'import json,sys; v=json.load(open("internal/openapi/openapi.json"))["info"]["version"]; sys.exit(0 if v=="1.3.3" else "OpenAPI info.version %s != 1.3.3" % v)' || return 1
  python3 scripts/check_openapi_typed.py
}

routedef_check() {
  python3 scripts/generate_routedef.py || return 1
  git diff --exit-code internal/api/routedef_table.go
}

leak_test() {
  python3 benchmarks/integrity/fixtures.py || return 1
  python3 -m unittest discover -s benchmarks/integrity/tests
}

govulncheck_run() {
  "$GO_BIN" install golang.org/x/vuln/cmd/govulncheck@latest || return 1
  local bin
  bin="$("$GO_BIN" env GOPATH)/bin/govulncheck"
  "$bin" ./...
}

windows_vet() {
  GOOS=windows "$GO_BIN" vet ./...
}

drop_precheck_db() {
  local admin="$1"
  local db="$2"
  [[ "$db" == precheck_engine_* || "$db" == precheck_store_* || "$db" == precheck_api_* ]] || {
    echo "refusing to drop database ${db}: precheck drops only databases it created" >&2
    return 1
  }
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${db}' AND pid <> pg_backend_pid();" >/dev/null || true
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS ${db};"
}

postgres_tests() {
  if [[ -z "${SAVED_DATABASE_URL:-}" ]]; then
    echo "DATABASE_URL is unset" >&2
    return 1
  fi
  need_cmd psql || return 1
  local base="${SAVED_DATABASE_URL%%\?*}"
  local admin="${base%/*}"
  local query=""
  if [[ "$SAVED_DATABASE_URL" == *\?* ]]; then
    query="?${SAVED_DATABASE_URL#*\?}"
  fi
  # Use DATABASE_URL only to reach the server. Never drop the named database.
  PRECHECK_PG_ADMIN="$admin"
  PRECHECK_PG_ENGINE="precheck_engine_$$"
  PRECHECK_PG_STORE="precheck_store_$$"
  PRECHECK_PG_API="precheck_api_$$"
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${PRECHECK_PG_ENGINE};" || return 1
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${PRECHECK_PG_STORE};" || return 1
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${PRECHECK_PG_API};" || return 1
  local pattern
  pattern="$("$GO_BIN" run scripts/postgres_tests.go ./internal/engine)" || return 1
  DATABASE_URL="${admin}/${PRECHECK_PG_ENGINE}${query}" \
    "$GO_BIN" test -race -timeout 10m ./internal/engine -count=1 -run "$pattern" || return 1
  pattern="$("$GO_BIN" run scripts/postgres_tests.go ./internal/streams)" || return 1
  DATABASE_URL="${admin}/${PRECHECK_PG_ENGINE}${query}" \
    "$GO_BIN" test -race -timeout 5m ./internal/streams -count=1 -run "$pattern" || return 1
  local package
  for package in ./internal/actions ./internal/decide; do
    pattern="$("$GO_BIN" run scripts/postgres_tests.go "$package")" || return 1
    DATABASE_URL="${admin}/${PRECHECK_PG_ENGINE}${query}" \
      "$GO_BIN" test -race -timeout 5m "$package" -count=1 -run "$pattern" || return 1
  done
  pattern="$("$GO_BIN" run scripts/postgres_tests.go ./internal/store)" || return 1
  DATABASE_URL="${admin}/${PRECHECK_PG_STORE}${query}" \
    "$GO_BIN" test -race -timeout 10m ./internal/store -count=1 -run "$pattern" || return 1
  pattern="$("$GO_BIN" run scripts/postgres_tests.go ./internal/api)" || return 1
  DATABASE_URL="${admin}/${PRECHECK_PG_API}${query}" \
    "$GO_BIN" test -race -timeout 10m ./internal/api -count=1 -run "$pattern"
}

cleanup_precheck() {
  stop_serve
  if [[ -n "${PRECHECK_PG_ENGINE:-}" && -n "${PRECHECK_PG_ADMIN:-}" ]]; then
    drop_precheck_db "$PRECHECK_PG_ADMIN" "$PRECHECK_PG_ENGINE" || true
    PRECHECK_PG_ENGINE=""
  fi
  if [[ -n "${PRECHECK_PG_STORE:-}" && -n "${PRECHECK_PG_ADMIN:-}" ]]; then
    drop_precheck_db "$PRECHECK_PG_ADMIN" "$PRECHECK_PG_STORE" || true
    PRECHECK_PG_STORE=""
  fi
  if [[ -n "${PRECHECK_PG_API:-}" && -n "${PRECHECK_PG_ADMIN:-}" ]]; then
    drop_precheck_db "$PRECHECK_PG_ADMIN" "$PRECHECK_PG_API" || true
    PRECHECK_PG_API=""
  fi
  if [[ -n "${PRECHECK_TMP:-}" && -d "$PRECHECK_TMP" ]]; then
    rm -rf "$PRECHECK_TMP"
  fi
  if [[ -n "${SAVED_AGENT_FACTORY_DB}" ]]; then
    export AGENT_FACTORY_DB="$SAVED_AGENT_FACTORY_DB"
  else
    unset AGENT_FACTORY_DB
  fi
}

self_test() {
  local failed=0
  first_fails() { false || return 1; true; }
  if first_fails; then
    echo "self-test failed: a function whose first command fails reported success" >&2
    failed=1
  fi
  if grep -F 'CREATE DATABASE ${PRECHECK_PG_ENGINE}' scripts/precheck.sh >/dev/null && grep -F 'precheck_engine_$$' scripts/precheck.sh >/dev/null; then
    :
  else
    echo "self-test failed: postgres tests do not create a unique engine database" >&2
    failed=1
  fi
  if ! grep -q 'CREATE DATABASE ${PRECHECK_PG_ENGINE}' scripts/precheck.sh; then
    echo "self-test failed: postgres tests do not create a unique engine database" >&2
    failed=1
  fi
  if ! grep -q -- '--no-workers' scripts/precheck.sh || ! grep -q 'AGENT_FACTORY_DB="$db"' scripts/precheck.sh; then
    echo "self-test failed: serve smoke does not isolate the database or disable workers" >&2
    failed=1
  fi
  if [[ -n "${SAVED_DATABASE_URL:-}" ]] && command -v psql >/dev/null 2>&1; then
    local base="${SAVED_DATABASE_URL%%\?*}"
    local admin="${base%/*}"
    local canary="precheck_canary_$$"
    psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${canary};" || return 1
    psql "${admin}/${canary}" -v ON_ERROR_STOP=1 -c "CREATE TABLE keep(id int); INSERT INTO keep VALUES (1);" || return 1
    PRECHECK_PG_ADMIN="$admin"
    PRECHECK_PG_ENGINE="precheck_engine_$$"
    PRECHECK_PG_STORE="precheck_store_$$"
    psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${PRECHECK_PG_ENGINE};" || return 1
    drop_precheck_db "$admin" "$canary" && {
      echo "self-test failed: drop_precheck_db dropped a database it did not create" >&2
      failed=1
    }
    local kept
    kept="$(psql "${admin}/${canary}" -tA -c "SELECT count(*) FROM keep")"
    if [[ "$kept" != "1" ]]; then
      echo "self-test failed: canary database was changed" >&2
      failed=1
    fi
    drop_precheck_db "$admin" "$PRECHECK_PG_ENGINE" || true
    PRECHECK_PG_ENGINE=""
    psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS ${canary};" || true
  fi
  return "$failed"
}

print_summary() {
  echo
  echo "precheck summary"
  local line
  for line in "${SUMMARY[@]}"; do
    echo "$line"
  done
  if [[ "$POSTGRES" -eq 0 ]]; then
    echo "SKIP  postgres (pass --postgres with DATABASE_URL to run required CI postgres tests)"
  fi
  python3 scripts/attest.py write "$PRECHECK_TMP/results.tsv" || FAILED=1
  if [[ "$FAILED" -ne 0 ]]; then
    echo "precheck: FAIL"
    return 1
  fi
  echo "precheck: PASS"
}

trap 'FAILED=1; print_summary; cleanup_precheck; exit 1' ERR
trap cleanup_precheck EXIT

need_cmd python3
need_cmd git
need_cmd bash

if [[ "$SELF_TEST" -eq 1 ]]; then
  trap - ERR
  self_test
  exit $?
fi

# The drift check itself is not a substitute for the named CI steps below.
run_step "precheck covers required CI" python3 scripts/check_precheck.py

run_step "Go ${CI_GO_VERSION} toolchain" setup_ci_go

# ci-step: go-packages/gofmt
run_step "gofmt" gofmt_check

# ci-step: go-packages/vet
run_step "go vet" "$GO_BIN" vet ./...

# ci-step: go-packages/vet for Windows
run_step "GOOS=windows go vet" windows_vet

# ci-step: go-packages/engine shard matrix
run_step "engine shard matrix" "$GO_BIN" run scripts/engine_shard.go check-workflow 5 2

# ci-step: go-packages/test
# ci-step: go-slow-packages/test
# ci-step: go-engine/test engine shard
run_step "go test -race" coverage_and_race_tests

# ci-step: go-packages/package boundaries
run_step "package boundaries" "$GO_BIN" run scripts/check_deps.go

# ci-step: go-packages/govulncheck
run_step "govulncheck" govulncheck_run

# ci-step: go-packages/go build without Node
run_step "go build without Node" plain_build

# ci-step: go/require Go jobs
record "PASS  required Go jobs covered by the race, vet, and coverage steps"

# ci-step: go/coverage floor
run_step "coverage floor" coverage_floor

# ci-step: web/python3 scripts/check_webui_placeholder.py
# ci-step: web/cd web && npm ci && npm run typecheck && npm run lint && npm test && npm run build
run_step "web" web_ci

# ci-step: binary/cd web && npm ci && npm run typecheck && npm run build
# ci-step: binary/python3 scripts/sync_webui.py
# ci-step: binary/CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
# ci-step: binary/./agent-factory version
# ci-step: binary/./agent-factory quickstart
# ci-step: binary/embedded UI matches current web build
run_step "binary-quickstart" binary_quickstart

# ci-step: binary/a case reaches an OpenTelemetry Collector
if docker info >/dev/null 2>&1; then
  run_step "trace smoke" trace_smoke
else
  echo
  echo "==> trace smoke skipped: Docker is not running"
  record "SKIP  trace smoke (Docker is not running)"
fi

# ci-step: binary/serve smoke
run_step "serve smoke" serve_smoke

# ci-step: binary/SDK tests
run_step "SDK tests" sdk_tests

# ci-step: binary/live SDK integration
run_step "live SDK integration" live_sdk_tests

# ci-step: docs/python3 scripts/check_precheck.py
run_step "precheck drift check" python3 scripts/check_precheck.py

# ci-step: docs/python3 scripts/check_prepared_scorecard.py
run_step "prepared scorecard" python3 scripts/check_prepared_scorecard.py

# ci-step: docs/python3 scripts/check_release_workflow.py
run_step "release workflow" python3 scripts/check_release_workflow.py

# ci-step: docs/python3 scripts/generate_routedef.py && git diff --exit-code internal/api/routedef_table.go
run_step "routedef table" routedef_check

# ci-step: docs/python3 scripts/check_store_all.py
run_step "store All list" python3 scripts/check_store_all.py

# ci-step: go/guard files from main
# ci-step: docs/guard files from main
# CI replaces guard files with the version on main. Here they are only compared.
run_step "guard files" python3 scripts/guard.py check

# ci-step: docs/review gate tests
run_step "review gate tests" python3 -m unittest discover -s scripts/tests

# ci-step: docs/benchmark leak test
run_step "benchmark leak test" leak_test

# ci-step: docs/OpenAPI document matches generator
run_step "OpenAPI document" openapi_check

# The first docs step is check_agent_docs.py; run it here as well so a later
# edit cannot hide a docs failure behind the drift check.
# ci-step: docs/python3 scripts/check_agent_docs.py
run_step "agent docs" python3 scripts/check_agent_docs.py

if [[ "$POSTGRES" -eq 1 ]]; then
  # ci-step: postgres/engine and stream tests on PostgreSQL
  # ci-step: postgres/action and decision tests on PostgreSQL
  # ci-step: postgres/store tests on PostgreSQL
  # ci-step: postgres/api tests on PostgreSQL
  run_step "postgres" postgres_tests
else
  echo
  echo "==> postgres skipped"
fi

trap - ERR
print_summary
