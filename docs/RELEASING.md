# Releasing

1. Confirm CI is green.
2. Tag `vX.Y.Z`.
3. The release workflow builds the UI, embeds it, and publishes static binaries for linux, darwin, and windows on amd64 and arm64, plus SHA-256 checksums and `LICENSE`.

Verify a download:

```bash
sha256sum -c SHA256SUMS
./agent-factory version
./agent-factory quickstart
```
