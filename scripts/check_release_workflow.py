#!/usr/bin/env python3
"""Fail if release.yml hashes artifacts before scorecard files are copied."""

from __future__ import annotations

import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
TEXT = (ROOT / ".github" / "workflows" / "release.yml").read_text(encoding="utf-8")


def main() -> int:
    hash_at = TEXT.find("SHA256SUMS")
    scorecard_at = TEXT.find("dist/proveit-scorecard")
    if hash_at < 0 or scorecard_at < 0:
        print("release.yml is missing SHA256SUMS or scorecard copy", file=sys.stderr)
        return 1
    if hash_at < scorecard_at:
        print("SHA256SUMS is computed before scorecard artifacts are copied", file=sys.stderr)
        return 1
    if "sha256sum *" in TEXT or "duplicate release asset name" not in TEXT or "{path.name}" not in TEXT:
        print("SHA256SUMS must list published asset basenames and reject duplicate names", file=sys.stderr)
        return 1
    if "body_path:" not in TEXT or "docs/release-notes/" not in TEXT:
        print("release.yml must publish docs/release-notes/<tag>.md", file=sys.stderr)
        return 1
    if "scripts/check_embedded_ui.py" not in TEXT or "web/dist" not in TEXT:
        print("release.yml must check that release binaries embed the UI built from current source", file=sys.stderr)
        return 1
    print("release workflow hashes artifacts after scorecard copy")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
