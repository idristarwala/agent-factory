#!/usr/bin/env python3
"""Derive store-inventory exceptions with fixed rules and a chronological split."""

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
CACHE = HERE.parent / "cache" / "inventory"
SAMPLE = HERE / "sample"
THRESH = MANIFEST["thresholds"]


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
        archive.extract("retail_store_inventory.csv", dest_dir)
    return dest_dir / "retail_store_inventory.csv"


def read_rows(path: Path) -> list[dict[str, str]]:
    with path.open(encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def num(row: dict[str, str], key: str) -> float:
    return float(row.get(key) or 0)


def days_cover(row: dict[str, str]) -> float:
    sold = max(num(row, "Units Sold"), 1.0)
    return num(row, "Inventory Level") / sold


def classify(row: dict[str, str]) -> dict[str, str]:
    sold = num(row, "Units Sold")
    inventory = num(row, "Inventory Level")
    forecast = num(row, "Demand Forecast")
    promo = str(row.get("Holiday/Promotion") or "0") == "1"
    cover = days_cover(row)
    ape = abs(forecast - sold) / max(sold, 1.0)
    if sold >= inventory or cover < THRESH["stockout_days_cover"]:
        return {
            "is_exception": "true",
            "exception_code": "P-STK",
            "root_cause": "true_stockout",
            "rule": "stockout",
        }
    if ape > THRESH["forecast_ape"]:
        cause = "demand_promo_effect" if promo else "other"
        return {
            "is_exception": "true",
            "exception_code": "P-FCH",
            "root_cause": cause,
            "rule": "forecast_divergence",
        }
    overstock_cut = THRESH["promo_overstock_cover"] if promo else THRESH["overstock_cover"]
    if cover > overstock_cut:
        return {
            "is_exception": "true",
            "exception_code": "P-EXC",
            "root_cause": "demand_promo_effect" if promo else "other",
            "rule": "promo_adjusted_overstock",
        }
    return {
        "is_exception": "false",
        "exception_code": "none",
        "root_cause": "none",
        "rule": "none",
    }


def row_id(row: dict[str, str]) -> str:
    return f"{row['Date']}:{row['Store ID']}:{row['Product ID']}"


def agent_record(row: dict[str, str]) -> dict[str, str]:
    return {
        "id": row_id(row),
        "date": row["Date"],
        "store_id": row["Store ID"],
        "product_id": row["Product ID"],
        "category": row["Category"],
        "region": row["Region"],
        "inventory_level": row["Inventory Level"],
        "units_sold": row["Units Sold"],
        "units_ordered": row["Units Ordered"],
        "demand_forecast": row["Demand Forecast"],
        "holiday_promotion": row["Holiday/Promotion"],
        "weather": row["Weather Condition"],
        "seasonality": row["Seasonality"],
    }


def plant(rows: list[dict[str, str]], seed: int) -> tuple[list[dict[str, str]], list[dict]]:
    rng = random.Random(seed)
    planted = []
    chosen = list(rows)
    pool = [row for row in chosen if classify(row)["is_exception"] == "false"]
    rng.shuffle(pool)
    for row in pool[:4]:
        sold = rng.randint(36, 140)
        inventory = rng.randint(8, max(9, sold - 1))
        row["Units Sold"] = str(sold)
        row["Inventory Level"] = str(inventory)
        planted.append({"id": row_id(row), "kind": "planted_stockout"})
    distractors = [row for row in chosen if str(row.get("Holiday/Promotion")) == "1" and classify(row)["is_exception"] == "false"]
    rng.shuffle(distractors)
    for row in distractors[:4]:
        planted.append({"id": row_id(row), "kind": "promo_distractor"})
    chosen.sort(key=lambda row: (row["Date"], row["Store ID"], row["Product ID"]))
    return chosen, planted


def split_by_date(rows: list[dict[str, str]]) -> tuple[list[dict[str, str]], list[dict[str, str]]]:
    cut = MANIFEST["split"]["heldout_from"]
    train = [row for row in rows if row["Date"] < cut]
    held = [row for row in rows if row["Date"] >= cut]
    return train, held


def consecutive_runs(rows: list[dict[str, str]], seed: int, runs: int = 3, length: int = 3) -> list[dict[str, str]]:
    by_key: dict[tuple[str, str], list[dict[str, str]]] = {}
    for row in rows:
        by_key.setdefault((row["Store ID"], row["Product ID"]), []).append(row)
    candidates = []
    for series in by_key.values():
        series = sorted(series, key=lambda row: row["Date"])
        for i in range(len(series) - length + 1):
            window = series[i : i + length]
            codes = [classify(row)["exception_code"] for row in window]
            if codes[0] != "none" and len(set(codes)) == 1:
                dates = [datetime.strptime(row["Date"], "%Y-%m-%d") for row in window]
                if all((dates[j] - dates[j - 1]).days == 1 for j in range(1, length)):
                    candidates.append(window)
    rng = random.Random(seed)
    rng.shuffle(candidates)
    chosen = []
    seen: set[str] = set()
    taken = 0
    for window in candidates:
        ids = [row_id(row) for row in window]
        if any(item_id in seen for item_id in ids):
            continue
        chosen.extend(window)
        seen.update(ids)
        taken += 1
        if taken >= runs:
            break
    return chosen


def sample_rows(rows: list[dict[str, str]], seed: int, limit: int) -> list[dict[str, str]]:
    rng = random.Random(seed)
    chosen = consecutive_runs(rows, seed)
    seen = {row_id(row) for row in chosen}
    exceptions = [row for row in rows if classify(row)["is_exception"] == "true" and row_id(row) not in seen]
    normals = [row for row in rows if classify(row)["is_exception"] == "false" and row_id(row) not in seen]
    rng.shuffle(exceptions)
    rng.shuffle(normals)
    half = max(limit // 2, len(chosen))
    for row in exceptions:
        if len(chosen) >= half:
            break
        chosen.append(row)
        seen.add(row_id(row))
    for row in normals:
        if len(chosen) >= limit:
            break
        chosen.append(row)
        seen.add(row_id(row))
    chosen.sort(key=lambda row: (row["Date"], row["Store ID"], row["Product ID"]))
    return chosen


def assign_duplicates(rows: list[dict[str, str]]) -> list[dict[str, str]]:
    labels = []
    last_key = None
    first_id = ""
    ordered = sorted(rows, key=lambda row: (row["Store ID"], row["Product ID"], row["Date"]))
    for row in ordered:
        derived = classify(row)
        key = (row["Store ID"], row["Product ID"], derived["exception_code"])
        item_id = row_id(row)
        duplicate_of = ""
        if derived["is_exception"] == "true" and key == last_key:
            # consecutive calendar days only
            prev = labels[-1]
            prev_date = datetime.strptime(prev["date"], "%Y-%m-%d")
            this_date = datetime.strptime(row["Date"], "%Y-%m-%d")
            if (this_date - prev_date).days == 1:
                duplicate_of = first_id
            else:
                first_id = item_id
        else:
            first_id = item_id
        last_key = key if derived["is_exception"] == "true" else None
        labels.append({
            "id": item_id,
            "date": row["Date"],
            "store_id": row["Store ID"],
            "product_id": row["Product ID"],
            "duplicate_of": duplicate_of,
            "holiday_promotion": row["Holiday/Promotion"],
            "weather": row["Weather Condition"],
            **derived,
            "label_source": "derived",
        })
    labels.sort(key=lambda row: row["id"])
    return labels


def write_jsonl(path: Path, rows: list[dict]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, sort_keys=True) + "\n")


def write_split(out_dir: Path, train: list[dict[str, str]], held: list[dict[str, str]], planted: list[dict]) -> dict:
    write_jsonl(out_dir / "train" / "agent.jsonl", [agent_record(row) for row in train])
    write_jsonl(out_dir / "heldout" / "agent.jsonl", [agent_record(row) for row in held])
    write_jsonl(out_dir / "train" / "labels.jsonl", assign_duplicates(train))
    write_jsonl(out_dir / "heldout" / "labels.jsonl", assign_duplicates(held))
    (out_dir / "planted.json").write_text(json.dumps(planted, indent=2) + "\n", encoding="utf-8")
    summary = {
        "source": MANIFEST["source_url"],
        "license": MANIFEST["license"],
        "checksum": MANIFEST["checksum"],
        "rules_version": MANIFEST["rules_version"],
        "thresholds": THRESH,
        "train_rows": len(train),
        "heldout_rows": len(held),
        "labels": "derived",
    }
    (out_dir / "manifest.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    (out_dir / "ATTRIBUTION.md").write_text((HERE / "ATTRIBUTION.md").read_text(encoding="utf-8"), encoding="utf-8")
    (out_dir / "RULES.md").write_text((HERE / "RULES.md").read_text(encoding="utf-8"), encoding="utf-8")
    return summary


def load_rows(args: argparse.Namespace) -> list[dict[str, str]]:
    if args.csv:
        return read_rows(Path(args.csv))
    zip_path = Path(args.zip) if args.zip else CACHE / "inventory.zip"
    if args.zip:
        verify_zip(zip_path)
    elif not zip_path.exists() or args.force:
        download_zip(zip_path)
    else:
        verify_zip(zip_path)
    return read_rows(extract_csv(zip_path, CACHE / "raw"))


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true")
    parser.add_argument("--zip")
    parser.add_argument("--csv")
    parser.add_argument("--out", default="")
    parser.add_argument("--write-sample", action="store_true")
    parser.add_argument("--force", action="store_true")
    args = parser.parse_args()
    if args.offline:
        if not (SAMPLE / "train" / "agent.jsonl").exists():
            raise SystemExit("committed sample is missing")
        print(json.dumps({"source": "sample", "path": str(SAMPLE)}, indent=2))
        return 0
    rows = load_rows(args)
    train, held = split_by_date(rows)
    train = sample_rows(train, int(MANIFEST["seed"]), 60)
    held = sample_rows(held, int(MANIFEST["seed"]) + 1, 40)
    train, planted_train = plant(train, int(MANIFEST["seed"]))
    held, planted_held = plant(held, int(MANIFEST["seed"]) + 1)
    planted = [{"split": "train", **item} for item in planted_train] + [{"split": "heldout", **item} for item in planted_held]
    out = Path(args.out) if args.out else (SAMPLE if args.write_sample else CACHE / "prepared")
    print(json.dumps(write_split(out, train, held, planted), indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
