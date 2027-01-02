# Example domains

Each folder is a complete domain. Copy one as a starting point for your own.

| Folder | Case | Outside action |
| --- | --- | --- |
| `product-grouping/` | a set of listings | update a pretend catalog group |
| `support-requests/` | one request | send to a pretend queue |
| `health-wellness-claims/` | one claim and its evidence | none; wording check only |
| `price-records/` | one SKU with named price fields | update a catalog price |
| `exception-sensing/` | one operational exception record | record a finding |

`tracing/` holds Docker Compose files for Langfuse, Jaeger, and Grafana Tempo. See [Tracing](../docs/tracing.md).

## Layout

- `domain.yaml` — goal, answers, authorities, limits
- `schema.json` — JSON Schema for records
- `policies.yaml` — harm limits and approval notes
- `SKILL.md` — procedural rubric used by propose, check, and evaluation

Test a domain, then load it:

```bash
./agent-factory domain test examples/product-grouping
./agent-factory load-domain examples/product-grouping
```

[Domain authoring](../docs/DOMAIN_AUTHORING.md) explains every field.
