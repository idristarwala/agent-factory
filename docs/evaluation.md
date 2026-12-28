# Evaluation

The harness uses synthetic data only. It shows the mechanism. It does not prove value on real operational data.

```bash
./agent-factory evaluate
```

That generates cases into `eval-data/`, runs baselines A–F with five repeats, and runs the planted-lesson gate. Reports land in `eval-results/`, including `eval-results/planted.json`.

Baselines A–F compare how answers change as lessons, checks, and review routing are added. The planted-lesson gate sends each planted lesson through the real replay assessment path. It must keep a harmful lesson from becoming active and must allow a useful lesson to become active.

```bash
./agent-factory evaluate --live
```

`--live` compares Agent Factory with a single-prompt baseline given the same notes. When no live provider is configured, the report records `offline_unavailable`.

See `.agents/skills/running-evals/SKILL.md` and Diagram 3 in [ARCHITECTURE.md](ARCHITECTURE.md) for the learning loop the planted gate exercises.
