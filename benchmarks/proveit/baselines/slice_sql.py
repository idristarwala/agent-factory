"""SQL GROUP BY slice search. P-values and FDR come from the Go primitives."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
from pathlib import Path
from typing import Any

REPO = Path(__file__).resolve().parents[3]


def _binary() -> str | None:
    env = os.environ.get("AGENT_FACTORY_BIN")
    candidates = []
    if env:
        candidates.extend([env, env + ".exe"])
    candidates.extend([str(REPO / "agent-factory"), str(REPO / "agent-factory.exe")])
    which = shutil.which("agent-factory") or shutil.which("agent-factory.exe")
    if which:
        candidates.append(which)
    for candidate in candidates:
        if candidate and Path(candidate).exists():
            return candidate
    return None


def adjust_pvalues(p_values: list[float], method: str = "benjamini_hochberg") -> list[float]:
    binary = _binary()
    if not binary:
        raise RuntimeError("agent-factory binary is required so slice search can call learning.AdjustPValues")
    raw = ",".join(str(p) for p in p_values)
    proc = subprocess.run(
        [binary, "stats", "adjust", "--pvalues", raw, "--method", method],
        check=True,
        capture_output=True,
        text=True,
    )
    return list(json.loads(proc.stdout)["adjusted"])


def binomial_tail(k: int, n: int) -> float:
    binary = _binary()
    if not binary:
        raise RuntimeError("agent-factory binary is required so slice search can call learning.BinomialTail")
    proc = subprocess.run(
        [binary, "stats", "binomial", "--k", str(k), "--n", str(n)],
        check=True,
        capture_output=True,
        text=True,
    )
    return float(json.loads(proc.stdout)["p_value"])


def slice_search(records: list[dict[str, Any]], dimensions: list[str], outcome: str = "outcome", threshold: float = 0.05) -> list[dict[str, Any]]:
    groups: dict[str, dict[str, Any]] = {}
    for rec in records:
        slice_vals = {dim: rec[dim] for dim in dimensions if rec.get(dim) not in (None, "")}
        if not slice_vals:
            continue
        key = "|".join(f"{k}={slice_vals[k]}" for k in sorted(slice_vals))
        bucket = groups.setdefault(key, {"slice": slice_vals, "hits": 0, "n": 0})
        bucket["n"] += 1
        if float(rec.get(outcome) or 0) > 0:
            bucket["hits"] += 1
    rows = []
    raw = []
    for key in sorted(groups):
        bucket = groups[key]
        p = binomial_tail(int(bucket["hits"]), int(bucket["n"]))
        raw.append(p)
        rows.append({**bucket, "raw_p": p, "method": "sql_group_by"})
    adjusted = adjust_pvalues(raw) if raw else []
    findings = []
    for row, adj in zip(rows, adjusted):
        row["adjusted_p"] = adj
        row["correction"] = "benjamini_hochberg"
        row["threshold"] = threshold
        if adj <= threshold:
            row["confirmed"] = True
            row["mechanism"] = "sql_slice"
            findings.append(row)
    return findings
