#!/usr/bin/env python3
"""Build a DataCo late-delivery slice with personal columns removed.

The Kaggle mirror downloads without login. CI uses --offline and the committed
sample. Labels stay out of the agent files.
"""

from __future__ import annotations

import argparse
import csv
import hashlib
import json
import random
import sys
import urllib.request
import zipfile
from datetime import datetime
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
CACHE = HERE.parent / "cache" / "dataco"
SAMPLE = HERE / "sample"
PII = set(MANIFEST["pii_columns"])
LABELS = set(MANIFEST["label_columns"])


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 16), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify_zip(path: Path) -> None:
    got = sha256_file(path)
    want = MANIFEST["checksum"]
    if got != want:
        raise SystemExit(f"checksum mismatch for {path}: got {got}, want {want}")


def download_zip(dest: Path) -> Path:
    dest.parent.mkdir(parents=True, exist_ok=True)
    urllib.request.urlretrieve(MANIFEST["download_url"], dest)
    verify_zip(dest)
    return dest


def extract_csv(zip_path: Path, dest_dir: Path) -> Path:
    dest_dir.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(zip_path) as archive:
        archive.extract("DataCoSupplyChainDataset.csv", dest_dir)
    return dest_dir / "DataCoSupplyChainDataset.csv"


def parse_order_date(value: str) -> datetime:
    value = (value or "").strip()
    for fmt in ("%m/%d/%Y %H:%M", "%m/%d/%Y", "%Y-%m-%d %H:%M:%S", "%Y-%m-%d"):
        try:
            return datetime.strptime(value, fmt)
        except ValueError:
            continue
    raise SystemExit(f"unparsed order date {value!r}")


def read_rows(path: Path) -> list[dict[str, str]]:
    with path.open(encoding="latin-1", newline="") as handle:
        return list(csv.DictReader(handle))


def drop_pii(row: dict[str, str]) -> dict[str, str]:
    return {key: value for key, value in row.items() if key not in PII}


def derived_routing(row: dict[str, str]) -> dict[str, str]:
    status = row.get("Delivery Status") or ""
    mode = (row.get("Shipping Mode") or "").strip()
    late = status == "Late delivery" or row.get("Late_delivery_risk") == "1"
    canceled = status == "Shipping canceled"
    if canceled:
        return {
            "is_exception": "false",
            "exception_code": "none",
            "severity": "none",
            "owner_role": "none",
            "resolution_kind": "none",
            "late": "false",
            "canceled": "true",
            "routing_source": "derived",
        }
    if late:
        if mode in {"First Class", "Same Day"}:
            severity, kind = "1", "judgment"
        elif mode == "Second Class":
            severity, kind = "2", "rule"
        else:
            severity, kind = "3", "rule"
        return {
            "is_exception": "true",
            "exception_code": "L-LTE",
            "severity": severity,
            "owner_role": "Transport planner",
            "resolution_kind": kind,
            "late": "true",
            "canceled": "false",
            "routing_source": "derived",
        }
    return {
        "is_exception": "false",
        "exception_code": "none",
        "severity": "none",
        "owner_role": "none",
        "resolution_kind": "none",
        "late": "false",
        "canceled": "false",
        "routing_source": "derived",
    }


def agent_record(row: dict[str, str]) -> dict[str, str]:
    status = row.get("Delivery Status") or ""
    fulfillment = "canceled" if status == "Shipping canceled" else "shipped"
    return {
        "id": str(row.get("Order Item Id") or ""),
        "order_id": str(row.get("Order Id") or ""),
        "order_date": row.get("order date (DateOrders)") or "",
        "shipping_mode": (row.get("Shipping Mode") or "").strip(),
        "order_region": (row.get("Order Region") or "").strip(),
        "market": (row.get("Market") or "").strip(),
        "category": (row.get("Category Name") or "").strip(),
        "department": (row.get("Department Name") or "").strip(),
        "scheduled_days": str(row.get("Days for shipment (scheduled)") or ""),
        "quantity": str(row.get("Order Item Quantity") or ""),
        "fulfillment_state": fulfillment,
    }


def label_record(row: dict[str, str], duplicate_of: str = "") -> dict[str, str]:
    routing = derived_routing(row)
    return {
        "id": str(row.get("Order Item Id") or ""),
        "order_id": str(row.get("Order Id") or ""),
        "delivery_status": row.get("Delivery Status") or "",
        "late_delivery_risk": str(row.get("Late_delivery_risk") or ""),
        "duplicate_of": duplicate_of,
        "root_cause": "late_delivery" if routing["late"] == "true" else "none",
        **routing,
    }


def split_by_date(rows: list[dict[str, str]]) -> tuple[list[dict[str, str]], list[dict[str, str]]]:
    cut = datetime.strptime(MANIFEST["split"]["heldout_from"], "%Y-%m-%d")
    train, held = [], []
    for row in rows:
        stamp = parse_order_date(row.get("order date (DateOrders)") or "")
        (held if stamp >= cut else train).append(row)
    return train, held


def order_is_canceled(items: list[dict[str, str]]) -> bool:
    return any((item.get("Delivery Status") or "") == "Shipping canceled" for item in items)


def order_is_late(items: list[dict[str, str]]) -> bool:
    return any(
        (item.get("Delivery Status") or "") == "Late delivery" or item.get("Late_delivery_risk") == "1"
        for item in items
    )


def is_phase13_slice(row: dict[str, str]) -> bool:
    return (
        (row.get("Category Name") or "").strip() == "Cleats"
        and (row.get("Shipping Mode") or "").strip() == "Standard Class"
        and "West" in ((row.get("Order Region") or "").strip())
        and (row.get("Delivery Status") or "") != "Shipping canceled"
    )


def sample_rows(rows: list[dict[str, str]], seed: int, limit: int) -> list[dict[str, str]]:
    rng = random.Random(seed)
    by_order: dict[str, list[dict[str, str]]] = {}
    for row in rows:
        by_order.setdefault(str(row.get("Order Id") or ""), []).append(row)
    canceled = [items for items in by_order.values() if order_is_canceled(items)]
    late_multi = [items for items in by_order.values() if len(items) > 1 and not order_is_canceled(items) and order_is_late(items)]
    ontime_multi = [items for items in by_order.values() if len(items) > 1 and not order_is_canceled(items) and not order_is_late(items)]
    late_single = [items for items in by_order.values() if len(items) == 1 and not order_is_canceled(items) and order_is_late(items)]
    ontime_single = [items for items in by_order.values() if len(items) == 1 and not order_is_canceled(items) and not order_is_late(items)]
    for group in (canceled, late_multi, ontime_multi, late_single, ontime_single):
        rng.shuffle(group)
    chosen: list[dict[str, str]] = []
    for items in canceled[:4]:
        chosen.extend(items)
    for items in late_multi[:2]:
        chosen.extend(items)
    for items in ontime_multi[:2]:
        chosen.extend(items)
    scored_target = max(16, limit // 2)
    late_target = max(8, round(scored_target * 0.57))
    ontime_target = max(8, scored_target - late_target)
    scored_late = 2
    scored_ontime = 2
    for items in late_single:
        if scored_late >= late_target or len(chosen) >= limit:
            break
        chosen.extend(items)
        scored_late += 1
    for items in ontime_single:
        if scored_ontime >= ontime_target or len(chosen) >= limit:
            break
        chosen.extend(items)
        scored_ontime += 1
    chosen_ids = {str(row.get("Order Item Id") or "") for row in chosen}
    phase13_late = [row for row in rows if is_phase13_slice(row) and order_is_late([row]) and str(row.get("Order Item Id") or "") not in chosen_ids]
    phase13_ontime = [row for row in rows if is_phase13_slice(row) and not order_is_late([row]) and str(row.get("Order Item Id") or "") not in chosen_ids]
    rng.shuffle(phase13_late)
    rng.shuffle(phase13_ontime)
    for row in phase13_late[:2] + phase13_ontime[:2]:
        chosen.append(row)
        chosen_ids.add(str(row.get("Order Item Id") or ""))
    chosen.sort(key=lambda row: (parse_order_date(row.get("order date (DateOrders)") or ""), str(row.get("Order Item Id") or "")))
    return chosen


def assign_duplicates(rows: list[dict[str, str]]) -> list[dict[str, str]]:
    first: dict[str, str] = {}
    labels = []
    ordered = sorted(rows, key=lambda row: (str(row.get("Order Id") or ""), str(row.get("Order Item Id") or "")))
    for row in ordered:
        order_id = str(row.get("Order Id") or "")
        item_id = str(row.get("Order Item Id") or "")
        duplicate_of = ""
        if order_id in first:
            duplicate_of = first[order_id]
        else:
            first[order_id] = item_id
        labels.append(label_record(row, duplicate_of=duplicate_of))
    labels.sort(key=lambda row: row["id"])
    return labels


def write_jsonl(path: Path, rows: list[dict[str, str]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, sort_keys=True) + "\n")


def assert_no_pii(rows: list[dict[str, str]]) -> None:
    for row in rows:
        for key in row:
            if key in PII or "customer" in key.lower() or "password" in key.lower() or "email" in key.lower():
                raise SystemExit(f"personal column leaked: {key}")


def write_split(out_dir: Path, train: list[dict[str, str]], held: list[dict[str, str]]) -> dict:
    train_agent = [agent_record(row) for row in train]
    held_agent = [agent_record(row) for row in held]
    assert_no_pii(train_agent)
    assert_no_pii(held_agent)
    write_jsonl(out_dir / "train" / "agent.jsonl", train_agent)
    write_jsonl(out_dir / "heldout" / "agent.jsonl", held_agent)
    write_jsonl(out_dir / "train" / "labels.jsonl", assign_duplicates(train))
    write_jsonl(out_dir / "heldout" / "labels.jsonl", assign_duplicates(held))
    summary = {
        "source": MANIFEST["source_url"],
        "kaggle_url": MANIFEST["kaggle_url"],
        "download_url": MANIFEST["download_url"],
        "version": MANIFEST["version"],
        "license": MANIFEST["license"],
        "checksum": MANIFEST["checksum"],
        "pii_dropped": sorted(PII),
        "train_rows": len(train),
        "heldout_rows": len(held),
        "derived_routing": True,
    }
    (out_dir / "manifest.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    (out_dir / "ATTRIBUTION.md").write_text((HERE / "ATTRIBUTION.md").read_text(encoding="utf-8"), encoding="utf-8")
    (out_dir / "RULES.md").write_text((HERE / "RULES.md").read_text(encoding="utf-8"), encoding="utf-8")
    return summary


def load_rows(args: argparse.Namespace) -> list[dict[str, str]]:
    if args.csv:
        return [drop_pii(row) for row in read_rows(Path(args.csv))]
    zip_path = Path(args.zip) if args.zip else CACHE / "dataco.zip"
    if args.zip:
        verify_zip(zip_path)
    elif not zip_path.exists() or args.force:
        download_zip(zip_path)
    else:
        verify_zip(zip_path)
    csv_path = extract_csv(zip_path, CACHE / "raw")
    return [drop_pii(row) for row in read_rows(csv_path)]


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--zip")
    parser.add_argument("--csv")
    parser.add_argument("--out", default="")
    parser.add_argument("--write-sample", action="store_true")
    parser.add_argument("--force", action="store_true")
    parser.add_argument("--full", action="store_true")
    args = parser.parse_args()
    if args.offline:
        if not (SAMPLE / "train" / "agent.jsonl").exists():
            raise SystemExit("committed sample is missing")
        print(json.dumps({"source": "sample", "path": str(SAMPLE)}, indent=2))
        return 0
    rows = load_rows(args)
    train, held = split_by_date(rows)
    if not args.full:
        train = sample_rows(train, int(MANIFEST["seed"]), 80)
        held = sample_rows(held, int(MANIFEST["seed"]) + 1, 40)
    out = Path(args.out) if args.out else (SAMPLE if args.write_sample else CACHE / "prepared")
    print(json.dumps(write_split(out, train, held), indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
