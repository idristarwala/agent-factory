# Tracing

Agent Factory records each case as one OpenTelemetry trace, from intake to the readback of an outside action. It sends traces over OTLP to any backend you choose. Nothing is sent until you set an endpoint.

- [Turn it on](#turn-it-on)
- [Langfuse](#langfuse), [Jaeger](#jaeger), and [Grafana Tempo](#grafana-tempo)
- [Open a trace from a case](#open-a-trace-from-a-case)
- [What a trace holds](#what-a-trace-holds)
- [How model details appear](#how-model-details-appear)
- [Scores](#scores)
- [Prompts and replies](#prompts-and-replies)
- [Sampling](#sampling)
- [A backend for each tenant](#a-backend-for-each-tenant)

## Turn it on

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
./agent-factory quickstart
```

These are the standard OpenTelemetry settings, so they work the same way for every backend.

| Setting | Purpose |
| --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Address of the backend. `/v1/traces` is added for HTTP |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` (default) or `grpc` |
| `OTEL_EXPORTER_OTLP_HEADERS` | Headers such as an API key, as `name=value,name=value` |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `_PROTOCOL`, `_HEADERS` | The same settings for traces only. They win over the general ones |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | Name and labels of this service. The default name is `agent-factory` |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | How many traces to keep. See [Sampling](#sampling) |
| `OTEL_SDK_DISABLED=true` | Turns export off |
| `AGENT_FACTORY_ENVIRONMENT` | Sets `deployment.environment.name`, such as `production` |

A slow or unreachable backend never holds up a case. Spans wait in a queue of limited size and are dropped when it is full. `GET /metrics` counts them in `agent_factory_trace_spans_dropped_total` and `agent_factory_trace_export_failures_total`.

## Langfuse

Langfuse accepts OTLP over HTTP. Its header is `Basic` followed by the base64 of `public key:secret key`. Keep the keys in your secret store or environment.

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT=https://cloud.langfuse.com/api/public/otel
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Basic $(printf '%s:%s' "$LANGFUSE_PUBLIC_KEY" "$LANGFUSE_SECRET_KEY" | base64 | tr -d '\n')"
```

Use `https://us.cloud.langfuse.com/api/public/otel` for the US region, or `https://<your host>/api/public/otel` when you host it yourself.

To try it on your own computer:

```bash
docker compose -f examples/tracing/langfuse.compose.yaml up -d
export LANGFUSE_PUBLIC_KEY=pk-lf-placeholder LANGFUSE_SECRET_KEY=sk-lf-placeholder
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:3000/api/public/otel
export AGENT_FACTORY_TRACE_URL_TEMPLATE='http://localhost:3000/project/agent-factory/traces/{trace_id}'
```

Set `OTEL_EXPORTER_OTLP_HEADERS` as above, then open <http://localhost:3000>. The sign-in is at the top of the compose file.

## Jaeger

```bash
docker compose -f examples/tracing/jaeger.compose.yaml up -d
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
export AGENT_FACTORY_TRACE_URL_TEMPLATE='http://localhost:16686/trace/{trace_id}'
```

Open <http://localhost:16686> and choose the service `agent-factory`.

## Grafana Tempo

```bash
docker compose -f examples/tracing/tempo.compose.yaml up -d
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317
export OTEL_EXPORTER_OTLP_PROTOCOL=grpc
```

Open <http://localhost:3000/explore> and search with TraceQL, such as `{ span.gen_ai.request.model = "gpt-4.1" }`. A new trace takes about half a minute to appear in search.

Any other OTLP backend, or an OpenTelemetry Collector in front of several, works with the same settings.

## Open a trace from a case

`GET /api/cases/{id}` returns `trace_id`, and the case page shows it. Set `AGENT_FACTORY_TRACE_URL_TEMPLATE` to the address of a trace in your viewer, with `{trace_id}` where the ID goes, and the case gets a link in `trace_url` and in the UI.

## What a trace holds

A case keeps one trace across queues, retries, and workers on different machines. The trace context also goes out as a W3C `traceparent` header to model providers, evidence sources, MCP servers, add-on tools, and action targets. A caller that sends `traceparent` with `POST /api/admit` gets the case in its own trace. Model providers and evidence sources get only that header. The others also receive baggage, which holds IDs and never secrets or personal data.

| Part of the work | Spans |
| --- | --- |
| HTTP request | `<METHOD> <route>` |
| Case | `case.admit`, `case.observe`, `source.lookup`, `case.propose`, `case.turn`, `case.check`, `case.decide`, `case.evaluate_done`, `case.reopen` |
| Queue | `work.advance`, `trigger.fire`, `triage.run` |
| Model and tools | `chat <model>`, `execute_tool <name>`, `mcp.<method>`, `addon.http` |
| Team | `steward.plan`, `steward.review_team`, `team.run`, `invoke_agent <role>`, `specialist.turn`, `team_talk.round`, `team.synthesize`, `board.publish`, `board.consume` |
| Review | `review.verifier`, `review.cold_verifier`, `review.arbiter`, `review.critic`, `review.judge`, `review.tools` |
| Approval | `approval.request`, `approval.resolve`, `review.bulk_decide`, `proposal_set.decide` |
| Outside action | `action.preview`, `action.authorize`, `action.cosign`, `action.execute`, `action.settle`, `action.late_proof`, `action.verify`, `action.undo`, `target.send`, `target.readback`, `target.undo` |
| Discovery | `investigation.run`, `discovery.round`, `discovery.partition`, `discovery.turn`, `discovery.confirm`, `patterns.share`, `patterns.deliver`, `investigation.turn`, `invoke_agent discovery`, `invoke_agent <agent>` |
| Goal build | `steward.build`, `steward.improve`, `steward.round`, `steward.score`, `steward.final_test` |
| Scoring | `eval.run`, `case.score`, `benchmark.run`, `benchmark.score` |
| Streams | `streams.publish`, `streams.consume` |

Work that starts a new trace links back to what caused it. `agent_factory.link.reason` says why: `enqueued`, `retry`, `takeover`, `scheduled_trigger`, `upstream_case`, `request`, `published`, or `evaluation`.

Useful attributes for finding problems:

| Attribute | Meaning |
| --- | --- |
| `case_id`, `domain_id`, `tenant_id` | Whose work it is |
| `agent_factory.partitions.run`, `.skipped`, `.failed` | What a discovery round did. A round where nothing ran still has a span |
| `agent_factory.review.model_called` | Whether a review asked a model |
| `agent_factory.review.fail_open` | The review passed without a usable verdict |
| `agent_factory.tool.decision`, `.gate`, `.decision_reason` | Why a tool call was allowed or refused |
| `agent_factory.approval.automatic` | Approved by a standing permission |
| `agent_factory.holdout_used` | Held-back records were used. The records are never on the span |

## How model details appear

Model calls follow the OpenTelemetry semantic conventions for generative AI, version 1.41.0.

| Attribute | Langfuse | Jaeger and Tempo |
| --- | --- | --- |
| `gen_ai.operation.name` = `chat` | Shown as a generation | Tag |
| `gen_ai.conversation.id` (the case ID) | Session | Tag |
| `gen_ai.request.model`, `gen_ai.response.model` | Model | Tag |
| `gen_ai.request.max_tokens` and other settings | Model parameters | Tag |
| `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens` | Usage | Tag |
| `gen_ai.usage.cost`, `agent_factory.cost_usd` | Cost, when the price is known | Tag |
| `gen_ai.input.messages`, `gen_ai.output.messages` | Input and output, when content is on | Tag |
| `deployment.environment.name` | Environment | Resource tag |
| Other attributes | Metadata | Tag |

Jaeger shows each attribute as a tag. Tempo can search each one with TraceQL.

## Scores

Verdicts and grades are `gen_ai.evaluation.result` events on the span that was judged.

| Event attribute | Langfuse score field |
| --- | --- |
| `gen_ai.evaluation.name` | `name` |
| `gen_ai.evaluation.score.value` (pass is 1, fail is 0) | `value` |
| `gen_ai.evaluation.score.label` | `comment`, or `value` of a categorical score |
| `agent_factory.score.source` | `metadata` |
| The trace ID and span ID | `traceId` and `observationId` |

Langfuse does not turn OTLP events into its own scores. To see them in its score charts, send them to `POST /api/public/scores` with the trace ID from the case or the run.

Scores come from these places:

- **Reviews and decisions**: the verifier, arbiter, critic, judge, person's decision, and done criteria, on the case trace.
- **Past cases** (`agent-factory eval` and the API): each replayed case has its own trace with `exact_match`, `score`, and `closeness`. The scorecard holds `trace_id` for the run and for each case.
- **Benchmarks**: `POST /api/proveit/baselines` takes a `cases` list with `case_id`, `investigation_id`, or `trace_id` beside `recall`, `precision`, `accuracy`, `false_discovery_rate`, and `cost_per_finding`. `POST /api/proveit/fdr-gate` takes `case_ids`, `investigation_id`, `trace_id`, and `cost_usd` on each trial. The results are written to those traces.

Scores are added after the work is graded. Only the numbers are exported, never the known answer, and agents cannot read traces.

## Prompts and replies

Prompts, replies, and tool arguments are left out by default. Set `AGENT_FACTORY_TRACE_CONTENT=true` to include them. Secrets and personal data are removed first, and each value is cut at `AGENT_FACTORY_TRACE_CONTENT_MAX_BYTES` (default 16384). Work that is scored against a known answer never exports content, whatever this is set to.

## Sampling

`OTEL_TRACES_SAMPLER=parentbased_traceidratio` with `OTEL_TRACES_SAMPLER_ARG=0.1` keeps one trace in ten. Traces with an error are kept as well, unless `AGENT_FACTORY_TRACE_KEEP_ERRORS=false`.

## A backend for each tenant

`AGENT_FACTORY_TRACE_ROUTES` names a JSON file that sends a tenant's traces to its own backend and sets who exports content.

```json
{
  "tenants": {
    "north": {
      "endpoint": "https://traces.north.example.com",
      "protocol": "http/protobuf",
      "headers_env": "NORTH_TRACE_HEADERS",
      "capture_content": false
    }
  },
  "domains": {
    "health-claims": { "capture_content": false }
  }
}
```

`headers_env` names the environment variable that holds the headers, so the file needs no credentials. A tenant without an `endpoint` uses the shared backend. `false` for a tenant or a domain always wins. If the file cannot be read, no tenant is exported until it is fixed.
