# Review reports

Deep reviews of Agent Factory against the goal of Epic #858, "Autonomous retail discovery: agents find problems nobody labeled". Each report is committed as written by its reviewer. Before committing, every file was scanned for secrets and tokens; none were found. The only connection strings present are placeholders such as `postgres://user:secret@`.

All rounds ran on Jan 1, 2027 (US Central Time).

## Method

- **Rounds 1-3:** sequential goal reviews. Each pass re-read the design and the issues filed so far.
- **Rounds 4-6:** four parallel area reviewers per round: A discovery and analytics, B verification and evaluation, C security and scale, D action orchestration and UI.
- **Round 6** found no new material gaps, but later rounds did. Resumed reviewers had declared the reviews saturated, and a fresh reviewer then found material gaps, three of them in code an earlier round had marked clean.
- **Round 7 onward (fresh-reviewer method):** each round uses brand-new reviewers. They form findings before reading earlier reviews, and they prioritize packages that no earlier review cited. From round 8, each round is a single pass with parallel reviewers, one per area, all working from one fixed checklist.
- **Round 11** was planned as cross-cutting concern slices: discovery and core capability, verification and leakage, security and PII, scale and continuous operation, the finding-to-action loop, analytics breadth, evaluation validity, and UI/API. It was stopped before it filed anything, after Idris froze the issue list at 4:05 PM CT on Jan 1, 2027.

## Rounds

| Round | Date | Method | Reports | Gaps found | Issues produced |
| --- | --- | --- | --- | --- | --- |
| 1 | Jan 1, 2027 | Goal review | [agent-factory-goal-review-2027-01-01.md](agent-factory-goal-review-2027-01-01.md) | 7 structural changes | Epic #858 and #859-#865 |
| 2 | Jan 1, 2027 | Second-pass goal review | [agent-factory-goal-review-2nd-pass-2027-01-01.md](agent-factory-goal-review-2nd-pass-2027-01-01.md) | 4 structural blind spots | #866-#870 |
| 3 | Jan 1, 2027 | Third-pass goal review | [agent-factory-goal-review-3rd-pass-2027-01-01.md](agent-factory-goal-review-3rd-pass-2027-01-01.md) | 6 gaps | #871-#875 |
| 4 | Jan 1, 2027 | Four parallel area reviews | [A](round4-A-discovery-analytics.md), [B](round4-B-verification-eval.md), [C](round4-C-security-scale.md), [D](round4-D-action-orchestration-ui.md) | 18 gaps (A 4, B 5, C 5, D 4) | #876-#882, #884-#891, and standalone security #883 |
| 5 | Jan 1, 2027 | Four parallel area reviews | [A](round5-A-discovery-analytics.md), [B](round5-B-verification-eval.md), [C](round5-C-security-scale.md), [D](round5-D-action-orchestration-ui.md) | 10 gaps (A 3, B 4, C 2, D 1) | #892-#899, plus edits to existing issues |
| 6 | Jan 1, 2027 | Four parallel area reviews, same reviewers | [A](round6-A-discovery-analytics.md), [B](round6-B-verification-eval.md), [C](round6-C-security-scale.md), [D](round6-D-action-orchestration-ui.md) | 0 new gaps; 2 small additions | Additions to #883 and #886 |
| 7 | Jan 1, 2027 | One fresh-eyes reviewer | [round7-fresh-eyes.md](round7-fresh-eyes.md) | 5 gaps | #902-#906 |
| 8 | Jan 1, 2027 | Single pass, four fresh parallel reviewers | [1](round8-1-model-runtime.md), [2](round8-2-decide-domains.md), [3](round8-3-security-api.md), [4](round8-4-data-eval-stats.md) | 36 gaps | #908-#933 |
| 9 | Jan 1, 2027 | Single pass, three fresh parallel reviewers | [1](round9-1-engine.md), [2](round9-2-steward-learning.md), [3](round9-3-runtime-sandbox.md) | 33 gaps (9, 12, 12), plus the Durable Streams message-bus request | Children #942-#959, standalone security #960-#971 |
| 10 | Jan 1, 2027 | Single pass, four fresh parallel reviewers | [1](round10-1-cli-ui-api.md), [2](round10-2-model-decide-domains.md), [3](round10-3-security-store.md), [4](round10-4-analytics-eval.md) | 29 gaps (5, 7, 9, 8) | Children #986-#999, standalone security #974-#985; the bizvalue.py gap was merged into #949 |

Security gaps from round 4 onward are standalone issues, following the #883 precedent, and are noted in #858.

The collaboration Epic #973, "Agentic collaboration: agents that find, ask, hand off and challenge each other", builds on #959.
