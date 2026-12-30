"""Public catalog of benchmark domains, tasks, and sealed-holdout commitments."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parents[1]
MANIFEST = ROOT / "manifests" / "holdouts.json"

PHASES = [
    {"id": "phase-1-retail-catalog", "phase": 1, "tasks": ["classification", "single_llm"], "split": "entity"},
    {"id": "phase-2-health-wellness", "phase": 2, "tasks": ["classification", "single_llm"], "split": "entity"},
    {"id": "phase-3-supply-chain", "phase": 3, "tasks": ["classification", "forecasting", "single_llm"], "split": "chronological"},
    {"id": "phase-4-cybersecurity", "phase": 4, "tasks": ["classification", "single_llm"], "split": "entity"},
    {"id": "phase-5-finance", "phase": 5, "tasks": ["classification", "single_llm"], "split": "entity"},
    {"id": "phase-6-taubench-retail", "phase": 6, "tasks": ["multi_turn", "single_llm"], "split": "entity"},
    {"id": "phase-7-last-mile", "phase": 7, "tasks": ["classification", "single_llm"], "split": "chronological"},
    {"id": "phase-8-freight-routing", "phase": 8, "tasks": ["tools", "single_llm"], "split": "entity"},
    {"id": "phase-9-ticketing", "phase": 9, "tasks": ["classification", "single_llm"], "split": "entity"},
    {"id": "phase-10-lia-availability", "phase": 10, "tasks": ["classification", "single_llm"], "split": "entity"},
    {"id": "phase-11-assortment", "phase": 11, "tasks": ["tools", "single_llm"], "split": "entity"},
    {"id": "phase-12-cid-feed", "phase": 12, "tasks": ["classification", "single_llm"], "split": "family"},
    {"id": "phase-13-incident-cluster", "phase": 13, "pack": "benchmarks/phase13/domains/incident-rca", "pattern_finding": True, "tasks": ["slice_search", "anomaly", "single_llm"], "split": "chronological"},
    {"id": "phase-14-inventory-censor", "phase": 14, "pack": "benchmarks/phase13/domains/inventory-anomaly", "pattern_finding": True, "tasks": ["slice_search", "anomaly", "single_llm"], "split": "chronological"},
    {"id": "phase-15-forecast-hierarchy", "phase": 15, "pack": "benchmarks/phase13/domains/forecast-regime", "pattern_finding": True, "tasks": ["forecasting", "anomaly", "slice_search", "single_llm"], "split": "chronological"},
]

PACKS = [
    {"id": "pattern-discovery", "phase": 13, "pack": "benchmarks/phase13/domains/pattern-discovery", "pattern_finding": True, "tasks": ["slice_search", "anomaly", "forecasting", "single_llm"], "split": "chronological"},
    {"id": "incident-rca", "phase": 13, "pack": "benchmarks/phase13/domains/incident-rca", "pattern_finding": True, "tasks": ["slice_search", "anomaly", "single_llm"], "split": "chronological"},
    {"id": "inventory-anomaly", "phase": 13, "pack": "benchmarks/phase13/domains/inventory-anomaly", "pattern_finding": True, "tasks": ["slice_search", "anomaly", "single_llm"], "split": "chronological"},
    {"id": "forecast-regime", "phase": 13, "pack": "benchmarks/phase13/domains/forecast-regime", "pattern_finding": True, "tasks": ["forecasting", "anomaly", "slice_search", "single_llm"], "split": "chronological"},
    {"id": "energy-load", "phase": 13, "pack": "benchmarks/phase13/domains/energy-load", "pattern_finding": True, "tasks": ["forecasting", "anomaly", "slice_search", "single_llm"], "split": "chronological"},
    {"id": "finance-anomaly", "phase": 13, "pack": "benchmarks/phase13/domains/finance-anomaly", "pattern_finding": True, "tasks": ["anomaly", "slice_search", "single_llm"], "split": "chronological"},
    {"id": "healthcare-ops", "phase": 13, "pack": "benchmarks/phase13/domains/healthcare-ops", "pattern_finding": True, "tasks": ["anomaly", "slice_search", "single_llm"], "split": "chronological"},
]

DEVELOPMENT_SEEDS = (7, 13, 21, 99)
RETIRED_RELEASE_SEEDS: tuple[int, ...] = ()


def catalog() -> list[dict[str, Any]]:
    rows = []
    for item in PHASES + PACKS:
        row = dict(item)
        row.setdefault("pattern_finding", False)
        row["null_controls"] = bool(row["pattern_finding"])
        rows.append(row)
    return rows


def pattern_finding_domains() -> list[dict[str, Any]]:
    return [row for row in catalog() if row.get("pattern_finding")]


def commitment(domain_id: str, split_version: str = "v1.3.0-wave1", extra: dict[str, Any] | None = None) -> str:
    payload = {"domain_id": domain_id, "split_version": split_version}
    if extra:
        payload.update(extra)
    raw = json.dumps(payload, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def holdout_commitment(row: dict[str, Any]) -> str:
    body = {k: v for k, v in row.items() if k != "commitment"}
    pack = body.get("pack")
    if not pack:
        for item in catalog():
            if item["id"] == body.get("domain_id") and item.get("pack"):
                pack = item["pack"]
                break
    if pack:
        pack_dir = REPO / str(pack)
        digest = hashlib.sha256()
        if pack_dir.exists():
            for file in sorted(p for p in pack_dir.rglob("*") if p.is_file()):
                digest.update(file.relative_to(pack_dir).as_posix().encode("utf-8"))
                digest.update(file.read_bytes())
        body["pack_sha256"] = digest.hexdigest()
    raw = json.dumps(body, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def holdout_manifest() -> list[dict[str, Any]]:
    if MANIFEST.exists():
        data = json.loads(MANIFEST.read_text(encoding="utf-8"))
        return list(data.get("holdouts") or data)
    rows = []
    for item in catalog():
        rows.append(
            {
                "domain_id": item["id"],
                "phase": item["phase"],
                "split": item["split"],
                "split_version": "v1.3.0-wave1",
                "public_partitions": ["train", "development"],
                "sealed_partitions": ["holdout", "release_test"],
                "commitment": commitment(item["id"]),
                "pattern_finding": item.get("pattern_finding", False),
                "null_controls": item.get("null_controls", False),
            }
        )
    return rows


def missing_holdouts(manifest: list[dict[str, Any]] | None = None) -> list[str]:
    have = {row["domain_id"] for row in (manifest or holdout_manifest())}
    return [row["id"] for row in catalog() if row["id"] not in have]


def missing_null_controls() -> list[str]:
    packs = REPO / "benchmarks" / "phase13" / "domains"
    missing = []
    declared = {row["id"] for row in pattern_finding_domains()}
    if packs.exists():
        for path in sorted(packs.iterdir()):
            if path.is_dir() and path.name not in declared:
                missing.append(path.name)
    for row in pattern_finding_domains():
        if not row.get("null_controls"):
            missing.append(row["id"])
    return missing
