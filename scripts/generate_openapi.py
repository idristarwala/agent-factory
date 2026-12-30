#!/usr/bin/env python3
"""Generate the embedded OpenAPI 3.1 document from Go structs and the route catalog."""

from __future__ import annotations

import pathlib
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]


def main() -> int:
    return subprocess.call(["go", "run", "./cmd/openapi-gen"], cwd=ROOT)


if __name__ == "__main__":
    raise SystemExit(main())
