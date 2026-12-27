"""Fifteen-minute quickstart using synthetic data and the offline provider."""

from __future__ import annotations

import json
import time
from pathlib import Path

from agent_factory.factory import Factory
from agent_factory.model import EvidenceStatus, LessonKind, Person, Sensitivity
from agent_factory.packs import load_pack_directory, shipped_pack_path
from agent_factory.sources import Lookup, MemorySource


def run(db_path: Path | None = None) -> dict[str, object]:
    started = time.perf_counter()
    path = db_path or Path(".agent-factory/quickstart.db")
    path.parent.mkdir(parents=True, exist_ok=True)
    if path.exists():
        path.unlink()
    factory = Factory(path)
    owner = Person(id="owner-1", name="Owner", authorities=["owner", "expert"])
    pack = load_pack_directory(shipped_pack_path("grouping"))
    factory.register_pack(pack)
    domain, _config = factory.define_from_pack(pack.manifest, [owner])
    fact_name = str(domain.sources[0]["name"])
    source = MemorySource()
    source.put(
        "set-1",
        Lookup(
            name=fact_name,
            status=EvidenceStatus.PRESENT,
            value=[
                {"id": "a", "model": "M1", "width": "regular"},
                {"id": "b", "model": "M1", "width": "wide"},
            ],
            sensitivity=Sensitivity.INTERNAL,
        ),
    )
    source.put(
        "set-2",
        Lookup(
            name=fact_name,
            status=EvidenceStatus.PRESENT,
            value=[
                {"id": "c", "model": "M2", "width": "regular"},
                {"id": "d", "model": "M2", "width": "wide"},
            ],
            sensitivity=Sensitivity.INTERNAL,
        ),
    )
    factory.register_source(domain.id, source)
    first = factory.admit(domain.id, "set-1")
    factory.observe(first.id, [fact_name])
    proposal = factory.propose(first.id)
    factory.check(proposal.id)
    factory.decide(proposal.id, owner.id, "accept", "looks grouped")
    feedback = factory.record_feedback(
        speaker_id=owner.id,
        words="Different widths are different products",
        looking_at={"proposal_id": proposal.id},
        case_id=first.id,
        correction="split",
    )
    lesson = factory.capture_lesson(
        domain_id=domain.id,
        statement="Different widths are different products",
        authority="owner",
        scope={"kind": "all"},
    )
    lesson.effect = {"answer": "split"}
    lesson.origin_case_id = first.id
    factory._save("lesson", lesson)
    factory.prepare_activation(lesson.id, owner.id, LessonKind.JUDGMENT)
    factory.assess_lesson(
        lesson.id,
        baseline={
            "other-1": [0, 0, 0, 0, 0],
            "other-2": [0, 0, 0, 0, 0],
            "other-3": [1, 1, 1, 1, 1],
        },
        candidate={
            "other-1": [1, 1, 1, 1, 1],
            "other-2": [1, 1, 1, 1, 1],
            "other-3": [1, 1, 1, 1, 1],
        },
    )
    factory.preview_activation(
        lesson.id,
        settled={},
        candidate_runs={},
        baseline_scores={"other-1": [0, 0, 0, 0, 0]},
        candidate_scores={"other-1": [1, 1, 1, 1, 1]},
        identical_a={"other-1": [0, 0, 0, 0, 0]},
        identical_b={"other-1": [0, 0, 0, 0, 0]},
    )
    factory.activate_lesson(lesson.id, owner.id)
    later = factory.admit(domain.id, "set-2")
    factory.observe(later.id, [fact_name])
    later_proposal = factory.propose(later.id)
    explained = factory.explain(later_proposal.id)
    elapsed = time.perf_counter() - started
    result = {
        "first_answer": proposal.answer,
        "feedback": feedback.outcome.value if feedback.outcome else None,
        "later_answer": later_proposal.answer,
        "reasons": later_proposal.reasons,
        "explanation_has_configuration": bool(explained.get("configuration")),
        "seconds": round(elapsed, 3),
        "within_fifteen_minutes": elapsed < 15 * 60,
    }
    factory.close()
    return result


def main() -> int:
    result = run()
    print(json.dumps(result, indent=2))
    if result["later_answer"] != "split":
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
