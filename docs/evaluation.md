# Evaluation

The harness uses synthetic data only.

```bash
make evaluate
```

That generates cases, runs baselines A–F with five repeats, and runs the
planted-lesson gate. Reports land in `eval-results/`.

Hidden rules are stored under the generator output's `hidden/` directory and
are not imported by the system.

The final split is for one measurement session. If the system changes after
that session, generate a new final set.
