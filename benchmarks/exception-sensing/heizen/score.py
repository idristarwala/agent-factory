#!/usr/bin/env python3
"""Score the Heizen sample: planted supplier patterns and routing baselines.

The scorer may read labels. Agent files must not contain those labels.
Severity and resolution_kind are reported next to a text baseline fitted on
train descriptions. The per-code majority uses the held-out code, which the
agent cannot see, so it is reported only as an oracle upper bound.
"""

from __future__ import annotations

import argparse
import json
import sys
from collections import Counter, defaultdict
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
SAMPLE = HERE / "sample"
LABEL_COLUMNS = set(MANIFEST["label_columns"]) | {"duplicate_of", "is_exception", "exception_type", "source_id"}
CODES = {
    "P-STK", "P-EXC", "P-FCH", "P-CAP", "P-MDM",
    "B-NCF", "B-PRC", "B-DTE", "B-QTY", "B-UOM", "B-SUB",
    "Q-OVR", "Q-DMG", "Q-INS", "Q-RNP",
    "L-MPU", "L-LTE", "L-TND", "L-CUS", "L-FBV",
    "F-HLD", "F-DUP", "F-DED", "F-BNK",
}
TYPE_NAMES = {
    "Projected stockout inside lead time",
    "Excess inventory above target",
    "Forecast change above threshold",
    "Capacity overload",
    "Planning master data error",
    "No supplier confirmation",
    "Confirmed price outside tolerance",
    "Confirmed date later than need date",
    "Confirmed quantity outside tolerance",
    "Unit of measure mismatch",
    "Supplier substitution",
    "Over or under delivery",
    "Damaged goods",
    "Failed inspection",
    "Receipt not posted",
    "Missed pickup",
    "Late delivery risk",
    "Tender rejected",
    "Customs hold",
    "Freight bill variance",
    "Invoice on hold (match failure)",
    "Possible duplicate invoice",
    "Customer deduction",
    "Vendor bank change request",
}
PLANTED = {(item["supplier_id"], item["code"]) for item in MANIFEST["planted_patterns"]}


def read_jsonl(path: Path) -> list[dict]:
    rows = []
    with path.open(encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line:
                rows.append(json.loads(line))
    return rows


REPEAT_MARKERS = (
    "second report",
    "same operational event",
    "-r1",
)


def ids_hide_duplicates(agent_rows: list[dict]) -> bool:
    ids = [str(row.get("id") or "") for row in agent_rows]
    for index, left in enumerate(ids):
        for right in ids[index + 1 :]:
            if left and right and (left in right or right in left):
                return False
    return True


def leak_report(agent_rows: list[dict]) -> list[str]:
    leaks = []
    if not ids_hide_duplicates(agent_rows):
        leaks.append("an agent id contains or extends another id")
    for row in agent_rows:
        for key in row:
            if key in LABEL_COLUMNS or key in {"family", "code", "severity", "owner_role", "resolution_kind"}:
                leaks.append(f"{row.get('id')}: agent row has label column {key}")
        blob = json.dumps(row).lower()
        for code in CODES:
            if code.lower() in blob:
                leaks.append(f"{row.get('id')}: agent row contains code {code}")
        for name in TYPE_NAMES:
            if name.lower() in blob:
                leaks.append(f"{row.get('id')}: agent row contains type name {name}")
        for marker in REPEAT_MARKERS:
            if marker in blob:
                leaks.append(f"{row.get('id')}: agent row contains repeat marker {marker}")
    return leaks


def joined(agent_rows: list[dict], labels: list[dict]) -> list[dict]:
    by_id = {row["id"]: row for row in labels}
    out = []
    for agent in agent_rows:
        label = by_id.get(agent["id"])
        if not label:
            raise SystemExit(f"missing label for {agent['id']}")
        item = dict(agent)
        item.update(label)
        out.append(item)
    return out


def supplier_counts(rows: list[dict], code: str) -> Counter:
    counts: Counter = Counter()
    for row in rows:
        if row.get("code") != code:
            continue
        supplier = row.get("supplier_id") or ""
        if supplier:
            counts[supplier] += 1
    return counts


def flag_pairs(rows: list[dict], min_count: int, min_ratio: float) -> list[tuple[str, str, int, int]]:
    flagged = []
    codes = sorted({row["code"] for row in rows})
    for code in codes:
        counts = supplier_counts(rows, code)
        if not counts:
            continue
        ranked = counts.most_common()
        top_supplier, top_count = ranked[0]
        second = ranked[1][1] if len(ranked) > 1 else 0
        if top_count >= min_count and top_count >= min_ratio * max(second, 1):
            flagged.append((top_supplier, code, top_count, second))
    return flagged


def frequency_baseline(rows: list[dict]) -> list[tuple[str, str]]:
    flagged = []
    for code in sorted({row["code"] for row in rows}):
        counts = supplier_counts(rows, code)
        if counts:
            flagged.append((counts.most_common(1)[0][0], code))
    return flagged


def majority_by_code(train: list[dict], field: str) -> dict[str, str]:
    buckets: dict[str, list[str]] = defaultdict(list)
    for row in train:
        if row.get("duplicate_of"):
            continue
        buckets[row["code"]].append(str(row[field]))
    out = {}
    for code, values in buckets.items():
        out[code] = Counter(values).most_common(1)[0][0]
    return out


def score_field(rows: list[dict], field: str, baseline: dict[str, str], predictor: str) -> dict:
    total = 0
    hits = 0
    for row in rows:
        if row.get("duplicate_of"):
            continue
        total += 1
        guess = baseline.get(row["code"]) if predictor == "oracle_code_upper_bound" else baseline.get("*")
        if guess == str(row[field]):
            hits += 1
    rate = hits / total if total else 0.0
    return {"field": field, "correct": hits, "total": total, "accuracy": round(rate, 4), "predictor": predictor}


def paraphrase(description: str) -> str:
    return description.split("; ")[-1].rstrip(".")


def text_majority(train_agent: list[dict], train_labels: list[dict], field: str) -> dict[str, str]:
    labels = {row["id"]: row for row in train_labels}
    buckets: dict[str, list[str]] = defaultdict(list)
    for row in train_agent:
        label = labels.get(row["id"]) or {}
        if label.get("duplicate_of"):
            continue
        buckets[paraphrase(str(row.get("description") or ""))].append(str(label.get(field) or ""))
    out = {}
    for text, values in buckets.items():
        out[text] = Counter(values).most_common(1)[0][0]
    fallback = global_majority(
        [labels[row["id"]] for row in train_agent if row["id"] in labels],
        field,
    )
    out["*"] = fallback.get("*", "")
    return out


def score_text_field(agent_rows: list[dict], labels: list[dict], field: str, baseline: dict[str, str]) -> dict:
    gold = {row["id"]: row for row in labels}
    total = 0
    hits = 0
    for row in agent_rows:
        label = gold.get(row["id"]) or {}
        if label.get("duplicate_of"):
            continue
        total += 1
        guess = baseline.get(paraphrase(str(row.get("description") or "")), baseline.get("*", ""))
        if guess == str(label.get(field) or ""):
            hits += 1
    rate = hits / total if total else 0.0
    return {
        "field": field,
        "correct": hits,
        "total": total,
        "accuracy": round(rate, 4),
        "predictor": "train_text_majority",
    }


def global_majority(train: list[dict], field: str) -> dict[str, str]:
    values = [str(row[field]) for row in train if not row.get("duplicate_of")]
    if not values:
        return {"*": ""}
    return {"*": Counter(values).most_common(1)[0][0]}


def pattern_report(rows: list[dict]) -> dict:
    flagged = flag_pairs(rows, min_count=5, min_ratio=2.0)
    flagged_pairs = {(supplier, code) for supplier, code, _, _ in flagged}
    baseline = set(frequency_baseline(rows))
    found = sorted(PLANTED & flagged_pairs)
    missed = sorted(PLANTED - flagged_pairs)
    false_flags = sorted(flagged_pairs - PLANTED)
    baseline_found = sorted(PLANTED & baseline)
    baseline_false = sorted(baseline - PLANTED)
    return {
        "planted": [list(pair) for pair in sorted(PLANTED)],
        "flagged": [
            {"supplier_id": supplier, "code": code, "count": count, "next_count": second}
            for supplier, code, count, second in flagged
        ],
        "recall": round(len(found) / len(PLANTED), 4) if PLANTED else 0.0,
        "found": [list(pair) for pair in found],
        "missed": [list(pair) for pair in missed],
        "false_supplier_flags": [list(pair) for pair in false_flags],
        "frequency_baseline": {
            "found": [list(pair) for pair in baseline_found],
            "false_supplier_flags": [list(pair) for pair in baseline_false],
            "flagged": [list(pair) for pair in sorted(baseline)],
        },
    }


def dedup_report(agent_rows: list[dict], labels: list[dict]) -> dict:
    gold = {row["id"]: row.get("duplicate_of") or "" for row in labels}
    planted = [row_id for row_id, dup in gold.items() if dup]
    leaked = [row["id"] for row in agent_rows if row.get("related_id")]
    originals = {dup for dup in gold.values() if dup}
    missing_original = sorted(originals - {row["id"] for row in agent_rows})
    original_texts = [
        row.get("description") or ""
        for row in agent_rows
        if row["id"] not in set(planted)
    ]
    unique_repeat_text = []
    by_id = {row["id"]: row for row in agent_rows}
    for row_id in planted:
        text = (by_id.get(row_id) or {}).get("description") or ""
        paraphrase = text.split("; ")[-1].rstrip(".")
        if paraphrase and not any(paraphrase in original for original in original_texts):
            unique_repeat_text.append(row_id)
    return {
        "planted": len(planted),
        "gold_hidden_from_agent": leaked == [] and ids_hide_duplicates(agent_rows) and unique_repeat_text == [],
        "missing_original": missing_original,
        "ids_hide_duplicates": ids_hide_duplicates(agent_rows),
        "repeat_text_seen_on_originals": unique_repeat_text == [],
    }


def score_dir(path: Path) -> dict:
    train_agent = read_jsonl(path / "train" / "agent.jsonl")
    held_agent = read_jsonl(path / "heldout" / "agent.jsonl")
    train_labels = read_jsonl(path / "train" / "labels.jsonl")
    held_labels = read_jsonl(path / "heldout" / "labels.jsonl")
    leaks = leak_report(train_agent) + leak_report(held_agent)
    train = joined(train_agent, train_labels)
    held = joined(held_agent, held_labels)
    severity_oracle = majority_by_code(train, "severity")
    resolution_oracle = majority_by_code(train, "resolution_kind")
    severity_global = global_majority(train, "severity")
    resolution_global = global_majority(train, "resolution_kind")
    severity_text = text_majority(train_agent, train_labels, "severity")
    resolution_text = text_majority(train_agent, train_labels, "resolution_kind")
    report = {
        "path": str(path),
        "leaks": leaks,
        "patterns": pattern_report(train + held),
        "dedup": {
            "train": dedup_report(train_agent, train_labels),
            "heldout": dedup_report(held_agent, held_labels),
        },
        "severity": {
            "heldout_global_majority": score_field(held, "severity", severity_global, "global_majority"),
            "heldout_text_majority": score_text_field(held_agent, held_labels, "severity", severity_text),
            "oracle_code_upper_bound": score_field(held, "severity", severity_oracle, "oracle_code_upper_bound"),
            "note": "The text baseline is fitted on train descriptions. The code oracle uses the held-out code, which agent files hide.",
        },
        "resolution_kind": {
            "heldout_global_majority": score_field(held, "resolution_kind", resolution_global, "global_majority"),
            "heldout_text_majority": score_text_field(held_agent, held_labels, "resolution_kind", resolution_text),
            "oracle_code_upper_bound": score_field(held, "resolution_kind", resolution_oracle, "oracle_code_upper_bound"),
            "note": "The text baseline is fitted on train descriptions. The code oracle uses the held-out code, which agent files hide.",
        },
        "owner_role_note": "owner_role is fixed by family, so it is reported only as a trivial map.",
    }
    return report


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--path", default="")
    args = parser.parse_args()
    path = Path(args.path) if args.path else SAMPLE
    if args.offline and not path.exists():
        raise SystemExit("committed sample is missing")
    report = score_dir(path)
    print(json.dumps(report, indent=2))
    if report["leaks"]:
        return 1
    if report["patterns"]["recall"] < 1:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
