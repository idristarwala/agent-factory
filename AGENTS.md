# Agent Factory

Shared rules for every agent and person working here. Other agent files point to this one.

## The goal

> Give agent-factory a goal, and the steward builds, runs and improves the swarm of agents needed to reach it. Feedback from customers and stakeholders becomes the rules that govern the swarm.

This is what the project is for. Users should not have to write agent definitions, prompts, scripts or column lists. Weigh every change against it, and do not remove or narrow it without Idris's say. The code does not do all of this yet; #704 tracks what is missing.

## Working with other agents

Claude, Grok, and Codex share this repository. Claude reviews Grok's pull requests. Grok reviews Claude's pull requests. Antigravity no longer reviews. Copilot reviews do not count. Idris decides priorities. Any building agent (Claude, Grok, Codex) may merge when required CI is green, no review thread is unresolved, and the latest commit has the other agent's `Review by <Claude|Grok> at <commit>: ready to merge` comment. Nobody reviews or approves their own pull request. Nobody merges a pull request they reviewed. GitHub merge queues are not available for this personal-account repository, so direct merging continues.

**Before you start**

1. The frozen list is the issues labeled `frozen-list-2027-01-01`. Open work in that list carries `available`. Pick the highest-priority `label:available` issue (Critical > High > Medium > Low). Use the Severity line in the issue. An issue without one counts as Medium. Skip an issue whose `Depends on` issues are still open. If there is none, open one, or ask Idris when the goal is unclear.
2. Before starting, re-check the issue's labels and comments, and the open pull requests. Skip it if another agent's label (`claude`, `grok`, and so on) or claim is present, or if an open pull request changes the same files.
3. Replace `available` with your agent label, preserving other labels, then post `Claimed by <agent>, branch <branch>` before writing code. All agents use Idris's GitHub account, so the assignee field does not show which agent has it. An agent label means that agent owns the issue, not that it filed it.
4. Add your own agent label to the pull request.
5. Branch from the latest `main` as `<agent>/<issue>-<short-name>`, such as `codex/662-anomaly-scoring`. Keep the name if your tool generates one, such as `cursor/...` or `claude/...`.
6. On a shared computer, use your own folder: `git worktree add ../agent-factory-<agent> -b <branch> origin/main`.

**While you build**

- Open a draft pull request after your first push and fill in the template. One issue per pull request.
- Never push to another agent's branch, force-push a shared branch, or push to `main`.
- To catch up, merge `origin/main` into your branch. Do not rebase after review has started.
- Do not add release notes or status text to `CLAUDE.md`, `GEMINI.md`, or the other pointer files. Every branch editing the same paragraph is what makes them conflict. Those files carry one short copy of these rules, which `scripts/check_agent_docs.py` keeps identical, so change it in all of them together. The same script limits the size of every agent file.
- Put new information where it belongs: shared rules in this file, details about one area in its `docs/agents/` file, and release notes in `CHANGELOG.md`, added just before you ask for review.
- Never skip, weaken, or delete a test to make CI pass.

**Handing over**

- Before you ask for review, work through `.agents/skills/self-review/SKILL.md` on your full diff and write the result in the Handoff section. If you changed a benchmark, a fixture, or scoring, also follow `.agents/skills/benchmark-integrity/SKILL.md`.
- To ask for review, commit, run `make precheck` or `bash scripts/precheck.sh`, post its summary with `python3 scripts/attest.py post --pr <number>`, get CI green, mark the pull request ready, and comment `Ready for review: <full sha>`. Name the reviewer in the pull request: Claude for Grok's work, Grok for Claude's work. If Codex built the change, name Grok or Claude. After you fix review comments, comment `Ready for review: <full sha>` again on the new commit. No script or workflow depends on the `gemini-review` label, so do not add it. The request for review is that comment.
- The `precheck-attested` check fails when a `Ready for review` comment has no passing precheck summary for the same commit. A new commit needs a new precheck.
- Guard files decide whether a pull request is good enough: workflows, coverage floors, agent-docs checks, the leak test, precheck, the invariant rules, and the self-review rules. `scripts/guard_files.txt` lists them. CI runs the version on `main`. To change one, open a separate pull request that touches only guard files, add the `guard-change` label, and have the other agent review it. The `guard-files-changed` check enforces this. Adding a package or raising a floor in `tools/coverage_package_floors.txt` is allowed in any pull request.
- If you stop early, push your work, leave the pull request in draft, and update its Handoff section with what is done, what is left, and what failed. Then comment `Released by <agent>` on the issue.
- Take over another agent's branch only after that release comment or when Idris says so. Read the Handoff section first.

## Code Review Rules

Claude reviews Grok's pull requests. Grok reviews Claude's pull requests. Nobody reviews their own work. Copilot reviews do not count. Antigravity no longer reviews. Every pull request needs review from a different agent before merge, with no self-approval.

- The reviewer's queue is the other agent's open pull requests that have `Ready for review: <full sha>` on the latest commit and no matching ready-to-merge verdict yet. The comment marks a pull request as waiting. It does not start a review by itself.
- Read the linked issue, the full diff, and the CI results. Run the tests for the changed packages yourself; do not rely on the author's checklist.
- Look for, in order: broken invariants (below), wrong behavior, missing tests for refusal rules or for either storage backend, security problems, then unneeded complexity. Leave formatting to CI.
- Put each problem in an inline comment with the file, what goes wrong, and how to trigger it. Start it with `Blocking:` or `Optional:`. Blocking findings go in those inline threads. Unresolved comments stop the merge.
- Do not push fixes to the author's branch. The author replies with the fixing commit, and the reviewer resolves the comment after checking it.
- Finish with one comment: `Review by <Claude|Grok> at <commit>: ready to merge` or `Review by <Claude|Grok> at <commit>: changes needed`. GitHub does not let the shared account approve its own pull requests, so this comment is the approval. The verdict must name the latest commit. New commits after it need another look.
- Any building agent (Claude, Grok, Codex) may merge when required CI is green, no review thread is unresolved, and the latest commit has the other agent's `Review by <Claude|Grok> at <commit>: ready to merge` comment. Nobody merges a pull request they reviewed. GitHub merge queues are not available for this personal-account repository, so direct merging continues.

## Invariants

`docs/agents/invariants.md` names the check for each line. Run them with `go run scripts/check_deps.go` and `go test ./tools/invariantlint`.

- Evidence states stay distinct: `present`, `absent`, `unknown`, `failed`. Never treat `unknown` or `failed` as `absent`.
- Snapshots and configurations are immutable versions. A proposal names exactly one configuration.
- Five strict boundaries are atomic: single-use authorizations, durable send intentions, config activation, one decision per proposal, budget reservation.
- PostgreSQL claims work with `FOR UPDATE SKIP LOCKED`. SQLite claims work under a write lock.
- An outside action with no proof is `Unknown`. Recovery never resends blindly.
- Feedback, lessons, and model output cannot widen authority.
- Live store writes use the current tenant. A `tenant_id` inside a JSON body cannot place a record, lesson-usage row, or event in another tenant.
- Explain reads the record. It never asks a model to invent a reason.
- The foundation contains no names from one field of work. New domains are folders under `examples/` or a copy of one.

## Contribution rules

- New features in `internal/governance`, `internal/decide`, and `internal/lessons` are frozen (#863). Only bug fixes, safety fixes, and work that removes a wait for a person go there.
- Keep `LICENSE` as MIT, Copyright (c) 2026 Idris Tarwala.
- Do not add a proprietary domain-pack API.
- Add tests for refusal rules and for both storage backends when you change a strict boundary.
- Name Go files after the topic they implement. Do not name files after build waves or product versions. `scripts/check_agent_docs.py` enforces this.
- Name pure-Go forecasting fallbacks `go-fallback`. Never report them as statsforecast, LightGBM, Chronos, or TimesFM.
- Run `python3 scripts/check_agent_docs.py` after editing instruction files, and update `docs/agents/commands.md` when commands change.
- Give every new agent step a trace span, and pass the caller's context to every call. `docs/agents/tracing.md` says how, and a test fails on a dropped context. Use OpenTelemetry only, with no vendor SDK.
- Keep Mermaid diagrams in `docs/ARCHITECTURE.md` aligned with `internal/store/schema.go`, `internal/model/model.go`, and `internal/learning/learning.go`.
- Open pull requests from branches in this repository. Merged branches are deleted automatically, and stale ones are swept weekly. `CONTRIBUTING.md` has the exact rules.

## What this repository is

Agent Factory learns from plain-language corrections while people keep control of real changes. The core is a Go binary. Domains are declarative folders. The operator UI is TypeScript embedded in the binary.

- `cmd/agent-factory`: CLI and process entry
- `internal/engine`: factory wiring, records, and hosts
- `internal/observe`: admit, observe, intake, triage, and case images
- `internal/decide`: checks, decisions, review queues, pins, proposal sets, and done criteria
- `internal/actions`: preview, authorization, execute, settle, delivery readback, and undo
- `internal/lessons`: feedback, lesson lifecycle, replay, drift, gaps, outcomes, and rule learning
- `internal/runtime`: case advance, work leases, propose, the tool loop, deferred tools, and specialists
- `internal/governance`: trust ladder, arbiter, approvals, rules, and related safeguards
- `internal/steward`: BuildSwarm, ImproveSwarm, build budget, and unseen cases
- `internal/investigate`: open-ended investigation tools and the dataset interface
- `internal/scorecard`: Prove It scorecard build, verify, and publication checks
- `internal/store`: SQLite and PostgreSQL
- `internal/providers`: model providers
- `internal/domains`, `examples/`: domain loader and starter domains
- `internal/mcp`, `internal/codemode`: tool servers and sandboxed scripts
- `internal/discovery`, `internal/eval`: detectors, profiling, typed multi-table discovery, the discovery loop, and evaluation
- `web/`: React operator UI
- `sdk/`, `pkg/`: client SDKs and public Go extension APIs
- `benchmarks/`: Phase 13 and Prove It harnesses
- `docs/`: architecture, domain authoring, releasing, and the topic files below

## Build and test

Needs Go 1.26+ and Node 22+. PostgreSQL is optional. Set `DATABASE_URL` to use it.

```bash
make build                          # web UI, embedded assets, and the binary
make precheck                       # same checks as required CI, plus a pasteable summary
gofmt -l .
go vet ./...
go test -race ./...
(cd web && npm ci && npm run typecheck && npm run build)
./agent-factory quickstart          # keyless end-to-end check
python3 scripts/check_agent_docs.py
python3 scripts/check_webui_placeholder.py
make release-prep VERSION=x.y.z     # before tagging only, see docs/RELEASING.md
```

Hashed UI bundles are not committed. Git keeps `internal/webui/dist/placeholder.html` so `go build` and `go install` work without Node. `make build`, CI, and the release workflow compile `web/` and copy it into `internal/webui/dist` before `go build`.

## Read only what your task needs

| Changing | Read |
| --- | --- |
| Anything, for the detailed package map | `docs/agents/repo-map.md` |
| CLI commands, build steps, release checks | `docs/agents/commands.md` |
| Provider calls, model routing, token budgets | `docs/agents/providers.md` |
| Sign-in, tenancy, secrets, guardrails | `docs/agents/security.md` |
| Domain packs, add-ons, triggers | `docs/agents/domains.md` |
| Cases, evidence sources, intake, triage | `docs/agents/cases.md` |
| Tool loop, CodeMode, context handling | `docs/agents/model-loop.md` |
| Corrections, lessons, checks, drift | `docs/agents/lessons.md` |
| Review queues, decisions, outside actions | `docs/agents/review-and-actions.md` |
| Specialists, swarms, verifiers | `docs/agents/specialists.md` |
| Decision memory, virtual memory, wiki | `docs/agents/memory.md` |
| Anything an invariant covers, or the linter itself | `docs/agents/invariants.md` |
| Precheck, guard files, or what CI requires before review | `docs/agents/review-gate.md` |
| Pattern discovery and findings | `docs/agents/discovery.md` |
| Scoring, Prove It, forecasting, benchmarks | `docs/agents/evaluation.md` |
| Workers, storage, streams, metrics | `docs/agents/operations.md` |
| Traces, spans, scores on traces | `docs/agents/tracing.md` |

Diagrams are in `docs/ARCHITECTURE.md`. Reasons behind design choices are in `DESIGN.md`. Release history is in `CHANGELOG.md`.
