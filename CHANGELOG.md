# Changelog

## Unreleased

### Security

- The first-start owner token stays bound to the same person across restarts, including when `AGENT_FACTORY_BOOTSTRAP_TOKEN` is set and a second owner exists. Restarts no longer fail with a unique constraint error. See #650.

### Engine

- `investigate` without a measure uses the numeric column the question names, and says so. When the question does not settle it, the run fails and lists the columns to choose from instead of reporting no pattern. The holdout check now reads the measure being tested. See #705.
- Confirming clarify-first intake keeps an investigation's measures, groups, filters, sources and limits. A plain-language success answer guides the worker instead of becoming an unknown test that always fails. See #705.
- The specialist coordinator asks for a team with its own prompt and schema. It used to inherit the domain's strict answer schema, which left no place to return specialists. See #705.
- Commands create the local database folder, so `load-domain` works in a new folder. See #705.
- Added labeled forecasting tools so agents orchestrate statistical models instead of inventing numbers: `forecast_series`, `backtest_forecast`, `select_forecast_model`, `forecast_tsfm`, `classify_demand_pattern`, `forecast_intermittent`, `impute_stockouts`, `reconcile_hierarchy`, `calibrate_intervals`, `forecast_global_panel`, `detect_regime_shifts`, and `residual_regime_critic`. Pure-Go fallbacks are named `go-fallback` and are never reported as statsforecast, LightGBM, Chronos, or TimesFM. Foundation-model weights fail explicitly when absent. Point-in-time cutoffs drop future observations. Shared PELT/BOCPD detectors live in `internal/changepoint`. See #655, #656, #657, #658, #659, and #660.
- Reopening or correcting a case keeps the evidence it was submitted with. Observe reuses that submitted evidence when live sources cannot collect the same facts again, so a correction no longer turns a present `sku` such as `ABC-12` into unknown. Lesson tests leave out cases whose evidence is missing and report those cases. See #639.
- Activation preview lists only settled cases whose majority answer differs with and without the lesson, and labels each change `improved`, `worsened`, or `changed`. A case that stays wrong in the same way is not listed. See #641.
- Upgraded `score_anomalies` to MSTL residuals with rolling residual MAD, full-series scores, and PELT/BOCPD change points. Added `detect_changepoints`, `score_subsequences`, `localize_multidim_rca`, `discover_causal_graph`, and `estimate_causal_effect` on the builtin registry, Starlark `pattern` module, and MCP bridge. Change-point detection reuses `internal/changepoint`. See #662, #663, and #664.
- Prove It offline fixtures now report VUS-PR and VUS-ROC and do not use point-adjusted F1. See #662.
- Pattern tools refuse missing, unknown, NaN, and infinite values instead of counting them as zero. Ratio KPIs weigh each slice by its share of the overall change, causal controls are read no later than the treatment, and `pattern` helpers in Starlark bill their loops to the step budget. See #662, #663, and #664.
- Provider settings accept extra request headers, can send the completion budget as `max_completion_tokens`, and Gemini single-message contents include `role`. Header values are treated as secrets and are never logged or returned by the API. See #651.
- Lesson conflict checks now use domain-agnostic constraints: incompatible numeric bounds, exact lengths, and always/never polarity on the same sentence. Domain-specific group/split wording is no longer built into the engine. Conflicting lessons notify both speakers even before either lesson is live. See #642.
- Domains may mark an answer field as an unordered list. Replay assessments report harm per field so an owner can see whether the lesson's own field got worse. See #647.
- The lesson-writing helper receives the domain's field names. An unknown field produces a clarifying question instead of a lesson. See #648.
- Offline evaluation plants right and wrong answers across starter domains and reports reviewer catch rate and false-rejection rate without changing reviewer design. See #649.
- Discovery specialists run a bounded 3–5 turn hypothesis loop: registered scan tools, including labeled forecasting and regime tools when the domain enables them, targeted Starlark or SQL tests, a hypothesis ledger, holdout/FDR verification, and a critic that blocks unsupported mechanism claims. Empty, nested, truncated, or summary-only plans continue the loop or fall back to the pack detector, and every fallback is recorded with a reason. See #661.
- Discovery structured-output schemas declare `slice_keys` items. Nested plans inside `answer` are parsed. Empty slice values are rejected, and generic findings are capped. See #661.
- CodeMode `stats` exposes Welch t, Fisher exact, Mann-Whitney, permutation tests, Benjamini-Hochberg, Benjamini-Yekutieli, Cohen's d, Cliff's delta, p-to-e calibration, and e-BH. Swarm confirmation needs Benjamini-Yekutieli, e-BH, and a minimum effect size to agree, and the saved pattern names the correction that ran. `ConfirmDiscovery` also needs e-BH and the effect size. Permutation, Fisher exact, and Cliff's delta calls are charged for the work they do, and Fisher exact no longer slows down with the square of the counts. See #665.
- Discovery measures every p-value on the records and caps support at the matching rows, so a p-value that a model or script reports never reaches the gates. A slice named without a query is tested directly on the discovery rows and again on the holdout, and a query is only replicated with the same query. Null and non-numeric cells are left out of series instead of counting as zero. The stricter gates lower offline planted recall from 0.625 to 0.5 with no false discoveries: one weak ticket burst (p = 0.013) no longer passes. See #661.
- Regime-shift findings from the forecasting tools are tested before versus after the change point, with corrections for autocorrelation and the change-point search. Rows that lack the measure are left out of slice tests instead of counting as zero. See #661.
- Discovery works from a goal and data alone. The engine finds the tables, slice columns, measures, and time columns itself and shows the model which slices stand out. The model no longer gets the case-decision prompt, which told it to abstain, and one answer can report several patterns. The pack detector now adds to model findings instead of running only when there are none. See #661.
- A discovery slice with no comparison rows must now show a change over time. Being present in every row used to pass. Slice tests also check whether extreme values are more common in the slice, so a short burst is not averaged away. A script that names findings without reading the data is tested as a claim.A name for a change over time must match what changed: a jump in level and a changed cycle are told apart.A pattern that a model splits into pieces is reported once, whole, and a pack's own check decides the name when a model gives the same event another one. See #661.
- CodeMode has a global `sum`, and `is None` in model-written scripts is accepted. See #661.
- Held-out lesson replay retries a failed or truncated answer, keeps finished cases, and can resume a stopped test. The assessment reports `missing_cases`; too many missing cases make the verdict `inconclusive`. See #643.
- Replay budget follows tokens actually used. A test that reaches the domain spending limit stops cleanly and keeps finished cases. See #644.
- Domain `replay.workers` sets replay parallelism. `POST /api/lessons/assess-estimate` reports expected cost before a test starts. Replay stops early once the paired result is statistically clear. Replication repeats reuse stored no-lesson baseline answers. Preview still lists every settled decision that would change. See #645.
- Activation checks consent, authority, and harm limits before any replication repeat starts. See #646.

### UI

- Approve and activate no longer assesses a lesson and accepts every affected case in one click. The owner sees each changed case before and after, accepts those cases deliberately, and nothing unseen is sent as consent. See #640.

### Evaluation

- The offline Phase 13 harness reports planted recall and FDR by discovery path. See #661.
- Added an optional Python MCP forecasting sidecar under `tools/forecast_mcp` and an offline Prove It forecasting-excellence section that invokes `agent-factory forecast`. Required CI stays hermetic and does not download model weights. Metrics that need Chronos, restricted M5/FreshRetailNet extracts, LightGBM, statsforecast, or a live OpenRouter sweep are reported as unverified when those dependencies are absent.

### CI

- Pull request checks run each test once. The `postgres` job runs only the tests that open PostgreSQL, and the store tests get their own database, so they no longer roll the schema back under the engine tests. Race builds keep their own build cache, and the offline false-discovery trials run in parallel with the same results. A new push cancels the checks of the previous push, and Dependabot updates rebase only on request. See #692.

## 1.7.2 - 2026-12-30

This release recovers Propose when reasoning models exhaust the completion budget, and includes the live-discovery and MCP circuit-breaker fixes already merged after v1.7.1. Schema remains v24.

### Engine

- After token escalation still truncates, Propose makes one compact recovery call with reasoning effort `none` and refuses any answer that remains incomplete. Recovery records actual usage and stays inside existing cost, token, and time limits. See #635.
- Live discovery retries a failed Starlark or SQL plan once with the error fed back, then falls back to the pack detector. See #629.
- MCP circuit breakers ignore unimplemented optional methods such as `resources/list`. See #630.

## 1.7.1 - 2026-12-30

This release republishes the completed work since v1.4.0 and fixes Prove It scorecard verification after squash merges. The v1.7.0 tag is unchanged. Schema remains v24.

### Engine

- Live discovery retries a failed Starlark or SQL plan once with the error fed back, then falls back to the pack detector and records `discovery_plan_recovered`. Swarm investigations whose partitions all fail execution finish as `failed` with `no_pattern: false` instead of a clean "no pattern" completion. See #629.
- MCP circuit breakers ignore JSON-RPC `method not found` on optional capabilities such as `resources/list` and `prompts/list`, remember the missing capability, and still open on transport or server failures. See #630.

### Evaluation

- Published the v1.7.1 15-domain real-world benchmark scorecard: 4271/4690 = 91.07% on single-turn phases, the same total as v1.4.0, and 66/70 = 94.29% on τ-bench Retail, on the trimmed 7-cell matrix. It adds offline and live pattern-finding results for domains 13–15, the methodology, OpenRouter spend, and the v1.4.0 comparison. See #627 and #628.

- Recorded a scorecard inputs digest over evaluated code and data, excluding published scorecard outputs. Verification accepts a rewritten commit only when that digest still matches, so a squash merge can publish the same evaluated tree. A changed engine, benchmark, dataset, or other input still fails the gate. See #621.
- Added a squash-merge regression test and a CI check that verifies the prepared scorecard against a same-tree commit with no parent relationship to the recorded commit.
- Prepared the v1.7.1 offline scorecard, changelog, and release notes for the pattern-finding, v1.5.0, and v1.6.0 work already on this tree. See #622.

## 1.7.0 - 2026-12-30

This release ships v1.7.0 pattern-finding domains 13–15, v1.5.0 platform hardening, and v1.6.0 Blitz Adoption on one tree. Schema v23 stores `observation_archive` and `model_facts`. Schema v24 stores composite `(tenant_id, ...)` primary keys and sealed `connector_secrets`.

### Security

- Registered every HTTP route in a declarative security table covering method, path, read/write scopes, minimum authority, rate-limit bucket, and confined path fields. Unmapped `/api` routes fail closed with HTTP 403, and CI regenerates the table. See #543.
- Replaced hand-rolled keyless Sigstore verification with `sigstore-go` and an embedded TUF-pinned trusted root. Keyless packs fail closed unless `AGENT_FACTORY_TRUSTED_OIDC_ISSUER` and `AGENT_FACTORY_TRUSTED_SIGNER_SAN` are set. Air-gap overrides remain `AGENT_FACTORY_FULCIO_ROOTS` and `AGENT_FACTORY_REKOR_PUBKEYS`. Optional online TUF refresh requires `AGENT_FACTORY_SIGSTORE_TUF_REFRESH=1`. See #545.
- Sealed ActionTarget tokens/headers and MCP OAuth access/refresh tokens in tenant-scoped `connector_secrets`. Connector credentials refuse plaintext persistence when `AGENT_FACTORY_MASTER_KEY` / KMS is unset. `db rotate-keys` re-wraps vault rows. See #545.

### Engine

- Added hub-and-spoke Failure Dossier diagnosis, hot Frontier promotion after post-advice failure, and bounded asymmetric review. See #565.
- Added a hermetic execution-tree harness, a ratcheting CI coverage floor, package-boundary checks, and `govulncheck`. See #570.
- Added SIFT evolutionary prompt/skill optimization with regularized Bradley-Terry ranking and anti-reward-hacking path guards. Candidate symlink checks treat Windows rooted targets such as `/etc/passwd` as escapes. See #571.
- Learned per-model capability constraints from provider refusals, cached them by provider and model, and retried the adapted request at most once. See #560.
- Archived truncated tool observations as `obs_<sha256>` and added Unicode-safe `recall_observation` paging with case isolation. Schema v23 stores `observation_archive` and `model_facts`. See #562.
- Pruned noisy tool output by stripping ANSI escapes, resolving carriage-return redraws, collapsing duplicate lines, and keeping a 30% head / 70% tail. Exact-read tools and `error`/`path`/`diagnostics` keys stay intact. See #563.
- Injected a deterministic `prompt_cache_key` on OpenAI-compatible requests and skipped providers that reject the field. See #564.
- Added opt-in `edge_compress` that compresses oversized tool outputs on a prompt copy, caches by content hash, and fails open on timeout or model error. See #566.
- Enforced the compiled proposal JSON Schema on the final synthesis turn after MCP or Starlark tool loops, with one bounded repair retry and `schema_repair` / `schema_refused` events. See #548.
- Replaced engine `Store.All` hot-path scans with `ListWhere` / `Find` lookups, including domain- and state-filtered discovery, drift, backtest, and active-lesson reads. See #549.
- Restarted crashed stdio MCP servers using a generation-scoped reader so a stale process cannot mark a replacement process crashed. See #592.

### Security

- Added sliding-window streaming secret redaction with PEM holdback so SSE tokens cannot leak credentials split across chunks. See #561.
- Added a two-stage tool-result prompt-injection guardrail with a deterministic pre-filter and an optional fail-closed judge. Domain packs configure `tool_guardrail.action` and `tool_guardrail.judge`. See #567.
- Added a loopback TokenBroker that mints short-lived 32-byte bearer leases for MCP subprocesses and add-ons, registers every lease with the redactor, and keeps refresh tokens out of child environments. See #568.
- Added a 3-state exponential-backoff circuit breaker for providers and MCP servers, an AST shell command policy that unpacks pipes, substitutions, `bash -c`, and wrappers, and a pre-install entropy secret scanner for domain packs and add-ons. See #569.
- Upgraded `go-git`, `go-billy`, `circl`, and `golang.org/x/crypto` so `govulncheck` reports no reachable vulnerabilities. See #570.
- Upgraded `sigstore-go`, `go-tuf/v2`, Rekor, timestamp-authority, in-toto, gRPC, and `go-openapi/swag/yamlutils` so `govulncheck` reports no reachable vulnerabilities in the Sigstore verification path.
- Registered every HTTP route in a declarative security table covering method, path, read/write scopes, minimum authority, rate-limit bucket, and confined path fields. Unmapped `/api` routes fail closed with HTTP 403, and CI regenerates the table. See #543.

### Runtime

- Bounded the OTLP export queue, dropped the oldest spans on overflow, and forwarded `OTEL_EXPORTER_OTLP_HEADERS`. See #549.
- Added `agent-factory worker` for API-less leased job processing and `agent-factory queue list|retry|dlq` for dead-letter recovery. See #549.
- Split Windows CI into a packages job and eight engine shards, then kept the required `windows` check as the aggregate of those jobs.

### UI

- Grouped the operator workbench into four role-gated workspaces and added investigation, forecasting, point-in-time backtest, and check-draft scorecard views. See #546.

### API

- Generated typed OpenAPI 3.1 request and response schemas from Go structs, and added incremental SSE iterators to the Go, TypeScript, and Python SDKs. See #547.

### Storage

- Migrated stateful SQLite and PostgreSQL tables to composite `(tenant_id, ...)` primary keys with `tenant_id NOT NULL DEFAULT ''`. Schema v24 rewrites unique indexes to lead with `tenant_id`, stops `\x1f` scoped-id prefixing, and tenant-isolates LISTEN/NOTIFY, retention, sessions, and idempotency lookup. Two tenants can reuse the same domain IDs, actor IDs, and stream names. See #544.

### Discovery

- Specialist discovery agents prompt a provider, emit bounded Starlark or read-only SQL from pack `pattern_vocab.slice_keys`, preflight and execute under CodeMode/SQL caps, register hypotheses, and re-run the same query on holdout partitions with Welch or Fisher tests. Discovery scans the full partition up to 20,000 rows under a 20,000,000-step analytics cap so later tables are not dropped. See #542.
- Raised the Prove It FDR minimum to 60 null trials. Forecast baselines invoke `prophet`, `lightgbm`, and `statsmodels` when those libraries are installed, and keep honest stand-in names otherwise. Live OpenRouter scorecard generation requires `PHASE13_SPEND_CAP_USD` and stays separate from offline fixtures.

### Benchmarks

- Published the v1.4.0 12-domain real-world benchmark scorecard: 4271/4690 = 91.07% on single-turn phases and 65/70 = 92.86% on τ-bench Retail, on the trimmed 7-cell matrix, with the methodology, infrastructure reruns, spend, and the v1.3.0 comparison. See [benchmarks/V1.4.0_SCORECARD.md](benchmarks/V1.4.0_SCORECARD.md).

### Evaluation

- Extended the Phase 13 planted-pattern harness for v1.7.0 domains 13–15. Positive scenarios inject phantom inventory, lead-time creep, POS-version ticket bursts, and seasonality breaks, write ground-truth manifests under `labels/`, and keep those labels out of agent-visible files. Restricted baselines stay in the local cache and are never committed. See #596.
- Hash-locked the pattern-finding grader, synonym table, and thresholds. The grader scores slice, mechanism, and joint precision/recall/F1 without an LLM, denies full credit to timestamp-only answers, and feeds null-control false discoveries into the FDR gate. See #597.
- Extended domain packs `incident-rca`, `inventory-anomaly`, and `forecast-regime` as standing domains 13–15, with synthetic fixtures, skipped restricted datasets, PrimaForja EOQ scoring, and deterministic MASE/WRMSSE plus seasonal-naive and Croston baselines. See #598, #599, and #600.
- Added domains 13–15 to the standing per-version suite, documented the trimmed OpenRouter matrix and per-domain cost estimates, and required unattended runs to pass `intake: false`. Scorecards record the evaluator hash. See #602 and #603.
- Documented that `POST /api/admit` and `POST /api/cases` stay attended. Hybrid and human-governed jobs wait for intake confirmation unless the job passes `intake: false`. Engine unattended paths never wait.

### Engine

- Added deterministic read-only MCP tools `decompose_series`, `score_anomalies`, `slice_drilldown`, and `correlate_logs_traces`. Identical inputs return identical outputs, slice drill-down reports effect sizes with Benjamini-Hochberg correction, log/trace correlation applies explicit time-zone offsets, and tool responses never include ground-truth labels. See #601.

## 1.4.0 - 2026-12-29

### Evaluation

- Promoted patterns, lessons, and findings only after N fresh replications judged by the worst run, and reported worst-of-N, mean, and N on benchmark and scorecard output. See #517.
- Hash-locked scoring rules and check files at run start, failed tampered runs with `evaluator_tampered`, and refused agent writes to evaluator paths. Schema v19 stores `replication_gates` and `evaluator_locks`. See #518.

### Engine

- Added a domain-declared triage cascade that filters items with deterministic rules, SQL, or Starlark, then a cheap model, then a strong model. Each run stores a seeded audit sample of discarded items, per-stage counts and cost, and a comparison with sending every item to the strong model. Stage costs go through `BudgetGuard`, and a budget cap stops the run cleanly. See #519.
- Added clarify-first intake. Attended hybrid and human-governed jobs restate the goal, ask up to five questions, and wait for confirmation before work starts. Autonomous jobs skip intake or use a Steward stand-in and never pause for a human. `POST /api/admit` and `POST /api/cases` stay attended; automated or unattended API clients that must not pause pass `intake: false`. Engine unattended paths (benchmarks, labeled eval, learning-curve replay, CLI batch commands, schedules, pipeline hops, proposal sets, and quickstart) never wait. Disable with `intake.enabled: false` or job `intake: false`. See #520.
- Schema v20 stores tenant-scoped `triage_runs` and `intake_records`.

### Engine

- Added a trust ladder for built-in, MCP, and HTTP tools (`allowed`, `not_yet`, `never`), secret scanning of tool inputs and outputs, and approval for destructive send, pay, and delete actions outside autonomous mode. Schema v21 stores `tool_trust_records` and `tool_tier_changes`. See #523.
- Added a fresh-context adversarial critic before costly or irreversible actions. Objections are labeled fact-with-source or guess, the most damaging fact is verified, and results are stored in `critic_reviews`. See #521.

### Engine

- Added a wiki memory layer over immutable content-hashed raw sources. Wiki pages cite numbers, dates, and names; a validator flags uncited or mismatched claims; answers that rely on flagged claims are marked unverified. Schema v22 stores `wiki_sources`, `wiki_pages`, and `wiki_lint_results` with tenant isolation. See #522.

### Reports

- Render findings, scorecards, and run reports from reusable HTML templates and structured JSON. Reports are deterministic, self-contained, and escaped. CLI: `agent-factory report`. HTTP: `POST /api/reports/render` and per-record `/report` routes. Existing Markdown scorecards remain unchanged. See #524.

### Release

- Hash only regular files when writing release `SHA256SUMS`, so the `proveit-scorecard` directory no longer fails the release job. Publish an existing tag by dispatching the release workflow from `main`. Do not move or delete the tag.
- Write release `SHA256SUMS` with the published asset basenames so `sha256sum -c SHA256SUMS` verifies a flat GitHub Release download.
- Published the v1.4.0 Prove It scorecard from the offline pipeline that invokes the `agent-factory` binary.
- Documented that the published v1.3.3 `SHA256SUMS` names scorecard files as `./proveit-scorecard/<name>`. Those digests are correct. GitHub releases are immutable, so verify v1.3.3 by placing the downloaded scorecard files under `proveit-scorecard/` before `sha256sum -c SHA256SUMS`.

## 1.3.3 - 2026-12-29

### Security

- Rejected huge Starlark sequence/string repeats and `range` bounds before CodeMode execution, charged analytics rows as `n * 64` bytes, unwrapped `EvalPure` `return` values without leaking `__codemode`, and required pipeline `allowed_routes` for a dynamic `route`. See #537.
- Bound interactive MCP OAuth callbacks to a short-lived `SameSite=Lax` state cookie, validated discovered OAuth endpoints with HTTPS and egress checks, expired pending OAuth state, gated MCP resource refresh on `ResourcesChanged()`, and refused unadvertised `read_mcp_resource` URIs. See #538.
- Scoped private Git tokens to `AGENT_FACTORY_GIT_AUTH_HOSTS` (default `github.com`) and required `GIT_AUTH_TOKEN_ENV` names to start with `AGENT_FACTORY_GIT_`. See #538.
- Refused unreviewed add-ons declared in `domain.yaml` and refreshed configuration checks after those pins. See #538.
- Scorecard and public-benchmark HTTP writes now require owner or policy authority, confine `out_dir` to `AGENT_FACTORY_ALLOWED_ROOT`, reject unsafe scorecard version segments, and refuse generality fixtures outside the repository root. See #531.
- Token scopes now fail closed, sensitive reads require an explicit scope, privileged mutations require owner or policy authority, holdout splits stay append-only, and rate limits use the rightmost untrusted forwarded IP and the authenticated actor. See #532.
- Tenant isolation now follows request context through `Store.For` / `Factory.WithTenant`, namespaces record and stream IDs per tenant, and scopes idempotency, sessions, retention, and queue metrics. See #533.
- Keyless Sigstore verification now rejects digest substitution, requires a Rekor checkpoint signed by `AGENT_FACTORY_REKOR_PUBKEYS`, verifies Fulcio intermediates at the authenticated `integratedTime`, and enforces `AGENT_FACTORY_TRUSTED_OIDC_ISSUER` / `AGENT_FACTORY_TRUSTED_SIGNER_SAN`. See #530.

### Engine

- Allowed consented policy lessons to activate when in-scope harm is accepted, honored settled lesson conflicts during classification, captured approved patterns with field predicates, deduplicated standing-permission drift samples, and made check-draft confirmation idempotent. See #539.

### Runtime

- Honored SQL `ORDER BY col DESC`, left `?` inside string literals and JSONB operators unchanged, assigned unique Gemini stream tool-call IDs, converted Gemini `anyOf` null to `nullable`, pinned the Postgres migration advisory lock to one connection, reused the process DEK when sealing, and wired `agent-factory proveit release-gate`. See #539.

### Release

- Published the v1.3.3 Prove It scorecard from the offline pipeline that invokes the `agent-factory` binary. The v1.3.0, v1.3.1, and v1.3.2 scorecards remain superseded.
- Documented schema version 18 and computed release `SHA256SUMS` after scorecard artifacts are copied. The documented `workflow_dispatch` scorecard overlay for a tag that lacks the directory is unchanged. See #539.

### UI

- Fixed standing-permission configuration bounds, quorum first-approval HTTP 202, check-draft backtests, pattern review error rendering, admin-tab refresh, SSE throttling, and streamed turn tokens. See #540.

### SDKs

- Stamped OpenAPI `info.version` as `1.3.3`, gated the generated document in CI, and made Go, TypeScript, and Python `StreamTurn` deliver SSE chunks as they arrive. See #540.

### Benchmarks

- Parsed inline YAML flow lists without PyYAML, resolved `agent-factory.exe` on Windows, normalized CRLF when verifying scorecard hashes, and added `.gitattributes` `eol=lf` for text scorecard files. See #541.

### Fixed

- Split the required `go` CI check across a package job and eight `internal/engine` shards so the race suite finishes under the default 10-minute test timeout. Every package and engine test still runs. See #534.
- Multi-field Propose keeps each field's `reason` and `cited_evidence` unless a verifier or active lesson changes that field's value. A lesson or verifier update rewrites only the changed field and leaves sibling reasons and citations intact. See #534.
- Carried the point-in-time as-of cutoff on the backtest call context instead of shared Factory fields, so concurrent live Observe, Propose, and RunTurn keep current sources, MCP tools, and active lessons. Two concurrent backtests with different cutoffs keep separate leakage reports. See #535.
- Corrected discovery, SQL slice-search, CodeMode `sign_test`, and live-outcome lesson significance math. Continuous slices use Welch or Mann-Whitney, binary rates test against the rest rate, `sign_test` is two-sided, and outcome lessons apply ratio bias only to the prediction target field. See #536.

### Integrity

- Marked the published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards as superseded. Those artifacts did not execute Agent Factory; offline fixture results recorded a hardcoded Agent Factory MAE of 0.4. See #528.
- Drove the Prove It offline scorecard through `agent-factory eval`, paired bootstrap CIs with N≥50, Clopper-Pearson FDR intervals over 60 null trials, honest `holt_linear` / `seasonal_naive_24` stand-ins, SHA-256 holdout commitments, and no `oracle_predictions` fallback in generality scoring. See #528.
- Removed hardcoded Phase 13 detectors, oracle label reads, prompt-string metric rigging, and regime peeking from `internal/engine`. Discovery now uses pack-declared generic detectors and `discovery.Compare`. Empty holdouts and empty release-holdout maps fail closed. See #529.

## Notes moved from the agent instruction files

These notes used to sit in `AGENTS.md`, `CLAUDE.md`, and `GEMINI.md`. They are kept word for word, grouped by version, and may repeat entries above. Notes that name no version sit with the ones they followed.

### Unreleased at the time of the move

- Unreleased work keeps submitted case evidence across reopen and correction, leaves missing-evidence cases out of lesson tests, lists only answers that change with a lesson, and requires the owner to accept each shown before/after change.
- Unreleased fixes also keep the bootstrap owner token bound to the same person across restarts and add provider settings for extra request headers, `max_completion_tokens`, and Gemini content roles.
- Unreleased forecasting tools (`forecast_series` and related) are labeled `go-fallback` unless the optional Python sidecar runs a real backend.
- It also adds domain-agnostic lesson conflicts, unordered-list scoring, per-field replay harm, field-aware lesson writing, and a planted-answer reviewer measurement.
- Unreleased work also retries failed lesson-replay answers, charges replay by tokens used, estimates cost before a test, and checks consent before replication repeats.
- Unreleased fixes also keep `AGENT_FACTORY_BOOTSTRAP_TOKEN` bound to the same owner across restarts when two owners exist, and add provider settings for extra request headers, `max_completion_tokens`, and Gemini content roles.

### v1.7.2

- v1.7.2 recovers Propose when a reasoning model exhausts the completion budget: after one doubled-token retry, Propose makes one compact recovery call and never accepts a truncated answer as a complete proposal.

### v1.7.1

- v1.7.1 verifies Prove It scorecards after squash merges by matching an inputs digest when the recorded commit was rewritten.
- After a version is tagged, ordinary evaluation checks published scorecard integrity without requiring later commits to match that release digest.
- Live discovery recovers from invalid Starlark or SQL plans by retrying once and falling back to the pack detector, and swarm investigations distinguish execution failure from `no_pattern`.
- MCP circuit breakers ignore unimplemented optional methods such as `resources/list`.

### v1.7.0

- v1.7.0 adds standing pattern-finding domains 13–15, a hash-locked slice/mechanism grader, and a dataset catalog that never commits restricted data.

### v1.6.0

- v1.6.0 adds streaming secret redaction, tool-result injection guardrails, TokenBroker leases, circuit breakers, AST command policy, pre-install secret scanning, model-capability self-learning, observation recall, tool-output pruning, sticky prompt cache keys, edge compression, Failure Dossier escalation, a hermetic execution-tree harness, CI coverage and dependency gates, and SIFT evolutionary optimization.

### v1.5.0

- v1.5.0 registers every HTTP route in a declarative security table, confines declared filesystem fields in middleware, enforces compiled proposal JSON Schema after tool loops, pushdowns engine list queries, bounds OTLP export, and adds `agent-factory worker` plus `agent-factory queue list|retry|dlq`.
- v1.5.0 groups the operator UI into four role-gated workspaces, generates typed OpenAPI 3.1 schemas from Go structs, and exposes incremental SSE iterators in the Go, TypeScript, and Python SDKs.
- Schema v23 stores `observation_archive` and `model_facts`.
- Schema v24 stores composite `(tenant_id, ...)` primary keys on stateful tables and sealed `connector_secrets`.
- Keyless Sigstore verification uses `sigstore-go` with an embedded TUF-pinned trusted root and mandatory OIDC issuer/SAN policy.

### v1.4.0

- v1.4.0 adds a done-criteria contract: tasks and jobs declare machine-checkable success checks (metric threshold, passing test, artifact exists/parses) in the domain pack or on admit; the engine evaluates them outside the agent loop when completion is claimed; a failing check keeps the run open within attempt limits or ends it as `incomplete`; unchecked tasks keep prior behavior and are flagged in the event log.
- Schema v18 stores `done_evaluations`.
- v1.4.0 promotes a pattern, lesson, or finding only after N fresh replications (default N=3, configurable as `replication.n`) judged by the worst run; a failed or errored replication counts as failure, and budget exhaustion leaves the candidate unpromoted.
- Benchmark, scorecard, and release reports show worst-of-N, mean, and N.
- v1.4.0 hash-locks scoring rules, graders, done-criteria checks, thresholds, and holdout manifests at run start; a changed evaluator fails with `evaluator_tampered` naming the paths, and agent tools cannot write those paths.
- Schema v19 stores `replication_gates` and `evaluator_locks`.
- v1.4.0 adds a triage cascade (deterministic filters, then a cheap model, then a strong model) with a seeded audit sample of discarded items and per-stage cost, plus clarify-first intake that restates the goal and asks up to five questions before work starts in hybrid and human-governed modes.
- Unattended runs never wait for intake confirmation.
- Schema v20 stores `triage_runs` and `intake_records`.
- v1.4.0 adds a trust ladder that assigns each tool `allowed`, `not_yet`, or `never`, scans tool inputs and outputs for secrets, and requires approval for destructive send, pay, and delete outside autonomous mode.
- v1.4.0 adds a fresh-context critic before costly or irreversible actions.
- Schema v21 stores `tool_trust_records`, `tool_tier_changes`, and `critic_reviews`.
- v1.4.0 adds a wiki memory layer: agents keep cited summary pages over immutable content-hashed raw sources; a citation validator flags uncited or mismatched numbers, dates, and names; answers that rely on flagged claims are marked unverified.
- Schema v22 stores `wiki_sources`, `wiki_pages`, and `wiki_lint_results`.
- v1.4.0 renders findings, scorecards, and run reports from reusable HTML templates and structured JSON.

### v1.3.3

- v1.3.3 hardens keyless Sigstore verification so a bundle digest must match the pack, Rekor roots are checkpoint-signed, Fulcio intermediates and integratedTime are honored, and OIDC issuer/SAN policy is enforced.
- v1.3.3 scopes tenant isolation to request context instead of goroutine IDs.
- v1.3.3 fails closed on token scopes, requires owner or policy authority for privileged mutations, keeps holdout splits append-only, and keys rate limits by the authenticated actor.
- v1.3.3 confines scorecard and public-benchmark writes to `AGENT_FACTORY_ALLOWED_ROOT` and requires owner or policy authority.
- The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory; those artifacts remain superseded; the v1.3.3 scorecard is generated by the offline pipeline that invokes the `agent-factory` binary.
- The offline scorecard pipeline invokes the `agent-factory` binary and records measured results, including weaker scores.
- `internal/engine` does not hard-code Phase 13 column detectors or read oracle labels; specialist discovery agents run a bounded tool-using hypothesis loop over registered scan tools, including labeled forecasting and regime tools when the domain enables them, test slice hypotheses with Starlark or read-only SQL from pack `pattern_vocab.slice_keys`, and re-execute that query on holdout partitions with Welch, Fisher, Mann-Whitney, or permutation tests.
- Empty, nested, truncated, or summary-only plans continue the loop or fall back to the pack detector and record `discovery_plan_recovered` with a reason.
- Swarm confirmation uses Benjamini-Yekutieli and anytime-valid e-BH.
- Prove It FDR uses at least 60 null trials.
- Discovery scans the full partition up to 20,000 rows under a 20,000,000-step analytics cap.
- v1.3.3 keeps multi-field Propose per-field reasons and citations unless a lesson or verifier changes that field.
- v1.3.3 also carries the point-in-time as-of cutoff on the backtest call context, tests discovery slices against the rest rate with Welch or Mann-Whitney for continuous measures, and rejects huge Starlark repeats and `range` bounds before execution.
- v1.3.3 confines scorecard and submission HTTP writes to the allowed root and requires owner or policy authority.
- The offline scorecard pipeline invokes the `agent-factory` binary and records measured results.
- Discovery confirmation uses pack-declared generic detectors and does not read oracle labels.
- v1.3.3 carries the point-in-time cutoff on the backtest call context, tests discovery slices against the rest rate, and rejects huge Starlark repeats before execution.
- Phase 13 tests parse YAML flow lists without PyYAML, Prove It finds agent-factory.exe, and scorecard hashes ignore CRLF.
- OpenAPI info.version is 1.3.3 and StreamTurn delivers SSE chunks incrementally.
- Schema version is 24.
- Release SHA256SUMS includes scorecard artifacts.
- v1.3.3 keeps SQL ORDER BY direction, unique Gemini tool-call IDs, a pinned Postgres migration lock, process-DEK sealing, and `proveit release-gate`.
- v1.3.3 binds the MCP OAuth callback to a SameSite=Lax state cookie, scopes Git tokens by host, and refuses unreviewed declared add-on pins.
- v1.3.3 lets consented policy lessons activate, honors settled conflicts, and captures approved patterns as field predicates.
- v1.3.3 repairs standing-permission grants, quorum 202 pending, check-draft backtests, and pattern review rendering.

### v1.3.2

- v1.3.2 stops multi-turn workers from sending a bare action label such as `respond` or empty content to the customer: the turn loop treats a `respond` tool call or ReAct action as the user-visible reply, re-prompts with a bounded retry when the model emits only a label, and records paired `tool_call`/`tool_result` events for every completed tool observation, including resume.

### v1.3.1

- v1.3.1 publishes the patch scorecard for the tagged tool-call pairing fix and lets `workflow_dispatch` copy a missing versioned scorecard from `main` without moving the tag.

### v1.3.0

- v1.3.0 Wave 4 publishes a reproducible Prove It scorecard for every release from recorded results: versioned JSON, CSVs, a run manifest, and Markdown, with a release-blocking publication gate.
- Offline reproduction needs no paid model calls.
- A live sweep is manual and cost-capped.
- v1.3.0 Wave 2 adds cross-field generality, pack-declared pattern vocabularies, a blocking domain-pack guard, and chronological learning-curve replay against a frozen copy, scored through the Wave 1 sealed-holdout and baseline machinery.
- v1.3.0 Wave 3 adds retail business-value scoring (stockout dollars, overstock carrying cost, analyst hours, and cost per correct finding), local public-benchmark submission files for TSB-AD, M5-style forecasting, and tau-bench, and an adversarial domain-pack challenge.
- Submission tooling writes files for a person to upload and never auto-submits.
- v1.3.0 Wave 1 adds classical, SQL, and single-LLM baselines on every benchmark sweep, sealed per-domain holdouts with a fresh release test set, and a release-blocking false-discovery gate at FDR 5% or less.
- Confirmation reuses `learning.BinomialTail`, Benjamini-Hochberg FDR, holdout splits, and the hypothesis ledger.

### v1.2.0

- v1.2.0 Wave 5 adds authenticated finding submission, a pattern review UI, confirmed-pattern monitoring and expiry alerts, provider message normalization, and governance-mode control of human-approval deferrals.
- v1.2.0 Wave 4 adds a collaborative discovery swarm: shared findings with `execution_status`, a pre-flight Code Fixer, parallel specialists with bounded concurrency, iterative follow-up rounds, a Critic stall-detector and objective check, a durable hypothesis ledger, partitioned search, and cost-aware scheduling with a hard budget guard outside the agent loop.
- Confirmed swarm patterns appear on the pattern review page and enter decay monitoring.
- Confirmed patterns still pass FDR, holdout, and harm-tolerance checks.
- v1.2.0 Wave 1 fixes the lesson significance test with a log-space binomial tail, adds Benjamini-Hochberg multiple-comparison control, immutable discovery/validation/test holdout splits, bounded statistical harm tolerance, and matched-control pattern validation.
- CodeMode `stats.binomial` calls `learning.BinomialTail`.
- CodeMode `stats.sign_test` calls `learning.TwoSidedBinomial`.
- v1.2.0 Wave 2 adds dataset field comparison, paginated SQL reads with loud truncation, CodeMode statistics for larger datasets, and first-class dataset investigation runs.
- v1.2.0 Wave 3 scores numeric forecasts by closeness, ingests live outcomes into candidate lessons, enforces point-in-time backtest cutoffs, and applies relative numeric lesson adjustments.

### v1.1.0

- v1.1.0 Wave 1 rehydrates persisted domains on `Factory.Open` and on a second Postgres worker, and adds gas-capped Starlark `pipeline_links` transforms.
- v1.1.0 Wave 3 adds governed check backtesting, leave-one-out drift attribution, interactive MCP OAuth 2.1 with PKCE and RFC 9728 discovery, dynamic MCP resource listing/subscription/reading during Propose, private Git `extends` auth, and Fulcio/Rekor Sigstore verification.
- v1.1.0 Wave 4 adds the enterprise admin UI for identity, quorum, standing permissions, check drafts, memory hygiene, and OIDC SSO, plus a complete OpenAPI 3.1 route catalog and typed Go/TypeScript/Python SDKs.
- v1.1.0 Wave 2 adds multi-node scheduler leases, Postgres LISTEN/NOTIFY, versioned `db migrate|status|rollback`, context-threaded tenant scope, and blocking Windows CI.
- v1.1.0 Wave 2 adds scheduler leases, versioned migrations, and strict tenant context.
- v1.1.0 Wave 4 adds the enterprise admin UI and complete OpenAPI/SDK coverage.
- v1.1.0 Wave 3 adds check backtesting, leave-one-out drift attribution, interactive MCP OAuth 2.1, dynamic MCP resources, private Git extends auth, and Fulcio/Rekor verification.
- v1.1.0 Wave 1 rehydrates persisted domains across restarts and multi-node Postgres workers without disturbing live scheduler leases, and adds Starlark `pipeline_links` transforms.

### v1.0.1

- v1.0.1 Wave A hardens Postgres atomicity, Durable Stream redaction, KMS DEK caching, tenant isolation, retention/backup, and metrics auth.
- v1.0.1 Wave B hardens the engine: Starlark CodeMode, predicate overlap, swarm verification order, memory hygiene, and residual learning, compaction, review, and authorization fixes.
- v1.0.1 Wave C hardens source env expansion, provider schemas/streaming, supply-chain digests, restart rehydration, and egress.
- v1.0.1 Wave D hardens token scopes, OIDC, path confinement, rate limits, SDKs, and the operator UI.
- v1.0.1 Wave B hardens the engine around Starlark CodeMode, predicate overlap, swarm verification order, and memory hygiene.

### Feature summary

- v1.4.0 worst-of-N replication and hash-locked evaluators
- v1.4.0 done-criteria contracts
- v1.4.0 triage cascades and clarify-first intake that unattended runs never wait on
- v1.4.0 trust-ladder tool permissions and a fresh-context adversarial critic
- v1.4.0 wiki memory
- v1.4.0 HTML report templates
- v1.3.3 multi-field Propose that keeps per-field reasons and citations unless a lesson or verifier changes that field
- v1.3.3 context-scoped point-in-time cutoffs, rest-rate and Welch/Mann-Whitney discovery tests, and Starlark pre-exec allocation guards
- v1.3.2 multi-turn reply guarding so a bare `respond` label or empty content is never forwarded to the customer
- paired tool-call/tool-result event logging
- v1.3.1 patch scorecard publication
- v1.3.0 Wave 4 reproducible Prove It scorecard publication
- v1.3.0 Wave 2 cross-field generality, pack-declared pattern vocabularies, the domain-pack guard, and chronological learning-curve replay
- v1.3.0 Wave 3 retail business-value scoring, public benchmark submission files, and the adversarial domain-pack challenge
- v1.3.0 Wave 1 Prove It baselines, sealed holdouts, and a 5% FDR release gate
- v1.2.0 Wave 5 finding submission, pattern review, confirmed-pattern monitoring, provider message normalization with strict tool-call pairing, and governance-mode deferrals
- v1.2.0 Wave 4 collaborative discovery swarm (shared findings, pre-flight Code Fixer, parallel specialists, iterative rounds, Critic stall-detector, hypothesis ledger, partitioned search, and a hard budget guard)
- v1.2.0 Wave 1 statistically sound discovery (stable binomial p-values shared with CodeMode stats, FDR control, holdout splits, bounded harm tolerance, matched controls)
- v1.2.0 Wave 2 dataset comparison, paginated SQL reads, CodeMode statistics, and dataset investigation runs
- v1.2.0 Wave 3 numeric forecast scoring, live outcome learning, point-in-time backtests, and relative numeric lesson adjustments
- v1.1.0 Wave 1 domain rehydration and Starlark `pipeline_links` transforms
- v1.1.0 Wave 3 on top of v1.1.0 Wave 4 enterprise admin UI and full OpenAPI/SDKs, v1.1.0 Wave 2 multi-node leases, LISTEN/NOTIFY, versioned migrations, and strict tenant scope, v1.0.1 GA Hardening Waves A, B, C, and D, and v1.0.0 Waves A, B, and C in `README.md` and `AGENTS.md`, including strict domain-compiled `json_schema` outputs, SSE token streaming, role prompts, provider fallback chains, the USD pricing catalog, the cold skeptical verifier, Starlark CodeMode, MCP resources/prompts/OAuth 2.1, signed outbound HTTP targets, schema v22 wiki, trust-ladder, triage, replication, and done-criteria tables, schema v17 business-value and submission tables, schema v16 Prove It runs, sealed-holdout access logs, and release freezes, envelope encryption, retention archival, online `db backup`, optional tenant isolation, structured slog, Prometheus `/metrics`, OpenTelemetry traces, deep `/readyz`, OpenAPI 3.1, typed Go/TypeScript/Python SDKs, and Ed25519/cosign supply-chain checks
- v0.13.0 review operations, identity, Durable Streams, deferred tools, and the operator workbench
- v0.12.0 sources, predicates, provenance, drift, MineGaps, split-half replay, and memory hygiene
- v0.11.0 swarm coordination and harness primitives
