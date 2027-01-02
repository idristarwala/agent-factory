# CLI reference

Run `agent-factory --help` for the full list. A command that takes flags prints them with `agent-factory <command> --help`.

## Run

| Command | Purpose |
| --- | --- |
| `quickstart [--serve] [--addr HOST:PORT]` | Run the keyless demo, and optionally serve its data |
| `serve [--addr HOST:PORT] [--no-workers] [--targets-config FILE] [--http-target NAME=URL]` | Serve the HTTP API and web UI. Default address: `127.0.0.1:8765`. `serve` refuses to start if the binary still has the placeholder UI; run `make build` or use a release binary |
| `worker [--concurrency N]` | Run workers without the HTTP API |
| `queue list\|dlq\|retry` | Inspect the work queue and recover failed jobs |
| `status` | Show case counts |
| `version` | Show the version and commit |

## From a goal to agents

| Command | Purpose |
| --- | --- |
| `build --goal TEXT --cases FILE [--rule TEXT] [--reply Q=A] [--max-agents N] [--rounds N] [--min-skill N] [--time-field F] [--split-by F] [--spending-limit USD \| --unlimited] [--max-tokens N] [--team-limits LIST] [--ask-me]` / `build --goal TEXT --mode investigation --datasets FILE` | Let the steward design, test, and correct the agents a goal needs, from past cases with known answers. `build --resume BUILD_ID --spending-limit USD` continues a stopped build. The new limit must be higher than what the build already spent, and that spend counts toward it. A practice round where most cases got no answer is tried again. For numeric goals, `--min-skill` is the margin over repeating today's value (default 0.10). `--time-field` names the date of a case, so that the newest cases are held back. `--split-by` keeps all cases of one store, customer, or other entity on one side. `--spending-limit` is the USD cap for the build and the new domain. Omitted uses `AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD`, or $25. `--unlimited` means no spending limit; the token limit still applies. `--max-tokens` is the token cap for the build. Omitted uses `AGENT_FACTORY_DEFAULT_BUILD_TOKENS`, or 3,000,000, scaled up when the spending limit is above the factory default. The spending limit remains the hard stop on money. `--team-limits` sets limits for the team, such as `agents=6,turns=10,tokens=300000`; [the configuration page](configuration.md#goal-builds) lists the names. `--ask-me` lets a person settle past answers that look wrong |
| `run --domain ID --cases FILE` | Answer new cases and print one JSON result per line |
| `feedback --case ID --answer TEXT --words TEXT` | Correct a result and say why. The reason can become a rule |
| `rules --domain ID [--add TEXT] [--learn] [--approve ID] [--pause ID] [--choose ID]` | List the rules with their source and score, or change them |
| `spending --domain ID [--limit USD \| --unlimited]` | Show what a domain has spent, or change its limit. `--unlimited` means no limit |
| `improve --domain ID` | Let the steward change the agents from settled answers |

## Domains

| Command | Purpose |
| --- | --- |
| `load-domain DIR` | Validate and load a domain folder |
| `domain resolve DIR [--json]` | Show the merged result of a domain that uses `extends` |
| `domain test DIR [--json] [--min-exact-match N] [--min-check-pass N] [--require-eval]` | Validate a domain and score its labeled cases in a temporary database |
| `domain waits ID` | List what can wait for a person in a loaded domain, and how to avoid it |
| `eval --domain ID --cases FILE [--live]` | Score a domain on past cases with known answers |
| `disable-specialists --domain ID` | Run a domain as one agent so a team and a single agent can be compared |
| `set-mode --domain ID --mode live\|practice` | Switch between live and practice mode |
| `shadow-summary` | Compare practice-mode results with real outcomes |
| `outcome-loop [--domain ID]` | Score realized outcomes and update finding-type trust, caps, and rollbacks |
| `triage --domain ID --items FILE` | Run the domain's triage stages over a list of items |

## Cases and decisions

| Command | Purpose |
| --- | --- |
| `explain ID` | Explain a stored record |
| `decide` | Decide a proposal, optionally with `--field-decisions JSON` |
| `intake-confirm --id ID [--restatement TEXT]` | Confirm the restated goal of a new case |
| `answer-question ID [--choice N] [--actor ID]` | Answer a clarifying question about feedback |
| `issue-token [--actor ID]` | Issue or rotate an API token |

## Lessons and checks

| Command | Purpose |
| --- | --- |
| `lessons` | List lessons |
| `reassess-lessons --domain ID` | Test stored lessons again |
| `diagnose --domain ID --window 24h` | Group repeated failures into gaps |
| `drift --domain ID [--attribution]` | Show whether live lessons and permissions are causing harm |
| `backtest-check --draft ID` | Test a drafted check against past decisions |
| `replication [--id ID]` | List repeat-run results |
| `evaluator-lock [--id ID]` | List locked scoring files |

## Patterns and forecasts

| Command | Purpose |
| --- | --- |
| `investigate --domain ID --question TEXT --records FILE` | Look for patterns across a dataset |
| `investigation --id ID [--results]` | Show an investigation's status or results |
| `investigation-cancel --id ID` | Cancel an investigation |
| `pattern score-anomalies\|detect-changepoints\|score-subsequences\|localize-rca\|causal-graph\|causal-effect\|vus\|eval --input FILE` | Run one analysis tool |
| `forecast --tool NAME --input FILE` | Run one forecasting tool |
| `stats binomial\|proportion\|adjust` | Compute p-values and corrections |

## Specialist teams

| Command | Purpose |
| --- | --- |
| `baseline-gate` | Compare a specialist team with a single agent |
| `promote-specialists` | Turn on a team after it passes, or by owner override |

## Add-ons and connections

| Command | Purpose |
| --- | --- |
| `addon install --path DIR [--global]` | Install an add-on |
| `addon list` / `addon inspect --name NAME [--version VERSION]` | List or inspect add-ons |
| `addon review --name NAME --version VERSION` | Mark an add-on as reviewed, which pinning requires |
| `addon pin --domain ID --name NAME --version VERSION` | Pin a reviewed add-on to a domain |
| `addon remove --name NAME --version VERSION [--domain ID]` | Remove an add-on |
| `mcp oauth --domain ID [--server NAME] [--redirect URL] [--timeout 5m]` | Sign in to an MCP server. Waits for the browser on a loopback URL |
| `mcp tools --domain ID` or `--target NAME` | Compare the tools of MCP servers, or of an MCP action target, with the approved ones |
| `mcp approve --domain ID --server NAME --digest SHA256` or `--target NAME --digest SHA256` | Approve changed tools. Use the digest that `mcp tools` printed |
| `mcp undo --domain ID --server NAME --tool NAME [--reason TEXT]` | Take back an agent's approval of a changed tool. The earlier version is the approved one again |

## Database

| Command | Purpose |
| --- | --- |
| `db migrate` / `db status` / `db rollback [--to VERSION]` | Apply, list, or revert schema migrations |
| `db backup [--out FILE]` | Back up the database while it is in use |
| `db retain` | Archive expired rows |
| `db rotate-keys` | Encrypt stored secrets with the current key |

## Reports and evaluation

| Command | Purpose |
| --- | --- |
| `report finding\|scorecard\|run [--input FILE] [--id ID] [--version VERSION] [--out FILE]` | Render an HTML report |
| `evaluate [--live]` | Run the built-in evaluation of the learning loop |
| `proveit catalog\|discover\|fdr-gate\|holdouts\|release-gate\|scorecard` | Run the release evaluation steps |
| `generality [--root DIR]` | Score domain packs from different fields |
| `learning-curve [--dataset NAME] [--scenario NAME] [--months N]` | Compare a learning copy with a frozen one over time |
| `business-value --input FILE` | Estimate retail value from predictions |
| `benchmark-submit --input FILE` | Write local files for a public benchmark, inside `AGENT_FACTORY_ALLOWED_ROOT` or the current directory |
| `challenge-intake --path DIR` | Validate a submitted domain pack |
