"""Sealed holdout policy: disjoint splits, seed reuse, freeze hashes, and CI refusal."""

from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
from typing import Any, Iterable

from .catalog import DEVELOPMENT_SEEDS, RETIRED_RELEASE_SEEDS, catalog, holdout_manifest, missing_holdouts

REPO = Path(__file__).resolve().parents[2]
SEALED_DIR_NAMES = ("sealed", "private-holdout", "release-holdout")


def chronological_split(rows: list[dict[str, Any]], time_key: str = "ts") -> dict[str, list[dict[str, Any]]]:
    ordered = sorted(rows, key=lambda row: str(row.get(time_key) or ""))
    n = len(ordered)
    cut_dev = n // 2
    cut_hold = (3 * n) // 4
    return {"development": ordered[:cut_dev], "holdout": ordered[cut_dev:cut_hold], "release_test": ordered[cut_hold:]}


def entity_split(rows: list[dict[str, Any]], entity_key: str = "entity_id") -> dict[str, list[dict[str, Any]]]:
    groups: dict[str, list[dict[str, Any]]] = {}
    for row in rows:
        groups.setdefault(str(row.get(entity_key) or row.get("id") or ""), []).append(row)
    keys = sorted(groups)
    n = len(keys)
    parts = {"development": [], "holdout": [], "release_test": []}
    for i, key in enumerate(keys):
        if n >= 3 and i >= (2 * n) // 3:
            parts["release_test"].extend(groups[key])
        elif n >= 2 and i >= n // 2:
            parts["holdout"].extend(groups[key])
        else:
            parts["development"].extend(groups[key])
    return parts


def overlap(left: Iterable[str], right: Iterable[str]) -> list[str]:
    return sorted(set(left) & set(right))


def dataset_checksum(rows: list[dict[str, Any]]) -> str:
    payload = json.dumps(rows, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(payload).hexdigest()


def freeze_hash(parts: dict[str, Any]) -> str:
    payload = json.dumps(parts, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(payload).hexdigest()


def sealed_paths_in_repo(root: Path | None = None) -> list[str]:
    root = root or REPO
    found = []
    skip = {".git", "web/node_modules", "sdk/ts/node_modules"}
    for dirpath, dirnames, filenames in os.walk(root):
        rel_dir = Path(dirpath).relative_to(root).as_posix()
        if any(rel_dir == item or rel_dir.startswith(item + "/") for item in skip):
            dirnames[:] = []
            continue
        base = Path(dirpath).name.lower()
        if base in SEALED_DIR_NAMES:
            found.append(rel_dir)
        for name in filenames:
            lowered = name.lower()
            if "sealed_seed" in lowered or lowered.endswith(".sealed.json"):
                found.append(f"{rel_dir}/{name}")
    return found


def reject_reused_seed(seed: int, retired: Iterable[int] | None = None, development: Iterable[int] | None = None) -> None:
    retired_set = set(retired if retired is not None else RETIRED_RELEASE_SEEDS)
    development_set = set(development if development is not None else DEVELOPMENT_SEEDS)
    if seed in retired_set:
        raise ValueError(f"retired release seed {seed} cannot be reused")
    if seed in development_set:
        raise ValueError(f"release seed {seed} collides with development data")


def refuse_pr_sealed_access(purpose: str) -> None:
    purpose = (purpose or "").strip().lower()
    if purpose in {"tune", "tuning", "prompt", "prompt_development", "pull_request", "development"}:
        raise PermissionError(f"sealed holdout is not available for {purpose}")
    if os.environ.get("GITHUB_EVENT_NAME") == "pull_request" and purpose not in {"", "offline_check"}:
        raise PermissionError("pull-request workflows cannot access sealed data")


def commitment_errors(manifest: list[dict[str, Any]] | None = None) -> list[str]:
    errors = []
    for row in manifest or holdout_manifest():
        value = str(row.get("commitment") or "")
        if len(value) != 64 or any(ch not in "0123456789abcdef" for ch in value):
            errors.append(f"{row.get('domain_id')} commitment is not a SHA-256 digest")
    return errors


def coverage_errors() -> list[str]:
    errors = []
    missing = missing_holdouts()
    if missing:
        errors.append("sealed holdout missing for " + ", ".join(missing))
    if len(holdout_manifest()) < len(catalog()):
        errors.append("holdout manifest is smaller than the domain catalog")
    leaked = sealed_paths_in_repo()
    if leaked:
        errors.append("sealed data present in the repository: " + ", ".join(leaked))
    errors.extend(commitment_errors())
    return errors


def release_gate(config_hash: str, frozen_hash: str, results: dict[str, Any] | None, viewed_then_changed: bool = False) -> dict[str, Any]:
    report = {"passed": False, "config_hash": config_hash, "frozen_hash": frozen_hash}
    if not results:
        report["reason"] = "missing sealed holdout results"
        return report
    if results.get("stale"):
        report["reason"] = "stale holdout results"
        return report
    if viewed_then_changed or results.get("viewed_then_changed"):
        report["reason"] = "prompt or threshold changed after viewing sealed results"
        return report
    if config_hash != frozen_hash:
        report["reason"] = "configuration changed after freeze"
        return report
    domains = results.get("domains") or {}
    missing = [row["id"] for row in catalog() if row["id"] not in domains]
    if missing:
        report["reason"] = "missing holdout results"
        report["missing"] = missing
        return report
    report["passed"] = True
    report["reason"] = "sealed holdout results match the frozen configuration"
    return report
