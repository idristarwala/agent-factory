#!/usr/bin/env python3
"""Fail if aggregate Go line coverage drops below tools/coverage_floor.txt."""

from __future__ import annotations

import pathlib
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
FLOOR_PATH = ROOT / "tools" / "coverage_floor.txt"


def main() -> int:
    floor = float(FLOOR_PATH.read_text(encoding="utf-8").strip() or "0")
    profile = ROOT / "coverage.out"
    listed = subprocess.run(
        ["go", "list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}", "./..."],
        cwd=ROOT,
        check=True,
        capture_output=True,
        text=True,
    )
    pkgs = [p for p in listed.stdout.split() if p and not p.endswith("/internal/engine")]
    cmd = ["go", "test", "-coverprofile", str(profile), "-count=1", *pkgs]
    proc = subprocess.run(cmd, cwd=ROOT)
    if proc.returncode != 0:
        return proc.returncode
    cover = subprocess.run(
        ["go", "tool", "cover", "-func", str(profile)],
        cwd=ROOT,
        check=True,
        capture_output=True,
        text=True,
    )
    total = 0.0
    for line in cover.stdout.splitlines():
        if line.startswith("total:"):
            total = float(line.split()[-1].rstrip("%"))
    print(f"coverage {total:.2f}% floor {floor:.2f}%")
    if total + 1e-9 < floor:
        print("coverage dropped below the recorded floor", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
