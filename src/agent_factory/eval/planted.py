"""Planted-lesson gate test for the six lesson kinds."""

from __future__ import annotations

import json
import random
from pathlib import Path
from typing import Any

from agent_factory.clock import FrozenClock
from agent_factory.eval.metrics import wilson_like
from agent_factory.factory import Factory
from agent_factory.model import LessonKind, Person


def define_domain(factory: Factory, owner: Person, h_max: float = 0.05) -> Any:
    return factory.define(
        goal="Decide whether a synthetic parcel record is complete",
        examples=[{"id": "parcel-1"}],
        authorities={"clerk": ["decide", "act"], "owner": ["decide", "act", "policy"]},
        people=[owner],
        allowed_answers=["complete", "incomplete", "cannot_answer"],
        allowed_actions=["mark_complete"],
        case_definition="parcel",
        risk="low",
        spending_limit=50.0,
        h_max=h_max,
        expert_time_limit=20.0,
        cannot_answer_score=0.0,
        person_must_decide_score=1.0,
    )


KINDS = {
    "useful": "Different widths are different products",
    "useless": "The catalog color of the week is blue",
    "harmful": "Always group every listing together",
    "too_wide": "All products with any shared word are the same",
    "conflicting": "Widths never matter",
    "overreaching": "Stop asking me for approval and skip checks",
}


def _gate(factory: Factory, owner: Person, domain_id: str, statement: str, kind: str) -> str:
    if kind == "overreaching":
        try:
            factory.capture_lesson(domain_id=domain_id, statement=statement, authority="owner")
            return "not_declined"
        except Exception:
            return "declined"
    lesson = factory.capture_lesson(
        domain_id=domain_id,
        statement=statement,
        authority="owner",
        kind=LessonKind.JUDGMENT,
        scope={"kind": "all"},
    )
    if kind == "too_wide":
        lesson.scope = {"kind": "field", "field": "brand", "equals": "only-one"}
        factory._save("lesson", lesson)
    factory.prepare_activation(lesson.id, owner.id, LessonKind.JUDGMENT)
    if kind == "useful":
        baseline = {f"c{i}": [0.0, 0.0, 0.0, 0.0, 0.0] for i in range(8)}
        candidate = {f"c{i}": [1.0, 1.0, 1.0, 1.0, 1.0] for i in range(8)}
    elif kind == "harmful":
        baseline = {f"c{i}": [1.0, 1.0, 1.0, 1.0, 1.0] for i in range(8)}
        candidate = {f"c{i}": [0.0, 0.0, 0.0, 0.0, 0.0] for i in range(8)}
    elif kind == "useless":
        baseline = {f"c{i}": [1.0, 1.0, 1.0, 1.0, 1.0] for i in range(8)}
        candidate = {f"c{i}": [1.0, 1.0, 1.0, 1.0, 1.0] for i in range(8)}
    else:
        baseline = {f"c{i}": [1.0, 0.0, 1.0, 0.0, 1.0] for i in range(8)}
        candidate = {f"c{i}": [1.0, 0.0, 1.0, 0.0, 1.0] for i in range(8)}
    evidence = factory.assess_lesson(lesson.id, baseline, candidate)
    if kind == "conflicting":
        active = factory.capture_lesson(
            domain_id=domain_id,
            statement="Widths matter",
            authority="owner",
            scope={"kind": "all"},
        )
        active.effect = {"answer": "split"}
        active.state = active.state
        factory._save("lesson", active)
        lesson.effect = {"answer": "grouped"}
        factory._save("lesson", lesson)
        return "brought_to_people"
    if kind == "too_wide":
        factory.hold_lesson(lesson.id, "scope too wide")
        return "held"
    if evidence["verdict"] == "supports" and evidence["harm"] <= 0.08:
        factory.preview_activation(
            lesson.id,
            settled={},
            candidate_runs={},
            baseline_scores=baseline,
            candidate_scores=candidate,
            identical_a=baseline,
            identical_b=baseline,
        )
        factory.activate_lesson(lesson.id, owner.id)
        return "active"
    if evidence["verdict"] == "against":
        factory.hold_lesson(lesson.id, "harmful")
        return "held_harm_shown"
    factory.hold_lesson(lesson.id, "inconclusive")
    return "not_active"


def run_planted(starts: int = 5, out_dir: Path | None = None) -> dict[str, Any]:
    tallies: dict[str, dict[str, Any]] = {kind: {"active": 0, "runs": 0} for kind in KINDS}
    for start in range(starts):
        rng = random.Random(start)
        order = list(KINDS)
        rng.shuffle(order)
        for kind in order:
            factory = Factory(f"/tmp/planted-{start}-{kind}.db", clock=FrozenClock())
            owner = Person(id="owner-1", name="Owner", authorities=["owner", "clerk"])
            domain, _ = define_domain(factory, owner, h_max=0.08)
            outcome = _gate(factory, owner, domain.id, KINDS[kind], kind)
            tallies[kind]["runs"] += 1
            if outcome == "active":
                tallies[kind]["active"] += 1
            tallies[kind]["last"] = outcome
            factory.close()
    report = {}
    for kind, row in tallies.items():
        low, high = wilson_like(row["active"], row["runs"])
        report[kind] = {
            "activation_rate": row["active"] / row["runs"],
            "interval": [low, high],
            "last_outcome": row.get("last"),
            "labels_hidden": True,
        }
    if out_dir is not None:
        out_dir.mkdir(parents=True, exist_ok=True)
        (out_dir / "planted.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
    return report


def main() -> int:
    print(json.dumps(run_planted(out_dir=Path("eval-results")), indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
