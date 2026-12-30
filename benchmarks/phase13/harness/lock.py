"""Hash-lock the pattern-finding grader, synonym table, thresholds, and manifests."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parents[2]
TAMPERED = "evaluator_tampered"

LOCK_FILES = (
    ROOT / "grade.py",
    ROOT / "synonyms.json",
    ROOT / "thresholds.json",
    ROOT / "lock.py",
    ROOT / "schema.py",
)


def _normalize(raw: bytes) -> bytes:
    return raw.replace(b"\r\n", b"\n")


def hash_file(path: Path) -> str:
    return hashlib.sha256(_normalize(path.read_bytes())).hexdigest()


def lock_paths(extra: list[Path] | None = None) -> list[Path]:
    paths = [path for path in LOCK_FILES if path.exists()]
    for path in extra or []:
        if path.exists():
            paths.append(path)
    return sorted({path.resolve() for path in paths}, key=lambda p: p.as_posix())


def build_lock(extra: list[Path] | None = None) -> dict[str, Any]:
    files = []
    digest = hashlib.sha256()
    for path in lock_paths(extra):
        rel = path.relative_to(REPO).as_posix() if REPO in path.parents or path == REPO else path.name
        try:
            rel = path.resolve().relative_to(REPO.resolve()).as_posix()
        except ValueError:
            rel = path.name
        file_hash = hash_file(path)
        files.append({"path": rel, "sha256": file_hash})
        digest.update(rel.encode("utf-8"))
        digest.update(b"\0")
        digest.update(file_hash.encode("utf-8"))
        digest.update(b"\n")
    return {"hash": digest.hexdigest(), "files": files}


def verify_lock(expected: dict[str, Any], extra: list[Path] | None = None) -> dict[str, Any]:
    current = build_lock(extra)
    if current["hash"] != expected.get("hash"):
        changed = []
        before = {row["path"]: row["sha256"] for row in expected.get("files") or []}
        after = {row["path"]: row["sha256"] for row in current["files"]}
        for path in sorted(set(before) | set(after)):
            if before.get(path) != after.get(path):
                changed.append(path)
        raise RuntimeError(f"{TAMPERED}: {', '.join(changed) or 'evaluator hash mismatch'}")
    return current


def write_lock(path: Path, extra: list[Path] | None = None) -> dict[str, Any]:
    lock = build_lock(extra)
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(lock, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return lock
