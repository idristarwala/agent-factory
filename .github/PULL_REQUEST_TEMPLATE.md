## Summary

<!-- What changes for the user, and why. -->

Closes #

- **Built by:** <!-- Claude, Grok, Codex, or other -->
- **Reviewer:** Antigravity <!-- if Antigravity built this, name another agent -->

## Handoff

- **Done:**
- **Left to do:** <!-- "Nothing" when ready for review -->
- **Failed or not tried:** <!-- failing checks, dead ends, anything you could not test -->
- **Look closely at:** <!-- the riskiest files or decisions -->

## Test plan

Tick only what you ran on the latest commit. Next to anything unticked, say why.

- [ ] `go vet ./...`
- [ ] `go test -race ./...`
- [ ] `cd web && npm ci && npm run typecheck && npm run build`
- [ ] `./agent-factory quickstart`
- [ ] `python3 scripts/check_agent_docs.py`

## Before asking for review

- [ ] No other open pull request changes the same files, or the overlap is explained above
- [ ] Up to date with `main`, and CI is green
- [ ] `gemini-review` label added, unless Antigravity built this
- [ ] No release notes or status text added to `CLAUDE.md`, `GEMINI.md`, or other pointer files
