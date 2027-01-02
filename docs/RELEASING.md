# Releasing

A release starts from a tag. The workflow in `.github/workflows/release.yml` builds the binaries, runs the release gates, and publishes the GitHub release.

## Before you tag

1. Confirm that CI, Windows, and Evaluation are all green on the commit of `main` that you will tag. The Windows tests and part of Evaluation do not run on most pull requests. If a newer commit replaced that run, start the workflow by hand from the Actions tab.
2. Move the entries under **Unreleased** in `CHANGELOG.md` to the new version, and write `docs/release-notes/vX.Y.Z.md`. The workflow publishes that file as the release notes.
3. Generate the scorecard and check it from a full clone:

   ```bash
   make release-prep VERSION=X.Y.Z
   python3 benchmarks/proveit/reproduce.py \
     --verify benchmarks/proveit/scorecards/vX.Y.Z --commit "$(git rev-parse HEAD)"
   ```

   This makes no model calls. To record a different commit, set `SCORECARD_COMMIT`.
4. Commit `benchmarks/proveit/scorecards/vX.Y.Z/` and `benchmarks/PROVEIT_SCORECARD.md` through a pull request.

## Tag

Tag the merged commit and push the tag:

```bash
git checkout main
git pull origin main
git tag -a vX.Y.Z -m "vX.Y.Z"
git push origin vX.Y.Z
```

The tag must match `vX.Y.Z`, and its tree must contain the scorecard for that version.

## What the workflow does

1. Checks out the tag with full history.
2. Builds the web UI from the tagged source, copies it into `internal/webui/dist`, embeds it in the binary, and checks that the Linux binary serves that build.
3. Builds static binaries for Linux, macOS, and Windows on amd64 and arm64, with the version and commit set through `-ldflags`.
4. Runs the release gates: sealed holdouts, baselines, false discoveries, generality, the domain-pack guard, learning curves, and public benchmark status.
5. Verifies the scorecard. The recorded commit must be the tagged commit, one of its ancestors, or a commit with the same code and data. This allows a squash merge.
6. Writes `SHA256SUMS` and publishes the release with the binaries and scorecard files.

Publication stops if a gate fails, or if the scorecard is missing, incomplete, or out of date.

## Publish an existing tag

If a tag exists but its release does not, run the workflow from `main`:

```bash
gh workflow run release.yml --ref main -f tag=vX.Y.Z
```

The binaries are built from the tag. If the tag has no scorecard, the workflow uses the one on `main`. Never move or delete a published tag. GitHub releases are immutable, so published files cannot be replaced.

## Verify a download

Download the release files into one folder, then run:

```bash
sha256sum -c SHA256SUMS
./agent-factory version
./agent-factory quickstart
```

For v1.3.3 only, first move the scorecard files into a `proveit-scorecard/` folder. The [v1.4.0 release notes](release-notes/v1.4.0.md#v133-checksum-paths) have the commands.
