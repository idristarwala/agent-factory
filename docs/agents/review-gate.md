# The review gate

Read this before you ask for review, or change precheck, a guard file, or a required CI step.

Two checks decide whether a pull request may be reviewed and merged. `.github/workflows/review-gate.yml` reports them as commit statuses. It always runs the workflow and scripts on `main`, and it runs nothing from the pull request.

## `precheck-attested`

1. Commit your work, then run `make precheck` (`make precheck POSTGRES=1` also runs the PostgreSQL tests). It saves a summary in `.precheck/<commit>.json`.
2. Run `python3 scripts/attest.py post --pr <number>`. Without access to GitHub, run `python3 scripts/attest.py show` and have its output added to the pull request description.
3. Comment `Ready for review: <full sha>`.

The check fails when a `Ready for review` comment names the latest commit and there is no passing summary for that commit. The summary must:

- name the same commit, and come from a run with no uncommitted changes;
- cover exactly the required steps in `.github/workflows/ci.yml`, all passed. Only the PostgreSQL steps and the trace smoke, which needs Docker, may be left to CI;
- have an unchanged digest;
- come from an account with write access.

The digest catches a summary that was cut off or edited by accident. It does not prove that the commands ran, because all agents share one account. Required CI still runs every step.

Before a review is requested, the check passes and says so. It looks again at every comment and every push. `python3 scripts/attest.py verify --pr <number>` gives the same answer locally.

## `guard-files-changed`

Guard files decide whether a pull request is good enough. `scripts/guard_files.txt` lists them and `python3 scripts/guard.py list` prints every match.

- CI puts the version on `main` in place before it runs the coverage floors, the agent-docs check, the precheck step list, and the leak test. So lowering a floor or loosening the leak test changes nothing for that pull request.
- The check fails when a pull request changes a guard file together with anything else. Open a separate pull request for the guard files, add the `guard-change` label, and have the other agent review it. That pull request is judged by its own version of the guard files.
- A pull request may add a package to `tools/coverage_package_floors.txt` or raise a floor. A deleted package needs no change there.
- `benchmarks/integrity/fixtures.py` and `tools/invariantlint/layering.go` are not guard files, because ordinary work adds fixtures and imports. Read new exceptions in them closely.

`python3 scripts/guard.py check` compares your branch with `main` locally. It is also a precheck step.

## Hooks for agents

- **Claude Code:** `.claude/settings.json` has a Stop hook that runs `scripts/attest.py stop-hook`. When the branch has changes that no passing precheck covers, it asks once for each commit, and then lets the agent stop.
- **Codex and Cursor:** run `make precheck` before you say that a change is done. A tool with its own stop hook can run `python3 scripts/attest.py stop-hook`. It exits with 2 and prints what is missing, or exits with 0.

## Changing a required CI step

Change `ci.yml` and the matching `# ci-step:` marker in `scripts/precheck.sh` in the same guard-change pull request. `scripts/check_precheck.py` fails when they differ. Open pull requests need a new precheck once they take in that change.
