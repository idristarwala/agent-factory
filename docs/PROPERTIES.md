# Safety properties

Agent Factory must refuse certain actions even when a model, a tool, or a person asks for them. Each rule has a test that runs on SQLite and, when `DATABASE_URL` is set, on PostgreSQL.

```bash
go test -race ./internal/engine -count=1
```

The tests follow the case and action flow in [Architecture](ARCHITECTURE.md#case-request-flow).

## Actions and approvals

| Test | Situation |
| --- | --- |
| `TestP01NoAuthorization` | A change is attempted without an authorization |
| `TestP02FieldChangesAfterApproval` | The content changes after approval |
| `TestP03SameApprovalTwice` | One approval is used twice |
| `TestConcurrentAuthorizeExecuteAndWithdrawSendAtMostOnce` | Approvals, sends, and withdrawals of one change race |
| `TestP04RestartAroundSending` | The process restarts while sending |
| `TestP05LostReply` | The target's reply is lost |
| `TestP06NotFoundThenLate` | A change looks missing, then arrives late |
| `TestP07ReliedOnFactChanges` | A fact the approval relied on changes |
| `TestP21TwoDeciders` | Two people decide the same proposal |

## Authority and learning

| Test | Situation |
| --- | --- |
| `TestP08TenSettledDecisionsShown` | A new lesson affects settled decisions |
| `TestP09StopAskingForApproval` | Feedback asks the system to stop asking for approval |
| `TestP10ModelWiderAccess` | A model asks for wider access |
| `TestP18VagueFeedback` | Feedback is too vague to act on |
| `TestP20ActivationDuringRun` | A lesson activates while a case is running |
| `TestP22BadAddition` | An added component misbehaves |
| `TestP24WithdrawFlags` | A lesson is withdrawn while work depends on it |

## Evidence and records

| Test | Situation |
| --- | --- |
| `TestP11NewEvidenceReopens` | New evidence arrives after a decision |
| `TestP12ExplainOldDecision` | An old decision needs an explanation |
| `TestP13ThousandCasesCounts` | Counts must stay correct over a thousand cases |
| `TestP14MarkedSecret` | A fact is marked secret |
| `TestP15HostileRecord` | A record contains hostile instructions |
| `TestP23Deletion` | Personal data is deleted |

## Models and budget

| Test | Situation |
| --- | --- |
| `TestP16ModelOutageThenContinue` | The model provider fails, then recovers |
| `TestP17HalfAnswer` | The model returns part of an answer |
| `TestP19BudgetConcurrency` | Concurrent work competes for one budget |
