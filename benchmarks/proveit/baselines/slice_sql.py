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


def rate_difference_p(slice_hits: int, slice_n: int, rest_hits: int, rest_n: int) -> float:
    binary = _binary()
    if not binary:
        raise RuntimeError("agent-factory binary is required so slice search can call learning.RateDifferencePValue")
    proc = subprocess.run(
        [
            binary, "stats", "proportion",
            "--slice-hits", str(slice_hits), "--slice-n", str(slice_n),
            "--rest-hits", str(rest_hits), "--rest-n", str(rest_n),
        ],
        check=True,
        capture_output=True,
        text=True,
    )
    return float(json.loads(proc.stdout)["p_value"])


def slice_search(records: list[dict[str, Any]], dimensions: list[str], outcome: str = "outcome", threshold: float = 0.05) -> list[dict[str, Any]]:
    groups: dict[str, dict[str, Any]] = {}
    global_hits, global_n = 0, 0
    for rec in records:
        global_n += 1
        hit = float(rec.get(outcome) or 0) > 0
        if hit:
            global_hits += 1
        slice_vals = {dim: rec[dim] for dim in dimensions if rec.get(dim) not in (None, "")}
        if not slice_vals:
            continue
        key = "|".join(f"{k}={slice_vals[k]}" for k in sorted(slice_vals))
        bucket = groups.setdefault(key, {"slice": slice_vals, "hits": 0, "n": 0})
        bucket["n"] += 1
        if hit:
            bucket["hits"] += 1
    rows = []
    raw = []
    for key in sorted(groups):
        bucket = groups[key]
        rest_hits = global_hits - int(bucket["hits"])
        rest_n = global_n - int(bucket["n"])
        p = rate_difference_p(int(bucket["hits"]), int(bucket["n"]), rest_hits, rest_n)
        raw.append(p)
        rows.append({**bucket, "raw_p": p, "rest_hits": rest_hits, "rest_n": rest_n, "method": "sql_group_by"})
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
