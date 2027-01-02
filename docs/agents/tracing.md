# Tracing

Read this when you add an agent step, call something outside the process, or change what is exported. `docs/tracing.md` is the operator's guide and holds the list of spans. Update it when you add one.

- `internal/obs` wraps the official OpenTelemetry SDK. No other package imports OpenTelemetry, and no vendor SDK is allowed. Backends are chosen with `OTEL_*` settings only.
- **Every new step has a span.** Keep the step in an unexported function and put its span in the package's `tracing.go`: `internal/engine/tracing.go` has `traced` and `step`, and `internal/runtime/tracing.go` has `step` and `endStep`. A loop gets one span for each round with `obs.Series`, including a round that did nothing. Do not add a span for each row.
- **Every new call passes its context on.** A case has one trace. Take `ctx` from the caller, or use `callContext(caseID)` in the engine and `Host.CallContext` elsewhere. `TestTheCasePathPassesItsContextOn` in `internal/obs/casepath_test.go` fails on a new `context.Background()`, `context.TODO()`, or `http.NewRequest`. Its list of exceptions needs a reason for each.
- Work that outlives its caller uses `obs.Detach`, which keeps the trace and drops the cancellation. Work that starts a trace of its own uses `obs.NewRoot` with `obs.WithLink`, which says what caused it.
- A queued job stores `traceparent` in its row, so another machine can go on with the trace. A second attempt links to the first with `retry` or `takeover`.
- Outgoing requests: `obs.InjectRequest` adds `traceparent` for model providers and evidence sources. `obs.InjectRequestBaggage` also adds baggage for MCP servers, add-on tools, targets, and streams. Baggage holds IDs only, never secrets or personal data.
- Model spans follow GenAI semantic conventions v1.41.0 (`semconv/v1.41.0` in `internal/obs`). Names that the conventions do not have start with `agent_factory.`. `internal/providers/tracing.go` writes them.
- A decision records what happened on its span: whether a model was called, the verdict, and whether it passed for lack of one. Use `obs.Score` for a verdict or a grade.
- **Content is off by default.** Put prompts, replies, and arguments on a span only when `obs.CapturesContent(ctx)` is true, and only through `obs.Content`, which redacts and cuts them. Graded and held-back work runs under `obs.WithoutContent`. Never put a known answer on a span, and never give trace data to an agent.
- Export runs on its own queue for each backend. A full queue drops spans and counts them. It never blocks a case.
- Tests record spans with `obstest.Record(t)`. Set environment variables before that call. `python3 scripts/trace_smoke.py --binary ./agent-factory` runs a case against a real OpenTelemetry Collector and needs Docker. CI runs it in `binary-quickstart`.
