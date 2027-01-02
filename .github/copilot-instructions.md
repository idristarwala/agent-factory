# Copilot instructions

<!-- shared-agent-rules:start -->
## Rules for every agent

Claude and Grok share this repository and review each other's pull requests. Claude reviews Grok's work. Grok reviews Claude's work. Nobody reviews their own pull request. Copilot reviews do not count. Antigravity no longer reviews. Any building agent (Claude, Grok, Codex) may merge when required CI is green, no review thread is unresolved, and the latest commit has the other agent's `Review by <Claude|Grok> at <commit>: ready to merge` comment. Nobody merges a pull request they reviewed. Every pull request needs review from a different agent before merge, with no self-approval. GitHub merge queues are not available for this personal-account repository, so direct merging continues. Read "Working with other agents", "Code Review Rules", and "Invariants" at the top of the root `AGENTS.md` before you change or review anything. If this file and `AGENTS.md` disagree, `AGENTS.md` wins.

**If you are building**

1. The frozen list is the issues labeled `frozen-list-2027-01-01`. Pick the highest-priority `label:available` issue (Critical > High > Medium > Low) from the Severity line; a missing Severity counts as Medium. Skip an issue whose `Depends on` issues are still open. Re-check its labels and comments; skip it if another agent's label (`claude`, `grok`, ...) or claim is present. Check that no open pull request changes the same files.
2. Replace `available` with your agent label, preserving other labels, then post `Claimed by <agent>, branch <branch>` before writing code. An agent label means that agent owns the issue, not that it filed it. Add your agent label to the pull request.
3. Work on your own branch from the latest `main`. Never push to `main` or to another agent's branch.
4. Open a draft pull request early and keep its Handoff section current.
5. When CI is green, mark it ready and comment `Ready for review: <full sha>`. Name Claude as reviewer of Grok's pull request, and Grok as reviewer of Claude's. Do not add the unused `gemini-review` label. Never skip or weaken a test to get there.

**If you are reviewing**

The queue is the other agent's open pull requests that have `Ready for review: <full sha>` on the latest commit and no matching ready-to-merge verdict yet.

1. Never review your own work. Claude reviews Grok. Grok reviews Claude.
2. Read the issue, the full diff, and the CI results, and run the tests for the changed packages.
3. Put each problem in an inline comment that starts with `Blocking:` or `Optional:`. Do not push fixes to the author's branch.
4. Finish with `Review by <Claude|Grok> at <commit>: ready to merge` or `Review by <Claude|Grok> at <commit>: changes needed`. The verdict must name the latest commit.

`AGENTS.md` also lists the build and test commands and which `docs/agents/` file to read for each area. New agent steps need a trace span and must pass their context on (`docs/agents/tracing.md`). Do not add release notes or status text to this file.
<!-- shared-agent-rules:end -->
