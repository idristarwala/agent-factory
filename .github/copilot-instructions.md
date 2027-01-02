# Copilot instructions

<!-- shared-agent-rules:start -->
## Rules for every agent

Claude, Gemini, and Codex build in this repository. Antigravity reviews Claude's and Codex's pull requests. Claude reviews Gemini's pull requests. Nobody reviews their own pull request, and one Claude session cannot approve another's. Copilot reviews do not count. Any building agent (Claude, Gemini, Codex) may merge when required CI is green, no review thread is unresolved, and the latest commit has the reviewer's `Review by <Antigravity|Claude> at <commit>: ready to merge` comment. Nobody merges a pull request they reviewed. Every pull request needs review from a different agent before merge, with no self-approval. GitHub merge queues are not available for this personal-account repository, so direct merging continues. Read "Working with other agents", "Code Review Rules", and "Invariants" at the top of the root `AGENTS.md` before you change or review anything. If this file and `AGENTS.md` disagree, `AGENTS.md` wins.

**If you are building**

1. The frozen list is the issues labeled `frozen-list-2027-01-01`. Pick the highest-priority `label:available` issue (Critical > High > Medium > Low) from the Severity line; a missing Severity counts as Medium. Skip an issue whose `Depends on` issues are still open. Re-check its labels and comments; skip it if another agent's label (`claude`, `gemini`, ...) or claim is present. Check that no open pull request changes the same files.
2. Replace `available` with your agent label, preserving other labels, then post `Claimed by <agent>, branch <branch>` before writing code. An agent label means that agent owns the issue, not that it filed it. Add your agent label to the pull request.
3. Work on your own branch from the latest `main`. Never push to `main` or to another agent's branch.
4. Open a draft pull request early and keep its Handoff section current.
5. When CI is green, mark it ready and comment `Ready for review: <full sha>`. Name the reviewer. If it is Antigravity, also add the `gemini-review` label. Never skip or weaken a test to get there.

**If you are reviewing**

The queue is the open pull requests you review that have `Ready for review: <full sha>` on the latest commit and no matching ready-to-merge verdict yet. Antigravity's also carry the `gemini-review` label.

1. Never review your own work. Antigravity reviews Claude and Codex. Claude reviews Gemini.
2. Read the issue, the full diff, and the CI results, and run the tests for the changed packages.
3. Put each problem in an inline comment that starts with `Blocking:` or `Optional:`. Do not push fixes to the author's branch.
4. Finish with `Review by <Antigravity|Claude> at <commit>: ready to merge` or `Review by <Antigravity|Claude> at <commit>: changes needed`. The verdict must name the latest commit.

`AGENTS.md` also lists the build and test commands and which `docs/agents/` file to read for each area. New agent steps need a trace span and must pass their context on (`docs/agents/tracing.md`). Do not add release notes or status text to this file.
<!-- shared-agent-rules:end -->
