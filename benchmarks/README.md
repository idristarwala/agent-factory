# Benchmarks

These benchmarks measure Agent Factory with live models on labeled public and operational data. Runs start with no lessons, so they show how an agent performs before it learns from corrections.

## Latest results

Recorded with v1.7.1 on seven model pairings.

| Phase | Domain | Correct | Accuracy |
| --- | --- | --- | --- |
| 1 | Retail and catalog | 481/560 | 85.9% |
| 2 | Health and wellness | 495/525 | 94.3% |
| 3 | Supply chain | 350/350 | 100.0% |
| 4 | Cybersecurity | 523/525 | 99.6% |
| 5 | Finance | 320/350 | 91.4% |
| 7 | Last-mile delivery | 480/588 | 81.6% |
| 8 | Freight routing | 210/210 | 100.0% |
| 9 | Ticketing and store operations | 503/588 | 85.5% |
| 10 | Store availability | 188/196 | 95.9% |
| 11 | Assortment optimization | 200/210 | 95.2% |
| 12 | Deduplication, feed repair, and taxonomy | 521/588 | 88.6% |
| | **All single-turn phases** | **4271/4690** | **91.1%** |
| 6 | τ-bench Retail, multi-turn with tools | 66/70 episodes | 94.3% |

[Full v1.7.1 results](results/v1.7.1.md) break this down by model and dataset.

### Pattern discovery

Pattern discovery is measured separately. Known patterns are planted in synthetic data, and a hit must name the exact slice and the cause.

| Method | Planted patterns found | Wrong findings, data with patterns | Wrong findings, data with none |
| --- | --- | --- | --- |
| Built-in detector, no model | 126/180 (70%) | 0 | 0 |
| Qwen4 35B and the detector | 134/180 (74%) | 5 | 0 |
| DeepSeek V4.1 Flash and the detector | 135/180 (75%) | 8 | 0 |

The last column comes from 60 detector runs, 18 Qwen runs and 3 DeepSeek runs. The Qwen and DeepSeek runs used earlier builds.

The target is 75%, so results are at the target but not clearly above it, and this feature is still experimental. [Live pattern discovery results](results/pattern-discovery-live.md) explain the method and what is missed.

### Earlier results

| Version | Pairings | Single-turn phases | τ-bench Retail |
| --- | --- | --- | --- |
| [v1.7.1](results/v1.7.1.md) | 7 | 4271/4690 (91.1%) | 66/70 (94.3%) |
| [v1.4.0](results/v1.4.0.md) | 7 | 4271/4690 (91.1%) | 65/70 (92.9%) |
| [v0.9.0](results/v0.9.0.md) | 8 | 4851/5360 (90.5%) | 78/80 (97.5%) |

v0.9.0 used a different set of models, so compare it only with its own baseline.

## The suite

| Phase | Datasets | Items per pairing | What is scored |
| --- | --- | --- | --- |
| 1 | ESCI, Open Food Facts, WDC | 80 | Listing match, product identity, grouping |
| 2 | DSLD, openFDA, PubMedQA | 75 | Supplement labels, drug labels, biomedical questions |
| 3 | FreshRetailNet, SupplyGraph | 50 | Demand and supply decisions |
| 4 | AgentDojo, CTI, SOC | 75 | Prompt-injection resistance, threat intelligence, alert triage |
| 5 | FinQA, FinAgent | 50 | Financial questions |
| 6 | τ-bench Retail | 10 episodes | Final state of the retail database |
| 7 | Amazon last-mile routes, LaDe delivery and pickup | 84 | Route, delivery, and pickup decisions |
| 8 | Freight routing | 30 | Routing answers that can use solver tools |
| 9 | Bitext, store operations, ticket priority | 84 | Support intent, operations, priority |
| 10 | Local inventory | 28 | Availability decisions |
| 11 | Assortment optimization | 30 | Assortment answers that can use solver tools |
| 12 | Deduplication, feed repair, taxonomy | 84 | Catalog cleanup |
| 13 to 15 | Incidents, inventory, forecasting | Synthetic scenarios | Exact slice and cause of planted patterns |

## Method

- Every version runs the same fixed items. An item is correct only if it matches the labeled answer.
- Errors, cut-off answers, and abstentions count as incorrect.
- Each pairing has one model that proposes answers. Steward, judge, and arbiter are three different frontier models. A release matrix run is refused when any two of those roles share a model.
- Reasoning effort is low, the completion limit is 4,096 tokens, and background workers are off.
- Each dataset and pairing starts from a fresh database.
- Cases are submitted with `intake: false`, so no run waits for a person.

### τ-bench Retail

A simulated customer talks to the agent, which uses retail tools through an MCP server to read and change a practice database. The episode passes only if the final database matches the expected one exactly. Each episode has at most 14 turns. The ten tasks cover cancellations, returns, exchanges, changes, and requests that policy says to refuse.

The benchmark domain marks its write tools as read-only, so the agent can call them against the practice database. Do not do this for a real system.

## Reproduce

Score the fixtures in this repository offline:

```bash
make build
for dir in benchmarks/fixtures/product-grouping benchmarks/fixtures/support-requests \
           benchmarks/fixtures/health-wellness-claims benchmarks/fixtures/price-records; do
  ./agent-factory domain test "$dir" --require-eval --min-exact-match 0.8 --min-check-pass 0.8
done
```

Score any labeled set with your configured model:

```bash
./agent-factory eval --domain <domain-dir> --cases <file.jsonl> --live
```

The item files for the live suite are not in this repository. The datasets are public or licensed separately.

## Related benchmarks

| Page | Contents |
| --- | --- |
| [Release scorecard](PROVEIT_SCORECARD.md) | Comparison with independent baselines, published with each release |
| [Pattern discovery](phase13/README.md) | Planted-pattern generator, datasets, and grader |
| [Exception sensing](exception-sensing/README.md) | Heizen, DataCo, inventory, and perpetual slices, plus the offline eval |
| [DataCo late delivery](exception-sensing/dataco/ATTRIBUTION.md) | Late-delivery slice with personal columns removed |
| [Store inventory exceptions](exception-sensing/inventory/RULES.md) | Derived forecast, stockout, and overstock rules |
| [Perpetual inventory and shrink](exception-sensing/perpetual/RULES.md) | Seeded planted scenarios and null controls |
| [Public benchmarks](PUBLIC_BENCHMARKS.md) | Files for TSB-AD, M5-style forecasting, and τ-bench |
| [Domain-pack challenge](CHALLENGE.md) | Submit a difficult domain |
| [Live-domain proof](live-domain-proof/README.md) | Goal-plus-data builds on four small public domains |
