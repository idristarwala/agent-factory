#!/usr/bin/env bash
# Run the same checks as required CI: go, postgres (optional), web,
# binary-quickstart, and agent-docs. Prints a pass or fail summary.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

POSTGRES=0
SAVED_DATABASE_URL="${DATABASE_URL:-}"
# Required CI runs the race suite without DATABASE_URL. Keep Postgres for the
# optional --postgres step only, matching the separate postgres CI job.
unset DATABASE_URL
for arg in "$@"; do
  case "$arg" in
    --postgres) POSTGRES=1 ;;
    -h|--help)
      echo "Usage: scripts/precheck.sh [--postgres]"
      echo "  --postgres  also run the required PostgreSQL CI tests; needs DATABASE_URL"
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
WARNED=0

record() {
  SUMMARY+=("$1")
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

warn_step() {
  local name="$1"
  shift
  echo
  echo "==> $name"
  if "$@"; then
    record "PASS  $name"
  else
    record "WARN  $name"
    WARNED=1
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
  export GOFLAGS="${GOFLAGS:--gcflags=modernc.org/...=-d=checkptr=0}"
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
  "$GO_BIN" test -race -timeout 10m -covermode=atomic -coverprofile=coverage-lessons.out ./internal/lessons || return 1
  "$GO_BIN" test -race -timeout 10m -covermode=atomic -coverprofile=coverage-api.out ./internal/api || return 1
  "$GO_BIN" test -race -timeout 10m -covermode=atomic -coverprofile=coverage-store.out ./internal/store || return 1
  local shard
  for shard in 0 1 2 3 4 5 6 7; do
    bash scripts/ci_engine_shard.sh "$shard" 8 || return 1
  done
}

coverage_floor() {
  python3 scripts/merge_coverage.py coverage.out \
    coverage-packages.out \
    coverage-lessons.out \
    coverage-api.out \
    coverage-store.out || return 1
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
  ./agent-factory quickstart || return 1
  python3 scripts/check_embedded_ui.py --binary ./agent-factory --dist web/dist
}

serve_smoke() {
  local port=8765
  if command -v python3 >/dev/null 2>&1; then
    port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
  fi
  AGENT_FACTORY_BOOTSTRAP_TOKEN=ci-bootstrap-token \
    ./agent-factory serve --addr "127.0.0.1:${port}" &
  local pid=$!
  local i
  for i in $(seq 1 30); do
    if curl -fsS "http://127.0.0.1:${port}/healthz" >/dev/null; then
      break
    fi
    sleep 1
  done
  curl -fsS "http://127.0.0.1:${port}/" | grep -q "Agent Factory" || { kill "$pid" >/dev/null 2>&1 || true; return 1; }
  test "$(curl -sS -o /dev/null -w '%{http_code}' "http://127.0.0.1:${port}/api/status")" = "401" || { kill "$pid" >/dev/null 2>&1 || true; return 1; }
  curl -fsS -H "Authorization: Bearer ci-bootstrap-token" "http://127.0.0.1:${port}/api/status" >/dev/null || { kill "$pid" >/dev/null 2>&1 || true; return 1; }
  kill "$pid" >/dev/null 2>&1 || true
  wait "$pid" >/dev/null 2>&1 || true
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

govulncheck_run() {
  "$GO_BIN" install golang.org/x/vuln/cmd/govulncheck@latest || return 1
  local bin
  bin="$("$GO_BIN" env GOPATH)/bin/govulncheck"
  "$bin" ./...
}

windows_vet() {
  GOOS=windows "$GO_BIN" vet ./...
}

reset_postgres_db() {
  local admin="$1"
  local db="$2"
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${db}' AND pid <> pg_backend_pid();" >/dev/null
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS ${db};"
  psql "${admin}/postgres" -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${db};"
}

postgres_tests() {
  if [[ -z "${SAVED_DATABASE_URL:-}" ]]; then
    echo "DATABASE_URL is unset" >&2
    return 1
  fi
  local DATABASE_URL="$SAVED_DATABASE_URL"
  need_cmd psql
  local base="${DATABASE_URL%%\?*}"
  local admin="${base%/*}"
  local engine_db="${base##*/}"
  local query=""
  if [[ "$DATABASE_URL" == *\?* ]]; then
    query="?${DATABASE_URL#*\?}"
  fi
  # CI starts from an empty Postgres service. Recreate the databases so a
  # second local run does not fail on leftover rows.
  reset_postgres_db "$admin" "$engine_db" || return 1
  reset_postgres_db "$admin" agent_factory_store || return 1
  local pattern
  pattern="$("$GO_BIN" run scripts/postgres_tests.go ./internal/engine)" || return 1
  DATABASE_URL="${admin}/${engine_db}${query}" \
    "$GO_BIN" test -race -timeout 10m ./internal/engine -count=1 -run "$pattern" || return 1
  pattern="$("$GO_BIN" run scripts/postgres_tests.go ./internal/store)" || return 1
  DATABASE_URL="${admin}/agent_factory_store${query}" \
    "$GO_BIN" test -race -timeout 10m ./internal/store -count=1 -run "$pattern"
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
  if [[ "$FAILED" -ne 0 ]]; then
    echo "precheck: FAIL"
    return 1
  fi
  if [[ "$WARNED" -ne 0 ]]; then
    echo "precheck: PASS (with warnings)"
    return 0
  fi
  echo "precheck: PASS"
}

trap 'FAILED=1; print_summary; exit 1' ERR

need_cmd python3
need_cmd git
need_cmd bash

# ci-step: docs/python3 scripts/check_agent_docs.py
# The drift check itself is not a substitute for the named CI steps below.
run_step "precheck covers required CI" python3 scripts/check_precheck.py

run_step "Go ${CI_GO_VERSION} toolchain" setup_ci_go

# ci-step: go-packages/gofmt
run_step "gofmt" gofmt_check

# ci-step: go-packages/vet
run_step "go vet" "$GO_BIN" vet ./...

# ci-step: go-packages/engine shard matrix
run_step "engine shard matrix" "$GO_BIN" run scripts/engine_shard.go check-workflow 8

# ci-step: go-packages/test
# ci-step: go-lessons/test
# ci-step: go-api/test
# ci-step: go-store/test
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

# ci-step: binary/serve smoke
run_step "serve smoke" serve_smoke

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

# ci-step: docs/OpenAPI document matches generator
run_step "OpenAPI document" openapi_check

# The first docs step is check_agent_docs.py; run it here as well so a later
# edit cannot hide a docs failure behind the drift check.
run_step "agent docs" python3 scripts/check_agent_docs.py

if [[ "$POSTGRES" -eq 1 ]]; then
  # ci-step: postgres/engine tests on PostgreSQL
  # ci-step: postgres/store tests on PostgreSQL
  run_step "postgres" postgres_tests
else
  echo
  echo "==> postgres skipped"
fi

warn_step "GOOS=windows go vet" windows_vet

trap - ERR
print_summary
