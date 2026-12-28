# Domain authoring

A domain is a folder. No Go code is required.

## Files

- `domain.yaml` or `domain.json`
- `schema.json`
- `policies.yaml` or `policies.json`
- `SKILL.md`

## Required limits

`h_max`, `spending_limit` (B), and `expert_time_limit` (T) must be positive.

## Load and validate

```bash
go test ./internal/domains
./agent-factory load-domain examples/product-grouping
```

Invalid records fail JSON Schema validation with a field-level error.

## MCP

Declare servers in the domain file when a domain needs an external tool, source, or judge. Tool calls still go through Preview, Authorize, Execute, and Settle.

## Starter templates

Copy one of:

- `examples/product-grouping`
- `examples/support-requests`
- `examples/health-wellness-claims`
