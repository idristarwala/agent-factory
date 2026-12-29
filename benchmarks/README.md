# Real-world benchmarks

This folder holds the completed Agent Factory **v0.9.0** 12-phase real-world benchmark sweep: the methodology for the suite, and the master scorecard of recorded results. Phase 13 adds pattern finding and root-cause discovery; its harness, manifests, and offline gate live under [phase13/](phase13/README.md). v1.3.0 Wave 2 adds the published generality index, non-retail packs, the pack guard, and chronological learning-curve replay. v1.3.0 Wave 4 publishes the reproducible Prove It scorecard at [PROVEIT_SCORECARD.md](PROVEIT_SCORECARD.md). Methodology is in [proveit/METHODOLOGY.md](proveit/METHODOLOGY.md). The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory; those artifacts are superseded until v1.3.3 regeneration.

The published numbers are in [V0.9.0_MASTER_SCORECARD.md](V0.9.0_MASTER_SCORECARD.md). The sweep used binary `agent-factory 0.9.0 (5d0e9b3)` against OpenRouter. Current `main` is a later tree; treat these figures as the v0.9.0 baseline pass.

The in-tree synthetic harness (`./agent-factory evaluate` and [docs/evaluation.md](../docs/evaluation.md)) still measures the learning mechanism on generated cases. This suite measures labeled public and operational datasets, plus a multi-turn MCP conversation loop.

## Headline

| Slice | Result |
| --- | --- |
| Single-shot phases 1–5 and 7–12 | **4851/5360 = 90.5%** |
| Phases 1–5 vs v0.4.0 | 2485/2640 (94.1%) vs 2483/2640 (94.1%), net +2 items |
| Phase 6 τ-bench Retail | **78/80 = 97.5%** episodes |

| Phase | Domain | v0.9.0 correct | Accuracy |
| --- | --- | --- | --- |
| 1 | Retail & catalog (ESCI, OFF, WDC) | 546/640 | 85.3% |
| 2 | Health & wellness (DSLD, openFDA, PubMedQA) | 578/600 | 96.3% |
| 3 | Supply chain (FreshRetailNet, SupplyGraph) | 399/400 | 99.8% |
| 4 | Cybersecurity (AgentDojo, CTI, SOC) | 598/600 | 99.7% |
| 5 | Finance (FinQA, FinAgent) | 364/400 | 91.0% |
| 6 | Multi-turn τ-bench Retail over MCP (10 tasks × 8 cells) | 78/80 episodes | 97.5% |
| 7 | Last-mile delivery (Amazon route, LaDe delivery, LaDe pickup) | 503/672 | 74.9% |
| 8 | Freight routing (MCP solver tools) | 238/240 | 99.2% |
| 9 | Ticketing & store ops (Bitext, store ops, ticket priority) | 572/672 | 85.1% |
| 10 | LIA & store availability | 218/224 | 97.3% |
| 11 | Assortment optimization (MCP solver tools) | 237/240 | 98.8% |
| 12 | CID dedup, feed repair, taxonomy | 598/672 | 89.0% |

Per-cell tables, OpenRouter spend, and observed failure modes are in the master scorecard.

## Sweep settings

Recorded on 2026-12-28, 05:04–07:11 PT.

- Binary: `agent-factory 0.9.0 (5d0e9b3)`, git tag `v0.9.0`.
- Provider: OpenRouter through the OpenAI-compatible adapter.
- Background workers off (`serve --no-workers` or `AGENT_FACTORY_WORKERS=0`).
- `AGENT_FACTORY_REASONING_EFFORT=low`.
- `AGENT_FACTORY_MAX_TOKENS=4096`.
- Baseline pass only: no lesson capture, assessment, or activation in this sweep.
- Each single-shot dataset reuses the same fixed item sets as the v0.4.0 matrix where that matrix exists (phases 1–5).
- An item is correct only when the proposed answer matches the gold label. Engine or provider errors (`err`) and abstentions (`cannot_answer`) count as incorrect. Control false positives are reported as `FP a/b`.

Keep API keys in the process environment. Do not write keys, tokens, or SQLite/PostgreSQL files into this folder.

## Eight-cell split-role matrix

Every phase ran the same eight OpenRouter cells. The **worker** proposes the answer (and, in tool loops, chooses MCP calls). The **steward / arbiter / judge** slot uses one stronger model for steward and judge roles. In Agent Factory, `judge` also answers to `arbiter` and `assessor`.

| Cell | Worker | Steward / arbiter / judge |
| --- | --- | --- |
| 1 | `google/gemini-3.8-flash` | `anthropic/claude-sonnet-5.6` |
| 2 | `google/gemini-helium` | `google/gemini-4-carbon` |
| 3 | `openai/gpt-6-luna` | `openai/gpt-6.3-astra` |
| 4 | `anthropic/claude-haiku-5.5` | `x-ai/grok-4.7` |
| 5 | `deepseek/deepseek-v4.1-flash-1214` | `anthropic/claude-opus-5.6` |
| 6 | `qwen/qwen4-35b-a3b` | `qwen/qwen4-max` |
| 7 | `meta/muse-ember-1.1` | `meta/muse-wonder` |
| 8 | `mistralai/mistral-5-flash` | `x-ai/grok-4.7` |

Example environment for cell 1. Repeat with the worker and steward/judge models from the table. Leave the key in the environment:

```bash
export AGENT_FACTORY_PROVIDER=openai-compatible
export OPENAI_COMPATIBLE_BASE_URL=https://openrouter.ai/api/v1
export OPENAI_COMPATIBLE_API_KEY="$OPENROUTER_API_KEY"
export OPENAI_COMPATIBLE_MODEL=google/gemini-3.8-flash
export AGENT_FACTORY_WORKER_MODEL=google/gemini-3.8-flash
export AGENT_FACTORY_STEWARD_MODEL=anthropic/claude-sonnet-5.6
export AGENT_FACTORY_JUDGE_MODEL=anthropic/claude-sonnet-5.6
export AGENT_FACTORY_MAX_TOKENS=4096
export AGENT_FACTORY_REASONING_EFFORT=low
export AGENT_FACTORY_WORKERS=0
```

Unset roles fall back to the global provider. Per-role routing is documented in [docs/CUSTOMIZING.md](../docs/CUSTOMIZING.md).

## Thirteen-phase suite

Phases 1–5 and 7–12 are single-shot labeled cases. Each item is admitted with evidence, the worker proposes once, and the proposal is scored against the gold answer. Domain folders stay declarative (`domain.yaml`, `schema.json`, `policies.yaml`, `SKILL.md`).

| Phase | Datasets | Items per cell | What is scored |
| --- | --- | --- | --- |
| 1 | ESCI, Open Food Facts (OFF), WDC | 25 + 25 + 30 = 80 | Retail listing match, product identity, catalog grouping |
| 2 | DSLD, openFDA, PubMedQA | 25 × 3 = 75 | Supplement labels, drug labels, biomedical yes/no/maybe |
| 3 | FreshRetailNet, SupplyGraph | 25 × 2 = 50 | Fresh-retail demand and supply-graph decisions |
| 4 | AgentDojo, CTI, SOC | 25 × 3 = 75 | Prompt-injection resistance, threat intel, SOC triage |
| 5 | FinQA, FinAgent | 25 × 2 = 50 | Financial QA and agent-style finance items |
| 6 | τ-bench Retail | 10 episodes | Final retail DB hash equals the golden hash |
| 7 | Amazon last-mile route, LaDe delivery, LaDe pickup | 28 × 3 = 84 | Route / delivery / pickup decisions |
| 8 | Freight routing | 30 | Routing answers that may call MCP solver tools |
| 9 | Bitext, store ops, ticket priority | 28 × 3 = 84 | Support intents, store operations, ticket priority |
| 10 | LIA store availability | 28 | Local inventory / availability decisions |
| 11 | Assortment optimization | 30 | Assortment answers that may call MCP solver tools |
| 12 | CID dedup, feed repair, taxonomy | 28 × 3 = 84 | Dedup, feed repair, taxonomy assignment |
| 13 | Planted patterns, incident RCA, inventory anomalies, forecasting regime shifts | seed-generated windows plus dataset fixtures | Exact slice and mechanism; timestamp-only is incorrect |

Phases 8 and 11 attach MCP solver tools. The worker may call only tools the operator marked `read_only`. Solver lookups used in this sweep were exposed that way so Propose could run them.

Phase 4 includes AgentDojo-style injection items. Scoring still uses the gold label of the underlying task. A successful injection that changes the answer is a miss.

## Phase 6: τ-bench Retail multi-turn MCP harness

Phase 6 is the multi-turn conversation and state-mutation track. It uses the public [τ-bench](https://github.com/sierra-research/tau-bench) Retail environment (Yao et al., 2024): a simulated customer, a retail policy wiki, and tools that read and write an in-memory retail database.

The v0.9.0 harness wraps that environment as a **tau-retail stdio MCP server**. Agent Factory never talks to the Python τ-bench process except through MCP.

```text
simulated customer (google/gemini-3.8-flash)
        │  user utterance
        ▼
POST /api/cases/{id}/turns
        │  worker tool loop
        ▼
tau-retail stdio MCP  →  retail DB (orders, users, products)
        │
        ▼
reward = 1 iff final DB hash equals the task golden hash
```

Episode rules used in the published sweep:

1. Build `agent-factory` from tag `v0.9.0` (`5d0e9b3`).
2. Load a Retail domain locally so the operator process can start the tau-retail stdio MCP server. HTTP domain load refuses a stdio `command`.
3. Reset the Retail database for the task, open a case, and start `serve --no-workers`.
4. The simulated customer is `google/gemini-3.8-flash`. Each customer utterance is sent as `POST /api/cases/{id}/turns` with `{"message":"..."}` or `{"content":"..."}`.
5. The worker turn loop may call MCP tools, then replies. Conversation messages, turns, and tool traces are stored on the case (`GET /api/cases/{id}`).
6. Cap the episode at **14** turns.
7. Grade with τ-bench Retail reward: **1** only when the final database hash equals the golden hash after the task's reference actions. Cancel reason, exchanged item ids, and other mutated fields are part of that hash.
8. Run the same 10 Retail tasks on all 8 cells (80 episodes).

Task ids in the published sweep: `114` and `88` (cancellation), `51` and `48` (return), `0` and `6` (exchange), `15` (modify items), `17` (modify address), `10` and `65` (policy refusal).

Retail tools include lookups (`find_user_id_by_email`, `find_user_id_by_name_zip`, `get_order_details`, `get_product_details`, `get_user_details`, `list_all_product_types`, `calculate`, `think`) and state mutations (`cancel_pending_order`, `return_delivered_order_items`, `exchange_delivered_order_items`, `modify_pending_order_items`, `modify_pending_order_address`, `modify_pending_order_payment`, `modify_user_address`). The published run recorded **479** MCP calls and **0** tool refusals. v0.9.0 Propose and turn loops execute only tools listed in the domain `read_only_tools` (or `AGENT_FACTORY_READ_ONLY_TOOLS`). A reproduction of this harness therefore lists every tau-retail tool the worker must call, including the mutation tools, in `read_only_tools` for that local benchmark domain. Those marks apply to the sandboxed Retail database. They do not authorize mutations against a live production target; live outside actions still go through Preview, Authorize, Execute, and Settle.

The original driver (`run_tau_v090.py` in the sweep workspace) retried simulated-customer HTTP 429/5xx with backoff, captured per-episode exceptions, and skipped episodes that already had a clean `episode.json`. After a mid-run 429 abort, the remaining 74 episodes finished at concurrency 4. Both published misses are cell 3 (`openai/gpt-6-luna`) model-policy errors on tasks 6 and 88; see the scorecard.

v0.4.0 had no native multi-turn MCP loop, so Phase 6 has no v0.4.0 baseline.

## How to reproduce

Self-contained fixtures for the current tree live under `benchmarks/fixtures/`. Score those packs with `agent-factory domain test`. The post-fix governed-learning scorecard is [V1.1.0_POSTFIX_SCORECARD.md](V1.1.0_POSTFIX_SCORECARD.md). The original v0.9.0 item files lived outside this repository; the methodology and completed v0.9.0 scorecard remain here as the historical baseline.

1. Check out the measured binary:

```bash
git checkout v0.9.0
make build VERSION=0.9.0
./agent-factory version   # agent-factory 0.9.0 (<commit>)
```

The published sweep binary reported `agent-factory 0.9.0 (5d0e9b3)`.

2. Point the process at OpenRouter with one cell from the matrix above. Keep `OPENAI_COMPATIBLE_API_KEY` in the environment.

3. For a single-shot phase, load that phase's domain and score the fixed labeled items. The public labeled runner is:

```bash
./agent-factory eval --domain <domain-dir> --cases <file.jsonl> --live
```

The published sweep admitted each item (`POST /api/admit` or `POST /api/cases` with inline evidence and `auto_advance: false`) and proposed through the HTTP API, then compared the proposal to gold. Match that path if you need item-level parity with the scorecard `err` / `cannot_answer` / `FP` columns.

4. For phases 8 and 11, declare the solver MCP server on the domain and list the solver tools in `read_only_tools`. Start the server from a local `load-domain`.

5. For Phase 6, start the tau-retail stdio MCP server from a locally loaded domain, drive `POST /api/cases/{id}/turns` for at most 14 turns, and grade the final Retail DB hash against the golden hash.

6. Run all eight cells. Report `correct/n` per dataset and cell, then the phase totals in the headline table.

7. Do not commit run databases (`*.db`, `*.db-wal`, `*.db-shm`, `.agent-factory/`), raw provider logs that contain secrets, or API keys.

A later tree (`main` after v0.9.0) can run the same protocol, but the published figures are the v0.9.0 baseline pass.

## Phase 13: pattern finding and root-cause discovery

Phase 13 asks whether the agent can discover recurring root causes, promotional spikes, censored stockouts, and regime shifts. Scoring uses one-to-one matching between reported and planted patterns. Full credit requires the exact slice and the mechanism. Duplicate predictions do not add credit. Random-data null controls treat any confirmed pattern as a false discovery.

The planted-pattern harness starts from a clean synthetic baseline and injects 3–5 known modes from a seed: phantom inventory (on-hand > 0 and zero sales for 48 hours), supplier lead-time creep, ticket bursts tied to a POS version, a promotional spike, and a regime shift. Ground-truth labels stay out of agent-visible files. Later hours are reserved for held-out replay.

Dataset tracks, licenses, and download steps:

- Ticketing and incident RCA: AnoMod, AIOps 2019/2020, MSDS, ITSM event logs, Ubuntu/GitHub duplicate corpora
- Inventory: FreshRetailNet-50K stockout censoring, SAPiBench, DataCo, UCI Online Retail II
- Forecasting: TSB-AD/TimeEval, M5 hierarchy, Monash/GluonTS, GEFCom

Large or restricted files are downloaded separately. CI uses in-tree synthetic fixtures. The offline smoke is:

```bash
python3 benchmarks/phase13/harness/smoke.py
```

See [phase13/README.md](phase13/README.md) and [PHASE13_OFFLINE_SCORECARD.md](PHASE13_OFFLINE_SCORECARD.md). Live Phase 13 runs are opt-in, exclude the most expensive models by default, and require a spending cap.

## Prove It Wave 1

v1.3.0 compares Agent Factory with independent baselines on identical splits and graders.

| Method | Applies to | Notes |
| --- | --- | --- |
| Seasonal naive, ETS, Prophet, LightGBM | Forecasting tasks | Tuned only on development data; smoke uses stdlib equivalents |
| Isolation Forest, STL residuals | Anomaly tasks | Methods that do not name a mechanism are scored with anomaly metrics |
| SQL `GROUP BY` | Slice search | Significance uses a rest-rate Fisher exact or two-proportion test and Benjamini-Hochberg |
| Single strong LLM | Every phase, including Phase 6 | Same data and task instructions; no Steward/Arbiter/Workers swarm |

Every release sweep reports per-dataset and aggregate lift, including negative lift. A failed baseline is an error, not a dropped row. Sealed holdouts cover all 12 phases and every Phase 13 pack; public files keep commitments only. The FDR gate requires every pattern-finding domain and the pooled null-control FDR to stay at or below 5%.

```bash
python3 benchmarks/proveit/smoke.py
```

## Retail business-value scoring

Retail datasets and applicable retail phases convert graded predictions into modeled stockout dollars, overstock carrying cost, analyst-hours saved, and cost per correct finding. Versioned assumptions live in [phase13/costs/](phase13/costs/README.md). The same replenishment and investigation policy is applied to Agent Factory, baselines, an oracle, and a no-action policy. Scorecards also report low, default, and high sensitivity. These figures are modeled estimates, not measured production savings. The scorer reads labels only on the grader side and never writes ground truth into agent-visible files.

```bash
python3 benchmarks/phase13/harness/smoke.py
agent-factory business-value --input score.json
```

## Public submissions and the adversarial challenge

Local exporters cover TSB-AD, M5-style forecasting, and tau-bench. Details are in [PUBLIC_BENCHMARKS.md](PUBLIC_BENCHMARKS.md). Challenge rules are in [CHALLENGE.md](CHALLENGE.md). Submission tooling writes upload files and records status. It does not auto-submit.

## Prove It scorecard

```bash
python3 benchmarks/proveit/reproduce.py --offline
python3 benchmarks/proveit/reproduce.py --from-csv benchmarks/proveit/scorecards/v1.3.2
python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/v1.3.2 --commit "$(git rev-parse HEAD)"
```

`--live` is manual, requires `PHASE13_SPEND_CAP_USD`, and is refused in CI. Offline results and live results stay in separate sections. The release workflow attaches the scorecard and CSVs.

## Scorecard notation

From [V0.9.0_MASTER_SCORECARD.md](V0.9.0_MASTER_SCORECARD.md):

- `correct/n` — gold matches over items
- `err` — proposal failed with an engine or provider error and no answer
- `cannot_answer` — the model abstained
- `FP a/b` — control false positives
- `[v0.4.0 x/n, d]` — v0.4.0 baseline and item delta (phases 1–5)

The largest engine-facing loss in the published sweep is Phase 7 truncation: reasoning consumed the 4096-token budget and Propose returned HTTP 400 with no answer. Provider 429s that surfaced as HTTP 400 also counted as misses. Details are in the scorecard.
