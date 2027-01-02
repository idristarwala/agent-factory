# Domain authoring

A domain is a folder that describes one kind of work: the goal, the allowed answers, who may decide, and the limits. No Go code is required. The quickest start is to copy a folder from [`examples/`](../examples) and edit it.

**Basics:** [Folder layout](#folder-layout) · [`domain.yaml`](#annotated-domainyaml) · [`schema.json`](#annotated-schemajson) · [`policies.yaml`](#annotated-policiesyaml) · [`SKILL.md`](#annotated-skillmd) · [Required limits](#required-limits) · [Load a domain](#load-and-validation-flow)

**Answers and evidence:** [Multi-field answers](#multi-field-answers) · [Exact checks](#custom-exact-checks) · [Evidence sources](#observe-registered-sources-and-inline-evidence) · [Images](#image-evidence) · [MCP](#mcp)

**Control:** [Governance and tool permissions](#governance-and-tool-permissions) · [Practice mode and specialist teams](#practice-mode-and-specialist-teams) · [Harm policy](#harm-policy-and-discovery-validation)

**Reuse:** [Inheritance](#extends-inheritance) · [Linked domains](#linked-domains) · [Add-ons](#add-ons) · [Pattern-finding domains](#pattern-finding-domains)

## Folder layout

```text
my-domain/
  domain.yaml      # or domain.yml / domain.json
  schema.json      # JSON Schema for case records
  policies.yaml    # or policies.json / rules.yaml / rules.json
  SKILL.md         # required rubric used in configuration instructions
```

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
spending_limit: 200                  # B; must be positive, or leave it out and set unlimited_spending: true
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
  # Optional connectors:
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

The loader reads `rules.yaml`, `rules.json`, `policies.yaml`, and `policies.json`, in that order. `offline_rules` from every file apply. For `h_max`, `spending_limit`, `expert_time_limit`, and `high_risk_requires_two_people`, the last file wins. Loading fails when one of these files cannot be read or parsed, or when a limit is not a number.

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

## Required limits

`h_max`, `spending_limit` (B), and `expert_time_limit` (T) must be positive. To have no spending limit, leave out `spending_limit` and set `unlimited_spending: true`. A pack that extends one with a limit also sets `spending_limit: 0`. A missing or zero limit alone is an error. A domain needs either `allowed_answers` or `answer_fields`. `id`, `goal`, and `case_definition` must be present. A pack with `mode: investigation` needs only `id`, `goal`, a spending limit, and `SKILL.md`; see [Pattern-finding domains](#pattern-finding-domains).

## Load and validation flow

```mermaid
flowchart TB
  Dir["Domain folder"] --> Manifest["Read domain.yaml yml or json"]
  Manifest --> Extends["Resolve extends bases if declared"]
  Extends --> Required["Require id goal case_definition and allowed_answers or answer_fields, unless mode is investigation"]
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

HTTP, folder path. The folder must be inside `AGENT_FACTORY_ALLOWED_ROOT`:

```bash
curl -sS http://127.0.0.1:8765/api/domains/load \
  -H "Authorization: Bearer $AGENT_FACTORY_BOOTSTRAP_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"path":"examples/product-grouping"}'
```

HTTP, inline definition: send `domain`, `skill`, optional `schema` and `policies`. `SKILL.md` text is required. Limits must be positive.

A record that does not match `schema.json` is refused with an error that names the field.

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

Supported metrics are `mae`, `mape`, `rmse`, `wape`, `smape`, `mase`, and `pinball`. Categorical fields stay exact. Numeric evaluation also scores the naive "same as today" baseline: the last known value on each case. `scoring.min_skill` is the margin recorded on that eval scorecard. A steward build uses `--min-skill` or API `min_skill` for the same margin. The default is `0.10`. Records with unknown availability are excluded from point-in-time backtests and mark the report unverified unless `unknown_availability: fail_closed` is set. The as-of cutoff is request/context scoped and does not affect concurrent live Observe, Propose, or RunTurn.

Close the loop from realized outcomes with `outcome_autonomy`. Every limit is optional and uses the documented default when omitted:

```yaml
outcome_autonomy:
  enabled: true
  min_scored_outcomes: 5
  promote_score: 0.80
  demote_score: 0.50
  drift_window: 5
  drift_drop: 0.15
  canary_blast_radius: 1
  expanded_blast_radius: 4
  canary_cost_usd: 1
  expanded_cost_usd: 10
  rollback_degrade: 0.10
  calibration_min_samples: 5
  verification_min_score: 0.70
  loop_budget_usd: 1
  action_cost_usd: 0.10
  cost_window_hours: 24
  measure_after_hours: 1
  metric_field: metric
  higher_is_better: false
  control_field: untouched_stores_metric
  guardrails:
    - field: gross_margin
      higher_is_better: true
      max_degrade: 0.05
```

Outcome autonomy is on by default in an `autonomous` domain; set `disabled: true` to turn it off. In `hybrid` and `human_governed` domains it runs only with `enabled: true`. New finding types start as canaries. After `min_scored_outcomes` at or above `promote_score`, trust expands. Drift or a recent mean below `demote_score` demotes the type. Execute then requires a target that can undo. A canary slot is held only while the action is waiting for an outcome, and the cost cap counts spend inside `cost_window_hours`. The scheduler reads `metric_field` after `measure_after_hours` (default 1) and records the action outcome. Set `higher_is_better` on the domain; Execute refuses an action when the direction or the metric cannot be read. An autonomous domain that sets no direction still runs the actions a person authorizes, and does not score them as canaries. An `action_id` or `finding_id` from another domain is refused. Learned calibration and model choice apply to later forecasts. When a finding type's recent scores fall below the verification floor, that type is held to canary caps. A learned change is kept only when it does better on newer outcomes that no earlier decision used.

`control_field` is the same metric for a group the actions do not touch. With it, a seasonal rise or fall that both groups share is not counted as the action's effect. `guardrails` are metrics that must not get worse while the main one improves: a breach rolls the action back, and a breach or a missing reading blocks promotion. `max_degrade` is a share of the earlier value and defaults to `rollback_degrade`. When a rollback fails it is retried up to six times, its finding type takes no new actions until it is settled, and an alert shows on `GET /api/outcome-autonomy`.

## Governance and tool permissions

`governance_mode` decides when a person must act. A new domain that does not set it is `autonomous`, or `hybrid` when it declares `person_required` or `deferred_policy`. If only `memory.governance_mode` is set, the domain uses that. A domain that is already loaded keeps its mode until its definition names another one, or adds `person_required` or `deferred_policy` to an autonomous domain, which makes it `hybrid`.

| Mode | Behavior |
| --- | --- |
| `autonomous` (default) | Answers, rules, tool calls, and trust changes do not wait for a person. A separate agent settles each answer, and approves or refuses new rules and changed MCP tools. Outside actions still need a standing permission. Destructive actions follow `destructive_policy`. Unset policy is `deny`. `allow` and `approve` are explicit grants. `approve` means the owner already approved that class of action. `arbitrate` requires a real arbiter model verdict and fails closed |
| `hybrid` | Waits for a person until `deferred_policy.timeout_seconds`, then applies `deferred_policy.fallback`: `deny`, `escalate`, or `auto_arbitrate`. With `auto_arbitrate` the arbiter model decides, and a missing or failed arbiter means no |
| `human_governed` | Waits for a person |

In autonomous mode the arbiter settles an answer that no standing permission covers. It is a separate model call that sees the case, the answer, the check results, your rules, and the evidence. An answer that fails its checks or that the arbiter refuses goes back to the agents with the reason. When they run out of attempts the case ends as `failed`. If the arbiter cannot be reached, the answer stays open and is tried again. Each verdict keeps its reason, and you can reopen or correct the case at any time. Answers settled this way are not used as known answers in lesson tests or as precedents. Without a model for the arbiter role, answers wait in the review queue. These always wait for a person: a `person_required` match whose `modes` list `autonomous`, a case held by `taint_policy.require_approval`, a pin, or a proposal set, and an answer that the cold verifier did not confirm.

`agent-factory domain waits ID` lists everything that can still wait for a person in a domain, and the setting that removes each wait.

Because an unset `destructive_policy` is `deny`, a new domain that should send, pay, or delete needs a `trust_ladder.destructive_policy` or another `governance_mode`. Outcome autonomy is also on in autonomous mode, so a standing permission to act needs `outcome_autonomy.higher_is_better`.

These optional blocks add control. [Optional runtime fields](#optional-runtime-fields) shows their syntax.

| Block | Purpose |
| --- | --- |
| `intake` | Restates the goal and asks up to five questions before work starts. On by default for cases opened through the API in `hybrid` and `human_governed` mode. Skip it per case with `intake: false`, or for the domain with `intake.enabled: false` |
| `done_criteria` | Checks that must pass before a case is complete: `metric_threshold`, `passing_test`, or `artifact`. An `artifact` path is read from `<root>/default/case/<case id>/`, or `<root>/tenants/<tenant>/case/<case id>/` for a named tenant (`investigation/<id>` for investigations). `AGENT_FACTORY_ARTIFACT_ROOT` sets the root. Files over 16 MB and links that leave the folder fail the check |
| `trust_ladder` | Sets each tool to `allowed`, `not_yet`, or `never`. A `not_yet` tool is promoted after enough clean calls. A violation or leaked secret demotes a tool |
| `tool_guardrail` | Scans tool results for prompt injection, then applies `redact` (default), `warn`, or `block`. `judge: true` adds a model check that fails closed. In a long result the model reads every match with the text around it, up to `max_judge_chars` (default 4000). When the matches do not fit, the result is handled as an injection |
| `command_policy` | Allows or denies commands that start MCP servers, including commands inside pipes, subshells, and `sh -c` scripts. `default` applies to a command that no rule matches, so `default: deny` with `allow` rules is an allowlist. List the shell or wrapper too, such as `sh` or `env`. `ask` does not start a server, because nobody can answer at that point. A command whose name is a variable or substitution is denied |
| `critic` | Reviews costly or irreversible actions with a fresh context. Each objection is a sourced fact or is labeled a guess |
| `triage_cascade` | Filters items with rules, then a cheap model, then a strong model. A sample of discarded items is kept for audit. `cheap_model`, `strong_model` and a stage's `model` name models of the configured provider; without them the provider's own model is used. Stage `sql` is one `SELECT` on a table named `items`. Number fields compare as numbers, text fields as text |
| `replication` | Number of fresh runs that must reproduce a lesson or pattern before promotion. The worst run counts. Default 3 |
| `pattern_monitor` | Rechecks confirmed patterns and can pause or expire them. Its `webhook` must be a public `https` address, unless the operator lists the host in `AGENT_FACTORY_EGRESS_ALLOWLIST` |
| `edge_compress` | Shortens large tool outputs in the prompt. Stored history is unchanged |
| `web_search` | With `enabled: true`, agents can search the web and cite the pages they rely on. Needs a worker model that can search. Off by default. See [Web search](#web-search) |

Send, pay, and delete actions need a person in `hybrid` and `human_governed` mode. Scoring rules, thresholds, and holdout lists are locked when a run starts, and agents cannot change them.

A domain may also declare `person_required`. `when` uses the same predicate algebra as checks and reads the proposed answer fields. Every field it names must be an answer field. In the listed `modes` (default `hybrid` and `human_governed`), a match or an unknown result waits for a person and wins over a standing permission, including when that permission tries to decide the case. The check also reads the answer from before lessons changed it, so a lesson cannot clear the hold by rewriting those fields. A live model sees lessons in its prompt, so that earlier answer is the structured check; the prompt effect itself is not a separate recorded answer. In autonomous mode the arbiter settles these answers unless `modes` lists `autonomous`.

```yaml
person_required:
  modes: [hybrid, human_governed]
  when:
    any:
      - field: resolution_kind
        op: eq
        value: judgment
      - field: severity
        op: eq
        value: "1"
```

## Web search

```yaml
web_search:
  enabled: true
```

Agents get a `web_search` tool that uses the search of the worker model's provider. It works with Gemini, Claude, OpenAI from GPT-5 on, Grok, and every model on OpenRouter. A specialist with a `tools` list needs `web_search` in it. An agent that the steward or the coordinator adds always needs it by name. Each claim in the result carries the id of its web page. An answer cites these ids in `cited_evidence`, and the proposal lists the pages in `web_sources`. A page that was not found while working on the same case cannot be cited, and a search that finds no source returns nothing.

- **Cost:** searches are charged on top of tokens, and both count toward `spending_limit`. Free monthly searches are not deducted.

  | Provider | Price per 1,000 |
  | --- | --- |
  | Gemini 3 and newer | $14 per search |
  | Older Gemini models | $35 per prompt that searches |
  | Claude | $10 per search |
  | OpenAI | $10 per search |
  | Grok | $5 per search or opened page |
  | OpenRouter | $7 per question, on top of the cost OpenRouter reports |

- **Limits:** each search sets aside $0.05 of the domain budget while it runs, or `unit_costs.web_search` when you set it. When that much is not left, no search is made. OpenAI searches at most 3 times for one question, and Grok stops after 3 turns. Claude searches at most 3 times, and again after each of up to 3 pauses in a long search. Gemini has no such limit. What the model reads also costs tokens, so a question can cost more than what was set aside, and the last one can pass the limit.
- **Teams the steward builds:** the steward can give web search to an agent whose job needs outside facts. Past cases are always tried without it, because the web may show how they ended, so the build's scores do not include its effect. Set `enabled: false` on the domain to switch it off. Later improvements keep your choice.
- **Privacy:** the question goes to the provider and its search engine. Agents are told to leave out names and private details, and secrets are removed.
- **Google's terms:** they limit how long results may be stored, forbid learning from them, and require the search suggestions to be shown with an answer. The review screens show them, and the API returns them in `web_suggestions`. With every provider, the factory does not learn from a case that searched the web: it never becomes a rule, a precedent, a memory, or a practice case, and rules are tested with web search off. What a person says about the answer can still become a rule. Read the [Gemini API terms](https://ai.google.dev/gemini-api/terms) before you turn this on.

Web pages are untrusted, so a case that used them is marked `tainted`. Point-in-time backtests cannot search the web. When `taint_policy.require_approval` is set, a tainted case waits for a person: a standing permission cannot decide it, and Execute refuses unless the stored decision was made by a person.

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
  allowed_model_tiers: [worker, steward]
specialists:
  - id: reader
    role: evidence-reader
    prompt: Summarize the snapshot facts
    tools: [lookup]
    model_tier: worker
    permissions: [read]
    limits:
      max_turns: 6
      max_tokens: 4000
```

`model_tier`, `permissions`, and `limits` are optional for each agent. `model_tier` names one of the model roles you configured. `permissions` narrows the agent's tools to `read` (read the case and calculate), `script` (run sandboxed scripts), or `web` (search the web). `limits` takes `max_turns`, `max_tokens`, `max_cost_usd`, and `max_wall_time_seconds` for one case, checked before each turn. An agent that is woken to answer a teammate gets its turns again, while its tokens, cost, and time add up over the case. The team's totals for tokens, cost, and time hold as well. `allowed_model_tiers` says which roles an agent that is added during a case may use; the default is worker, steward, arbiter, and critic.

Specialist-team mode stays gated by a replay against the single-agent baseline unless an owner override is recorded. Caps stop spawning cleanly and write a `budget_exhausted` event. Keep field names and specialist prompts in the domain folder.

Fields for specialists that share a case board:

```yaml
swarm_policy:
  max_board_rounds: 16
  max_replies: 2
  max_case_tokens: 16000
  discovery_rounds: 3
  share_findings: true
  critic_stall_rounds: 2
  critic_similarity: 0.85
  max_discovery_cost_usd: 2.0
adversarial_verifier:
  enabled: true
  provider: anthropic
  model: claude-haiku-5-5
  max_verifier_rounds: 2
  risk_tiers: [high]
  confidence_threshold: 0.6
escalation:
  enabled: true
  target_model: grok-4.7
  max_escalations: 1
  triggers: [conflicting_evidence, repeated_tool_errors, low_confidence, verifier_rejection]
specialists:
  - id: matcher
    role: matcher
    owns: [group_id]
    must_not_touch: [policy_flag]
    done_criteria: [group_id is set]
  - id: checker
    role: checker
    after: [matcher]
```

An agent with `after` starts when those agents have reported, and reads the reports on the board first. Agents without it start together. `max_replies` is how many rounds of answers the team may give to questions its agents ask each other; `0`, the default, turns questions off.

Idle specialists park until `@mentioned` or handed off. The operator UI Case Board, Roster, and Graph tabs read `GET /api/cases/{id}/board`.

Cost, fallback, and verification fields:

```yaml
unit_costs:
  prompt_token: 0.00000010
  completion_token: 0.00000050
fallback_chain:
  - provider: openai-compatible
    model: gpt-6-luna
arbiter:
  cold_verifier: true
  max_contest_rounds: 2
  # provider/model optional; unset uses the arbiter/judge role, then the default provider
  # offline_verdict is for offline tests only and is ignored when a live arbiter model is configured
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

If `facts` is empty, Observe uses the domain `sources` names, or `status` when the domain lists none. A source with `kind: http`, `graphql`, `sql`, or `mcp` is looked up through that connector. `200` or a SQL row is `present`. `404` or no row is `absent`. Timeout, `5xx`, or schema mismatch is `failed`. A name-only or skipped source stays `unknown` unless a registered `source.Source` supplies the fact. HTTP(S) calls use the SSRF-safe client. SQL queries must be parameterized `SELECT`/`WITH` statements and read the DSN from `dsn_env` named `AGENT_FACTORY_SOURCE_DSN_*`. Optional `page_size`, `max_rows`, `max_bytes`, `cursor_keys`, and `order_by` control pagination. A sort key is a column name with an optional `ASC` or `DESC`, and anything else is refused. `cursor_keys` must together identify one row, or rows with equal keys at a page boundary are skipped. A truncated read stays `present` when rows exist and records `truncated`, `complete`, `row_count`, `next_cursor`, and `warning` on the evidence. Header `${}` expansion accepts only `AGENT_FACTORY_SOURCE_SECRET_*` on static config. MCP sources may call only operator-marked `read_only` tools.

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

An empty inline status becomes `unknown`. A missing name is refused. Non-present evidence that carries a value is refused. `unknown` and `failed` are never treated as `absent`. Secret facts stay out of model input. A check can test whether a secret fact is present, but a check that needs its value reports `could_not_tell`.

Observe writes evidence rows and an immutable snapshot. Propose freezes that snapshot.

## MCP

Declare servers in the domain file when a domain needs an external tool, source, or judge:

```yaml
mcp:
  - name: catalog
    transport: stdio
    command: ./bin/catalog-mcp
    read_only_tools: [lookup_item]
    env:
      CATALOG_TOKEN: "${secret:AGENT_FACTORY_SOURCE_SECRET_CATALOG}"
      PYTHONPATH: ./tools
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

Stdio servers do not inherit the factory process environment. The child receives `PATH`, `HOME`, `TMPDIR`/`TEMP`, `LANG`, and on Windows `SystemRoot` and related runtime names, plus the keys in `env`. `${secret:NAME}` copies that process environment variable into the child; HTTP-loaded domains may name only `AGENT_FACTORY_SOURCE_SECRET_*` and cannot set loader, search-path, or interpreter-startup names such as `LD_PRELOAD`, `PATH`, or `PYTHONPATH`. Set `inherit_env: true` only for a trusted local server; the factory logs a warning and passes the host environment, except the server's configured `token_env` and OAuth env names stay withheld. The HTTP API refuses `inherit_env`.

Loading a domain from disk through the CLI or process connects the declared servers, discovers tools, and keeps the sessions until `Factory.Close`. The HTTP API refuses a stdio MCP `command`; only the local operator may start those processes. Worker Propose and `POST /api/cases/{id}/turns` may call only tools named in `read_only_tools`. Other tools such as `delete_listing` or `send_price_change` are treated as mutating and blocked during proposal. Mutating changes go through Preview, Authorize, Execute, and Settle. `max_tool_steps` defaults to 15. Optional `max_turns` and `tool_timeout_seconds` bound the loop. Tool errors return as tool-role messages so the model can recover.

The tools a server offers on first connection are approved. The list is read again when the server sends `notifications/tools/list_changed`. If one changes later, or a new one appears, the worker cannot use it until you review it with `agent-factory mcp tools --domain ID` and run `agent-factory mcp approve`. In an `autonomous` domain, a separate agent compares the old and new versions and approves or refuses each tool. `mcp tools` shows its reason, and `agent-factory mcp undo` takes an approval back. One server gets at most five reviews in 24 hours; after that, its changes wait for you. Secrets and personal data in MCP results, such as email addresses, phone numbers, and card numbers, are masked before they become evidence or reach a model.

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

### Optional runtime fields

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
      schema: json          # read from the case's own artifact folder, see below
trust_ladder:
  enabled: true
  default_tier: allowed
  promote_after_successes: 3
  secret_policy: block
  destructive_policy: deny   # deny (default) | arbitrate | approve | allow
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

## Pattern-finding domains

A domain that looks for patterns across a dataset declares `pattern_vocab`, with its `slice_keys`, `mechanisms`, `time_fields`, `data_mappings`, `tasks`, `tools`, and generic `detectors`. The available detectors are `mean_shift`, `zero_run`, `threshold_cross`, `cluster_count`, `residual_bias`, `pelt_level`, `pelt_slope`, `pelt_seasonality`, `pelt_variance`, and `pelt_intermittency`. The task `forecasting` gives the agents the forecasting tools, and `tools` limits them to the ones it names. The task `investigation` marks a discovery domain. It may omit `allowed_answers`, `case_definition`, `h_max`, and `expert_time_limit`, and `tools` may name investigation tools such as `query_sql`, `run_script`, `compare_records`, `score_anomalies`, `detect_changepoints`, `discover_causal_graph`, `estimate_causal_effect`, and `localize_multidim_rca`.

A pack that only looks for patterns can be this short. `mode: investigation` does the same as the `investigation` task:

```yaml
id: grocery-discovery
goal: Find what costs the stores money
mode: investigation
spending_limit: 25
mcp:
  - name: erp
    transport: http
    url: https://erp.example.com/mcp
    read_only_tools: [stock_levels, open_orders]
```

Its `SKILL.md` reaches every discovery agent, up to 16,000 bytes. Use it to say what matters in this field of work.

Discovery agents may call the MCP tools that you list as `read_only_tools`. When the pack names no agents, its single investigator gets all of them. Otherwise each agent gets the ones in its own `tools`. Any other MCP tool is refused during discovery, because it could change a live system. Changes go through [approved actions](CUSTOMIZING.md#connect-an-action-target). A tool on the `never` trust tier is not offered. A tool with the same name as a built-in one is shown as `server__tool`.

To let the steward design the agents, load the pack and build on its id:

```bash
./agent-factory load-domain ./grocery-discovery
./agent-factory build --domain grocery-discovery --mode investigation \
  --goal "Find lost sales" --datasets tables.json
```

The steward can give the agents the pack's read-only MCP tools. The pack keeps its own goal, `SKILL.md`, limits, and governance, and it keeps the agents when you load it again.

These domains receive the [analysis tools](patterns-and-forecasting.md#analysis-tools). In a forecasting domain, tell the agent in `SKILL.md` to call `forecast_series` and related tools for numbers. Examples are in [`benchmarks/phase13/domains`](../benchmarks/phase13/domains).

## Example: health and wellness claims

[`examples/health-wellness-claims`](../examples/health-wellness-claims) compares claim wording with supplied evidence. It checks wording only and gives no medical advice. An empty claim goes to a person, and words such as `treats` or `cures` are marked `overclaim`.

For work like this, keep `cannot_answer` in `allowed_answers` so a failed lookup can stay unanswered. Record manufacturer text, OCR text, and verified measurements as separate facts, so a lesson can apply to one of them.
