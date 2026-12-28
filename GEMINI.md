# Gemini instructions

Follow the canonical instructions in `AGENTS.md`. That file is the source of truth for repo map, commands, invariants, contribution rules, OpenAI-compatible provider setup, and per-role model routing.

Domain packs may declare `extends` to inherit a local or pinned git base. Inspect the merged result with `agent-factory domain resolve <dir>`. Build with `make build`. Current tree features are documented through v0.11.0 in `README.md` and `AGENTS.md`, including Wave A case board, adversarial verifier, disjoint specialist scopes, and mid-case escalation, plus Wave B capability bundles, tiered compaction, and runtime loop self-healing, plus v0.12.0 Wave C field-weighted precedent memory, the virtual `/memories` tool, and memory hygiene. Provider defaults, truncation retry, 429 mapping, citation repair, and refusal fallback are documented in `AGENTS.md`.
