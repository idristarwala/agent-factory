"""Unplanted real data: late deliveries in the DataCo orders (CC BY 4.0, see ../exception-sensing/dataco/ATTRIBUTION.md).

Nobody knows the full truth here, so a finding is checked on later orders that the
method never saw. An unconfirmed finding is reported as unconfirmed, not as false.
"""

from __future__ import annotations

import csv
import json
import math
from collections import Counter, defaultdict
from pathlib import Path

from score import checked

SAMPLE = Path(__file__).resolve().parents[1] / "exception-sensing" / "dataco" / "sample"
COLUMNS = ("shipping_mode", "market", "order_region", "department", "category", "scheduled_days")
ALPHA = 0.05
MIN_ROWS = 5
TASK = {
    "goal": "Find which orders are delivered late more or less often than the rest.",
    "rules": ["An empty list is a valid answer.", "Each finding is checked on later orders that you cannot see."],
    "answer_format": {
        "context": "columns from orders with one value each", "variables": ["orders.late"], "relationship": ["rises", "falls"],
        "summary": "one sentence",
    },
}


def load(folder: Path, split: str) -> list[dict]:
    """Orders with their delivery result. Canceled orders have none and are left out."""
    def read(name: str) -> dict:
        lines = (folder / split / name).read_text(encoding="utf-8").splitlines()
        return {row["id"]: row for row in map(json.loads, filter(None, lines))}

    agent, labels = read("agent.jsonl"), read("labels.jsonl")
    return [
        {**{c: agent[key].get(c, "") for c in COLUMNS}, "late": labels[key]["late"] == "true"}
        for key in agent if labels[key].get("canceled") != "true"
    ]


def fisher(hits: int, size: int, other_hits: int, other_size: int) -> float:
    """One-sided p-value that the slice's rate is higher."""
    total, every = hits + other_hits, size + other_size
    top = sum(math.comb(total, k) * math.comb(every - total, size - k) for k in range(hits, min(size, total) + 1))
    return top / math.comb(every, size)


def compare(rows: list[dict], context: dict) -> dict:
    inside = [r["late"] for r in rows if all(str(r.get(k)) == str(v) for k, v in context.items())]
    outside = [r["late"] for r in rows if not all(str(r.get(k)) == str(v) for k, v in context.items())]
    if not inside or not outside:
        return {"rows": len(inside), "p_higher": 1.0, "p_lower": 1.0}
    a, n, b, m = sum(inside), len(inside), sum(outside), len(outside)
    return {"rows": n, "rate": round(a / n, 4), "rest": round(b / m, 4), "p_higher": fisher(a, n, b, m), "p_lower": fisher(n - a, n, m - b, m)}


def baseline(train: list[dict]) -> list[dict]:
    """Every common value of every column, with the limit divided by the number of comparisons."""
    values: dict = defaultdict(Counter)
    for row in train:
        for column in COLUMNS:
            values[column][row[column]] += 1
    contexts = [{c: v} for c in COLUMNS for v in sorted(values[c]) if values[c][v] >= MIN_ROWS]
    found = []
    for context in contexts:
        result = compare(train, context)
        for word, p in (("rises", result["p_higher"]), ("falls", result["p_lower"])):
            if p <= ALPHA / (2 * len(contexts)):
                found.append({"context": context, "variables": ["late"], "relationship": word})
    return found


def write_agent_folder(folder: Path, sample: Path = SAMPLE) -> None:
    """The earlier orders with their results, in the same form as the made-up businesses."""
    folder.mkdir(parents=True)
    with (folder / "orders.csv").open("w", newline="", encoding="utf-8") as handle:
        writer = csv.writer(handle, lineterminator="\n")
        writer.writerow([*COLUMNS, "late"])
        writer.writerows([*(row[c] for c in COLUMNS), int(row["late"])] for row in load(sample, "train"))
    (folder / "schema.json").write_text(json.dumps({"orders": {**dict.fromkeys(COLUMNS, "text"), "late": "integer"}}), encoding="utf-8")
    (folder / "task.json").write_text(json.dumps(TASK), encoding="utf-8")


def confirm(findings: list[dict], later: list[dict]) -> dict:
    """Each finding must hold in the later orders, with the limit shared between all findings."""
    results = []
    for finding in findings:
        known = set(finding["context"]) <= set(COLUMNS) and finding["context"] and finding["relationship"] in ("rises", "falls")
        result = compare(later, finding["context"]) if known else {"rows": 0, "p_higher": 1.0, "p_lower": 1.0}
        p = result["p_higher" if finding["relationship"] == "rises" else "p_lower"]
        results.append({**finding, "later_rows": result["rows"], "p": round(p, 6), "confirmed": p <= ALPHA / len(findings)})
    return {"findings": len(findings), "confirmed": sum(c["confirmed"] for c in results), "checks": results}


def score(answers: dict[str, dict], folder: Path = SAMPLE) -> dict:
    """`answers` maps a method to {"findings": [...]} or {"error": "..."}."""
    train, later = load(folder, "train"), load(folder, "heldout")
    answers = {"statistical": {"findings": baseline(train)}, **answers}
    return {
        "dataset": "DataCo Smart Supply Chain", "license": "CC BY 4.0", "train_rows": len(train), "later_rows": len(later),
        "methods": {
            name: {"failed": found["error"]} if "error" in found else confirm(checked(found["findings"]), later) for name, found in answers.items()
        },
    }
