"""Expert and operator CLI. Corrections are plain language; review has no default verdict."""

from __future__ import annotations

import argparse
import json
from pathlib import Path

from agent_factory.factory import Factory
from agent_factory.interface import serve
from agent_factory.model import LessonKind
from agent_factory.quickstart import run as run_quickstart
from agent_factory.telemetry import telemetry_opted_in


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="agent-factory")
    parser.add_argument("--db", default=".agent-factory/factory.db")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("status", help="health, counts, spending, unknown and failed work")
    sub.add_parser("quickstart", help="run the keyless synthetic quickstart")
    sub.add_parser("lessons", help="list lessons, including those on trial")
    explain = sub.add_parser("explain", help="explain a proposal, decision, or action")
    explain.add_argument("subject_id")
    teach = sub.add_parser("teach", help="give a correction in plain language")
    teach.add_argument("--speaker", required=True)
    teach.add_argument("--words", required=True)
    teach.add_argument("--case")
    teach.add_argument("--proposal")
    withdraw = sub.add_parser("withdraw", help="withdraw a lesson")
    withdraw.add_argument("lesson_id")
    withdraw.add_argument("--actor", required=True)
    settle = sub.add_parser("settle", help="settle an unknown action outcome")
    settle.add_argument("action_id")
    progress = sub.add_parser("progress", help="say whether quality changed")
    progress.add_argument("--domain", required=True)
    progress.add_argument("--before", type=float, required=True)
    progress.add_argument("--after", type=float, required=True)
    progress.add_argument("--cases", type=int, required=True)
    progress.add_argument("--certainty", required=True)
    web = sub.add_parser("serve", help="open the local expert and operator interface")
    web.add_argument("--port", type=int, default=8765)
    args = parser.parse_args(argv)
    if args.command == "quickstart":
        print(json.dumps(run_quickstart(), indent=2))
        return 0
    path = Path(args.db)
    path.parent.mkdir(parents=True, exist_ok=True)
    if args.command == "serve":
        serve(path, port=args.port)
        return 0
    factory = Factory(path)
    try:
        if args.command == "status":
            domains = factory.store.all_records("domain")
            spending = {
                item["id"]: factory.budget_snapshot(item["id"])
                for item in domains
                if not item.get("disabled")
            }
            print(
                json.dumps(
                    {
                        "counts": factory.case_counts(),
                        "spending": spending,
                        "permissions": factory.store.all_records("permission"),
                        "telemetry_opted_in": telemetry_opted_in(),
                    },
                    indent=2,
                )
            )
            return 0
        if args.command == "explain":
            print(json.dumps(factory.explain(args.subject_id), indent=2, default=str))
            return 0
        if args.command == "lessons":
            print(json.dumps(factory.store.all_records("lesson"), indent=2))
            return 0
        if args.command == "teach":
            feedback = factory.record_feedback(
                speaker_id=args.speaker,
                words=args.words,
                looking_at={"proposal_id": args.proposal},
                case_id=args.case,
            )
            print(
                json.dumps(
                    {"outcome": feedback.outcome, "reason": feedback.outcome_reason},
                    default=str,
                )
            )
            return 0
        if args.command == "withdraw":
            print(json.dumps(factory.withdraw_lesson(args.lesson_id, args.actor), indent=2))
            return 0
        if args.command == "settle":
            receipt = factory.settle(args.action_id)
            print(json.dumps({"outcome": receipt.outcome.value, "proof": receipt.proof}))
            return 0
        if args.command == "progress":
            print(
                json.dumps(
                    factory.improving_indicator(
                        args.domain, args.before, args.after, args.cases, args.certainty
                    ),
                    indent=2,
                )
            )
            return 0
        _ = LessonKind
    finally:
        factory.close()
    return 1
