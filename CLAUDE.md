# Claude instructions

Follow the canonical instructions in `AGENTS.md`. That file is the source of truth for repo map, commands, invariants, contribution rules, OpenAI-compatible provider setup, and per-role model routing.

Domain packs may declare `extends` to inherit a local or pinned git base. Inspect the merged result with `agent-factory domain resolve <dir>`. Build with `make build`. Current tree features are documented through v0.13.0 Wave A in `README.md` and `AGENTS.md`, including human review claiming, ExpertTimeLimit SLAs, inter-reviewer calibration, named scoped tokens, standing-permission admin, optional OIDC/SSO, and two-session authorize/cosign quorum, plus v0.12.0 sources, predicates, provenance, drift, MineGaps, split-half replay, and memory hygiene, plus v0.11.0 swarm coordination and harness primitives. Provider defaults, truncation retry, 429 mapping, citation repair, and refusal fallback are documented in `AGENTS.md`.
