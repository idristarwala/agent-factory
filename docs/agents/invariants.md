# Invariants and their checks

Read this before you change code that an invariant in `AGENTS.md` covers, or the linter itself.

`go run scripts/check_deps.go` builds `tools/invariantlint` and runs it over the whole module with `go vet -vettool`. CI runs the same command in the package boundaries step. The tests in `tools/invariantlint` run with the other Go tests.

## What checks each invariant

| Invariant | Rules in `tools/invariantlint` | Tests |
| --- | --- | --- |
| Evidence states stay distinct | `evidencestates` | `TestUnknownEvidenceStaysUnknown` in `internal/predicate`, `TestEvidenceStatesStayDistinct` in `internal/engine` |
| Snapshots and configurations are immutable | `versionwrites` | `TestSnapshotImmutableAfterUse` in `internal/engine` |
| Single-use authorizations and send intents | `strictwrites` | `FuzzAuthorization` and `TestConcurrentSendAndWithdraw` in `internal/engine`, `internal/store/authorization_test.go` |
| Config activation | `strictwrites` | `TestConcurrentActivationsKeepEachOther` in `internal/store` |
| One decision per proposal | `strictwrites` | `TestOneDecisionPerProposal` in `internal/engine` |
| Budget reservation | `strictwrites` | `FuzzBudget` and the other tests in `internal/store/budget_property_test.go` |
| Work is claimed under a lock | `claimlocks` | `internal/store/work_fence_test.go` |
| Recovery never resends | none | `TestReach`, `FuzzAuthorization`, `TestInterruptActionKeepsARecordedResult` |
| Learning cannot widen authority | none | `TestReach`, `TestP10ModelWiderAccess` in `internal/engine` |
| Explain reads the record | none | `TestReach` |
| No names from one field of work | `domainnames` | the pack guard in the evaluation workflow |
| Fallback forecasts are labelled `go-fallback` | `forecastlabels` | |
| Packages import only what the table allows | `layering` | `TestLayeringTable` |

`TestReach` builds the call graph of the module. It fails when Explain can reach a model call, when Recover can reach a send, or when learning code can reach code that grants authority. Each of its rules lists the functions where the search stops, and why.

## What only a reader can check

- Whether a transaction covers everything that has to change together. `strictwrites` sees that a write is inside a transaction, not that the value written was read inside it. Read the record again in the transaction with `GetTxForUpdate`, or use the helpers in `internal/store`, such as `LockAction`, `UpdateAuthorization` and `PutInForce`.
- Whether a new kind of record needs a strict boundary at all.
- Whether a message to a person presents `unknown` or `failed` evidence as if it were `absent`.
- Whether a field name from one field of work has slipped in under a word that `domainnames` does not know.

## Allowing an exception

Put a comment on the line, or on the line above it:

```go
//invariant:allow strictwrites -- a throwaway factory that no other process can open
```

The rule name and the reason are both required. The linter refuses a comment that has no reason or names a rule that does not exist. Say in the pull request why the exception is safe. To allow a new import between packages, change `allowedImports` in `tools/invariantlint/layering.go`.

## Changing a rule

Each rule has code that must fail and code that must pass under `tools/invariantlint/testdata/src`. Add both for a new rule or a new case. A rule that starts to report existing code is fixed in the same pull request, by correcting the code or by an exception with a reason.

## Property tests

`FuzzBudget` and `FuzzAuthorization` turn random bytes into a sequence of steps and compare each step with a plain model or with the invariant. `go test` runs their listed inputs on SQLite, and on PostgreSQL when `DATABASE_URL` is set. The evaluation workflow searches for new inputs every night. To search locally:

```bash
go test ./internal/store -run '^$' -fuzz '^FuzzBudget$' -fuzztime 1m -fuzzminimizetime 5x
go test ./internal/engine -run '^$' -fuzz '^FuzzAuthorization$' -fuzztime 1m -fuzzminimizetime 5x
```

Go saves an input that fails under `testdata/fuzz`. Commit that file with the fix, so the input runs in every later test.
