---
name: onboarding
description: Orient on Agent Factory and get a first keyless result.
---

# Onboarding

1. Read `AGENTS.md`.
2. Build and run the keyless quickstart:

```bash
make build
./agent-factory quickstart
```

The same build without Make:

```bash
cd web && npm ci && npm run typecheck && npm run build
cd ../ && mkdir -p internal/webui/dist && rm -rf internal/webui/dist/* && cp -a web/dist/. internal/webui/dist/
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
./agent-factory quickstart
```

3. Confirm `later_answer` is `split` and the run finishes in under 15 minutes. The demo is unattended, so clarify-first intake does not wait for a person. Attended hybrid and human-governed jobs still wait for confirmation.
4. Read `docs/ARCHITECTURE.md` for the Mermaid diagrams of request flow, learning, storage, and state machines.
5. Load a domain with `./agent-factory load-domain examples/product-grouping`.
