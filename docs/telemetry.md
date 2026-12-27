# Telemetry

Agent Factory sends **no usage data unless the person who runs it agrees**.

## Default

Telemetry is off. The process does not open a network connection to report
usage, crashes, or configuration. There is no hidden identifier and no
background reporter.

## Opt in

An operator may set:

```bash
export AGENT_FACTORY_TELEMETRY=1
```

Even then, this Phase 1 build still sends nothing. The flag only records
that the operator opted in, so a later reporter can be added without
changing the default. Until a reporter exists, the flag has no effect
beyond that recorded consent.

## What is never collected

Credentials, personal data, case content, feedback text, and model inputs
are never usage data. Logs redact secrets and private payloads.
