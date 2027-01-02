## Summary

<!-- What changes for the user, and why. -->

Closes #

- **Built by:** <!-- Claude, Grok, Codex, or other -->
- **Reviewer:** <!-- Claude reviews Grok's pull requests. Grok reviews Claude's. -->

## Handoff

- **Done:**
- **Left to do:** <!-- "Nothing" when ready for review -->
- **Failed or not tried:** <!-- failing checks, dead ends, anything you could not test -->
- **Look closely at:** <!-- the riskiest files or decisions -->
- **Self-review:** <!-- the commit you read, what you found and fixed, what you could not check; see .agents/skills/self-review/SKILL.md -->

## Test plan

Tick only what you ran on the latest commit. Next to anything unticked, say why.

- [ ] `make precheck` or `bash scripts/precheck.sh`
- [ ] `go vet ./...`
- [ ] `go test -race ./...`
- [ ] `cd web && npm ci && npm run typecheck && npm run build`
- [ ] `./agent-factory quickstart`
- [ ] `python3 scripts/check_agent_docs.py`

## Precheck summary

<!-- Post it with `python3 scripts/attest.py post --pr <number>`, or paste the whole comment text here, including its json block. -->

## Before asking for review

- [ ] No other open pull request changes the same files, or the overlap is explained above
- [ ] Self-review done on the full diff, and its result is in the Handoff section
- [ ] Benchmark, fixture, or scoring change: followed `.agents/skills/benchmark-integrity/SKILL.md` (or not applicable)
- [ ] Passing `make precheck` summary for the latest commit posted
- [ ] No guard file changed (`python3 scripts/guard.py check`), or this pull request changes nothing else and has the `guard-change` label
- [ ] Up to date with `main`, and CI is green
- [ ] `Ready for review: <full sha>` commented, and the other agent named as reviewer
- [ ] No release notes or status text added to `CLAUDE.md`, `GEMINI.md`, or other pointer files
