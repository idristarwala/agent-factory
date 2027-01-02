## Summary

<!-- What changes for the user, and why. -->

Closes #

- **Built by:** <!-- Claude, Gemini, Codex, or other -->
- **Reviewer:** <!-- Antigravity reviews Claude's and Codex's pull requests. Claude reviews Gemini's. -->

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

<!-- Paste the summary printed by `make precheck`. -->

## Before asking for review

- [ ] No other open pull request changes the same files, or the overlap is explained above
- [ ] Self-review done on the full diff, and its result is in the Handoff section
- [ ] Benchmark, fixture, or scoring change: followed `.agents/skills/benchmark-integrity/SKILL.md` (or not applicable)
- [ ] `make precheck` summary pasted above
- [ ] Up to date with `main`, and CI is green
- [ ] `Ready for review: <full sha>` commented, the reviewer named, and `gemini-review` added when it is Antigravity
- [ ] No release notes or status text added to `CLAUDE.md`, `GEMINI.md`, or other pointer files
