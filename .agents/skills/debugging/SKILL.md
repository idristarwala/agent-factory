---
name: debugging
description: Debug refusals, Unknown actions, and storage issues.
---

# Debugging

```bash
go test -race ./...
./agent-factory status
./agent-factory explain <id>
```

- A refusal is recorded as an event and must leave state unchanged.
- An outside action left `sent` after a crash becomes `Unknown`.
- SQLite is the default. Set `DATABASE_URL` to use PostgreSQL.
- Evidence `unknown` and `failed` are not `absent`.
