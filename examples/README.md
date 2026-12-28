# Starter domain templates

Each folder is a declarative domain. The Go core loads them without domain-specific code.

| Folder | Case | Outside action |
| --- | --- | --- |
| `product-grouping/` | a set of listings | update a pretend catalog group |
| `support-requests/` | one request | send to a pretend queue |
| `health-wellness-claims/` | one claim and its evidence | none; wording check only |
| `price-records/` | one SKU with named price fields | update a catalog price |

## Layout

- `domain.yaml` — goal, answers, authorities, limits
- `schema.json` — JSON Schema for records
- `policies.yaml` — harm limits and approval notes
- `SKILL.md` — procedural rubric used by propose, check, and evaluation

Copy a folder, change the files, and load it with the same loader. Do not edit the foundation to add a field of work.

```bash
./agent-factory load-domain examples/product-grouping
```

Annotated files, inline evidence, and MCP declarations are in `docs/DOMAIN_AUTHORING.md`.
