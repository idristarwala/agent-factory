# Agent Factory

[![CI](https://github.com/idristarwala/agent-factory/actions/workflows/ci.yml/badge.svg)](https://github.com/idristarwala/agent-factory/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/idristarwala/agent-factory)](https://github.com/idristarwala/agent-factory/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**The goal:** Give agent-factory a goal, and the steward builds, runs and improves the swarm of agents needed to reach it. Feedback from customers and stakeholders becomes the rules that govern the swarm.

Agent Factory is an open source platform for running AI agents on real operational work. Agents propose answers, ordinary code checks them, and people keep control of what changes. When someone corrects an answer in plain language, the correction is tested against past cases before it becomes a rule.

Give it a goal and past cases with known answers, and the steward (`internal/steward`) writes the instructions, creates agents, and tests them on cases it held back. It keeps a team only when the team beats one agent. For a numeric goal, meeting it also requires beating the naive "same as today" baseline. If a build stops before that final test, it keeps the best design it already scored and says that the design was not finally tested. You can also describe the work yourself in a small folder of files, called a domain.

## Features

- **Learns from corrections.** Plain-language feedback becomes a rule with a clear scope. Each rule is tested on held-out cases, and its owner sees every decision it would change before it goes live. Feedback, lessons, replay, drift, and outcomes live in `internal/lessons`.
- **People stay in charge.** Outside changes go through preview, approval, a single-use authorization, and a confirmed receipt. Neither feedback nor model output can widen an agent's permissions.
- **Agents find and help each other.** Each agent has a card with its skills, tools, and limits, and looks up others of the same tenant. Every message is signed and says what its author had read. An agent that answers another one may use only the tools that both have.
- **Explains every answer.** Evidence, checks, decisions, and rules are recorded, so an explanation is read from the record and never invented by a model.
- **Works in any field.** A domain is a folder of YAML, JSON Schema, and Markdown. No engine code changes.
- **Uses the models you choose.** OpenAI, Anthropic, Gemini, xAI, and any OpenAI-compatible gateway, with a separate model for each role if you want one.
- **Connects to your systems.** MCP servers, HTTP, GraphQL, and SQL sources, signed webhooks, and schedules. HTTP action targets use the same egress policy as other outbound calls.
- **Forecasts with statistical models.** Agents call forecasting and change-point tools instead of guessing numbers. Pattern discovery across whole datasets is experimental. Swarm discovery searches only the discovery split, runs later rounds, and confirms on holdout after search ends. Detectors, profiling, and the discovery loop live in `internal/discovery`. Discovery model inputs mask personal data and fence untrusted dataset text. Holdout is chronological or entity-grouped, and a finding is checked against confounders and data-quality artifacts before it is kept. A discovery run stops at its cost and token caps, remembers verified findings across runs, and records a trace for each hypothesis. Investigations load typed named tables through the read-only SQL connector, so queries can join those tables. The steward can also build an investigation swarm that queries named tables with read-only SQL, runs sandboxed scripts, and calls pattern tools.
- **Learns from realized outcomes.** In autonomous mode, or when `outcome_autonomy` is enabled, the factory scores forecasts, findings, and actions against what happened, raises or lowers trust per finding type, canaries actions, applies learned calibration, and rolls back changes that make the target metric worse.
- **Runs as one binary.** The CLI, HTTP API, workers, and web UI ship together, with SQLite for one machine and PostgreSQL for many. Both keep tenant rows isolated and migrate the schema in place. A signed-in session keeps the tenant and scopes of the token that created it. Live writes use the store tenant; a `tenant_id` inside a JSON body cannot retarget another tenant. Case advance, propose, the tool loop, deferred tools, and specialists live in `internal/runtime`.

## Quickstart

You need Go 1.26 or later and Node 22 or later. No account or API key is required. `make build` compiles the web UI and embeds it. A plain `go build` or `go install` still works without Node, using a committed placeholder; `serve` then asks you to run `make build` or download a release binary.

```bash
git clone https://github.com/idristarwala/agent-factory
cd agent-factory
make build
./agent-factory quickstart
```

The demo groups product listings, takes a correction, tests the new rule on held-out cases, activates it, and answers a later case the new way. It uses a built-in offline provider, so it makes no model calls.

To explore the web UI with the same data:

```bash
./agent-factory quickstart --serve
```

Open <http://127.0.0.1:8765> and sign in with the owner token printed in the terminal.

Prebuilt binaries for Linux, macOS, and Windows are on the [releases page](https://github.com/idristarwala/agent-factory/releases). Next, follow [Getting started](docs/getting-started.md) to connect a live model and load your own domain.

## How it works

```mermaid
flowchart LR
  Case["Case and evidence"] --> Propose["Worker proposes"]
  Propose --> Check["Code checks"]
  Check --> Decide["Person or standing permission decides"]
  Decide --> Act["Approved change is sent and confirmed"]
  Decide --> Feedback["Correction in plain language"]
  Feedback --> Test["New rule is tested on past cases"]
  Test --> Approve["Owner approves"]
  Approve --> Propose
```

| Role | What it does |
| --- | --- |
| Worker | Proposes an answer from the evidence and the active rules |
| Steward | Turns feedback into a precise rule and drafts improvements |
| Judge | Comments on rule tests. The pass or fail gate is statistical and runs in ordinary code |
| Specialist agents | Split a case or an investigation between several agents that share a board |

The CLI, API, and domain files call a rule a `lesson`. [Names in the app](docs/getting-started.md#names-in-the-app) lists the other differences.

[Architecture](docs/ARCHITECTURE.md) covers the request flow, storage, and state machines. Prove It scorecards are built in `internal/scorecard`. Trust, the arbiter, approvals, and rules live in `internal/governance`. Feedback, lessons, and outcomes live in `internal/lessons`. Admit and observe live in `internal/observe`. Checks and decisions live in `internal/decide`. Preview, execute, and delivery live in `internal/actions`.

## Use a live model

Set a provider key and start the server:

```bash
export ANTHROPIC_API_KEY=...
./agent-factory load-domain examples/support-requests
./agent-factory serve
```

[Configuration](docs/configuration.md) lists every provider, per-role models, and gateways such as OpenRouter.

## Benchmarks

The latest live sweep ran v1.7.1 with seven model pairings on fixed item sets.

| Suite | Result |
| --- | --- |
| 11 single-turn domains: retail, health, supply chain, security, finance, logistics, and support | 4,271 of 4,690 correct (91.1%) |
| τ-bench Retail, multi-turn with tools | 66 of 70 episodes (94.3%) |

Results by domain and model, including pattern discovery, are in [Benchmarks](benchmarks/README.md).

`examples/exception-sensing` is the starter domain for detecting, deduplicating, attributing, and routing operational exceptions. Its offline eval needs no network and no API key:

```bash
python3 benchmarks/exception-sensing/eval/run.py --offline --out /tmp/exception-sensing-scorecard.json
```

The scorecard covers detection and dedup, attribution, and routing on the Heizen, DataCo, store-inventory, and perpetual-inventory slices. Dataset sources, licenses, and which labels are derived are in [Exception-sensing evaluation](docs/benchmarks/exception-sensing.md).

## Documentation

| Guide | Contents |
| --- | --- |
| [Getting started](docs/getting-started.md) | Install, run the demo, connect a model, load a domain |
| [Domain authoring](docs/DOMAIN_AUTHORING.md) | Every file and field in a domain folder |
| [Configuration](docs/configuration.md) | Providers, storage, workers, limits, and environment variables |
| [Tracing](docs/tracing.md) | Follow a case in Langfuse, Jaeger, Grafana Tempo, or another OpenTelemetry backend. [Why it is vendor-neutral](DESIGN.md#vendor-neutral-agent-tracing) |
| [CLI reference](docs/cli.md) | All commands |
| [HTTP API](docs/api.md) | All routes, plus OpenAPI and SDKs |
| [Security](docs/security.md) | Authentication, permissions, network rules, and secrets |
| [Architecture](docs/ARCHITECTURE.md) | How the system is built |

The [documentation index](docs/README.md) lists everything else.

## Contributing

Issues and pull requests are welcome. Start with [CONTRIBUTING.md](CONTRIBUTING.md). Coding agents should also read [AGENTS.md](AGENTS.md). Go files use topic names, and CI checks aggregate and per-package coverage floors.

## License

[MIT](LICENSE)
