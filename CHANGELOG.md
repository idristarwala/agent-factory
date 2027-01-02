# Changelog

## Unreleased

### Discovery

- Discovery runs enforce `max_cost_usd` and `max_tokens` by reserving each model call's worst-case cost and tokens before the call. Timeouts keep that hold. Swarm accounting charges actual provider spend. Two turns with no new supported findings stop the loop and keep partial results. Cross-run memory stores code-verified findings, quirks, and failed hypotheses separately from LLM synthesis, scoped by tenant and domain. Confirmed memory keeps the measure. Only a real rejection is stored as failed; an inconclusive check is not. Hypothesis traces record cost, tokens, latency, queries, and the verification verdict. Providers accept `temperature` and `seed` for reproducible discovery and benchmark runs. See #868.
- Investigation holdout is chronological when records have timestamps. Without timestamps, rows are held out inside each entity so a finding about that entity can still be checked. The interleaved row split is gone. See #867.
- Discovery verification no longer lets a level shift or a tiny slice skip the effect-size floor, and the critic no longer drops a mechanism just because it is missing from `PatternVocab`. Each kept finding is checked against holiday, promo, and seasonal confounders, unit-of-measure mismatches, duplicates, missingness, out-of-sample stability, a placebo shuffle, and whether the query tests the stated claim. Holdout replication requires significance, effect size, and direction for a slice, and a significant change-point or a holdout that stays at the new level for a level shift or a past event. Support of two rows is not enough. A rejected finding keeps its reason. Existing FDR gates still apply. This also covers the self-verification work in #672. See #867.
- Investigations load typed named tables through `internal/source`. Column types are inferred, mixed columns fall back to `TEXT` with a warning, SQL can join those tables, and the old silent 20,000-row cap is replaced by explicit row, byte, and time limits. Each table records its timestamp column and entity keys when they can be identified. Single-table `records` queries still work. `ReadOnlySQL` ignores comment markers, semicolons, and keywords inside string literals. Discovery SQL runs with `QueryContext`, a per-query timeout, and explicit row guardrails. Read-only checks use SQLite or PostgreSQL quoting from the opened connection, catalogs refuse attached databases, codes that do not round-trip stay text, trailing-zero prices stay numeric, and each investigation reuses its own catalog. Holdout checks and lesson replication close catalogs they open, and the catalog cache keys on the record slice rather than a JSON hash of every row. Investigations can load `sources` or confined `paths` larger than the 2 MiB request body. See #860.

### Security

- Discovery prompts mask personal data and fence untrusted dataset text before any model call. Personal-data helpers detect emails, phones, SSNs, payment cards, customer names, street addresses, and loyalty IDs without changing secret-only `Text` and `Value`. Business measures such as `mobile_sessions` stay visible. Stored investigation runs, discovery events, and retention archives mask the same personal data and keep large integers exact. Injected instructions in dataset text cannot grant tools or change budgets. CodeMode accounts runtime-sized Starlark allocation against `MemoryMB`, charges full copies for `+`, and keeps list `+=` in place. SQL timeout and string-literal lexing stay with #860. See #871.

### Steward

- A stopped `agent-factory build` can continue with `build --resume BUILD_ID --spending-limit USD`. Finished rounds, the best design so far, the held-out split, and prior spend are kept. The new limit must be higher than what the build already spent, and that spend counts toward it. A practice round where most cases got no answer is tried again on resume. A scored round is kept if the build stops while it studies the mistakes. The build lease is an owner token and an expiry that the running build renews. See #840.

### Evaluation

- Scorecard verification detects edits. It rebuilds every value from the recorded results, compares `scorecard.json` and the contents of each CSV with them, and fails when a CSV has no checksum. See #997.
- Scorecards, release gates, and labeled evaluations no longer report three replications of a single run. Replication is shown only when repeated runs are recorded. See #930.
- An evaluator check without a lock, a release holdout without a configuration hash, and a discovery candidate without a tested p-value now fail instead of passing by default. See #946.
- Modeled analyst savings count only alerts that a correct finding resolves. Taking no action saves nothing. Earlier business-value results overstate `no_action`. `AgentVisibleCopy` removes ground truth at any depth. See #949.
- `evaluate --live` no longer shows the model the right answer, and its Agent Factory side runs through the engine with the lessons active. Live comparison results from earlier versions are invalid. The planted `too_wide` lesson is judged on evidence like the others. SIFT ranks by score when there is no judge, stops at its budget, and refuses writes through linked folders. See #927.
- Skill ablation runs really leave out `SKILL.md`, thresholds given to `domain test` win over the pack's own, and `--json` or `--require-eval` may stand before the directory. See #911.
- The Heizen exception adapter downloads the public zip, checks the recorded sha256, and writes a date-split sample. Agent files hide the scoring labels. Planted repeats use shuffled ids and a paraphrase that also appears on original rows. The offline check reports the two planted supplier patterns against a frequency baseline, planted duplicate reports, and severity and resolution-kind majority baselines. CI uses the committed sample and makes no network or paid calls. See #832.
- The DataCo late-delivery adapter drops customer personal columns, splits by order date, and keeps canceled shipments out of the on-time class. Detection, order-item dedup, and slice attribution score predictions keyed by id. Majority and per-mode baselines are learned on train. Severity, owner role, and resolution kind are derived by documented rules. CI uses the committed sample. See #833.
- Store-inventory exceptions are derived by versioned rules for forecast divergence, low days of cover, and promo-adjusted overstock. Holiday, promotion, and weather days are distractors unless a rule fires. Detection, consecutive-day dedup, and root-cause attribution score predictions keyed by id. CI uses the committed CC0 sample. See #834.
- A seeded generator plants perpetual-inventory and shrink scenarios, including null controls and near misses. Train and held-out use different stores, SKUs, and quantities. Agent ids do not name the scenario. Scoring takes predictions keyed by id and reports detection, linked dedup, and root cause. Null controls stay under a 0.05 false-discovery limit. See #835.
- One offline command scores detection and dedup, attribution, and routing across the Heizen, DataCo, store-inventory, and perpetual-inventory slices, and writes a scorecard. Heizen severity and resolution kind are reported next to a text baseline fitted on train descriptions. The per-code majority is labeled `oracle_code_majority` because it uses the held-out code. CI runs the harness with no network or paid calls. See #836.

### Docs

- README, DESIGN, the domain notes, and the language-model indexes describe the exception-sensing domain and its offline eval. Dataset sources, licenses, and which labels are derived are listed with the eval. See #838.

### Domains

- `examples/exception-sensing` is a declarative exception-sensing domain. It uses the Heizen 24-type taxonomy (CC BY 4.0) and answers with detection, dedup, root cause, severity, owner role, and resolution kind. The same labeled cases run in autonomous, hybrid, and human-governed mode. See #831.
- Domains may declare `person_required`. In hybrid and human-governed mode a matching or unknown answer waits for a person, and that hold wins over a standing permission, including when the permission tries to decide the case. The check also uses the answer from before lessons. Autonomous mode keeps the ordinary review queue. See #831.

### CI

- Required checks `go`, `postgres`, `web`, `binary-quickstart`, and `agent-docs` now also run on GitHub `merge_group` events. Check names stay the same. The merge-queue rule is not enabled. See #935.
- Engine tests are packed into CI shards by recorded duration instead of a hash of the test name. A checked-in duration file and `scripts/engine_shard.go` assign every listed test to exactly one shard, including tests that have no recorded time yet. `internal/lessons`, `internal/api`, and `internal/store` run in their own jobs. The required `go` check still waits for every Go job and still enforces the same race, vet, gofmt, and coverage floors. See #762.

### UI

- `web/src/App.tsx` is a route shell. Shared state lives in hooks, and screens live in view components. Hashed UI bundles are no longer committed. Git keeps `internal/webui/dist/placeholder.html` so `go build` and `go install` work without Node, and a UI build does not overwrite that file. `make build`, CI, and the release workflow compile `web/` before `go build`, and CI checks that release binaries serve the UI built from current source. See #764.

### Forecasting

- Online change-point detection (`method="bocpd"`) now reports changes. It compared a probability that always equals the hazard with the threshold, so `detect_regime_shifts` returned no regimes. It now works in any unit of measure, returns a score for each change, ignores single spikes, allows for correlated neighbors, and no longer loses track of quiet series longer than 256 points. Later points never change an earlier result. Forecasting tools refuse NaN and infinite values. Earlier `bocpd` regime results are empty by construction and do not measure the detector. See #904.

### Docs

- Frozen-list issues, labeled `frozen-list-2027-01-01`, carry `available` until an agent claims them. Builders pick the highest-priority available issue from the Severity line, treat a missing Severity as Medium, skip issues whose `Depends on` issues are still open, re-check labels and comments, replace `available` with their agent label, and post the claim before writing code. An agent label means that agent owns the issue. Every pull request still needs review from a different agent, with no self-approval. GitHub merge queues are not available for this personal-account repository, so direct merging continues. See #1021.
- Go files are named after the topic they implement. Wave and version labels such as `wave17.go` and `v090.go` are gone, and `scripts/check_agent_docs.py` refuses those names. CI also enforces per-package coverage floors in `tools/coverage_package_floors.txt`. See #763.
- Claude reviews Grok's pull requests, and Grok reviews Claude's. Antigravity no longer reviews. Copilot reviews do not count. Ask for review with `Ready for review: <full sha>`. The unused `gemini-review` label is no longer required. See #796.

### Store

- Scheduler lease heartbeats, renewals, and releases now require the matching fencing token. A stale holder cannot extend or delete a newer lease. The retention loop uses a fencing token that is unique per process start. See #906.
- PostgreSQL `ClaimWork` now emits `LIMIT 1 FOR UPDATE SKIP LOCKED`. Completing, failing, dead-lettering, and renewing a work lease update `work_queue` only when the fencing token still matches, so a stale worker cannot overwrite a job another worker has claimed. See #926.
- Schema version 26 adds the append-only `outcome_audit` hash chain used by outcome-grounded autonomy. SQLite and PostgreSQL both migrate it up and down. See #673.
- Lesson withdrawal and pause look up affected proposals and actions in the indexed `lesson_usage` table. Schema version 25 backfills that table from existing records. Saving a proposal or action updates the record and its usage rows in one transaction. Tenant filters are bound with typed helpers, including the default empty tenant, and store tests cover every migration up and down on SQLite and PostgreSQL. The Go coverage floor is 60%. See #761.

### Engine

- TokenBroker leases now carry tenant and domain, so an OAuth MCP server resolves that tenant's access token or connector secret. The process-wide connector env token is only for the default tenant. An expired stored token is refreshed or rejected. See #905.
- Observe, check, decide, and execute now live in `internal/observe`, `internal/decide`, and `internal/actions`. Admit, intake, triage, case images, and evidence retention moved with observe. Review queues, pins, proposal sets, and done criteria moved with decide. Preview, authorization, settle, delivery readback, and undo moved with execute. The engine still loads domains, stores records, and supplies hosts. Each tenant copy builds these services from the calling factory. Behavior is unchanged: lesson changes still go through `ruleMu`, money is still compared with `Domain.LimitUSD()`, and recovery still marks an unproven sent action `Unknown` and never resends. The pack guard scans the new packages. See #762.
- Feedback, the lesson lifecycle, replay, drift, gaps, check backtests, replication, outcomes, outcome autonomy, and rule learning now live in `internal/lessons`. The engine still runs cases, stores records, and supplies the host. Each tenant copy builds its own lessons service, and those copies share the learn lock, drift cache, and replication holdout. Behavior is unchanged: lesson changes still go through `ruleMu`, money is still compared with `Domain.LimitUSD()`, and recovery still marks an unproven sent action `Unknown` and never resends. Tests that only need the moved learning logic moved with the code, and CI records a coverage floor for the new package. The pack guard scans `internal/lessons`. See #762.
- Propose, the tool loop, deferred tools, specialists, the case board, and verifiers now live in `internal/runtime` with case advance and work leases. The engine still observes, checks, stores records, and supplies tool implementations. Tests that only need the moved runtime logic moved with the code, and the runtime coverage floor stays just below the measured statement coverage. Runtime work tests now check dead-lettering, lease recovery, a saved `Unknown` action, and a fence that goes stale during Propose. Each tenant copy builds its own runtime runner, and those copies share token sinks, board subscribers, and escalation state. Behavior is unchanged: recovery still marks an unproven sent action `Unknown` and never resends, lesson changes still go through `ruleMu`, and money is still compared with `Domain.LimitUSD()`. See #762.
- Case advance, work leases, recover, context compaction, loop healing, customer-reply checks, truncation and citation retry helpers, escalation detection, failure dossiers, and deferred-pause types now live in `internal/runtime`. The engine still observes, proposes, checks, and stores records. Recovery still marks an unproven sent action `Unknown` and never resends. Tests that only need runtime logic moved with the code, and CI records a coverage floor for the new package. The pack guard scans `internal/runtime`. Unused governance wrappers `TrustLadderActive`, `DeclaredToolTier`, `ActionLooksDestructive`, `ToolLooksDestructive`, `anySlice`, and the engine `ruleStatements` helper are gone. See #762.
- Trust ladder, arbiter, approvals, rules, critic reviews, quorum, and standing permissions now live in `internal/governance`. The engine still runs cases, scores rules in throwaway factories, and supplies the host. Behavior is unchanged: the arbiter still calls a model, lesson changes still go through `ruleMu`, and money is still compared with `Domain.LimitUSD()`. Tests that only need governance logic moved with the code, and CI records a coverage floor for the new package. The pack guard scans `internal/governance`. See #762.
- Steward builds, improvements, the build budget, unseen practice cases, and past-answer checks now live in `internal/steward`. The engine still scores designs in throwaway factories and adopts the result. Lesson changes still go through `ruleMu`, and money is still compared with `Domain.LimitUSD()`. Tests that only need steward logic moved with the code, and CI records a coverage floor for the new package. The pack guard scans `internal/steward`. See #762.
- Discovery detectors, profiling, SQL and Starlark checks, and the bounded hypothesis loop now live in `internal/discovery`. The engine still stores investigations, runs the swarm, and supplies the model and tool host. Behavior is unchanged. See #762.
- Prove It scorecard build, verification, and publication checks moved from `internal/engine` to `internal/scorecard`. CLI, API, and published artifacts are unchanged. See #762.
- Domains can enable `outcome_autonomy`. The setting stays opt-in. Realized outcomes score forecasts, findings, and actions; trust and action scope move per finding type from documented thresholds; drift demotes; calibration and model choice apply to later forecasts, a type below the verification floor is held to canary caps, and a change that worsens holdout error is discarded. Actions start as canaries under configurable blast-radius and cost caps; a scored action releases its slot, and cost and the loop budget count inside `cost_window_hours`. The scheduler records action metrics after `measure_after_hours`. Calibration scales only the scored forecast field, using the raw forecast. Degrading actions roll back automatically only in their own domain and only when `higher_is_better` is known. A hash-chained audit trail links each step, and PostgreSQL serializes concurrent appends. Autonomous mode needs no person. Hybrid and human-governed modes still score, cap, and roll back, and wait for a person only to promote trust. See #673.
- An owner can choose to have no spending limit, for a build or for an existing domain: `build --unlimited`, `spending --unlimited`, `unlimited_spending` in the API and in a domain file, and a switch in the app. It is off by default, costs are still counted and shown, and a limit can be set again at any time. `spending` shows what a domain has spent and changes its limit. See #756.
- Forecast tool `auto` no longer defaults to Holt-Winters. `forecast_series` and `select_forecast_model` backtest the available go-fallback models on the series' own recent history and keep the lowest rolling-origin error. Scores use the same forecasts the tool returns, including negative values when `non_negative` is false. Short series that cannot support two training folds repeat the last value. `select_forecast_model` keeps that last-value choice for a non-intermittent series. The optional statsforecast sidecar uses the same two-fold rolling-origin rule. When inventory is present, `forecast_series`, `select_forecast_model`, and `backtest_forecast` impute each training fold from that fold's own sales and stock. Sold-out holdout weeks are left out of the score. That includes Croston, SBA, and TSB. Full-history imputation is used only for the final forecast. `select_forecast_model` scores those intermittent models on the same rolling backtest and leaves out a model with no usable fold. A short intermittent series still gets one fold, and if none can be scored the tool uses a demand-rate forecast. If it picks Croston, SBA, or TSB, the returned forecast is that intermittent model. The result names the chosen model, the scores, and why it was chosen. See #788.
- In `autonomous` domains agents approve and undo rules themselves, whatever a rule is about. An agent that did not write the rule approves or refuses it, chooses between rules that contradict each other, and records its reason. A rule that makes results worse is switched off, whoever added it. A person can approve or pause any rule, and agents leave that decision alone. Domains where a person decides work as before. See #751.
- Pattern discovery reports now tag every finding as `model_plan`, `pack_detector`, or `tool_scan` and score those sources separately. A model plan keeps that credit only when it already named the same rows and the same mechanism, or the same non-empty change over time. A different name with no change kind stays `pack_detector`, and the field's own check still replaces a query that used a generic name. Same-row checks use record positions, because ids can repeat across tables. Discovery SQL reads every table and stores missing cells as SQL NULL. A column whose name is a SQLite keyword is also available under a safe alias, such as `sql_table` for `table`, and the query is run as written. An alias projection still keeps the original column name on the finding slice. Column lookup ignores case, a row that spells one column two ways is refused, and each SQL finding keeps the schema of the rows it ran on for holdout and replication. Discovery Starlark may be longer than the ordinary 8,192-byte CodeMode cap. Each turn records the plan, its error, and its finding count. See #760.
- The owner can set a goal build's token cap beside the spending limit. `agent-factory build --max-tokens N`, `max_tokens` on `POST /api/swarms/builds`, and the web build form take a whole number greater than zero. Builds that omit it use `AGENT_FACTORY_DEFAULT_BUILD_TOKENS`, or 3,000,000 when that is unset, scaled up when the spending limit is above the factory default so a larger budget can still be spent on design. Zero and invalid values are refused. The spending limit stays the hard stop on money. The build reports when the token limit stopped it. See #787.
- For numeric and forecast goals, "goal met" now requires beating the naive "same as today" baseline. Repeating today's value often already scores about 96% closeness, so 80% closeness was not enough. Each held-back case with a prior value is also scored by repeating that value. Goal met needs the design's error to be at least 10% lower than that baseline, unless `--min-skill` or `min_skill` sets another margin. Cases with no prior value are left out. Build results, the CLI, the API, and the web UI show the design score, the baseline score, and the skill. See #772.
- A steward build estimates the final held-back test from the measured cost of a past case, with a safety margin, and skips or shrinks that test when the remaining budget cannot cover it. If a build stops after a design has been scored, that design is kept and marked as not finally tested. See #771.
- Agents can search the web with Gemini when a domain sets `web_search: { enabled: true }`. Each claim carries the id of its page, answers cite these ids, and the proposal lists the pages in `web_sources`. A page that was not found while working on the same case is refused. Search fees count toward the spending limit. The factory does not learn from a case that searched the web. See #748.
- The steward can give web search to the agents it builds when the worker model is Gemini. Past cases are tried without it, and the result says so. An owner who switches it off keeps it off through later improvements. Each search sets aside part of the domain budget while it runs. See #782.
- Forecasting tools accept stock levels recorded at each end of a period. Eight weekly flows with nine levels now run, each week paired with its opening stock, and `impute_stockouts` and `backtest_forecast` use the same alignment. `backtest_forecast` fills stockouts only inside each training fold and scores the observed holdout. To forecast those nine levels, pass them as the series and omit inventory. Other length mismatches still fail, and the error says which shapes are accepted. See #789.
- The default OpenAI model is `gpt-6-luna`, because OpenAI shuts down `gpt-4o-mini` on January 14, 2027. Requests to OpenAI's reasoning models use `max_completion_tokens`. Prices and token limits also recognize ids such as `openrouter/anthropic/claude-haiku-5.5`. See #755.
- OpenAI models from GPT-5.4 on can reason while they use tools. These calls go to OpenAI's Responses API with the configured reasoning effort, and the model's encrypted reasoning returns with the tool results. `gpt-6-astra` and `gpt-6.1-sol` can use tools too. See #799.
- Web search works with Claude, OpenAI from GPT-5 on, Grok, and every model on OpenRouter, besides Gemini. Each uses its provider's own search, with the same citations, budget and ban on learning. See #802.
- The reasoning effort setting now reaches Claude and Gemini, at the nearest level the model accepts. Claude 5 models and Gemini models that reason by default get a reply budget of 16,384 tokens instead of 8,192. See #805.
- Claude keeps its reasoning while it uses tools. The reasoning blocks go back with the tool results, and the API leaves out any that no longer fit after an earlier turn was shortened. See #807.
- Claude's prompts are cached, so the steps of an agent pay much less for the instructions, tools and history they repeat. Costs now follow each provider's prices for cached tokens, cache writes and long prompts. See #808.
- Opening a SQLite database while another process writes to it no longer fails with "database is locked". See #816.
- Agents that use tools get the strict answer format as well, with OpenAI, Claude and Gemini from version 3 on. A malformed final answer no longer costs an extra call there. See #811.
- Grok 4.3 and later keep their reasoning while they use tools, and get the strict answer format too. The reasoning effort setting is sent at the nearest level the model accepts. See #815.
- A streamed reply from Claude or Gemini that hit its length limit is now recognized as cut off. See #819.

### Security

- Challenge packs are scored in a throwaway factory from a copy of the checked files, and cannot declare MCP servers or action targets. Submission and learning-curve directories must stay inside the allowed root. See #966.
- Challenge packs that contain symlinks or exceed the size limit while being read are refused. See #985.
- The prompt injection guard no longer believes a judge that answered after its time limit when the machine's timer runs late. It fails closed. See #785.

## 1.9.0 - 2026-12-31

### Docs

- Any building agent may merge after Antigravity's ready-to-merge review, and each agent labels the issues and pull requests it claims. See #773.

### Security

- Autonomous destructive actions no longer default to allow. Unset `destructive_policy` is `deny`. `arbitrate` calls the configured arbiter model and fails closed on error, timeout, budget exhaustion, unparseable output, or missing arbiter config. Each verdict is recorded with model id, reason, and cost. `offline_verdict` is ignored on live factories. Unknown or offline `arbiter.provider` values, fallback-chain hops, and evidence-load failures reject the action. See #758.
- Stdio MCP servers no longer inherit the factory process environment. Children receive an OS allowlist plus declared `mcp[].env` values, including `${secret:NAME}` references. `inherit_env: true` is an explicit opt-in that logs a warning. HTTP-loaded domains cannot set loader, search-path, or interpreter-startup names in `mcp[].env`. See #759.

### Engine

- The owner can set a goal build's spending limit. `agent-factory build --spending-limit USD`, `spending_limit` on `POST /api/swarms/builds`, and the web build form take a positive USD amount. Builds that omit it use `AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD`, or $25 when that is unset. Zero and negative values are refused. The build record and the app show the limit. See #769.
- The agents correct past answers that the evidence contradicts. A separate check, which is not told which answer is the past one, has to rule the past answer out twice. Every correction keeps the original, the reason and who decided, and can be undone. The build also shows the score against the answers as given. New builds are `autonomous`; with `--ask-me` or `governance_mode` a person settles these answers instead. `agent-factory past-answers`, `/api/domains/{id}/past-answers`, and the SDKs. See #747.
- Practice runs in a steward build, and in lesson tests, start faster. Each one works in a database of its own, which is now a copy of an empty one instead of being created table by table. See #747.
- Gemini workers can call the forecasting tools. Native Gemini and OpenRouter Gemini models such as `google/gemini-3.8-flash` receive tool schemas rewritten into Gemini's accepted subset, including array `items`. Other providers keep the original schemas. See #770.

## 1.8.0 - 2026-12-31

### Security

- The first-start owner token stays bound to the same person across restarts, including when `AGENT_FACTORY_BOOTSTRAP_TOKEN` is set and a second owner exists. Restarts no longer fail with a unique constraint error. See #650.

### Engine

- `investigate` without a measure uses the numeric column the question names, and says so. When the question does not settle it, the run fails and lists the columns to choose from instead of reporting no pattern. The holdout check now reads the measure being tested. See #705.
- Spending uses the charge the provider reports when it reports one. Models missing from the price list used to be counted at $100 per million tokens, so a domain could stop after a few cents of real use. A call that reports no charge is still priced from its tokens (#713).
- Anthropic, Gemini and xAI use a current model when none is named: `claude-haiku-5-5`, `gemini-3.5-flash-lite` and `grok-4.3`. The providers no longer offer the previous defaults. The built-in price list covers current Claude, Gemini, GPT and Grok models, dated model names always get the price of the closest listed model, and a model without a known price is reported in the log. See #750.
- `agent-factory build --goal TEXT --cases FILE` lets the steward design, test, and correct the agents a goal needs. It keeps a team only when the team beats one agent on past cases the steward never saw. `run` answers new cases and `improve` lets the steward change the team from settled answers. Also on `/api/swarms/builds` and in the SDKs (#706, #707).
- Rules govern the swarm. Supply them with the goal, let a correction's reason become one, or let the factory discover them. Each shows its source and whether it helps or harms, measured on settled cases with and without it. `agent-factory rules` and `agent-factory feedback`, `/api/domains/{id}/rules`, and the SDKs (#708).
- The steward can give its agents forecasting tools from a fixed list. Numeric answers are compared by how close they are, an agent keeps its last turn for its report, and a design reply that was cut off is asked for again without reasoning. See #726.
- Agents in a team can wait for others and read their reports, and can ask each other questions on the case board (`after`, `swarm_policy.max_replies`). The steward studies the causes of its mistakes before each redesign and sizes its tests so that every try fits the budget. See #730.
- A team's token and time limits for one case grow with the length of the case, so later agents are not left out. The steward sees which agent a limit stopped. An agent whose reply is cut off before it reports is asked once more, and is marked failed if it still reports nothing. See #739.
- Agents the steward builds see the images in a case. A field that holds an image link or an inline image is attached to the case, in past cases and in new records. An image that cannot be opened does not stop the case, and the agents are told. See #741.
- The steward no longer sees every practice case. From 12 practice cases up, about a third stay hidden from it, and the design that does best on those is kept. The build record shows that score as `unseen`, and the reason says when held-back cases went much worse than practice. See #743.
- One spending limit covers a whole steward build: designs, practice and the final test. It used to apply to each of up to 16 parallel test runs on its own. A build that reaches it fails and says so, and a half-finished test never picks a design. The build record shows `cost_usd`. See #727.
- A steward build says when the goal is not met: when fewer than 80% of the held-back answers are right, or when always giving the most common answer would do as well. The build record shows `goal_met`. Blank values no longer turn a numeric answer into required text. A build or improvement is charged to its domain, and an improvement can spend what is left. The coordinator is told why an agent failed, and a plan sent as plain text is used. Only an owner may call the build and improve routes, and the route list now says so. See #728.
- The coordinator can add agents while a case is running, within the team's caps (#707).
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
- A discovery slice with no comparison rows must now show a change over time. Being present in every row used to pass. Slice tests also check whether extreme values are more common in the slice, so a short burst is not averaged away. A script that names findings without reading the data is tested as a claim. A name for a change over time must match what changed: a jump in level and a changed cycle are told apart. A pattern that a model splits into pieces is reported once, whole, and a pack's own check decides the name when a model gives the same event another one. See #661.
- Discovery confirms an event that started and ended before the holdout, such as a burst or a stockout, with a stricter test, and labels it `event_over`, also on the saved pattern, the patterns page and the report. The holdout check no longer passes a finding because the slice has eight rows or because an ordinary average falls on the right side: a difference must repeat with significance and enough size. See #661.
- CodeMode has a global `sum`, and `is None` in model-written scripts is accepted. See #661.
- Held-out lesson replay retries a failed or truncated answer, keeps finished cases, and can resume a stopped test. The assessment reports `missing_cases`; too many missing cases make the verdict `inconclusive`. See #643.
- Replay budget follows tokens actually used. A test that reaches the domain spending limit stops cleanly and keeps finished cases. See #644.
- Domain `replay.workers` sets replay parallelism. `POST /api/lessons/assess-estimate` reports expected cost before a test starts. Replay stops early once the paired result is statistically clear. Replication repeats reuse stored no-lesson baseline answers. Preview still lists every settled decision that would change. See #645.
- Activation checks consent, authority, and harm limits before any replication repeat starts. See #646.

### UI

- The UI opens on Home, with a menu of Home, Needs you, Agents, Rules and Advanced. Home shows what needs a person, how each goal did in its newest test, and a Practice only switch. Every specialist screen is under Advanced with a plain name, and role limits are unchanged. The review queue moved from `/` to `/proposals`. See #715.
- Needs you checks one answer at a time and shows what was looked up before the suggestion. A reason given with a correction becomes a suggested rule. See #715.
- `GET /api/proposals?status=pending` leaves out proposals whose case has ended or has a newer proposal, so a corrected answer does not return to the queue. See #715.
- Rules has its own plain screen. Each rule shows where it came from and whether it helps, and owners can add, approve, pause, or choose between rules that disagree. Rules that wait for a person also show under Needs you. The older lessons screen is under Advanced. See #724.
- Agents has its own plain screen. It lists who works on each goal, how the group did against one agent on the same test, and what each agent was told and did lately. A test on fewer than 30 requests is called an early sign. The older specialist screen is under Advanced. See #733.
- Owners can start a goal from Home, with past examples from a CSV or JSON file and rules they already know. The screen says that building spends money, and starts only after a second yes. A page follows each design and the final test, takes answers to the factory's questions, and says plainly when the result is weak or untested. Home shows builds in progress and the test from the build. See #736.
- Rules made at the same moment keep the order they were made in. On a coarse clock, such as Windows, the first of two rules that disagree could be the one left waiting. See #737.
- Approve and activate no longer assesses a lesson and accepts every affected case in one click. The owner sees each changed case before and after, accepts those cases deliberately, and nothing unseen is sent as consent. See #640.

### Evaluation

- The offline Phase 13 harness reports planted recall and FDR by discovery path. See #661.
- Added an optional Python MCP forecasting sidecar under `tools/forecast_mcp` and an offline Prove It forecasting-excellence section that invokes `agent-factory forecast`. Required CI stays hermetic and does not download model weights. Metrics that need Chronos, restricted M5/FreshRetailNet extracts, LightGBM, statsforecast, or a live OpenRouter sweep are reported as unverified when those dependencies are absent.

### CI

- Pull request checks run each test once. The `postgres` job runs only the tests that open PostgreSQL, and the store tests get their own database, so they no longer roll the schema back under the engine tests. Race builds keep their own build cache, and the offline false-discovery trials run in parallel with the same results. A new push cancels the checks of the previous push, and Dependabot updates rebase only on request. See #692.

## 1.7.2 - 2026-12-30

- A truncated model answer gets one compact recovery call after the token limit has been raised. An answer that is still incomplete is refused. (#635)
- Discovery retries an invalid script or SQL plan once, then falls back to the domain's detector. (#629)
- MCP circuit breakers ignore optional methods that a server does not implement. (#630)

## 1.7.1 - 2026-12-30

- An investigation whose searches all fail now ends as `failed`, not as "no pattern found". (#629)
- Scorecard verification accepts a squash-merged commit when the evaluated code and data are identical. Any other change still fails. (#621)
- Published [live benchmark results](benchmarks/results/v1.7.1.md) for 15 domains, including pattern discovery. (#627, #628)

## 1.7.0 - 2026-12-30

This release also contains the work planned as 1.5.0 and 1.6.0, which were not released separately. The database schema moves to v24.

### Security

- Every HTTP route is declared in a security table with its scopes, minimum authority, and rate limit. Unlisted `/api` routes return 403. (#543)
- Keyless signature verification uses `sigstore-go`. It requires `AGENT_FACTORY_TRUSTED_OIDC_ISSUER` and `AGENT_FACTORY_TRUSTED_SIGNER_SAN`. (#545)
- Connector credentials and OAuth tokens are encrypted, and are refused when no master key is set. (#545)
- Secrets are redacted from streams even when split across chunks. (#561)
- Tool results pass a prompt-injection guardrail, set with `tool_guardrail`. (#567)
- MCP subprocesses and add-ons receive short-lived credentials instead of long-lived ones. (#568)
- Added circuit breakers for providers and MCP servers, a shell command policy, and secret scanning before a package is installed. (#569)

### Engine

- Failed work can be escalated to a stronger model with a written diagnosis. (#565)
- Added prompt and skill optimization with protected evaluation files. (#571)
- The engine learns which request options each model refuses. (#560)
- Long tool output is trimmed, archived, and available again through `recall_observation`. Compression with a small model is optional. (#562, #563, #566)
- Requests to providers that support it carry a stable prompt cache key. (#564)
- Final answers are checked against the domain's JSON Schema after tool use, with one repair attempt. (#548)
- Crashed stdio MCP servers restart cleanly. (#592)
- Added the read-only tools `decompose_series`, `score_anomalies`, `slice_drilldown`, and `correlate_logs_traces`. (#601)
- Discovery agents write bounded scripts or SQL, and each finding is retested on held-out data. (#542)

### Storage and runtime

- Tables use tenant-scoped primary keys, so two tenants can use the same domain and actor ids. (#544)
- Added `agent-factory worker` and `agent-factory queue list|retry|dlq`. (#549)
- The trace export queue has a size limit, and `OTEL_EXPORTER_OTLP_HEADERS` is sent. (#549)

### UI, API, and evaluation

- The web UI is organized into four workspaces by role, with investigation, forecasting, and backtest views. (#546)
- OpenAPI schemas are generated from Go types, and the SDKs stream events as they arrive. (#547)
- Added the `incident-rca`, `inventory-anomaly`, and `forecast-regime` benchmark domains, with a locked grader. (#596 to #603)

## 1.4.0 - 2026-12-29

### Engine

- A domain can declare success checks that must pass before a job counts as done.
- Patterns, lessons, and findings must pass several fresh replications, judged by the worst run. (#517)
- Scoring rules and check files are locked when a run starts. A changed file fails the run with `evaluator_tampered`. (#518)
- Added triage that filters items with rules, then a cheap model, then a strong model, and audits a sample of discarded items. (#519)
- Added intake that restates the goal and asks up to five questions before attended work. Unattended API clients pass `intake: false`. (#520)
- Tools are `allowed`, `not_yet`, or `never`. Send, pay, and delete actions need approval outside autonomous mode. (#523)
- A critic with fresh context reviews costly or irreversible actions. (#521)
- Added wiki memory with cited pages. Answers that rely on flagged claims are marked unverified. (#522)

### Reports and release

- Findings, scorecards, and run reports can be rendered as HTML. (#524)
- `SHA256SUMS` lists plain file names, so a flat download verifies directly. For v1.3.3, see the [release notes](docs/release-notes/v1.4.0.md#v133-checksum-paths).
- Published [live benchmark results](benchmarks/results/v1.4.0.md) for 12 domains.

## 1.3.3 - 2026-12-29

### Correction

- The v1.3.0, v1.3.1, and v1.3.2 release scorecards are invalid. They did not run Agent Factory, and their fixture results used a fixed error value. From this version, scorecards are generated by running the `agent-factory` binary. (#528)
- Discovery no longer uses built-in benchmark detectors or reads benchmark labels. (#529)

### Security

- Scripts that request very large values are refused before they run. (#537)
- MCP OAuth callbacks are bound to the browser session, and discovered endpoints are validated. (#538)
- Private Git tokens are limited to `AGENT_FACTORY_GIT_AUTH_HOSTS`. (#538)
- Add-ons declared by a domain must be reviewed before use. (#538)
- Token scopes are enforced by default, and privileged changes need owner or policy authority. (#531, #532)
- Tenant isolation follows the request context. (#533)
- Keyless signature verification rejects substituted digests and requires a signed Rekor checkpoint. (#530)

### Fixed

- Fields keep their own reasons and citations when a lesson changes another field. (#534)
- Backtests running at the same time as live work no longer share a cutoff time. (#535)
- Corrected the statistics for discovery, SQL slice search, `sign_test`, and live-outcome lessons. (#536)
- Accepted policy lessons can activate, and settled lesson conflicts stay settled. (#539)
- Fixed SQL sort direction, Gemini tool-call ids, and the PostgreSQL migration lock. (#539)
- Fixed standing permissions, second approvals, check drafts, and pattern review in the web UI. (#540)
- SDK turn streaming delivers events as they arrive. (#540)
- Benchmarks run on Windows. (#541)

## 1.3.2

- Multi-turn replies never send a bare action label or empty text to the customer. The engine asks the model again a limited number of times.
- Every completed tool call records a matching result, including after a pause.

## 1.3.1

- Fixed tool-call pairing in provider message history.
- An existing tag can be published without moving it, using a scorecard committed later.

## 1.3.0

- Releases are compared with classical, SQL, and single-model baselines on sealed holdouts, and are blocked when false discoveries exceed 5%.
- Added the versioned release scorecard, with JSON, CSV files, and a manifest. The scorecards for 1.3.0 to 1.3.2 were later found invalid. See 1.3.3.
- Added cross-field generality scoring and learning-curve replay against a frozen copy.
- Added modeled retail business value, public benchmark files, and the domain-pack challenge.

## 1.2.0

- Added dataset investigations, the discovery swarm, finding submission, pattern review, and monitoring of confirmed patterns.
- Added false-discovery control, immutable holdout splits, bounded harm tolerance, and matched controls.
- Added numeric forecast scoring, live outcome learning, point-in-time backtests, and relative numeric lessons.
- Added paginated SQL reads that report truncation, and statistics for scripts.
- Added governance modes that control when agents wait for a person.

## 1.1.0

- Loaded domains are restored after a restart and on every PostgreSQL node.
- Added scripted transforms between linked domains.
- Added scheduler leases, versioned migrations with rollback, and strict tenant isolation.
- Added check backtesting and drift attribution.
- Added interactive MCP OAuth, dynamic MCP resources, private Git bases, and Sigstore verification.
- Added the admin UI, a complete OpenAPI document, and typed Go, TypeScript, and Python SDKs.

## 1.0.1

- Hardened PostgreSQL atomicity, tenant isolation, retention, backup, token scopes, OIDC, rate limits, path confinement, and outbound network rules.
- Moved scripts to Starlark and improved overlap detection between lessons.

## 1.0.0

- Added strict structured outputs, token streaming, provider fallback chains, a price list, and sandboxed scripts.
- Added MCP resources, prompts, and OAuth, signed outbound requests, and secret encryption with key rotation.
- Added structured logs, metrics, traces, readiness checks, OpenAPI, SDKs, and signed packages.

## 0.13.0

- Added review claiming, service targets, calibration, named tokens, single sign-on, and two-person approval.
- Added resumable event streams, paused tool calls, and the operator workbench.

## 0.12.0

- Added declarative evidence sources, a shared rule language for checks and lesson scopes, and source tracking for prompt content.
- Added drift monitoring with automatic pausing, gap mining, higher-fidelity replay, and governed memory.

## 0.11.0

- Added specialist teams with a shared case board, model escalation, and an optional verifier.
- Added on-demand capabilities, staged context compaction, and recovery from tool loops.

## 0.10.0

- Domains can extend a local folder or a pinned Git base.

## 0.9.0

- Added image evidence, linked domains with lineage, and versioned add-ons.
