#!/usr/bin/env python3
"""Fail if aggregate or per-package Go line coverage drops below the recorded floors."""

from __future__ import annotations

import pathlib
import subprocess
import sys
from collections import defaultdict

ROOT = pathlib.Path(__file__).resolve().parents[1]
FLOOR_PATH = ROOT / "tools" / "coverage_floor.txt"
PACKAGE_FLOOR_PATH = ROOT / "tools" / "coverage_package_floors.txt"
MODULE = "github.com/idristarwala/agent-factory/"
# Packages with no tests. A new untested package must be added here or given tests.
NO_TEST_EXEMPT = {
    "cmd/openapi-gen",
    "examples",
    "pkg/source",
}
# Engine tests run in shards and do not write the CI coverage profile.
COVERAGE_EXEMPT = {
    "internal/engine",
}


def run_tests(profile: pathlib.Path) -> int:
    listed = subprocess.run(
        ["go", "list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}", "./..."],
        cwd=ROOT,
        check=True,
        capture_output=True,
        text=True,
    )
    pkgs = [p for p in listed.stdout.split() if p and not p.endswith("/internal/engine")]
    return subprocess.run(["go", "test", "-coverprofile", str(profile), "-count=1", *pkgs], cwd=ROOT).returncode


def package_name(path: str) -> str:
    trimmed = path[len(MODULE) :] if path.startswith(MODULE) else path
    return str(pathlib.PurePosixPath(trimmed).parent)


def package_coverage(profile: pathlib.Path) -> dict[str, float]:
    statements: dict[str, int] = defaultdict(int)
    covered: dict[str, int] = defaultdict(int)
    for line in profile.read_text(encoding="utf-8").splitlines():
        if not line or line.startswith("mode:"):
            continue
        parts = line.rsplit(" ", 2)
        if len(parts) != 3:
            continue
        location, num_stmt_s, count_s = parts
        file_path = location.split(":", 1)[0]
        num_stmt = int(num_stmt_s)
        count = int(count_s)
        pkg = package_name(file_path)
        statements[pkg] += num_stmt
        if count > 0:
            covered[pkg] += num_stmt
    out: dict[str, float] = {}
    for pkg, total in statements.items():
        out[pkg] = 0.0 if total == 0 else 100.0 * covered[pkg] / total
    return out


def read_package_floors() -> dict[str, float]:
    floors: dict[str, float] = {}
    if not PACKAGE_FLOOR_PATH.exists():
        return floors
    for raw in PACKAGE_FLOOR_PATH.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        name, value = line.split()
        floors[name] = float(value)
    return floors


def main() -> int:
    floor = float(FLOOR_PATH.read_text(encoding="utf-8").strip() or "0")
    profile = ROOT / "coverage.out"
    if len(sys.argv) > 1:
        # CI passes the profile its race run already wrote, so the tests run once.
        profile = pathlib.Path(sys.argv[1]).resolve()
    else:
        code = run_tests(profile)
        if code != 0:
            return code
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
    failed = False
    if total + 1e-9 < floor:
        print("coverage dropped below the recorded floor", file=sys.stderr)
        failed = True
    measured = package_coverage(profile)
    floors = read_package_floors()
    for pkg, want in sorted(floors.items()):
        got = measured.get(pkg)
        if got is None:
            print(f"{pkg} coverage missing from profile; floor {want:.1f}%", file=sys.stderr)
            failed = True
            continue
        print(f"{pkg} coverage {got:.1f}% floor {want:.1f}%")
        if got + 1e-9 < want:
            print(f"{pkg} coverage dropped below the recorded floor", file=sys.stderr)
            failed = True
    for pkg in sorted(measured):
        if pkg not in floors and pkg not in COVERAGE_EXEMPT:
            print(f"{pkg} has coverage but no floor in tools/coverage_package_floors.txt", file=sys.stderr)
            failed = True
    listed = subprocess.run(
        ["go", "list", "-f", "{{.ImportPath}}\t{{len .TestGoFiles}}\t{{len .XTestGoFiles}}", "./..."],
        cwd=ROOT,
        check=True,
        capture_output=True,
        text=True,
    )
    for line in listed.stdout.splitlines():
        path, tests, xtests = line.split("\t")
        pkg = path[len(MODULE) :] if path.startswith(MODULE) else path
        if int(tests) or int(xtests):
            continue
        if pkg not in NO_TEST_EXEMPT:
            print(f"{pkg} has no tests and is not on the coverage exemption list", file=sys.stderr)
            failed = True
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
