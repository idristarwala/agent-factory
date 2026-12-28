# Claude instructions

Follow the canonical instructions in `AGENTS.md`. That file is the source of truth for repo map, commands, invariants, contribution rules, OpenAI-compatible provider setup, and per-role model routing.

Domain packs may declare `extends` to inherit a local or pinned git base. Inspect the merged result with `agent-factory domain resolve <dir>`. Build with `make build`. Current tree features are documented through v0.12.0 Waves A, B, and C in `README.md` and `AGENTS.md`, including declarative evidence sources, the public `pkg/source` SDK, unified predicate/scope algebra, source/authority provenance with taint tracking, the live drift circuit-breaker, `MineGaps` diagnose drafts, policy-aware split-half replay, field-weighted precedent memory, the virtual `/memories` tool, and memory hygiene, plus v0.11.0 swarm coordination and harness primitives. Provider defaults, truncation retry, 429 mapping, citation repair, and refusal fallback are documented in `AGENTS.md`.
