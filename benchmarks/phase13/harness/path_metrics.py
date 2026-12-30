#!/usr/bin/env python3
"""Offline recall and FDR by discovery path. Makes no paid model calls."""

from __future__ import annotations

import json
import os
import subprocess
import tempfile
from collections import defaultdict
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]


def planted_records() -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    discovery: list[dict[str, Any]] = []
    holdout: list[dict[str, Any]] = []
    for hour in range(72):
        qty = 0.0 if hour >= 10 else 5.0
        ts = f"2026-03-01T{hour % 24:02d}:00:00Z"
        discovery.append(
            {
                "table": "sales",
                "ts": ts,
                "store_id": "S1",
                "category": "dairy",
                "sku": "SKU-D1",
                "sales_qty": qty,
            }
        )
        discovery.append(
            {
                "table": "sales",
                "ts": ts,
                "store_id": "S2",
                "category": "grocery",
                "sku": "SKU-G1",
                "sales_qty": 5.0,
            }
        )
    for hour in range(24):
        ts = f"2026-03-04T{hour:02d}:00:00Z"
        holdout.append(
            {
                "table": "sales",
                "ts": ts,
                "store_id": "S1",
                "category": "dairy",
                "sku": "SKU-D1",
                "sales_qty": 0.0,
            }
        )
        holdout.append(
            {
                "table": "sales",
                "ts": ts,
                "store_id": "S2",
                "category": "grocery",
                "sku": "SKU-G1",
                "sales_qty": 5.0,
            }
        )
    return discovery, holdout


def null_records() -> list[dict[str, Any]]:
    rows: list[dict[str, Any]] = []
    for hour in range(48):
        ts = f"2026-03-01T{hour % 24:02d}:00:00Z"
        rows.append(
            {
                "table": "sales",
                "ts": ts,
                "store_id": "S1",
                "category": "dairy",
                "sku": "SKU-D1",
                "sales_qty": 4.0 + float(hour % 3),
            }
        )
        rows.append(
            {
                "table": "sales",
                "ts": ts,
                "store_id": "S2",
                "category": "grocery",
                "sku": "SKU-G1",
                "sales_qty": 5.0 + float(hour % 2),
            }
        )
    return rows


def _binary() -> Path | None:
    env = os.environ.get("AGENT_FACTORY_BIN")
    candidates = []
    if env:
        candidates.append(Path(env))
    candidates.extend([REPO / "agent-factory", REPO / "agent-factory.exe"])
    for path in candidates:
        if path.exists():
            return path
    return None


def _run_discover(binary: Path, discovery: list[dict[str, Any]], holdout: list[dict[str, Any]], work: Path) -> dict[str, Any]:
    rec = work / "discovery.json"
    hol = work / "holdout.json"
    rec.write_text(json.dumps(discovery), encoding="utf-8")
    hol.write_text(json.dumps(holdout), encoding="utf-8")
    env = os.environ.copy()
    env["AGENT_FACTORY_DB"] = str(work / "path-metrics.db")
    proc = subprocess.run(
        [str(binary), "proveit", "discover", "--domain", "pattern-discovery", "--records", str(rec), "--holdout", str(hol)],
        cwd=str(work),
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(proc.stderr.strip() or proc.stdout.strip() or "proveit discover failed")
    return json.loads(proc.stdout)


def _path_of(result: dict[str, Any]) -> str:
    if result.get("path"):
        return str(result["path"])
    detector = str(result.get("detector") or "")
    if "pack_detector" in detector:
        return "pack_detector"
    if result.get("recovery"):
        return str(result["recovery"])
    return "hypothesis_loop"


def _hit(confirmed: list[dict[str, Any]]) -> bool:
    for row in confirmed:
        slice_ = row.get("slice") or {}
        if isinstance(slice_, str):
            text = slice_
            if "SKU-D1" in text or "S1" in text:
                return True
            continue
        sku = str(slice_.get("sku") or "")
        store = str(slice_.get("store_id") or "")
        if sku == "SKU-D1" or store == "S1":
            return True
    return False


def report(binary: Path | None = None) -> dict[str, Any]:
    binary = binary or _binary()
    planted_discovery, planted_holdout = planted_records()
    null = null_records()
    by_path: dict[str, dict[str, float]] = defaultdict(lambda: {"planted_runs": 0, "null_runs": 0, "hits": 0, "false_discoveries": 0, "confirmed": 0})
    engine_ran = False
    planted_result: dict[str, Any] = {}
    null_result: dict[str, Any] = {}
    if binary is not None:
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp)
            planted_work = work / "planted"
            planted_work.mkdir()
            planted_result = _run_discover(binary, planted_discovery, planted_holdout, planted_work)
            null_work = work / "null"
            null_work.mkdir()
            null_result = _run_discover(binary, null, null, null_work)
            engine_ran = True
            planted_path = _path_of(planted_result)
            null_path = _path_of(null_result)
            by_path[planted_path]["planted_runs"] += 1
            by_path[planted_path]["hits"] += 1 if _hit(planted_result.get("confirmed") or []) else 0
            by_path[planted_path]["confirmed"] += len(planted_result.get("confirmed") or [])
            by_path[null_path]["null_runs"] += 1
            by_path[null_path]["false_discoveries"] += len(null_result.get("confirmed") or [])
            by_path[null_path]["confirmed"] += len(null_result.get("confirmed") or [])
    summary = {
        "offline": True,
        "llm_calls": 0,
        "engine_ran": engine_ran,
        "by_path": {},
        "planted": planted_result,
        "null": {"confirmed": (null_result.get("confirmed") or []), "path": _path_of(null_result) if null_result else ""},
    }
    for path, row in by_path.items():
        planted_runs = row["planted_runs"]
        confirmed = row["confirmed"]
        summary["by_path"][path] = {
            "planted_runs": planted_runs,
            "null_runs": row["null_runs"],
            "recall": (row["hits"] / planted_runs) if planted_runs else 0.0,
            "false_discoveries": row["false_discoveries"],
            "fdr": (row["false_discoveries"] / confirmed) if confirmed else 0.0,
        }
    return summary


def main() -> int:
    summary = report()
    out = REPO / "eval-results"
    out.mkdir(exist_ok=True)
    (out / "phase13-path-metrics.json").write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(json.dumps({"by_path": summary["by_path"], "engine_ran": summary["engine_ran"]}, indent=2, sort_keys=True))
    if summary["engine_ran"] and summary["null"]["confirmed"]:
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
