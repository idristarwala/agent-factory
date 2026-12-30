#!/usr/bin/env python3
"""Fail if OpenAPI request/response schemas are bare untyped objects."""

from __future__ import annotations

import json
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
SPEC = json.loads((ROOT / "internal" / "openapi" / "openapi.json").read_text(encoding="utf-8"))


def schema_of(node: dict) -> dict:
    content = node.get("content") or {}
    app = content.get("application/json") or {}
    return app.get("schema") or {}


def untyped(schema: dict) -> bool:
    if not schema or "$ref" in schema:
        return False
    if schema.get("type") != "object":
        return False
    return "properties" not in schema and "additionalProperties" not in schema


def main() -> int:
    errors: list[str] = []
    for path, item in (SPEC.get("paths") or {}).items():
        for method, op in item.items():
            if not isinstance(op, dict):
                continue
            if "requestBody" in op and untyped(schema_of(op["requestBody"])):
                errors.append(f"{method.upper()} {path} requestBody is untyped")
            ok = (op.get("responses") or {}).get("200") or {}
            if untyped(schema_of(ok)):
                errors.append(f"{method.upper()} {path} 200 response is untyped")
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print("openapi typed schemas passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
