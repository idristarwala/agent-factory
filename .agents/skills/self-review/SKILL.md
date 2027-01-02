---
name: self-review
description: Review your own full diff the way the other agent will, before commenting Ready for review.
---

# Self-review

Do this on your own pull request before you comment `Ready for review: <full sha>`. Read the whole diff, not your memory of it:

```bash
git fetch origin main && git diff origin/main...HEAD
```

Go in this order, which is the reviewer's order. Fix what you find, then start again at step 1 on the new diff.

1. **Invariants.** Take each invariant in `AGENTS.md` and name the lines in the diff that touch it. `docs/agents/invariants.md` says which ones a check covers and which ones only a reader can catch.
2. **Behaviour.** Reread the linked issue. Point to the test for every acceptance point. If storage is involved, run the tests on both SQLite and PostgreSQL. Break the code on purpose once and see the new test fail.
3. **Interruption and repeat.** Stop the change after each step that writes or spends. Resume it. Run it twice. Then try a crash, a timeout, an empty model answer, and two workers at once. Nothing may be charged, sent, or created twice, and nothing finished may be lost.
4. **Refusals and authority.** Show that feedback, lessons, and model output cannot widen what the factory may do. Look for a second way around each approval hold, such as another route, another mode, or a standing permission.
5. **Data exposure.** Check API responses, logs, and error messages for held-out cases, secrets, personal data, and other tenants' data.
6. **Generated files and docs.** Check `internal/openapi/openapi.json`, the coverage floors in `tools/`, the area's file in `docs/agents/`, and `CHANGELOG.md` under Unreleased.
7. **Benchmarks.** If the change touches a benchmark, a fixture, or scoring, follow `.agents/skills/benchmark-integrity/SKILL.md`.

## Write it down

Fill in the **Self-review** line of the Handoff section: the commit you read, what you found and fixed, and what you could not check. "Nothing found" is fine when it is true. Say which steps did not apply.

```text
- **Self-review:** at 1a2b3c4. Step 3 found that a second resume charged the build again, fixed in 1a2b3c4 with a test. Step 7 does not apply. Not checked: Windows.
```

## When a review finds something this missed

If a reviewer raises the same kind of blocking finding a second time, add it here or to the area's `docs/agents/` file in the pull request that fixes it. Describe the kind of mistake, not the one case.

Mistakes seen more than once:

- A stopped build that could not resume, or that lost finished work or charged again (#841).
- A hold for a person that another path decided anyway (#839).
- Planted rows that the agent could tell apart from real ones (#844 to #847).
- A check that reported success because an earlier command's failure was ignored (#852).
