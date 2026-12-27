"""Command-line entry for operators. The record is readable without engineering tools."""

from __future__ import annotations

import argparse
import json
from pathlib import Path

from agent_factory.factory import Factory
from agent_factory.telemetry import telemetry_opted_in


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="agent-factory")
    parser.add_argument("--db", default=".agent-factory/factory.db")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("status", help="show case counts and telemetry consent")
    explain = sub.add_parser("explain", help="explain a proposal, decision, or action")
    explain.add_argument("subject_id")
    args = parser.parse_args(argv)
    path = Path(args.db)
    path.parent.mkdir(parents=True, exist_ok=True)
    factory = Factory(path)
    try:
        if args.command == "status":
            print(
                json.dumps(
                    {
                        "counts": factory.case_counts(),
                        "telemetry_opted_in": telemetry_opted_in(),
                    },
                    indent=2,
                )
            )
            return 0
        if args.command == "explain":
            print(json.dumps(factory.explain(args.subject_id), indent=2, default=str))
            return 0
    finally:
        factory.close()
    return 1
