#!/usr/bin/env python3
"""Fail when a domain pack needs engine changes or the engine hard-codes pack names.

The guard:
- loads every discovered pack into an unmodified engine binary
- fails if internal/engine, internal/discovery, internal/steward, internal/governance, internal/runtime, internal/lessons, internal/observe, internal/decide, internal/actions, or internal/domains contains a pack id or a
  pack-unique slice/mechanism name that is not in the historical default vocabulary
- fails a pack-only tree when domain test cannot run
- can be pointed at a synthetic engine file to prove the domain-specific branch check
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
sys.path.insert(0, str(ROOT))

from harness.generality import discover_packs  # noqa: E402
from harness.schema import MECHANISMS, SLICE_KEYS, load_pack_vocab  # noqa: E402

HISTORICAL = set(SLICE_KEYS) | set(MECHANISMS) | {
    "store_id",
    "sku",
    "sales_qty",
    "on_hand",
    "promised_lead_hours",
    "actual_lead_hours",
}


def _fail(message: str) -> None:
    raise SystemExit(message)


def scan_engine(engine_root: Path, packs: list[Path]) -> list[str]:
    hits: list[str] = []
    files = list(engine_root.rglob("*.go"))
    texts = {}
    for path in files:
        if not path.is_file():
            continue
        # The Prove It catalog lists pack ids as public holdout commitments.
        # That catalog is not a domain-specific engine branch.
        if path.name in {"proveit.go", "proveit_test.go"}:
            continue
        texts[path] = path.read_text(encoding="utf-8")
    for pack in packs:
        vocab = load_pack_vocab(pack)
        pack_id = pack.name
        unique = []
        for name in list(vocab.get("slice_keys") or []) + list(vocab.get("mechanisms") or []):
            if name and name not in HISTORICAL and name not in {"no_pattern"}:
                unique.append(name)
        unique.append(pack_id)
        for path, text in texts.items():
            for name in unique:
                if not name or name in HISTORICAL:
                    continue
                if re.search(r"\b" + re.escape(name) + r"\b", text):
                    hits.append(f"{path.relative_to(REPO) if path.is_relative_to(REPO) else path}: hard-coded pack name {name}")
            if re.search(r"domain(?:ID|Id|_id)?\s*==\s*\"" + re.escape(pack_id) + r"\"", text):
                hits.append(f"{path}: domain-specific branch for {pack_id}")
    return hits


def load_packs(binary: Path, packs: list[Path]) -> list[str]:
    failures = []
    for pack in packs:
        proc = subprocess.run(
            [str(binary), "domain", "test", str(pack), "--require-eval", "--min-exact-match", "0.8", "--min-check-pass", "0.8"],
            cwd=str(REPO),
            capture_output=True,
            text=True,
        )
        if proc.returncode != 0:
            failures.append(f"{pack.name} cannot run on the unmodified engine: {proc.stderr or proc.stdout}")
    return failures


def git_coupling() -> list[str]:
    """If a pack changed and engine/domains also changed, require the engine diff to stay generic."""
    try:
        diff = subprocess.check_output(["git", "diff", "--name-only", "origin/main...HEAD"], cwd=str(REPO), text=True)
    except (subprocess.CalledProcessError, FileNotFoundError):
        try:
            diff = subprocess.check_output(["git", "diff", "--name-only", "HEAD"], cwd=str(REPO), text=True)
        except (subprocess.CalledProcessError, FileNotFoundError):
            return []
    names = [line.strip() for line in diff.splitlines() if line.strip()]
    pack_changed = any(name.startswith("benchmarks/phase13/domains/") or name.startswith("examples/") for name in names)
    engine_changed = [name for name in names if name.startswith("internal/engine/") or name.startswith("internal/discovery/") or name.startswith("internal/steward/") or name.startswith("internal/governance/") or name.startswith("internal/runtime/") or name.startswith("internal/lessons/") or name.startswith("internal/observe/") or name.startswith("internal/decide/") or name.startswith("internal/actions/") or name.startswith("internal/domains/")]
    if pack_changed and engine_changed:
        # Generic contract files are allowed; pack-id mentions in the diff are not.
        patch = subprocess.check_output(["git", "diff", "origin/main...HEAD", "--", "internal/engine", "internal/discovery", "internal/steward", "internal/governance", "internal/runtime", "internal/lessons", "internal/observe", "internal/decide", "internal/actions", "internal/domains"], cwd=str(REPO), text=True, stderr=subprocess.DEVNULL)
        packs = discover_packs()
        hits = []
        for pack in packs:
            if pack.name in patch and pack.name not in {"pattern-discovery"}:
                # Allow comments that mention the freeze, but not identifier coupling.
                if re.search(r"\b" + re.escape(pack.name) + r"\b", patch):
                    hits.append(f"engine/domains diff mentions pack {pack.name}")
        return hits
    return []


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", default=os.environ.get("AGENT_FACTORY_BIN") or str(REPO / "agent-factory"))
    parser.add_argument("--engine-root", default=str(REPO / "internal" / "engine"))
    parser.add_argument("--discovery-root", default=str(REPO / "internal" / "discovery"))
    parser.add_argument("--steward-root", default=str(REPO / "internal" / "steward"))
    parser.add_argument("--governance-root", default=str(REPO / "internal" / "governance"))
    parser.add_argument("--runtime-root", default=str(REPO / "internal" / "runtime"))
    parser.add_argument("--lessons-root", default=str(REPO / "internal" / "lessons"))
    parser.add_argument("--observe-root", default=str(REPO / "internal" / "observe"))
    parser.add_argument("--decide-root", default=str(REPO / "internal" / "decide"))
    parser.add_argument("--actions-root", default=str(REPO / "internal" / "actions"))
    parser.add_argument("--domains-root", default=str(REPO / "internal" / "domains"))
    parser.add_argument("--skip-load", action="store_true")
    parser.add_argument("--simulate-engine-file", default="")
    args = parser.parse_args()
    packs = discover_packs()
    if not packs:
        _fail("no domain packs discovered")
    engine_root = Path(args.engine_root)
    discovery_root = Path(args.discovery_root)
    steward_root = Path(args.steward_root)
    governance_root = Path(args.governance_root)
    runtime_root = Path(args.runtime_root)
    lessons_root = Path(args.lessons_root)
    observe_root = Path(args.observe_root)
    decide_root = Path(args.decide_root)
    actions_root = Path(args.actions_root)
    domains_root = Path(args.domains_root)
    hits = scan_engine(engine_root, packs) + scan_engine(discovery_root, packs) + scan_engine(steward_root, packs) + scan_engine(governance_root, packs) + scan_engine(runtime_root, packs) + scan_engine(lessons_root, packs) + scan_engine(observe_root, packs) + scan_engine(decide_root, packs) + scan_engine(actions_root, packs) + scan_engine(domains_root, packs)
    if args.simulate_engine_file:
        simulated = Path(args.simulate_engine_file)
        hits.extend(scan_engine(simulated.parent, packs) if simulated.is_dir() else [])
        text = simulated.read_text(encoding="utf-8") if simulated.is_file() else ""
        for pack in packs:
            if pack.name in text:
                hits.append(f"simulated engine contains pack id {pack.name}")
    failures = []
    binary = Path(args.binary)
    if not binary.is_absolute():
        binary = (REPO / binary).resolve()
    if not args.skip_load:
        if not binary.exists():
            _fail(f"engine binary missing: {binary}")
        failures.extend(load_packs(binary, packs))
    failures.extend(hits)
    report = {"ok": not failures, "failures": failures, "packs": [p.name for p in packs]}
    out = REPO / "eval-results"
    out.mkdir(exist_ok=True)
    (out / "pack-guard.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    if failures:
        _fail("pack guard failed:\n" + "\n".join(failures))
    print("pack guard passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
