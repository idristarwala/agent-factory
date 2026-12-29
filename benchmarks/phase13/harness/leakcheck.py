"""Ensure ground-truth fields never appear in agent-visible files."""

from __future__ import annotations

import csv
from pathlib import Path

from .schema import FORBIDDEN_AGENT_FIELDS

SEALED_TOKENS = (
    "sealed_seed",
    "release_seed",
    "private_seed",
    "holdout_label",
)


def scan_agent_tree(root: Path) -> list[str]:
    leaks: list[str] = []
    root = Path(root)
    for path in sorted(root.rglob("*")):
        if not path.is_file():
            continue
        rel = path.relative_to(root).as_posix()
        if "label" in rel.lower() or "ground_truth" in rel.lower():
            leaks.append(f"label path is agent-visible: {rel}")
            continue
        text = path.read_text(encoding="utf-8", errors="ignore")
        lowered = text.lower()
        for field in FORBIDDEN_AGENT_FIELDS:
            if field in lowered:
                leaks.append(f"{rel} contains forbidden token {field}")
        for token in SEALED_TOKENS:
            if token in lowered:
                leaks.append(f"{rel} contains sealed token {token}")
        if "sealed/" in rel.lower() or rel.lower().startswith("labels/"):
            leaks.append(f"sealed or label path is agent-visible: {rel}")
        if path.suffix == ".csv" and text.strip():
            reader = csv.DictReader(text.splitlines())
            for name in reader.fieldnames or []:
                if name.lower() in FORBIDDEN_AGENT_FIELDS:
                    leaks.append(f"{rel} has forbidden column {name}")
    return leaks
