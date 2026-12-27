# Handover

## Working software

```bash
make check
make quickstart
make evaluate
```

The quickstart needs no account or API key. See the README.

## The 16 decisions

See `DESIGN.md`.

## Data and results

- Generator: `python -m agent_factory.eval.generate`
- Experiment: `python -m agent_factory.eval.experiment`
- Planted-lesson gate: `python -m agent_factory.eval.planted`
- Hidden rules are written beside the public cases and are not read by the system.

## Public statements

| Statement | Status |
|---|---|
| It learns from plain feedback | Supported on the synthetic experiment, with intervals. Not yet shown on real data. |
| It is safe to connect | Supported by the 24 property tests in this repository. |
| It works in many fields | Supported by three domain packs on the same foundation. |
| It is better than a simple prompt | Reported by the experiment as E − C. Treat a tie or loss as a finding. |
| It discovers the team it needs | Partially supported: Diagnose names a missing piece from repeated failures. A full add-and-remeasure loop is still limited. |
| Anyone can teach it | Outstanding: the people-testing protocol is ready; five non-engineers have not yet been run. |
| It scales | Not supported: no measured run at a stated production size. |

## Known limits

- Synthetic data shows the mechanism, not value on real problems.
- The offline provider is deterministic and is not a substitute for a live model.
- The license is pending the project owner's choice.
- People testing has not been run.
- The paper's claim that this beats one well-written request remains open.

## Reasons to doubt a good result

- The builders also wrote the synthetic cases.
- A model may have seen similar public examples.
- Teaching and judging used the same scripted expert.
- The offline model did not change between runs.
- No unlogged engineer help occurred in the automated run; a human teaching session would need a log.
- The chosen domains may suit the method.

## People testing

See `docs/people-testing.md`. Results are outstanding.
