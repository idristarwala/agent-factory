.PHONY: help web go-build build test lint format vet typecheck quickstart evaluate check docs-check check-docs precheck release-prep clean forecast-test forecast-eval live-domain-proof live-domain-proof-offline

VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
SCORECARD_COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT)

help:
	@echo "Agent Factory make targets:"
	@echo "  make web         Install, typecheck, lint, test, and build the UI, then sync internal/webui/dist"
	@echo "  make build       Build the UI, sync embed assets, and compile the agent-factory binary"
	@echo "  make test        Run go test -race ./..."
	@echo "  make check-docs  Run python3 scripts/check_agent_docs.py"
	@echo "  make release-prep VERSION=x.y.z  Generate the Prove It scorecard before tagging"
	@echo "  make check       Lint, vet, test, and check agent docs"
	@echo "  make precheck    Run the same checks as required CI and print a summary"
	@echo "  make clean       Remove the binary and generated UI build output"

web:
	cd web && npm ci && npm run typecheck && npm run lint && npm test && npm run build
	python3 scripts/sync_webui.py

go-build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o agent-factory ./cmd/agent-factory

build: web go-build

test:
	go test -race ./...

lint: vet
	@test -z "$$(gofmt -l . | grep -v '^web/' || true)"

format:
	gofmt -w $$(find . -name '*.go' -not -path './web/*')

vet:
	go vet ./...

typecheck:
	cd web && npm ci && npm run typecheck

quickstart: go-build
	./agent-factory quickstart

evaluate:
	./agent-factory evaluate

docs-check:
	python3 scripts/check_agent_docs.py

check-docs: docs-check

release-prep:
	@echo "$(VERSION)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$$' || { echo "release-prep requires VERSION=x.y.z"; exit 1; }
	CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
	AGENT_FACTORY_BIN=$(CURDIR)/agent-factory python3 benchmarks/proveit/reproduce.py --offline --version $(VERSION) --commit $(SCORECARD_COMMIT) --out benchmarks/proveit/scorecards/v$(VERSION) --publish-latest
	python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/v$(VERSION) --commit $(SCORECARD_COMMIT)
	python3 scripts/check_prepared_scorecard.py $(VERSION)

forecast-test:
	go test ./internal/forecast ./internal/changepoint
	PYTHONPATH=tools python3 -m unittest discover -s tools/forecast_mcp/tests

forecast-eval: go-build
	AGENT_FACTORY_BIN=$(CURDIR)/agent-factory python3 benchmarks/proveit/forecast_excellence.py

live-domain-proof-offline: go-build
	AGENT_FACTORY_BIN=$(CURDIR)/agent-factory python3 benchmarks/live-domain-proof/harness/run.py --offline

live-domain-proof: go-build
	AGENT_FACTORY_BIN=$(CURDIR)/agent-factory python3 benchmarks/live-domain-proof/harness/run.py --spend-cap-usd $${LIVE_DOMAIN_PROOF_SPEND_CAP_USD:-5}

check: lint vet test docs-check

precheck:
	bash scripts/precheck.sh $(if $(POSTGRES),--postgres,)

clean:
	rm -f agent-factory agent-factory.exe
	rm -rf web/dist
	python3 scripts/sync_webui.py --clean
