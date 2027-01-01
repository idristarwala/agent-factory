#!/usr/bin/env python3
"""Merge Go coverprofiles that use the same mode into one profile."""

from __future__ import annotations

import pathlib
import sys


def merge(paths: list[pathlib.Path], dest: pathlib.Path) -> None:
    mode = None
    blocks: dict[str, tuple[int, int]] = {}
    for path in paths:
        lines = path.read_text(encoding="utf-8").splitlines()
        if not lines:
            raise SystemExit(f"{path} is empty")
        header = lines[0]
        if not header.startswith("mode:"):
            raise SystemExit(f"{path} is missing a coverprofile mode line")
        this_mode = header.split(":", 1)[1].strip()
        if mode is None:
            mode = this_mode
        elif this_mode != mode:
            raise SystemExit(f"{path} mode {this_mode} != {mode}")
        for raw in lines[1:]:
            if not raw:
                continue
            parts = raw.rsplit(" ", 2)
            if len(parts) != 3:
                raise SystemExit(f"{path} has a malformed line: {raw}")
            location, stmts_s, count_s = parts
            stmts = int(stmts_s)
            count = int(count_s)
            prev = blocks.get(location)
            if prev is None:
                blocks[location] = (stmts, count)
                continue
            if prev[0] != stmts:
                raise SystemExit(f"{location} statement count changed across profiles")
            blocks[location] = (stmts, prev[1] + count)
    if mode is None:
        raise SystemExit("no coverprofiles to merge")
    out = [f"mode: {mode}"]
    for location in sorted(blocks):
        stmts, count = blocks[location]
        out.append(f"{location} {stmts} {count}")
    dest.write_text("\n".join(out) + "\n", encoding="utf-8")


def main() -> int:
    if len(sys.argv) < 3:
        print("usage: merge_coverage.py <dest> <profile>...", file=sys.stderr)
        return 2
    dest = pathlib.Path(sys.argv[1])
    paths = [pathlib.Path(p) for p in sys.argv[2:]]
    merge(paths, dest)
    return 0


if __name__ == "__main__":
    sys.exit(main())
