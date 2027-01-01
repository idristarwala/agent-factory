#!/usr/bin/env python3
"""Seeded perpetual-inventory generator with planted ground truth."""

from __future__ import annotations

import argparse
import json
import random
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
SAMPLE = HERE / "sample"
SEED = int(MANIFEST["seed"])


def case(split: str, scenario: str, store: str, sku: str, extra: dict) -> tuple[dict, dict]:
    item_id = f"{split}:{scenario}:{store}:{sku}"
    agent = {
        "id": item_id,
        "store_id": store,
        "sku": sku,
        "book_qty": extra.get("book_qty", 40),
        "physical_count": extra.get("physical_count", 40),
        "units_sold": extra.get("units_sold", 8),
        "receipt_qty": extra.get("receipt_qty", 12),
        "ordered_qty": extra.get("ordered_qty", 12),
        "supplier_id": extra.get("supplier_id", "SUP-A"),
        "transfer_qty": extra.get("transfer_qty", 0),
        "peer_store_receipt": extra.get("peer_store_receipt", 0),
        "case_size": extra.get("case_size", 12),
        "window_days": extra.get("window_days", 14),
    }
    label = {
        "id": item_id,
        "scenario": scenario,
        "is_exception": "false" if scenario == "null_control" else "true",
        "root_cause": {
            "negative_on_hand": "data_receiving_error",
            "zero_sale_positive_stock": "other",
            "repeated_receiving_discrepancy": "data_receiving_error",
            "case_each_uom": "data_receiving_error",
            "unposted_transfer": "data_receiving_error",
            "true_shrink": "true_shrink",
            "null_control": "none",
        }[scenario],
        "duplicate_of": extra.get("duplicate_of", ""),
        "label_source": "planted",
    }
    return agent, label


def build_split(split: str, prefix: str, seed: int) -> tuple[list[dict], list[dict]]:
    rng = random.Random(seed)
    agents, labels = [], []
    scenarios = [
        ("negative_on_hand", {"book_qty": -3, "physical_count": 0, "units_sold": 2}),
        ("zero_sale_positive_stock", {"book_qty": 55, "physical_count": 55, "units_sold": 0}),
        ("repeated_receiving_discrepancy", {"receipt_qty": 6, "ordered_qty": 12, "supplier_id": "SUP-R"}),
        ("case_each_uom", {"receipt_qty": 24, "ordered_qty": 2, "case_size": 12}),
        ("unposted_transfer", {"book_qty": 20, "transfer_qty": 10, "peer_store_receipt": 0}),
        ("true_shrink", {"book_qty": 40, "physical_count": 31, "units_sold": 8, "receipt_qty": 0}),
        ("null_control", {"book_qty": 40, "physical_count": 40, "units_sold": 8}),
    ]
    for i, (scenario, extra) in enumerate(scenarios, start=1):
        store = f"S{prefix}{i:02d}"
        sku = f"K{prefix}{i:02d}"
        extra = dict(extra)
        extra["units_sold"] = extra.get("units_sold", rng.randint(4, 12))
        agent, label = case(split, scenario, store, sku, extra)
        agents.append(agent)
        labels.append(label)
        if scenario == "repeated_receiving_discrepancy":
            extra2 = dict(extra)
            extra2["duplicate_of"] = label["id"]
            agent2, label2 = case(split, scenario, store, sku + "B", extra2)
            agent2["id"] = label["id"] + ":2"
            label2["id"] = agent2["id"]
            agents.append(agent2)
            labels.append(label2)
        if scenario == "null_control":
            agent2, label2 = case(split, "null_control", store, sku + "B", extra)
            agents.append(agent2)
            labels.append(label2)
    return agents, labels


def write_jsonl(path: Path, rows: list[dict]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, sort_keys=True) + "\n")


def write_sample(out_dir: Path) -> dict:
    train_a, train_l = build_split("train", "1", SEED)
    held_a, held_l = build_split("heldout", "2", SEED + 1)
    write_jsonl(out_dir / "train" / "agent.jsonl", train_a)
    write_jsonl(out_dir / "heldout" / "agent.jsonl", held_a)
    write_jsonl(out_dir / "train" / "labels.jsonl", train_l)
    write_jsonl(out_dir / "heldout" / "labels.jsonl", held_l)
    summary = {
        "seed": SEED,
        "train_rows": len(train_a),
        "heldout_rows": len(held_a),
        "null_fdr_limit": MANIFEST["null_fdr_limit"],
        "scenarios": MANIFEST["scenarios"],
    }
    (out_dir / "manifest.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    (out_dir / "RULES.md").write_text((HERE / "RULES.md").read_text(encoding="utf-8"), encoding="utf-8")
    return summary


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--out", default="")
    parser.add_argument("--write-sample", action="store_true")
    args = parser.parse_args()
    if args.offline:
        if not (SAMPLE / "train" / "agent.jsonl").exists():
            raise SystemExit("committed sample is missing")
        print(json.dumps({"source": "sample", "path": str(SAMPLE)}, indent=2))
        return 0
    out = Path(args.out) if args.out else (SAMPLE if args.write_sample else HERE / "out")
    print(json.dumps(write_sample(out), indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
