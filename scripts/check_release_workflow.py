#!/usr/bin/env python3
"""Fail if release.yml hashes artifacts before scorecard files are copied."""

from __future__ import annotations

import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
TEXT = (ROOT / ".github" / "workflows" / "release.yml").read_text(encoding="utf-8")


def main() -> int:
    hash_at = TEXT.find("sha256sum")
    scorecard_at = TEXT.find("dist/proveit-scorecard")
    if hash_at < 0 or scorecard_at < 0:
        print("release.yml is missing sha256sum or scorecard copy", file=sys.stderr)
        return 1
    if hash_at < scorecard_at:
        print("SHA256SUMS is computed before scorecard artifacts are copied", file=sys.stderr)
        return 1
    if "sha256sum *" in TEXT or "find . -type f ! -name SHA256SUMS" not in TEXT:
        print("SHA256SUMS must hash regular files only; a directory argument fails the release job", file=sys.stderr)
        return 1
    print("release workflow hashes artifacts after scorecard copy")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
