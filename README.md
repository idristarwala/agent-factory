# Agent Factory

Agent Factory is an open-source system that learns from corrections given in
plain language, while people keep control of real changes. A correction is a
hypothesis about future cases. It takes effect only after it is understood,
checked for conflicts, and supported by evidence.

This repository is being built from *Agent Factory: technical design paper*
(27 Dec 2026). Phase 1 delivers the architecture, domain model, core
operations, durable storage, domain-pack boundary, and properties P1–P13.
The learning loop, three shipped domains, quickstart UI, and evaluation
harness land in Phase 2 on this same foundation.

## Run from a clean checkout

```bash
make check
```

That command creates a virtualenv, installs the package, and runs tests,
lint, and typecheck. The runtime uses only the Python standard library.
Tests need `pytest`, `ruff`, and `mypy` (installed by `make`).

The system runs with **no account and no API key**. The default model
provider is offline and deterministic.

```bash
.venv/bin/agent-factory --help
```

## Open-source commitments

- Anyone can run, inspect, change, and build on this code. The license is
  pending the project owner's choice; see `LICENSE.md`.
- The system does not depend on one AI company, cloud, or employer. Model
  providers sit behind an interface.
- Examples and fixtures use synthetic data only. No personal information.
- **No telemetry or usage reporting happens by default.** Optional reporting
  stays off unless the operator sets `AGENT_FACTORY_TELEMETRY=1`. See
  `docs/telemetry.md`.
- Builders work from the design paper and public knowledge.

## Where to read next

- `ARCHITECTURE.md` — structure, work loop, learning loop, foundation boundary
- `DESIGN.md` — the 16 builder decisions
- `docs/domain-packs.md` — how to add a field without changing the foundation
- `docs/telemetry.md` — usage reporting is opt-in and off by default
