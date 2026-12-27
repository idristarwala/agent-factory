# Releasing

## CI gates

Pull requests and pushes to `main` run these stable check names:

- `lint` — `ruff check`
- `format` — `ruff format --check`
- `typecheck` — `mypy`
- `test` — unit and integration tests, including the 24 property tests
- `property-tests` — the external property suite on its own
- `quickstart` — keyless synthetic smoke test
- `package` — build sdist and wheel, then install each in a clean environment

Recommended branch protection requires all of those checks.

## Evaluation

`.github/workflows/evaluation.yml` runs on `main`, weekly, and on demand.
It writes `eval-results/` and uploads that directory as the
`evaluation-report` artifact.

## Release

Tag a version as `vMAJOR.MINOR.PATCH`. The release workflow:

1. Runs the full gate.
2. Builds wheel and sdist.
3. Writes SHA-256 checksums.
4. Installs the wheel in a clean environment.
5. Creates a GitHub Release with generated notes and the build artifacts.

Publishing to an external package registry is optional and is not enabled.
A tag release succeeds with `GITHUB_TOKEN` alone.

`workflow_dispatch` builds and checks artifacts without creating a release
unless the run is on a version tag.
