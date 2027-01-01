#!/usr/bin/env python3
"""Fail if git tracks hashed UI bundles or the committed UI is not the placeholder."""

from __future__ import annotations

import pathlib
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
DIST = "internal/webui/dist"
PLACEHOLDER = f"{DIST}/placeholder.html"


def tracked_files() -> list[str]:
    out = subprocess.check_output(["git", "ls-files", DIST], cwd=ROOT, text=True)
    return [line.strip() for line in out.splitlines() if line.strip()]


def main() -> int:
    tracked = tracked_files()
    extra = [path for path in tracked if path != PLACEHOLDER]
    if extra:
        print("hashed or extra UI files are committed:", file=sys.stderr)
        for path in extra:
            print(f"  {path}", file=sys.stderr)
        return 1
    if PLACEHOLDER not in tracked:
        print("internal/webui/dist/placeholder.html must stay committed so go build works without Node", file=sys.stderr)
        return 1
    text = subprocess.check_output(["git", "show", f":{PLACEHOLDER}"], cwd=ROOT, text=True)
    if "UI_PLACEHOLDER" not in text:
        print("committed internal/webui/dist/placeholder.html must contain UI_PLACEHOLDER", file=sys.stderr)
        return 1
    if "/assets/" in text:
        print("placeholder must not reference hashed asset bundles", file=sys.stderr)
        return 1
    print("git tracks only the UI placeholder")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
