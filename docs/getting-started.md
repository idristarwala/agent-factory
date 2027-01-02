# Getting started

This guide takes you from a fresh checkout to your own domain running on a live model.

## 1. Install

Download a binary from the [releases page](https://github.com/idristarwala/agent-factory/releases), or build from source with Go 1.26 or later and Node 22 or later:

```bash
git clone https://github.com/idristarwala/agent-factory
cd agent-factory
make build
./agent-factory version
```

`make build` compiles the web UI, embeds it, and builds one static binary. `go install github.com/idristarwala/agent-factory/cmd/agent-factory@latest` works without Node and embeds a placeholder page; `serve` then asks you to run `make build` or download a [release binary](https://github.com/idristarwala/agent-factory/releases).

## 2. Run the demo

```bash
./agent-factory quickstart
```

The demo loads the product-grouping example and runs the whole loop with the offline provider:

1. The agent groups a set of listings.
2. A reviewer says that different widths are different products.
3. The rule is tested on held-out cases and activated.
4. A later case is answered as `split`.

In the JSON output, `first_answer` is `grouped` and `later_answer` is `split`. `mode` is `scripted_demo` for the offline provider and `live` when a model provider is configured.

Run `./agent-factory quickstart --serve` to open the same data in the web UI.

## 3. Connect a model

Set one provider key. For example:

```bash
export OPENAI_API_KEY=...
export OPENAI_MODEL=gpt-6-luna
```

You can use a different model for each role, or a gateway such as OpenRouter. See [Configuration](configuration.md#model-providers).

## 4. Give it a goal

Save some past cases with the answer a person gave, as CSV, JSON, or JSONL. Then state the goal:

```bash
./agent-factory build --goal "Route each supplier contract to the right decision" --cases past.csv --spending-limit 25
./agent-factory run --domain supplier-contract-routing --cases new.jsonl
```

The steward writes the instructions, tests them on cases it held back, and corrects its mistakes. When the cases have dates, it holds back the newest ones; name the field with `--time-field` if it is not found. Use `--split-by store` to test on stores it has never seen. For a numeric goal, the result also says how close the design came, how close repeating today's value would have been, and the skill over that baseline. It creates a team of agents, decides who works after whom, and lets them read each other's reports and ask each other questions. It keeps the team only when the team beats one agent on those cases. The build prints the domain id to use with `run`. `--spending-limit` sets how many USD the build and the new domain may spend. Leave it off to use `AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD`, or $25 when that is unset. `--max-tokens` sets how many tokens the build may use. Leave it off to use `AGENT_FACTORY_DEFAULT_BUILD_TOKENS`, or 3,000,000 when that is unset; a spending limit above the factory default scales that token cap up so the larger budget can still be spent on design. Zero and invalid values are refused. The spending limit remains the hard stop on money. The build says whether the spending limit or the token limit stopped it. A field that holds an image link (`https://`, ending in `.jpg`, `.jpeg`, `.png`, `.webp`, or `.gif`) or an inline image is shown to every agent as a picture, so use a model that can read images. If the data leaves something open, the steward asks, and you answer with `--reply "question=answer"`.

Past answers can be wrong too. When the evidence of a case contradicts its past answer, the agents correct it, and you can review or undo each correction:

```bash
./agent-factory past-answers --domain supplier-contract-routing
./agent-factory past-answers --domain supplier-contract-routing --restore past-12
```

Add `--ask-me` to `build` to settle these yourself. Until you do, those cases are left out of the examples. On the cases that were held back for the final test, the past answer always counts as given, and one that looks wrong is only listed for you to settle.

`spending` shows what a domain has spent and changes its limit:

```bash
./agent-factory spending --domain supplier-contract-routing
./agent-factory spending --domain supplier-contract-routing --limit 100
./agent-factory spending --domain supplier-contract-routing --unlimited
```

With `--unlimited`, on `spending` or on `build`, nothing stops the domain from spending. Its costs are still counted and shown, and you can set a limit again at any time.

When a result is wrong, correct it and say why:

```bash
./agent-factory feedback --case CASE_ID --answer finance_review --words "Finance has to look when we must pay in fewer than 30 days."
./agent-factory rules --domain supplier-contract-routing
```

The reason becomes a rule for every agent. `rules` shows where each rule came from and whether it helps or harms. Pass rules you already know to `build` with `--rule`. A separate agent approves or refuses the rules the factory finds and gives its reason, and you can approve or pause any rule. In a domain built with `--ask-me`, those that need approval wait for you.

You can also write the definition yourself, as the next step shows.

## 5. Or load your own domain

A domain is a folder that describes one kind of work. Copy an example and edit it:

```bash
cp -r examples/support-requests my-domain
./agent-factory domain test my-domain
./agent-factory load-domain my-domain
```

| File | Purpose |
| --- | --- |
| `domain.yaml` | Goal, allowed answers, authorities, and limits |
| `schema.json` | The shape of a case record |
| `policies.yaml` | Harm limits and approval notes |
| `SKILL.md` | Instructions the agent follows |

[Domain authoring](DOMAIN_AUTHORING.md) explains every field.

## 6. Start the server

```bash
./agent-factory serve
```

Open <http://127.0.0.1:8765> and sign in with the owner token printed by `serve`. To choose the token yourself, set `AGENT_FACTORY_BOOTSTRAP_TOKEN` before the first start.

The menu shows only what your role can use:

| Menu item | What it is for |
| --- | --- |
| **Home** | The goal, what is waiting for a person, the latest test result, and the **Practice only** switch |
| **Needs you** | Answers to check, steps and changes to approve, and questions to answer |
| **Agents** | The agents that work together on a case |
| **Findings** | Problems your agents found in your data, what each one costs, and the tests and changes that came from it |
| **Rules** | What Agent Factory learned from corrections, with test results |
| **Advanced** | Every other screen, such as bulk review, patterns, forecasts, people, and permissions |

### Names in the app

The app uses plain words. The CLI, API, and domain files use the technical names.

| In the app | In the CLI, API, and files |
| --- | --- |
| Goal | Domain |
| Answer | Proposal |
| Rule | Lesson |
| Agent | Specialist |
| Two-person approval | Quorum |
| Practice only | Practice mode, or `shadow` |

## 7. Submit a case

```bash
curl -sS http://127.0.0.1:8765/api/cases \
  -H "Authorization: Bearer $AGENT_FACTORY_BOOTSTRAP_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "domain_id": "support-requests",
    "item_id": "ticket-1001",
    "intake": false,
    "evidence": [
      {"name": "text", "status": "present", "value": "My parcel arrived damaged."},
      {"name": "damaged", "status": "present", "value": true}
    ]
  }'
```

By default a new case restates the goal and waits for you to confirm it. `"intake": false` skips that step, which suits automated callers.

A worker proposes an answer, the checks run, and the answer appears under **Needs you**.

## 8. Correct an answer

Open **Needs you**. You see what was looked up, then the suggested answer. Choose **No, change it**, give the right answer, and say why in plain language. Your reason becomes a suggested rule. Under **Rules**, Agent Factory tests it on past cases and shows each decision it would change. The rule takes effect only after you approve it.

## Next steps

- Score your domain on past cases: [Evaluation](evaluation.md#score-your-own-domain)
- Send approved changes to a real system: [Customizing](CUSTOMIZING.md#connect-an-action-target)
- Try changes without sending them: [Practice mode](DOMAIN_AUTHORING.md#practice-mode-and-specialist-teams)
- Run on several nodes with PostgreSQL: [Configuration](configuration.md#storage)
