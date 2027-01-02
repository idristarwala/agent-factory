# Retail discovery benchmark

Can agents find what costs a retailer money when nobody tells them what to look for? Each dataset is one made-up business with 15 related tables over 18 weeks: sales, stock, orders, shipments, promotions, prices, returns, staff hours, and online orders. Six businesses hide three problems each. Two have nothing wrong, and two have nothing wrong but strong holidays. There are nine kinds of problem, and each one shows only when tables are joined.

```bash
python3 benchmarks/retail-discovery/run.py --offline --binary ./agent-factory
python3 -m unittest discover -s benchmarks/retail-discovery/tests
```

The offline run uses a public practice seed and a scripted stand-in for the model. It checks that the parts work and is not a result.

## What is compared

| Method | What it is |
| --- | --- |
| `sql_agent` | One model with read-only SQL. No pack detectors and no labels |
| `statistical` | No model: weekly measures for every store, region, category, supplier, and product |
| `pack_detectors` | The fixed checks of the `inventory-anomaly` pack, alone and with no model, on sales and supplier lead times |
| `agent_factory` | The factory itself. It gets the goal and the tables, builds its own swarm, and investigates. No fixed detectors and no labels |

All methods go through the same scorer. A dataset where a method failed counts as all of its problems missed and fails the gate. It never counts as "found nothing".

## Scoring

- **Problems found:** the finding names the right place, tables, and direction. A place may be named in any way that covers the same stores and products.
- **With the right cause:** it also names the table and place where the cause starts.
- **False discoveries:** false findings divided by all findings, separately for planted, quiet, and holiday data. Each must be at most 5% to pass the gate. A repeated finding is false.
- **Impact order:** pairs of problems in one business that were put in the right order by dollars lost. A missed problem makes its pairs wrong.
- **Specificity:** the average match of place and period, variables, and direction over all planted problems, minus 0.5 for each false finding per planted problem. Many broad guesses score below zero.
- **Cost:** dollars per true finding, and turns.

`real_slice.py` adds real late-delivery orders from DataCo (CC BY 4.0). Nobody knows the full truth there, so a finding counts as confirmed only when later orders show it too. The committed sample is small, so few findings can be confirmed on it. Pass `--real-folder` with the output of `exception-sensing/dataco/prepare.py` for the full data.

## How the answers stay sealed

- A live run draws a secret seed. Answers and seed go to a private folder that must be outside the repository and apart from the agents' data.
- The plain agent's only tool is SQL on tables in memory. It cannot read files, attach databases, or reach any host except the model provider.
- The factory runs in an empty folder without keys. Its only way out is a relay on the same machine that passes calls to the four models, holds the cap, and keeps every message for the audit.
- Each answer file holds a canary. The agents' data is checked before the run, and every transcript after it, for canaries, the seed, problem names, and answer paths. A hit or a missing transcript fails the audit.
- The scorecard has a SHA-256 of the answers, so they can be shown later and checked.

## Live run

```bash
RETAIL_DISCOVERY_SPEND_CAP_USD=5 OPENROUTER_API_KEY=... \
  python3 benchmarks/retail-discovery/run.py --live --binary ./agent-factory --keep /path/outside/the/repo --out /path/for/the/scorecard
```

`models.json` sets the models, temperature 0, and the seed. Before each call the run reserves its highest possible cost and stops when that would cross the cap. Steward, judge, and arbiter must come from three different makers. The plain agent uses only the worker model. Without `--binary`, the factory and the fixed checks are reported as not run.

## Limits

The businesses are synthetic and have nine kinds of problem, so a good score does not prove much about a real retailer. There is no human analyst to compare with yet.
