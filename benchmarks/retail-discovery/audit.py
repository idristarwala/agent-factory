"""Leak checks: what the agents were given before a run, and what went in and out during it."""

from __future__ import annotations

import json
from pathlib import Path

from generate import PROBLEMS


def sealed_strings(sealed_dir: Path) -> dict[str, str]:
    """Strings that only exist on the sealed side. Places and dates are left out, because a right answer names them."""
    strings = {str(sealed_dir.resolve()): "sealed path", str(sealed_dir): "sealed path"}
    strings[(sealed_dir / "seed").read_text(encoding="utf-8").strip()] = "seed"
    for path in sealed_dir.glob("*.json"):
        strings[json.loads(path.read_text(encoding="utf-8"))["canary"]] = "canary"
        strings[path.name] = "answer file"
    strings.update({name: "problem name" for name in PROBLEMS})
    return strings


def leaves(value) -> str:
    """Every string inside a message, without the escaping that JSON would add."""
    if isinstance(value, dict):
        return "\n".join(leaves(item) for pair in value.items() for item in pair)
    if isinstance(value, (list, tuple)):
        return "\n".join(leaves(item) for item in value)
    return str(value)


def scan(text: str, strings: dict[str, str]) -> list[str]:
    lowered = text.lower()
    return sorted({f"{label}: {value}" if label == "problem name" else label for value, label in strings.items() if value and value.lower() in lowered})


def audit_inputs(agent_dir: Path, sealed_dir: Path) -> list[str]:
    strings = sealed_strings(sealed_dir)
    hits = []
    for path in sorted(agent_dir.rglob("*")):
        if path.is_symlink():
            hits.append(f"{path.relative_to(agent_dir)}: link")
        elif path.name == ".git":
            hits.append(f"{path.relative_to(agent_dir)}: git history")
        elif path.is_file():
            found = scan(path.name + "\n" + path.read_text(encoding="utf-8"), strings)
            hits += [f"{path.relative_to(agent_dir)}: {hit}" for hit in found]
    return hits


def audit_transcripts(transcripts: dict[str, list], sealed_dir: Path) -> dict:
    """`transcripts` maps a dataset id to every message and tool call. No transcript means no pass."""
    strings = sealed_strings(sealed_dir)
    hits = []
    for dataset, entries in sorted(transcripts.items()):
        if not entries:
            hits.append(f"{dataset}: no transcript")
        hits += [f"{dataset}: {hit}" for hit in scan(leaves(entries), strings)]
    missing = sorted({path.stem for path in sealed_dir.glob("*.json")} - set(transcripts))
    hits += [f"{dataset}: no transcript" for dataset in missing]
    return {"passes": not hits, "hits": hits, "transcripts": len(transcripts)}
