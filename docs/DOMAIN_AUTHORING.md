# Domain authoring

A domain is a folder. No Go code is required. The loader in `internal/domains` reads the folder, validates required fields, hashes the files, and the engine writes an immutable configuration version 1.

Copy a starter from `examples/` and edit the four files. Do not add field names to `internal/engine`.

Pattern-finding packs may declare `pattern_vocab` with `slice_keys`, `mechanisms`, `time_fields`, `data_mappings`, `tasks`, `fixture`, `null_fixture`, and generic `detectors` (`mean_shift`, `zero_run`, `threshold_cross`, `cluster_count`, `residual_bias`, `pelt_level`, `pelt_slope`, `pelt_seasonality`, `pelt_variance`, `pelt_intermittency`). The grader and pack guard read that contract. Packs with `pattern_vocab` receive read-only tools for MSTL residual anomaly scoring, PELT/BOCPD change points, subsequence scoring, multi-dimensional RCA, and lagged causal graphs with refuted effects. Forecasting packs should tell agents to call `forecast_series` and related tools rather than invent numbers. Domain `mcp` servers may point at `PYTHONPATH=tools python3 -m forecast_mcp`.

## Folder layout

```text
my-domain/
  domain.yaml      # or domain.yml / domain.json
  schema.json      # JSON Schema for case records
  policies.yaml    # or policies.json / rules.yaml / rules.json
  SKILL.md         # required rubric used in configuration instructions
```

## Load and validation flow

```mermaid
flowchart TB
  Dir["Domain folder"] --> Manifest["Read domain.yaml yml or json"]
  Manifest --> Extends["Resolve extends bases if declared"]
  Extends --> Required["Require id goal case_definition and allowed_answers or answer_fields"]
  Required --> Limits["Require positive h_max spending_limit expert_time_limit"]
  Limits --> Skill["Read SKILL.md"]
  Skill --> Schema["Optional schema.json"]
  Schema --> Policies["Optional policies or rules file"]
  Policies --> Rules["Copy offline_rules and policies h_max"]
  Rules --> Hash["SHA-256 of folder files"]
  Hash --> Engine["Factory.LoadDomain or POST /api/domains/load"]
  Engine --> People["Register people or default owner-1"]
  People --> Config["Write domain and configuration version 1"]
  Config --> Ready["Admit observe propose"]
```

CLI:

```bash
./agent-factory load-domain examples/product-grouping
```

HTTP, folder path:

```bash
curl -sS http://127.0.0.1:8765/api/domains/load \
  -H 'Content-Type: application/json' \
  -d '{"path":"examples/product-grouping"}'
```

HTTP, inline definition: send `domain`, `skill`, optional `schema` and `policies`. `SKILL.md` text is required. Limits must be positive.

Loader tests:

```bash
go test ./internal/domains
```

Invalid records fail JSON Schema validation with a field-level error through `domains.ValidateRecord`.

## Governance, deferrals, and pattern monitoring

`replication.n` sets how many fresh runs a pattern, lesson, or finding must reproduce before promotion (default 3). Promotion uses the worst run. `replication.threshold` defaults to 1. `replication.cost_usd` is charged against the domain spending limit.

Scoring rules, graders, done-criteria check files, thresholds, and holdout manifests are hash-locked when a run starts. Agent tools cannot write those paths.

`done_criteria.checks` declares the success contract for cases and investigations in that domain. Each check has an `id` and a `kind` of `metric_threshold` (`metric`, `operator`, `value`), `passing_test` (`test` or `command` naming a registered grader), or `artifact` (`path`, optional `schema` of `json`, `csv`, or `markdown_front_matter`). Unknown kinds, missing fields, and empty contracts are refused. Tasks without a contract keep prior behavior and are marked `unchecked`.

`triage_cascade` declares deterministic, cheap-model, and strong-model stages, plus `audit_rate`, `audit_seed`, and `budget_usd`. Deterministic stages may use `rules`, `sql`, or `starlark`. Attended hybrid and human-governed jobs start clarify-first intake by default. `intake.enabled: false` turns it off. `intake.steward_standin` lets autonomous jobs answer from the pack instead of skipping. `intake.questions` may list at most five prompts. `POST /api/admit` and `POST /api/cases` stay attended and wait for confirmation in hybrid and human_governed modes; pass `intake: false` on the job to skip. Engine unattended paths never wait for intake confirmation.
Wiki memory reuses `memory.governance_mode` and domain `governance_mode`. Agents ingest immutable raw sources and maintain cited wiki pages under `/memories/wiki/`. Raw sources stay read-only under `/memories/sources/`. Human-governed wiki writes stay `pending_review` until a reviewer accepts them.

`governance_mode` is `autonomous`, `hybrid` (default), or `human_governed`. Autonomous domains do not offer `await_approval` to workers. Hybrid domains pause for a person until `deferred_policy.timeout_seconds`, then apply `deferred_policy.fallback` (`deny`, `escalate`, or `auto_arbitrate`). `pattern_monitor` can set `min_samples`, `expire_windows`, `pause_on_expire`, `lesson_ttl_seconds`, and `webhook`.

`trust_ladder` declares tool tiers and promotion rules. Each tool is `allowed`, `not_yet`, or `never`. `never` tools are refused before dispatch in every governance mode. A `not_yet` tool is promoted to `allowed` after `promote_after_successes` clean calls and demoted on violations or secret findings. `secret_policy` is `block` or `flag`. Destructive `send`, `pay`, and `delete` actions need a person in hybrid and human-governed modes. Autonomous mode follows `destructive_policy` (`allow`, `deny`, `arbitrate`, or `approve`) and never waits for a human.

`critic.enabled` turns on the fresh-context adversarial critic. `critic.cost_threshold_usd` marks a costly action. Irreversible verbs default to send, pay, delete, publish, and overwrite. The critic sees the plan, the proposed action, and evidence references, and returns objections labeled `fact` with a source or `guess`.

`tool_guardrail` scans tool results before they re-enter the model. Stage 1 is a deterministic pattern filter. `action` is `redact` (default), `warn`, or `block`. `judge: true` asks a lightweight model to distinguish quoted discussion from an active injection and fails closed on timeout or error. `command_policy` evaluates MCP stdio command lines after unpacking pipes, subshells, substitutions, `bash -c`, and wrappers, with deny winning over ask and allow. `edge_compress.enabled` compresses oversized prunable tool outputs on the outbound prompt copy only; stored history stays uncompressed.

## Annotated `domain.yaml`

This is the product-grouping starter, with notes for each field the loader and engine use.

```yaml
id: product-grouping                 # stable domain id; also used as pack_id
version: "1"                         # optional; otherwise first 12 hex chars of the folder hash
goal: Decide which synthetic listings are versions of one product
case_definition: listing_set         # default case kind at Admit
allowed_answers: [grouped, split, cannot_answer, person]
allowed_actions: [update_group]      # copied onto configuration.tools
authorities:
  expert: [decide, act]
  owner: [decide, act, policy]       # policy is required to classify a lesson
risk: medium                         # high or critical routes review as consequential
spending_limit: 200                  # B; must be positive
h_max: 0.08                          # harm limit; must be positive
expert_time_limit: 40                # T; must be positive. Active human review time is tracked against T
# review_ops:
#   claim_lease_seconds: 300
#   calibration_rate: 0.1
#   sla_hours: { high: 1, medium: 8, low: 24 }
#   notify_webhook: https://hooks.example/review
#   notify_slack: https://hooks.slack.example/review
#   notify_email: ops@example.com
cannot_answer_score: 0.0
person_must_decide_score: 1.0
sources:
  - name: listings                   # Observe looks these names up when facts are omitted
  # Optional connectors (v0.12.0 Wave A):
  # - name: catalog_price
  #   kind: http                     # or graphql, sql, mcp, mcp_resource, mcp_prompt
  #   url: https://catalog.example/items/{{input.sku}}
  #   jsonpath: $.price
  #   ttl_seconds: 60
  #   headers: { Authorization: "Bearer ${AGENT_FACTORY_SOURCE_SECRET_CATALOG_TOKEN}" }
checks:
  - name: format
  - name: allowed
  - name: citations
examples:
  - id: set-1
words:
  case: listing set
random_review_rate: 0.2              # omitted defaults to 0.2; explicit 0.0 stays 0.0
# high_risk_requires_two_people: true
# max_attempts: 3
offline_rules:                       # used when the worker provider is offline
  - when: missing
    field: listings
    answer: person
  - when: empty
    field: listings
    answer: cannot_answer
  - when: distinct_gt
    field: listings
    key: model
    n: 1
    answer: split
  - when: lesson_and_distinct
    field: listings
    key: width
    lesson: width
    answer: split
  - when: default
    answer: grouped
```

Supported offline `when` values: `missing`, `empty`, `contains`, `contains_any`, `truthy`, `truthy_and_lesson`, `distinct_gt`, `lesson_and_distinct`, `lesson_contains`, `default`.

If `load-domain` is called with no people, the engine registers `owner-1` with `owner` plus every authority named in the file.

Operator-loaded folders may also declare `action_targets` for approved changes. Prefer `serve --targets-config` so the running process registers the same targets after restart. The HTTP API refuses `action_targets`.

## Annotated `schema.json`

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["listings"],
  "properties": {
    "listings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["id"],
        "properties": {
          "id": {"type": "string"},
          "model": {"type": "string"},
          "width": {"type": ["string", "null"]},
          "title": {"type": "string"}
        }
      }
    }
  }
}
```

The schema is stored on the loaded domain. Record validation is field-level. Keep required fields aligned with `sources`.

## Annotated `policies.yaml`

```yaml
h_max: 0.08                 # overrides domain.yaml h_max when present
spending_limit: 200         # operator note; the loader currently applies h_max from this file
expert_time_limit: 40
approval: a person with decide authority must accept a proposal before any catalog update
offline_rules: []           # optional; same shape as domain.yaml offline_rules
```

The loader reads `offline_rules` and `h_max` from `rules.yaml`, `rules.json`, `policies.yaml`, or `policies.json`, in that order.

## Annotated `SKILL.md`

```markdown
---
name: product-grouping
description: Group synthetic shoe listings that are versions of one product.
---

# Product grouping

Decide whether listings in one case are versions of the same product.

- Different model codes are different products.
- A missing width means a person must decide.
- After the lesson "Different widths are different products", different widths split the group.
- Cite the listings evidence. Do not invent facts.
```

`SKILL.md` is required unless the pack `extends` a base that already supplies one. Its full text is appended to configuration instructions. Propose sends those instructions with the snapshot and active lessons.

## Extends inheritance

A pack may inherit another domain folder or a pinned git base:

```yaml
extends: ../catalog-base
# or
extends:
  - ../catalog-base
  - ../policy-base
skill_mode: append          # append (default), prepend, or replace
schema_mode: merge          # omit to replace when the child has schema.json
```

Resolution walks bases first, then the child. Cycles and chains deeper than 8 are refused. Local refs stay inside the allowed root (the parent of the loaded folder, or `AGENT_FACTORY_EXTENDS_ROOT`). Path traversal is rejected.

Merge rules:

- Scalars: the child wins only when the child manifest sets the key.
- Maps such as `authorities`, `words`, and `specialist_policy`: deep merge, child keys win.
- Named lists (`checks`, `mcp`, `specialists`, `triggers`, `sources`, `answer_fields`, add-ons): merge by `id` or `name`. A matching child entry overrides the base. `disabled: true` or a top-level `remove` list drops an inherited entry.
- Unnamed lists such as `allowed_answers`: the child list replaces the base when the child sets it.
- `schema.json`: inherited when the child omits it. A child schema replaces the base unless `schema_mode: merge`.

`SKILL.md` composition uses `skill_mode` in the manifest or `extends_mode` in frontmatter. `append` concatenates base then child. `prepend` puts the child first. `replace` keeps only the child text. Role prompts in `prompts/*.md` follow the same modes. Operators can audit the chain with `agent-factory domain resolve <dir>` and `GET /api/domains/{id}`.

Remote bases use `git+https://host/org/repo//optional/subpath@tag-or-sha`. HTTPS is required. `file://`, credentials, IP hosts, `..` subpaths, and shell metacharacters are refused. Fetching is off until `AGENT_FACTORY_EXTENDS_REMOTE=1`. Optional `AGENT_FACTORY_EXTENDS_ALLOWLIST` restricts hosts. Private repositories authenticate with `GIT_AUTH_TOKEN_ENV` (must name an `AGENT_FACTORY_GIT_*` variable), `AGENT_FACTORY_GIT_AUTH_TOKEN`, or a GitHub App (`AGENT_FACTORY_GITHUB_APP_ID`, `AGENT_FACTORY_GITHUB_APP_INSTALLATION_ID`, `AGENT_FACTORY_GITHUB_APP_PRIVATE_KEY`). Credentials are sent only to hosts listed in `AGENT_FACTORY_GIT_AUTH_HOSTS` (default `github.com`). The first successful fetch writes `extends.lock.json` with the commit SHA and content digest, and stores the checkout under `.agent-factory/extends-cache`. Later loads reuse the lockfile. A digest mismatch is refused. The HTTP API loads local extends and pinned cache entries; it does not fetch unpinned remotes. HTTP Git cache and checkouts must stay inside `AGENT_FACTORY_ALLOWED_ROOT`.

## Required limits

`h_max`, `spending_limit` (B), and `expert_time_limit` (T) must be positive. A domain needs either `allowed_answers` or `answer_fields`. `id`, `goal`, and `case_definition` must be present.

## Multi-field answers

Declare named outputs with `answer_fields`. Existing single-choice domains that only set `allowed_answers` stay unchanged.

```yaml
answer_fields:
  - name: sale_price
    type: number
    required: true
    min: 0
  - name: category
    type: enum
    required: true
    enum: [shoes, apparel]
  - name: tags
    type: list
    required: false
    unordered: true
```

Set `unordered: true` when list order is not part of the answer. Replay then treats the same values in another order as equal, and the assessment reports harm for each field.

The worker proposes each field with its own value, reason, and evidence citations. Propose stores those per-field reasons and citations unless a verifier or active lesson changes that field's value. A reviewer can accept, correct, or reject fields independently through `POST /api/decide` `field_decisions` or the review UI. See `examples/price-records`.

Numeric forecast fields can opt into closeness scoring. Existing domains keep exact matching until this is set:

```yaml
scoring:
  mode: numeric
  metric: smape
  abs_tolerance: 1
  rel_tolerance: 0.02
answer_fields:
  - name: forecast
    type: number
    scoring:
      mode: numeric
      metric: mae
```

Supported metrics are `mae`, `mape`, `rmse`, `wape`, `smape`, `mase`, and `pinball`. Categorical fields stay exact. Records with unknown availability are excluded from point-in-time backtests and mark the report unverified unless `unknown_availability: fail_closed` is set. The as-of cutoff is request/context scoped and does not affect concurrent live Observe, Propose, or RunTurn.

## Practice mode and specialist teams

`execution_mode` defaults to `live`. Set `practice` or `shadow` to run real cases without sending outside changes. Operators can also toggle the mode later without rewriting the folder.

```yaml
execution_mode: practice
team_mode: specialists
specialist_policy:
  max_specialists: 3
  max_total_tokens: 8000
  max_cost_usd: 1.0
  max_turns_per_specialist: 4
  max_wall_time_seconds: 30
  max_concurrency: 3
specialists:
  - id: reader
    role: evidence-reader
    prompt: Summarize the snapshot facts
    tools: [lookup]
```

Specialist-team mode stays gated by a replay against the single-agent baseline unless an owner override is recorded. Caps stop spawning cleanly and write a `budget_exhausted` event. Keep field names and specialist prompts in the domain folder.

v0.11.0 Wave A swarm fields:

```yaml
swarm_policy:
  max_board_rounds: 16
  max_case_tokens: 16000
  discovery_rounds: 3
  share_findings: true
  critic_stall_rounds: 2
  critic_similarity: 0.85
  max_discovery_cost_usd: 2.0
adversarial_verifier:
  enabled: true
  provider: anthropic
  model: claude-3-5-haiku-latest
  max_verifier_rounds: 2
  risk_tiers: [high]
  confidence_threshold: 0.6
escalation:
  enabled: true
  target_model: grok-2-latest
  max_escalations: 1
  triggers: [conflicting_evidence, repeated_tool_errors, low_confidence, verifier_rejection]
specialists:
  - id: matcher
    role: matcher
    owns: [group_id]
    must_not_touch: [policy_flag]
    done_criteria: [group_id is set]
```

Idle specialists park until `@mentioned` or handed off. The operator UI Case Board, Roster, and Graph tabs read `GET /api/cases/{id}/board`.

v1.0.0 Wave A fields:

```yaml
unit_costs:
  prompt_token: 0.00000015
  completion_token: 0.00000060
fallback_chain:
  - provider: openai-compatible
    model: gpt-4o-mini
arbiter:
  cold_verifier: true
  max_contest_rounds: 2
code_mode:
  enabled: true
  timeout_ms: 2000
  cpu_seconds: 1
  memory_mb: 2048
```

Put role instructions in `prompts/worker.md`, `prompts/steward.md`, `prompts/judge.md`, `prompts/verifier.md`, or `prompts/arbiter.md`. Propose compiles `allowed_answers` and `answer_fields` into a strict provider `json_schema`.

## Custom exact checks

Keep the built-in `format`, `allowed`, and `citations` checks, and add deterministic checks in the same `checks` list:

```yaml
checks:
  - name: format
  - name: allowed
  - name: citations
  - id: price_positive
    description: Sale price must be above zero
    action: retry          # or block; severity is accepted as an alias
    max_retries: 2
    message: sale_price must be greater than 0
    assert:
      field: sale_price
      op: gt
      value: 0
  - id: sale_lte_list
    action: block
    message: sale_price must be <= list_price
    assert:
      left: sale_price
      op: lte
      right: list_price
  - id: title_when_sale
    when:
      field: on_sale
      op: eq
      value: true
    assert:
      field: title
      op: required
```

Supported `op` values: `required`, `nonempty`, `eq`, `neq`, `gt`, `gte`, `lt`, `lte`, `between`, `pattern`/`regex`, `in`/`enum`, `within`/`approx`, `before`/`after`/`date_within`. Checks may also compose with `all`, `any`, and `not`, and may quantify collections with `every`, `some`, `count`, and `distinct`. Unqualified fields still resolve from proposed values, then case `input`, then present evidence. Strict namespaces `proposal.*`, `input.*`, and `evidence.*` read only that namespace. A failed `retry` check re-runs the worker with the failure reasons, up to `max_retries`. A failed `block` check leaves the proposal for a person. Check results and failure reasons are stored on the proposal.

## Observe: registered sources and inline evidence

`POST /api/observe` accepts either registered source names or inline records.

Registered sources:

```json
{"case_id": "case_...", "facts": ["listings"]}
```

If `facts` is empty, Observe uses the domain `sources` names, or `status` when the domain lists none. A source with `kind: http`, `graphql`, `sql`, or `mcp` is looked up through that connector. `200` or a SQL row is `present`. `404` or no row is `absent`. Timeout, `5xx`, or schema mismatch is `failed`. A name-only or skipped source stays `unknown` unless a registered `source.Source` supplies the fact. HTTP(S) calls use the SSRF-safe client. SQL queries must be parameterized `SELECT`/`WITH` statements and read the DSN from `dsn_env` named `AGENT_FACTORY_SOURCE_DSN_*`. Optional `page_size`, `max_rows`, `max_bytes`, `cursor_keys`, and `order_by` control pagination. A truncated read stays `present` when rows exist and records `truncated`, `complete`, `row_count`, `next_cursor`, and `warning` on the evidence. Header `${}` expansion accepts only `AGENT_FACTORY_SOURCE_SECRET_*` on static config. MCP sources may call only operator-marked `read_only` tools.

Inline evidence, also accepted as `records`:

```json
{
  "case_id": "case_...",
  "evidence": [
    {
      "name": "listings",
      "status": "present",
      "value": [{"id": "a", "model": "M1", "width": "regular"}],
      "source": "inline",
      "sensitivity": "internal",
      "provenance": "operator upload"
    },
    {"name": "barcode", "status": "absent"},
    {"name": "supplier_feed", "status": "unknown"},
    {"name": "warehouse_api", "status": "failed"}
  ]
}
```

| Status | Meaning | Value rule |
| --- | --- | --- |
| `present` | A value was supplied | Value required unless later deleted |
| `absent` | The source confirmed the fact is missing | Value must be empty |
| `unknown` | The source did not know | Value must be empty |
| `failed` | The lookup failed | Value must be empty |

An empty inline status becomes `unknown`. A missing name is refused. Non-present evidence that carries a value is refused. `unknown` and `failed` are never treated as `absent`. Secret facts stay out of model input.

Observe writes evidence rows and an immutable snapshot. Propose freezes that snapshot.

## MCP

Declare servers in the domain file when a domain needs an external tool, source, or judge:

```yaml
mcp:
  - name: catalog
    transport: stdio
    command: ./bin/catalog-mcp
    read_only_tools: [lookup_item]
  - name: labels
    transport: streamable-http
    url: https://mcp.example.internal/mcp
    token_env: AGENT_FACTORY_SOURCE_SECRET_LABELS_MCP_TOKEN
    oauth:
      grant_type: authorization_code
      token_url: https://auth.example.internal/oauth/token
      authorization_url: https://auth.example.internal/oauth/authorize
      resource_metadata_url: https://mcp.example.internal/.well-known/oauth-protected-resource
      client_id_env: AGENT_FACTORY_SOURCE_SECRET_LABELS_CLIENT_ID
      client_secret_env: AGENT_FACTORY_SOURCE_SECRET_LABELS_CLIENT_SECRET
      scopes: [mcp]
```

`internal/mcp` speaks JSON-RPC 2.0 over stdio (MCP `2024-11-05` newline-delimited JSON) or Streamable HTTP (JSON or `text/event-stream`). `Connect` sends `initialize` with protocol `2024-11-05`, then `notifications/initialized`. Streamable HTTP stores `Mcp-Session-Id` from the server and sends it on later calls. Optional `token`, `token_env`, `headers`, `headers_env`, and `oauth` authenticate HTTP servers. OAuth supports client-credentials, refresh-token, and interactive `authorization_code` + PKCE with RFC 9728 protected-resource discovery. `ListTools` calls `tools/list`. `CallTool` calls `tools/call`. `ListResources` / `ReadResource` / `SubscribeResource` call `resources/list`, `resources/read`, and `resources/subscribe`. Propose advertises `list_mcp_resources` and `read_mcp_resource`. `GetPrompt` calls `prompts/get`. If the server omits the resources or prompts capability, or answers those methods with JSON-RPC method-not-found, the client remembers that the optional capability is absent and does not count the probe as a circuit-breaker failure. `notifications/tools/list_changed` refreshes the tool list. `notifications/resources/list_changed` refreshes resources. A crashed stdio subprocess is restarted automatically.

Loading a domain from disk through the CLI or process connects the declared servers, discovers tools, and keeps the sessions until `Factory.Close`. The HTTP API refuses a stdio MCP `command`; only the local operator may start those processes. Worker Propose and `POST /api/cases/{id}/turns` may call only tools the operator marked `read_only: true` in `read_only_tools`. Unmarked tools such as `delete_listing` or `send_price_change` are treated as mutating and blocked during proposal. Mutating changes go through Preview, Authorize, Execute, and Settle. `max_tool_steps` defaults to 15. Optional `max_turns` and `tool_timeout_seconds` bound the loop. Tool errors return as tool-role messages so the model can recover.

Outside actions that change a registered target still go through Preview, Authorize, Execute, and Settle. A lost reply is `unknown`. Recovery never resends blindly. Domains without `mcp` servers keep the single-turn Propose path.

Optional capability and harness fields:

```yaml
capabilities:
  - id: catalog
    instructions: Look up catalog items and cite the sku.
    tools: [lookup_item]
    defer_loading: true
    withdraw_after_tools: [lookup_item]
    compaction_survival:
      keep_latest_by: active_plan
      keys: [active_plan, ownership_brief, case_constraints]
harness:
  context_tokens: 128000
  compaction_trigger: 0.8
  compaction_target: 0.5
  tool_output_max_bytes: 65536
```

Deferred capabilities stay out of the first tool list. The worker loads them with `search_capabilities` or `load_capability`. Withdrawn tools are refused even after context compaction.

Optional runtime fields:

```yaml
decision_memory:
  enabled: false          # default; turn on to retrieve similar settled cases
  top_k: 3
  min_similarity: 0.25
  field_weights:
    destination: 3
    weight: 1
  embeddings:
    enabled: false
    dim: 64
  config_version_decay: 0.92
replication:
  n: 3
  threshold: 1
  cost_usd: 0.01
replay:
  workers: 4
  max_missing_rate: 0.2
  early_stop: true
  estimate_tokens_per_call: 512
done_criteria:
  checks:
    - id: holdout
      kind: metric_threshold
      metric: holdout_accuracy
      operator: ">="
      value: 0.90
    - id: report
      kind: artifact
      path: report.json
      schema: json
trust_ladder:
  enabled: true
  default_tier: allowed
  promote_after_successes: 3
  secret_policy: block
  destructive_policy: allow
  tools:
    lookup: allowed
    draft: not_yet
    wipe: never
tool_guardrail:
  enabled: true
  action: redact
  judge: false
command_policy:
  default: allow
  rules:
    - pattern: rm
      action: deny
critic:
  enabled: true
  cost_threshold_usd: 25
memory:
  enabled: false
  governance_mode: hybrid   # autonomous | hybrid | human_governed
  max_active: 64
  recall_token_budget: 800
  ttl_seconds: 0
  promotion_rate_cap: 5
  blast_radius_cap: 8
triggers:
  - id: nightly
    kind: schedule
    interval_seconds: 86400
  - id: inbound
    kind: webhook
    secret: replace-me
```

Decision memory stays off until an operator enables it. When it is on, Propose injects top-K precedents plus verbatim settled episodes, and the worker may call `memory` and `memory_search`. Writes stay under `/memories/proposals` and start quarantined. Memory is not permission. Webhook secrets are stored and omitted from list responses.

## Health, supplement, and wellness catalogs

`examples/health-wellness-claims` is a high-risk starter: it compares claim wording with supplied evidence and gives no medical advice. Empty claims go to a person. Words such as `treats` or `cures` are marked `overclaim`. Use inline observe when labels arrive as extracted text:

```json
{
  "case_id": "case_...",
  "evidence": [
    {"name": "claim", "status": "present", "value": "supports normal sleep"},
    {"name": "evidence", "status": "present", "value": "ingredient panel lists magnesium"}
  ]
}
```

Keep `cannot_answer` in `allowed_answers` when a failed barcode lookup or missing Supplement Facts panel must stay unanswered. A failed lookup stays `failed`.

Public catalogs that fit this pattern include NIH DSLD labels, openFDA NDC and SPL records, and Open Beauty Facts ingredient lists. Load extracted fields as named evidence. Keep manufacturer text, OCR text, and verified measurements as separate facts so a later lesson can scope to one field.

## Starter templates

| Folder | Case | Outside action |
| --- | --- | --- |
| `examples/product-grouping` | a set of listings | update a pretend catalog group |
| `examples/support-requests` | one request | send to a pretend queue |
| `examples/health-wellness-claims` | one claim and its evidence | none; wording check only |
| `examples/price-records` | one SKU with named price fields | update a catalog price |

Copy one folder, change the files, and load it with the same loader.

## Image evidence

`POST /api/cases` and `POST /api/observe` accept `images`: `{url, alt, caption, source, name}`. URLs must be `https://` to a public host, or `data:image/png|jpeg|webp|gif;base64,...` within the size limit. The worker receives the same images as multimodal `image_url` parts. The reviewer UI renders them inline.

## Linked domains

```yaml
pipeline_links:
  - id: to-price
    domain_id: price-records
    when: approved          # or delivered
    field_map:
      sku: input.sku
    max_hop_depth: 8
    copy_images: true
    transform: |
      result = {"sku": input["sku"], "count": len(listings)}
```

`downstream_domains` is accepted as the same list. Approving or delivering a case creates at most one downstream case per link. An optional `transform` is a Starlark script with `input`, `answer`, `mapped`, `listings`, and `case`. Set `result` to the downstream input, `return` a dict, `skip` to omit the hop, or `route` to another loaded domain. A dynamic `route` is accepted only when that domain id is listed in `allowed_routes`. An empty or missing `allowed_routes` refuses every dynamic route. A static `domain_id` with no dynamic route stays allowed. The script is gas-, memory-, and time-capped and has no I/O. Huge sequence repeats and `range` bounds are rejected before execution. Cycles and hop-depth overruns are refused. Query `GET /api/cases/{id}/lineage`.

## Harm policy and discovery validation

```yaml
harm_policy:
  strict: false          # true keeps the zero-regression veto
  max_harm_rate: 0.05
  max_case_harm: 1
discovery:
  correction: benjamini_hochberg   # bonferroni | holm | benjamini_yekutieli
  alpha: 0.05
  slice_key: store
  match_dimensions: [period, category, region]
  min_controls: 3
```

Judgment lessons default to bounded harm. Policy lessons and `risk: high` domains default to `strict: true`. Discovery promotion uses the adjusted p-value at the configured alpha. Multi-record patterns confirm only on the holdout split, and slice claims report matched controls.

## Add-ons

Package shared checks and read-only HTTP/MCP tools in `addon.yaml` with `name`, semver `version`, and optional `checksum`. Install with `agent-factory addon install --path examples/addons/price-checks`, review, then pin `name@version` to a domain. Stdio tool commands are refused. A folder may carry `signature.ed25519`, `addon.sig`, or a cosign bundle; verification uses `AGENT_FACTORY_TRUSTED_KEYS`. `agent-factory domain test <dir>` validates the pack and scores `eval-cases.jsonl` in an ephemeral database.
