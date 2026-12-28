---
name: authoring-a-domain
description: Add a declarative domain without changing the Go foundation.
---

# Author a domain

Copy `examples/product-grouping` and edit:

- `domain.yaml`
- `schema.json`
- `policies.yaml`
- `SKILL.md`

Load it with the same loader used by the starter templates. See `docs/DOMAIN_AUTHORING.md`.

```bash
go test ./internal/domains
./agent-factory load-domain examples/product-grouping
```

`POST /api/observe` accepts inline evidence. Keep `present`, `absent`, `unknown`, and `failed` distinct. Domain `sources:` may bind a fact to `kind: http`, `graphql`, `sql`, or `mcp`. SQL needs `dsn_env` and a read-only query.

Use `allowed_answers` for a single choice, or `answer_fields` for named structured outputs. Custom exact checks belong in domain `checks` with an `id` and `assert`; do not add field names to the Go engine.

Set `execution_mode: practice` to record proposed changes without sending. Declare `specialists` and `specialist_policy` in the same folder; keep those prompts in the domain, not in the Go engine.

To reuse a canonical pack, set `extends: ../base-domain` in `domain.yaml`. Inspect the merge with `agent-factory domain resolve`. Remote bases must be `git+https://` refs pinned in `extends.lock.json`.
