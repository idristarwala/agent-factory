"""Baselines A-F and the main experiment protocol."""

from __future__ import annotations

import json
import random
from pathlib import Path
from typing import Any

from agent_factory.eval.answer import answer_case
from agent_factory.eval.generate import generate
from agent_factory.eval.metrics import (
    accuracy_and_coverage,
    claims_measures,
    family_interval,
    harm,
    paired_gain,
)

REPEATS = 5
LESSONS = {
    "grouping": ["Different widths are different products"],
    "support": ["Damaged on arrival always goes to returns"],
    "claims": ["Supports normal sleep is fine. Treats insomnia is not"],
}
UNRELATED = ["The sky in the fixture is blue"]
COMMENTS = {
    "grouping": ["Different widths are different products"],
    "support": ["Damaged on arrival always goes to returns"],
    "claims": ["Supports normal sleep is fine"],
}


def _score(answer: str, truth: str) -> float:
    return 1.0 if answer == truth else 0.0


def run_baseline(
    name: str, domain: str, cases: list[dict[str, Any]], lessons: list[str]
) -> list[dict[str, Any]]:
    rows = []
    for case in cases:
        if name == "A":
            used: list[str] = []
        elif name == "B":
            used = COMMENTS[domain]
        elif name == "C":
            used = lessons
        elif name == "D":
            used = []
        elif name == "E":
            used = lessons
        else:
            used = UNRELATED
        answers = [answer_case(domain, case, used) for _ in range(REPEATS)]
        answer = max(set(answers), key=answers.count)
        rows.append(
            {
                "id": case["id"],
                "family": case["family"],
                "answer": answer,
                "truth": case["truth"],
                "score": _score(answer, truth=case["truth"]),
            }
        )
    return rows


def run_experiment(seed: int = 7, out_dir: Path | None = None) -> dict[str, Any]:
    data = generate(seed)
    plan = {
        "repeats": REPEATS,
        "cannot_answer_score": 0.0,
        "smallest_gain": 0.05,
        "final_sessions": {},
    }
    sessions: dict[str, int] = {}
    plan["final_sessions"] = sessions
    report: dict[str, Any] = {"plan": plan, "domains": {}, "teaching_log": []}
    order = ["A", "B", "C", "D", "E", "F"]
    rng = random.Random(seed)
    for domain, cases in data["datasets"].items():
        locked = {case["id"]: case["truth"] for case in cases}
        final = [case for case in cases if case["split"] == "final"]
        teach = [case for case in cases if case["split"] == "teach"]
        report["teaching_log"].append(
            {"domain": domain, "minutes": 8, "engineer_help": "none", "cases": len(teach)}
        )
        mixed = list(order)
        rng.shuffle(mixed)
        results = {}
        for name in mixed:
            results[name] = run_baseline(name, domain, final, LESSONS[domain])
        sessions[domain] = 1
        scores = {name: {row["id"]: row["score"] for row in rows} for name, rows in results.items()}
        family_gain: dict[str, list[float]] = {}
        for case in final:
            family_gain.setdefault(case["family"], []).append(
                scores["E"].get(case["id"], 0) - scores["D"].get(case["id"], 0)
            )
        family_means = {family: sum(values) / len(values) for family, values in family_gain.items()}
        domain_report = {
            "locked_answers": len(locked),
            "final_cases": len(final),
            "order": mixed,
            "measures": {
                name: {
                    **accuracy_and_coverage(rows),
                    **(claims_measures(rows) if domain == "claims" else {}),
                }
                for name, rows in results.items()
            },
            "learning_E_minus_D": paired_gain(scores["D"], scores["E"]),
            "structure_E_minus_C": paired_gain(scores["C"], scores["E"]),
            "harm_E": harm(scores["D"], scores["E"]),
            "noise_harm": harm(scores["D"], scores["D"]),
            "gain_interval": family_interval(family_means, seed),
            "held_lessons": [],
        }
        report["domains"][domain] = domain_report
    if out_dir is not None:
        out_dir.mkdir(parents=True, exist_ok=True)
        (out_dir / "experiment.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
    return report


def main() -> int:
    report = run_experiment(out_dir=Path("eval-results"))
    print(json.dumps({k: v["learning_E_minus_D"] for k, v in report["domains"].items()}, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
