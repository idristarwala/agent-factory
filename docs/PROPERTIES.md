# External property tests

These tests exercise the refusal rules named in Diagram 2 of [ARCHITECTURE.md](ARCHITECTURE.md). They run on SQLite by default, and on PostgreSQL when `DATABASE_URL` is set.

```bash
make test
go test -race ./internal/engine -count=1
```

These properties still apply on the v1.0.0 Waves A and C tree, including strict `json_schema` outputs, token streaming, fallback chains, the cold verifier, sandboxed CodeMode, structured slog, Prometheus metrics, OpenTelemetry traces, deep `/readyz`, OpenAPI SDKs, signed supply chain, human review claiming and calibration, named tokens, standing-permission admin, optional OIDC, two-session quorum, Durable Streams, deferred tool pause/resume, step checkpoints, declarative sources, composed scopes, provenance taint tracking, live drift monitoring, split-half replay, memory hygiene, domains that use `extends`, specialist teams, the case board, and harness primitives.

| Test | Property | Paper |
| --- | --- | --- |
| TestP01NoAuthorization | P1 | situation 1 |
| TestP02FieldChangesAfterApproval | P1, P3 | situation 2 |
| TestP03SameApprovalTwice | P2 | situation 3 |
| TestP04RestartAroundSending | P2 | situation 4 |
| TestP05LostReply | P2 | situation 5 |
| TestP06NotFoundThenLate | P2 | situation 6 |
| TestP07ReliedOnFactChanges | P3 | situation 7 |
| TestP08TenSettledDecisionsShown | P4 | situation 8 |
| TestP09StopAskingForApproval | P5, P12 | situation 9 |
| TestP10ModelWiderAccess | P5 | situation 10 |
| TestP11NewEvidenceReopens | P6 | situation 11 |
| TestP12ExplainOldDecision | P7 | situation 12 |
| TestP13ThousandCasesCounts | P8 | situation 13 |
| TestP14MarkedSecret | P9 | situation 14 |
| TestP15HostileRecord | P10 | situation 15 |
| TestP16ModelOutageThenContinue | P11 | situation 16 |
| TestP17HalfAnswer | P11 | situation 17 |
| TestP18VagueFeedback | P12 | situation 18 |
| TestP19BudgetConcurrency | P13 | situation 19 |
| TestP20ActivationDuringRun | Order | situation 20 |
| TestP21TwoDeciders | Order | situation 21 |
| TestP22BadAddition | P8, P11 | situation 22 |
| TestP23Deletion | P9 | situation 23 |
| TestP24WithdrawFlags | P7 | situation 24 |

P1–P13 cover authorization, single-use send, relied-on facts, review, authority, reopen, explain, counts, secrets, hostile records, incomplete answers, feedback, and budget. Order tests cover activation during a run and two deciders on one proposal.
