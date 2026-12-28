# Customizing

## Fork

```bash
git clone https://github.com/idristarwala/agent-factory
cd agent-factory
```

## Change a domain

Copy a folder under `examples/`, edit the YAML/JSON and `SKILL.md`, and load that folder. Do not add field names to `internal/engine`.

## Change a provider

Set the environment variables in `README.md`. To force the offline provider:

```bash
AGENT_FACTORY_PROVIDER=offline ./agent-factory quickstart
```

## Change storage

```bash
DATABASE_URL=postgres://user:pass@host:5432/agent_factory ./agent-factory serve
```

## Change the UI

Edit `web/src`, then:

```bash
cd web && npm ci && npm run typecheck && npm run build
```

Rebuild the Go binary so `go:embed` picks up the new assets.
