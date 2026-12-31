# Copilot instructions

<!-- shared-agent-rules:start -->
## Rules for every agent

Several agents share this repository. Antigravity reviews, any other agent can build, and any building agent (Claude, Grok, Codex) may merge when CI is green, no review thread is unresolved, and the latest commit has Antigravity's `Review by <agent> at <commit>: ready to merge` comment. Nobody merges a pull request they reviewed. Read "Working with other agents", "Code Review Rules", and "Invariants" at the top of the root `AGENTS.md` before you change or review anything. If this file and `AGENTS.md` disagree, `AGENTS.md` wins.

**If you are building**

1. Take one GitHub issue that nobody has claimed, and check that no open pull request changes the same files.
2. Claim it with an issue comment: `Claimed by <agent>, branch <branch>`. Add your own agent label to the issue and the pull request.
3. Work on your own branch from the latest `main`. Never push to `main` or to another agent's branch.
4. Open a draft pull request early and keep its Handoff section current.
5. When CI is green, mark it ready, comment `Ready for review: <commit>`, and add the `gemini-review` label. Never skip or weaken a test to get there.

**If you are reviewing**

Antigravity's queue is the open pull requests labeled `gemini-review`.

1. Never review your own work. If Antigravity built the change, another agent reviews it.
2. Read the issue, the full diff, and the CI results, and run the tests for the changed packages.
3. Put each problem in an inline comment that starts with `Blocking:` or `Optional:`. Do not push fixes to the author's branch.
4. Finish with `Review by <agent> at <commit>: ready to merge` or `Review by <agent> at <commit>: changes needed`, then remove the `gemini-review` label.

`AGENTS.md` also lists the build and test commands and which `docs/agents/` file to read for each area. Do not add release notes or status text to this file.
<!-- shared-agent-rules:end -->
