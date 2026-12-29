#!/usr/bin/env python3
"""Prepare sampled Phase 13 subsets with chronological held-out splits.

Reads downloaded files from cache when present. Otherwise copies the in-tree
synthetic fixtures so CI and offline scoring still run.
"""

from __future__ import annotations

import argparse
import csv
import json
import shutil
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MANIFEST = json.loads((ROOT / "manifests" / "datasets.json").read_text(encoding="utf-8"))
CACHE = ROOT / "cache"
PREP = ROOT / "cache" / "prepared"


def sample_csv(src: Path, dest: Path, limit: int) -> int:
    dest.parent.mkdir(parents=True, exist_ok=True)
    with src.open(encoding="utf-8", newline="") as handle:
        reader = csv.DictReader(handle)
        rows = []
        for i, row in enumerate(reader):
            if i >= limit:
                break
            rows.append(row)
    if not rows:
        dest.write_text("", encoding="utf-8")
        return 0
    with dest.open("w", encoding="utf-8", newline="") as handle:
        writer = csv.DictWriter(handle, fieldnames=list(rows[0].keys()))
        writer.writeheader()
        writer.writerows(rows)
    return len(rows)


def chronological_split(rows: list[dict[str, str]], time_field: str, holdout_frac: float = 0.2):
    ordered = sorted(rows, key=lambda r: r.get(time_field) or "")
    cut = max(1, int(len(ordered) * (1 - holdout_frac)))
    return ordered[:cut], ordered[cut:]


def copy_fixture(dataset_id: str, fixture: str) -> Path:
    src = Path(fixture)
    if not src.is_absolute():
        src = ROOT.parents[1] / fixture
    dest = PREP / dataset_id
    if dest.exists():
        shutil.rmtree(dest)
    shutil.copytree(src, dest)
    return dest


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--sample", type=int, default=500)
    parser.add_argument("--dataset", action="append")
    args = parser.parse_args()
    PREP.mkdir(parents=True, exist_ok=True)
    summary = []
    wanted = set(args.dataset or [])
    for item in MANIFEST["datasets"]:
        if wanted and item["id"] not in wanted:
            continue
        cache_dir = CACHE / item["id"]
        prepared = {"id": item["id"], "source": "fixture"}
        csvs = list(cache_dir.glob("*.csv")) if cache_dir.exists() else []
        if csvs:
            dest = PREP / item["id"] / "agent"
            dest.mkdir(parents=True, exist_ok=True)
            for src in csvs:
                n = sample_csv(src, dest / src.name, args.sample)
                prepared["rows"] = n
            prepared["source"] = "download"
        else:
            copy_fixture(item["id"], item["fixture"])
        # Keep labels out of the prepared agent tree.
        label_src = Path(item["fixture"])
        if not label_src.is_absolute():
            label_src = ROOT.parents[1] / item["fixture"] / "labels"
        if label_src.exists():
            label_dest = PREP / item["id"] / "labels"
            if label_dest.exists():
                shutil.rmtree(label_dest)
            shutil.copytree(label_src, label_dest)
        summary.append(prepared)
        print(f"prepared {item['id']} from {prepared['source']}")
    (PREP / "prep-report.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
