.PHONY: web go-build build test lint format vet typecheck quickstart evaluate check docs-check

VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT)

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

check: lint vet test docs-check
