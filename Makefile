.PHONY: help web go-build build test lint format vet typecheck quickstart evaluate check docs-check check-docs clean

VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT)

help:
	@echo "Agent Factory make targets:"
	@echo "  make web         Install, typecheck, lint, test, and build the UI, then sync internal/webui/dist"
	@echo "  make build       Build the UI, sync embed assets, and compile the agent-factory binary"
	@echo "  make test        Run go test -race ./..."
	@echo "  make check-docs  Run python3 scripts/check_agent_docs.py"
	@echo "  make check       Lint, vet, test, and check agent docs"
	@echo "  make clean       Remove the binary and generated UI build output"

web:
	cd web && npm ci && npm run typecheck && npm run lint && npm test && npm run build
	mkdir -p internal/webui/dist
	rm -rf internal/webui/dist/*
	cp -a web/dist/. internal/webui/dist/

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

check: lint vet test docs-check

clean:
	rm -f agent-factory agent-factory.exe
	rm -rf web/dist
