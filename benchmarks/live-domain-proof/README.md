# Live-domain proof

This harness measures whether a goal plus labeled cases is enough for `BuildSwarm` to build a working team on four small public domains.

Read [the methodology](../../docs/benchmarks/live-domain-proof.md) before a live run.

```bash
# CI and local dry-run. Uses a fake OpenAI-compatible provider.
make live-domain-proof-offline

# Live run. Needs OPENROUTER_API_KEY. Default spend cap is $5.
export OPENROUTER_API_KEY=...
make live-domain-proof
```

The live command refuses to start in CI. Results go to `results/<date>/` or `results/<date>-offline/`.
