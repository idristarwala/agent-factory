# Releasing

Releases are tag-driven. The workflow is `.github/workflows/release.yml`.

## Tag a release

1. Confirm CI is green on `main`: Go tests, PostgreSQL tests, web typecheck and build, binary quickstart, `python3 scripts/check_agent_docs.py`, SDK tests, Windows tests, and the evaluate job. Evaluate checks out full git history and tags, then runs `python3 benchmarks/proveit/smoke.py`, generality, the pack guard, offline learning-curve replay, and `python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/vX.Y.Z --commit "$(git rev-parse HEAD)"`. That commit check is the same gate the release workflow uses. Refresh public-benchmark status with `python3 benchmarks/phase13/harness/release_sweep.py`. That command writes local files only and does not upload to a leaderboard.
2. Freeze the release candidate. Run the Prove It pre-release sweep on that candidate, then commit the versioned scorecard under `benchmarks/proveit/scorecards/vX.Y.Z/` and the stable link `benchmarks/PROVEIT_SCORECARD.md`.
3. Verify `python3 benchmarks/proveit/reproduce.py --verify benchmarks/proveit/scorecards/vX.Y.Z --commit "$(git rev-parse HEAD)"` from a full clone. The tagged commit must contain the evaluated candidate scorecard, or contain that candidate as an ancestor. A missing, incomplete, inconsistent, or gate-failing scorecard blocks publication. A shallow checkout cannot prove the ancestor relationship.
4. Tag `vX.Y.Z` on the commit you want to publish.
5. Push the tag. The release workflow starts on `v*.*.*`.

```bash
git checkout main
git pull origin main
git tag -a v0.2.0 -m "v0.2.0"
git push origin v0.2.0
```

## Publish an existing tag

If a tag is already on the intended commit and the GitHub Release is missing, dispatch the release workflow from `main` with that tag. Do not move or delete the tag.

```bash
gh workflow run release.yml --ref main -f tag=v1.3.0
```

The dispatch checks out the named tag with full history, builds binaries for that tag, runs the same Prove It gates, and publishes the GitHub Release for the existing tag.

## What the workflow does

1. Checks out the tagged commit with full history and tags (`fetch-depth: 0`, `fetch-tags: true`).
2. Builds the operator UI with `npm ci && npm run typecheck && npm run build`.
3. Copies `web/dist` into `internal/webui/dist` so `go:embed` includes the real SPA.
4. Sets `VERSION` from the tag with the leading `v` stripped, and `COMMIT` from the first seven characters of the tagged commit.
5. Builds static binaries with:

```bash
CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build \
  -ldflags "-X main.version=${VERSION} -X main.commit=${COMMIT}" \
  -o dist/agent-factory-${os}-${arch} \
  ./cmd/agent-factory
```

Targets: linux, darwin, and windows on amd64 and arm64. Windows artifacts use a `.exe` suffix.

6. Runs `./dist/agent-factory-linux-amd64 version` and requires `agent-factory ${VERSION} (${COMMIT})`.
7. Runs the Prove It offline release gates: sealed-holdout policy, baseline smoke, the FDR gate, generality, the pack guard, learning-curve replay, and public-benchmark status. A domain or pooled FDR above 5%, missing holdout results, or a reused release seed blocks publication.
8. Verifies the committed Prove It scorecard for the tagged version with `--commit` set to the tagged commit. The workflow fails if the scorecard is missing, incomplete, inconsistent with its CSVs, leaking secrets or sealed labels, or failing a blocking gate. The tagged commit must match the evaluated candidate or contain it as an ancestor. Full history is required for that ancestor check.
9. Writes `SHA256SUMS`, copies `LICENSE`, attaches the scorecard and CSVs, and publishes the GitHub release.

Local builds use the same flags through the Makefile:

```bash
make build VERSION=0.2.0
./agent-factory version
```

Default `VERSION` is `dev` and default `COMMIT` is the short git SHA, or `none`.

## Verify a download

```bash
sha256sum -c SHA256SUMS
./agent-factory version
./agent-factory quickstart
./agent-factory load-domain examples/product-grouping
```

`quickstart` embeds the starter domains, so it runs from any working directory. `serve` requires the embedded UI; a binary built without copying `web/dist` into `internal/webui/dist` refuses to start.
