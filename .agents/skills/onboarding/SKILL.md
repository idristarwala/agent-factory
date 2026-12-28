---
name: onboarding
description: Orient on Agent Factory and get a first keyless result.
---

# Onboarding

1. Read `AGENTS.md`.
2. Build and run the keyless quickstart:

```bash
cd web && npm ci && npm run typecheck && npm run build
cd ../ && mkdir -p internal/webui/dist && cp -a web/dist/. internal/webui/dist/
CGO_ENABLED=0 go build -o agent-factory ./cmd/agent-factory
./agent-factory quickstart
```

3. Confirm `later_answer` is `split` and the run finishes in under 15 minutes.
