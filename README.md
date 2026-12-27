# Agent Factory

Agent Factory is an open-source system that learns from corrections given in
plain language, while people keep control of real changes. A correction is a
hypothesis about future cases. It takes effect only after it is understood,
checked for conflicts, and supported by evidence.

## Quickstart (about 15 minutes, no account or key)

```bash
git clone https://github.com/idristarwala/agent-factory.git
cd agent-factory
make quickstart
```

That installs the package and runs a synthetic grouping session with the
offline provider. You should see a first proposal, a plain-language
correction, and a later case answered with the learned lesson.

A dry run of `make quickstart` on this build finished in well under a minute
after install. The 15-minute budget is for a newcomer who also reads the
proposal, gives the correction, and opens the explanation.

```bash
.venv/bin/agent-factory explain <proposal-id>
.venv/bin/agent-factory serve
```

## Check the repository

```bash
make check
make evaluate
```

`make check` runs tests, lint, format, and typecheck. The 24 external
property tests live in `tests/test_external_properties.py`.

## Open-source commitments

- Anyone can run, inspect, change, and build on this code. The license is
  pending the project owner's choice; see `LICENSE.md`.
- The system does not depend on one AI company, cloud, or employer.
- Examples and fixtures use synthetic data only.
- No telemetry happens by default. See `docs/telemetry.md`.

## Where to read next

- `ARCHITECTURE.md` — structure and foundation boundary
- `DESIGN.md` — the 16 builder decisions
- `docs/domain-packs.md` — add a field without changing the foundation
- `docs/evaluation.md` — synthetic benchmarks and the experiment
- `docs/HANDOVER.md` — statements, limits, and outstanding people tests
- `docs/RELEASING.md` — CI gates, branch protection, and releases
