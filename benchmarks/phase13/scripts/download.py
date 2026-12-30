#!/usr/bin/env python3
"""Download Phase 13 datasets into a gitignored cache. Never writes large files into git."""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MANIFEST = ROOT / "manifests" / "datasets.json"
CACHE = ROOT / "cache"

PUBLIC_URLS = {
    "freshretailnet-50k": [
        "https://huggingface.co/datasets/Dingdong-Inc/FreshRetailNet-50K/resolve/main/data/eval.parquet",
    ],
    "sapibench": [
        "https://raw.githubusercontent.com/clcamar74/SAPiBench-inventory-simulation-dataset-2026/main/material_master.csv",
        "https://raw.githubusercontent.com/clcamar74/SAPiBench-inventory-simulation-dataset-2026/main/synthetic_7year_demand.csv",
    ],
    "online-retail-ii": [
        "https://archive.ics.uci.edu/static/public/502/online+retail+ii.zip",
    ],
    "itsm-uci": [
        "https://archive.ics.uci.edu/static/public/498/incident+management+process+enriched+event+log.zip",
    ],
    "m5": [
        "https://zenodo.org/records/12636070/files/m5-forecasting-accuracy.zip?download=1",
    ],
    "tsb-ad": [
        "https://www.thedatum.org/datasets/TSB-AD-U.zip",
    ],
    "anomod": [
        "https://zenodo.org/records/18342898/files/AnoMod.zip?download=1",
    ],
    "msds": [
        "https://zenodo.org/records/3549604/files/sequential_data.zip?download=1",
    ],
}


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 16), b""):
            digest.update(chunk)
    return digest.hexdigest()


def md5(path: Path) -> str:
    digest = hashlib.md5()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 16), b""):
            digest.update(chunk)
    return digest.hexdigest()


def download(url: str, dest: Path) -> None:
    dest.parent.mkdir(parents=True, exist_ok=True)
    print(f"GET {url}")
    urllib.request.urlretrieve(url, dest)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--dataset", action="append", help="Dataset id from the manifest; default is every public id")
    parser.add_argument("--force", action="store_true")
    args = parser.parse_args()
    manifest = json.loads(MANIFEST.read_text(encoding="utf-8"))
    wanted = set(args.dataset or [])
    CACHE.mkdir(parents=True, exist_ok=True)
    report = []
    for item in manifest["datasets"]:
        if wanted and item["id"] not in wanted:
            continue
        entry = {"id": item["id"], "status": "skipped"}
        if item.get("manual_download") or item.get("login_required"):
            entry["status"] = "manual"
            entry["reason"] = item.get("notes")
            print(f"{item['id']}: manual download required ({item['license']})")
            report.append(entry)
            continue
        urls = PUBLIC_URLS.get(item["id"])
        if not urls:
            entry["status"] = "manual"
            entry["reason"] = "no public direct URL recorded"
            report.append(entry)
            continue
        files = []
        for url in urls:
            name = url.rstrip("/").split("/")[-1].split("?")[0]
            dest = CACHE / item["id"] / name
            if dest.exists() and not args.force:
                print(f"exists {dest}")
            else:
                try:
                    download(url, dest)
                except Exception as exc:  # noqa: BLE001
                    entry["status"] = "failed"
                    entry["error"] = str(exc)
                    report.append(entry)
                    break
            files.append(
                {
                    "path": str(dest.relative_to(ROOT)),
                    "sha256": sha256(dest),
                    "md5": md5(dest),
                    "bytes": dest.stat().st_size,
                }
            )
        else:
            entry["status"] = "downloaded"
            entry["files"] = files
            report.append(entry)
            continue
    out = CACHE / "download-report.json"
    out.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(f"wrote {out}")
    return 0 if all(r["status"] in {"downloaded", "manual", "skipped"} for r in report) else 1


if __name__ == "__main__":
    sys.exit(main())
