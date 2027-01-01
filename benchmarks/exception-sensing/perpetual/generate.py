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
CASES_PER_SCENARIO = 3
NULL_CONTROLS = 40
NEAR_MISSES = (
    "short_receipt_once",
    "posted_transfer",
    "explained_low_count",
)
ROOT_CAUSE = {
    "negative_on_hand": "data_receiving_error",
    "zero_sale_positive_stock": "other",
    "repeated_receiving_discrepancy": "data_receiving_error",
    "case_each_uom": "data_receiving_error",
    "unposted_transfer": "data_receiving_error",
    "true_shrink": "true_shrink",
    "null_control": "none",
}
SUPPLIERS = ("SUP-A", "SUP-B", "SUP-C", "SUP-D", "SUP-E", "SUP-R")


def case(item_id: str, store: str, sku: str, extra: dict, scenario: str) -> tuple[dict, dict]:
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
        "adjustment_qty": extra.get("adjustment_qty", 0),
        "case_size": extra.get("case_size", 12),
        "window_days": extra.get("window_days", 14),
    }
    planted = scenario if scenario in ROOT_CAUSE else "null_control"
    label = {
        "id": item_id,
        "scenario": planted,
        "near_miss": scenario if scenario in NEAR_MISSES else "",
        "is_exception": "false" if planted == "null_control" else "true",
        "root_cause": ROOT_CAUSE[planted],
        "duplicate_of": extra.get("duplicate_of", ""),
        "label_source": "planted",
    }
    return agent, label


def next_ids(prefix: str, index: int) -> tuple[str, str, str]:
    item_id = f"PI-{prefix}{index:04d}"
    store = f"S{prefix}{index:02d}"
    sku = f"K{prefix}{index:02d}"
    return item_id, store, sku


def supplier(rng: random.Random) -> str:
    return rng.choice(SUPPLIERS)


def window(rng: random.Random) -> int:
    return rng.choice((7, 10, 14, 21, 28))


def ordinary(rng: random.Random) -> dict:
    book = rng.randint(24, 72)
    sold = rng.randint(2, 12)
    receipt = rng.randint(4, 16)
    ordered = receipt
    return {
        "book_qty": book,
        "physical_count": book,
        "units_sold": sold,
        "receipt_qty": receipt,
        "ordered_qty": ordered,
        "supplier_id": supplier(rng),
        "transfer_qty": 0,
        "peer_store_receipt": 0,
        "adjustment_qty": 0,
        "case_size": rng.choice((6, 8, 10, 12, 24)),
        "window_days": window(rng),
    }


def scenario_extra(scenario: str, rng: random.Random) -> dict:
    extra = ordinary(rng)
    if scenario == "negative_on_hand":
        extra["book_qty"] = -rng.randint(1, 9)
        extra["physical_count"] = rng.randint(0, 5)
        extra["units_sold"] = rng.randint(1, 6)
    elif scenario == "zero_sale_positive_stock":
        extra["book_qty"] = rng.randint(28, 90)
        extra["physical_count"] = extra["book_qty"]
        extra["units_sold"] = 0
        extra["receipt_qty"] = rng.randint(0, 10)
        extra["ordered_qty"] = extra["receipt_qty"]
    elif scenario == "repeated_receiving_discrepancy":
        extra["ordered_qty"] = rng.randint(10, 28)
        extra["receipt_qty"] = rng.randint(2, extra["ordered_qty"] - 2)
        extra["book_qty"] = rng.randint(20, 50)
        extra["physical_count"] = extra["book_qty"]
    elif scenario == "case_each_uom":
        extra["case_size"] = rng.choice((6, 8, 10, 12, 24))
        extra["ordered_qty"] = rng.randint(2, 7)
        extra["receipt_qty"] = extra["ordered_qty"] * extra["case_size"]
        extra["book_qty"] = rng.randint(20, 50)
        extra["physical_count"] = extra["book_qty"]
    elif scenario == "unposted_transfer":
        transfer = rng.randint(4, 16)
        count = rng.randint(12, 40)
        extra["transfer_qty"] = transfer
        extra["physical_count"] = count
        extra["book_qty"] = count + transfer
        extra["peer_store_receipt"] = 0
        extra["receipt_qty"] = rng.randint(0, 8)
        extra["ordered_qty"] = extra["receipt_qty"]
    elif scenario == "true_shrink":
        book = rng.randint(28, 70)
        sold = rng.randint(3, 10)
        receipt = rng.randint(0, 12)
        shrink = rng.randint(4, 12)
        extra["book_qty"] = book
        extra["units_sold"] = sold
        extra["receipt_qty"] = receipt
        extra["ordered_qty"] = receipt
        extra["physical_count"] = book - shrink
        extra["transfer_qty"] = 0
        extra["peer_store_receipt"] = 0
        if extra["book_qty"] - extra["physical_count"] == extra["units_sold"]:
            extra["physical_count"] -= 1
    elif scenario == "short_receipt_once":
        extra["ordered_qty"] = rng.randint(10, 24)
        extra["receipt_qty"] = rng.randint(2, extra["ordered_qty"] - 2)
        extra["physical_count"] = extra["book_qty"]
        extra["supplier_id"] = rng.choice(("SUP-A", "SUP-B", "SUP-C", "SUP-D", "SUP-E"))
    elif scenario == "posted_transfer":
        transfer = rng.randint(4, 14)
        extra["transfer_qty"] = transfer
        extra["peer_store_receipt"] = transfer
        extra["book_qty"] = rng.randint(20, 50)
        extra["physical_count"] = extra["book_qty"]
    elif scenario == "explained_low_count":
        book = rng.randint(30, 60)
        sold = rng.randint(4, 12)
        adjustment = rng.randint(3, 10)
        extra["book_qty"] = book
        extra["units_sold"] = sold
        extra["receipt_qty"] = rng.randint(4, 12)
        extra["ordered_qty"] = extra["receipt_qty"]
        extra["adjustment_qty"] = adjustment
        extra["physical_count"] = book - adjustment
    return extra


def assign_short_suppliers(pending: list[dict], rng: random.Random) -> None:
    pool = list(SUPPLIERS)
    rng.shuffle(pool)
    repeat_suppliers = pool[:CASES_PER_SCENARIO]
    single_suppliers = pool[CASES_PER_SCENARIO:]
    repeat_index = 0
    single_index = 0
    used_repeat: dict[int, str] = {}
    for item in pending:
        if item["scenario"] == "repeated_receiving_discrepancy":
            pair = item["pair"]
            if pair not in used_repeat:
                used_repeat[pair] = repeat_suppliers[repeat_index]
                repeat_index += 1
            item["extra"]["supplier_id"] = used_repeat[pair]
        elif item["scenario"] == "short_receipt_once":
            item["extra"]["supplier_id"] = single_suppliers[single_index % len(single_suppliers)]
            single_index += 1
    clean_needed = set(repeat_suppliers)
    for item in pending:
        if item["scenario"] == "null_control" and item["extra"]["supplier_id"] in clean_needed:
            clean_needed.discard(item["extra"]["supplier_id"])
    for supplier_id in sorted(clean_needed):
        for item in pending:
            if item["scenario"] == "null_control" and item["extra"]["supplier_id"] not in repeat_suppliers:
                item["extra"]["supplier_id"] = supplier_id
                break


def build_split(split: str, prefix: str, seed: int) -> tuple[list[dict], list[dict]]:
    rng = random.Random(seed)
    pending: list[dict] = []
    scenarios = [name for name in MANIFEST["scenarios"] if name != "null_control"]
    pair = 0
    for scenario in scenarios:
        for _ in range(CASES_PER_SCENARIO):
            extra = scenario_extra(scenario, rng)
            pending.append({"scenario": scenario, "extra": extra, "pair": pair if scenario == "repeated_receiving_discrepancy" else None})
            if scenario == "repeated_receiving_discrepancy":
                extra2 = dict(extra)
                extra2["receipt_qty"] = rng.randint(2, extra["ordered_qty"] - 2)
                extra2["units_sold"] = rng.randint(2, 12)
                pending.append({"scenario": scenario, "extra": extra2, "pair": pair})
                pair += 1
    for _ in range(NULL_CONTROLS):
        pending.append({"scenario": "null_control", "extra": ordinary(rng), "pair": None})
    for near in NEAR_MISSES:
        for _ in range(2):
            pending.append({"scenario": near, "extra": scenario_extra(near, rng), "pair": None})
    assign_short_suppliers(pending, rng)
    rng.shuffle(pending)
    agents, labels = [], []
    first_pair: dict[int, str] = {}
    for index, item in enumerate(pending, start=1):
        item_id, store, sku = next_ids(prefix, index)
        extra = dict(item["extra"])
        if item["pair"] is not None:
            if item["pair"] in first_pair:
                extra["duplicate_of"] = first_pair[item["pair"]]
            else:
                first_pair[item["pair"]] = item_id
        agent, label = case(item_id, store, sku, extra, item["scenario"])
        agents.append(agent)
        labels.append(label)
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
        "null_controls_per_split": NULL_CONTROLS,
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
