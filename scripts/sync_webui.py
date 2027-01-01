#!/usr/bin/env python3
"""Copy the built operator UI into internal/webui/dist without touching the placeholder."""

from __future__ import annotations

import argparse
import pathlib
import shutil
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
DIST = ROOT / "internal" / "webui" / "dist"
PLACEHOLDER = DIST / "placeholder.html"
WEB_DIST = ROOT / "web" / "dist"


def keep_placeholder() -> None:
    DIST.mkdir(parents=True, exist_ok=True)
    if not PLACEHOLDER.is_file():
        raise SystemExit("internal/webui/dist/placeholder.html is missing")
    for path in DIST.iterdir():
        if path.name == "placeholder.html":
            continue
        if path.is_dir():
            shutil.rmtree(path)
        else:
            path.unlink()


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--clean", action="store_true", help="remove generated UI files and keep the placeholder")
    args = parser.parse_args()
    keep_placeholder()
    if args.clean:
        print("kept internal/webui/dist/placeholder.html")
        return 0
    if not (WEB_DIST / "index.html").is_file():
        print("web/dist/index.html is missing; build the UI first", file=sys.stderr)
        return 1
    for path in WEB_DIST.iterdir():
        target = DIST / path.name
        if path.is_dir():
            shutil.copytree(path, target)
        else:
            shutil.copy2(path, target)
    print("copied web/dist into internal/webui/dist")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
