#!/usr/bin/env python3
"""Offline recall and FDR by discovery path. Makes no paid model calls."""

from __future__ import annotations

import csv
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


def planted_labels() -> dict[str, Any]:
    labels = ROOT / "fixtures" / "planted-seed-13" / "labels" / "ground_truth.json"
    if labels.exists():
        return json.loads(labels.read_text(encoding="utf-8"))
    return {
        "patterns": [
            {
                "mechanism": "phantom_inventory",
                "slice": {"store_id": "S1", "sku": "SKU-D1"},
            }
        ]
    }


def _load_fixture_dir(directory: Path) -> list[dict[str, Any]]:
    rows: list[dict[str, Any]] = []
    for table in ("sales", "inventory", "deliveries", "tickets", "promotions", "series"):
        path = directory / f"{table}.csv"
        if not path.exists():
            continue
        with path.open(encoding="utf-8", newline="") as handle:
            reader = csv.DictReader(handle)
            for index, item in enumerate(reader, start=1):
                row = dict(item)
                row["id"] = f"{directory.name}-{table}-{index}"
                row["table"] = table
                rows.append(row)
    return rows


def scenario_records() -> tuple[list[dict[str, Any]], list[dict[str, Any]], list[dict[str, Any]], list[dict[str, Any]], dict[str, Any]]:
    planted_dir = ROOT / "fixtures" / "planted-seed-13"
    null_dir = ROOT / "fixtures" / "null-seed-13"
    if (planted_dir / "agent").exists() and (null_dir / "agent").exists():
        return (
            _load_fixture_dir(planted_dir / "agent"),
            _load_fixture_dir(planted_dir / "heldout"),
            _load_fixture_dir(null_dir / "agent"),
            _load_fixture_dir(null_dir / "heldout"),
            planted_labels(),
        )
    discovery, holdout = planted_records()
    null = null_records()
    return discovery, holdout, null, null, planted_labels()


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


def _source_of(row: dict[str, Any], fallback: str) -> str:
    source = str(row.get("source") or "")
    if source:
        return source
    path = str(row.get("path") or fallback)
    if path == "pack_detector":
        return "pack_detector"
    if path == "tool_scan":
        return "tool_scan"
    return "model_plan"


def _findings_by_source(result: dict[str, Any]) -> dict[str, list[dict[str, Any]]]:
    grouped: dict[str, list[dict[str, Any]]] = defaultdict(list)
    fallback = _path_of(result)
    for row in result.get("confirmed") or []:
        grouped[_source_of(row, fallback)].append(row)
    return grouped


def _baseline_of(result: dict[str, Any]) -> list[dict[str, Any]]:
    """What the pack's own checks confirmed. The engine reports it apart from the agents."""
    baseline = result.get("detector_baseline") or {}
    if baseline.get("error"):
        raise RuntimeError(f"detector baseline failed: {baseline['error']}")
    return list(baseline.get("confirmed") or [])


def _slice_of(row: dict[str, Any]) -> dict[str, str]:
    slice_ = row.get("slice") or {}
    if isinstance(slice_, str):
        return {"label": slice_}
    return {str(k): str(v) for k, v in slice_.items()}


def _matches_gold(row: dict[str, Any], gold: dict[str, Any]) -> bool:
    if str(row.get("mechanism") or "") != str(gold.get("mechanism") or ""):
        return False
    pred = _slice_of(row)
    want = {str(k): str(v) for k, v in (gold.get("slice") or {}).items()}
    return pred == want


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


def _score_source(findings: list[dict[str, Any]], labels: dict[str, Any], planted: bool) -> dict[str, float]:
    gold = labels.get("patterns") or []
    hits = 0
    used: set[int] = set()
    false = 0
    for row in findings:
        matched = None
        for i, item in enumerate(gold):
            if i not in used and _matches_gold(row, item):
                matched = i
                break
        if matched is None:
            # Unmatched findings and repeats of a correct finding are false discoveries.
            false += 1
        else:
            used.add(matched)
            hits += 1
    confirmed = len(findings)
    recall = (hits / len(gold)) if planted and gold else 0.0
    fdr = (false / confirmed) if confirmed else 0.0
    return {
        "confirmed": confirmed,
        "hits": hits,
        "false_discoveries": false if planted else confirmed,
        "recall": recall,
        "fdr": fdr if planted else (1.0 if confirmed else 0.0),
    }


def report(binary: Path | None = None) -> dict[str, Any]:
    binary = binary or _binary()
    planted_discovery, planted_holdout, null, null_holdout, labels = scenario_records()
    by_path: dict[str, dict[str, float]] = defaultdict(lambda: {"planted_runs": 0, "null_runs": 0, "hits": 0, "false_discoveries": 0, "confirmed": 0})
    by_source: dict[str, dict[str, float]] = {}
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
            null_result = _run_discover(binary, null, null_holdout, null_work)
            engine_ran = True
            for path, confirmed in (
                (_path_of(planted_result), planted_result.get("confirmed") or []),
                ("pack_detector", _baseline_of(planted_result)),
            ):
                score = _score_source(confirmed, labels, True)
                by_path[path]["planted_runs"] += 1
                by_path[path]["hits"] += score["hits"]
                by_path[path]["false_discoveries"] += score["false_discoveries"]
                by_path[path]["confirmed"] += len(confirmed)
            for path, confirmed in (
                (_path_of(null_result), null_result.get("confirmed") or []),
                ("pack_detector", _baseline_of(null_result)),
            ):
                by_path[path]["null_runs"] += 1
                by_path[path]["false_discoveries"] += len(confirmed)
                by_path[path]["confirmed"] += len(confirmed)
            planted_groups = _findings_by_source(planted_result)
            null_groups = _findings_by_source(null_result)
            if "pack_detector" in planted_groups or "pack_detector" in null_groups:
                raise RuntimeError("a pack detector finding was reported as a discovery")
            planted_groups["pack_detector"] = _baseline_of(planted_result)
            null_groups["pack_detector"] = _baseline_of(null_result)
            for source in sorted(set(planted_groups) | set(null_groups) | {"model_plan", "pack_detector"}):
                planted_score = _score_source(planted_groups.get(source) or [], labels, True)
                null_score = _score_source(null_groups.get(source) or [], {"patterns": []}, False)
                planted_false = planted_score["false_discoveries"]
                null_false = null_score["false_discoveries"]
                planted_confirmed = planted_score["confirmed"]
                null_confirmed = null_score["confirmed"]
                combined = planted_confirmed + null_confirmed
                by_source[source] = {
                    "planted_confirmed": planted_confirmed,
                    "null_confirmed": null_confirmed,
                    "recall": planted_score["recall"],
                    "false_discoveries": planted_false + null_false,
                    "planted_false_discoveries": planted_false,
                    "null_false_discoveries": null_false,
                    "planted_fdr": planted_score["fdr"],
                    "null_fdr": (null_false / null_confirmed) if null_confirmed else 0.0,
                    "fdr": ((planted_false + null_false) / combined) if combined else 0.0,
                }
    summary = {
        "offline": True,
        "llm_calls": 0,
        "engine_ran": engine_ran,
        "detector_baseline_ran": bool(planted_result.get("detector_baseline")) and bool(null_result.get("detector_baseline")),
        "by_path": {},
        "by_source": by_source,
        "model_plan_recall": (by_source.get("model_plan") or {}).get("recall", 0.0),
        "pack_detector_recall": (by_source.get("pack_detector") or {}).get("recall", 0.0),
        "planted": planted_result,
        "null": {"confirmed": (null_result.get("confirmed") or []) + _baseline_of(null_result), "path": _path_of(null_result) if null_result else ""},
    }
    for path, row in by_path.items():
        planted_runs = row["planted_runs"]
        confirmed = row["confirmed"]
        summary["by_path"][path] = {
            "planted_runs": planted_runs,
            "null_runs": row["null_runs"],
            "recall": (row["hits"] / max(1, len(labels.get("patterns") or []))) if planted_runs else 0.0,
            "false_discoveries": row["false_discoveries"],
            "fdr": (row["false_discoveries"] / confirmed) if confirmed else 0.0,
        }
    return summary


def main() -> int:
    summary = report()
    out = REPO / "eval-results"
    out.mkdir(exist_ok=True)
    (out / "phase13-path-metrics.json").write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(json.dumps({"by_path": summary["by_path"], "by_source": summary["by_source"], "engine_ran": summary["engine_ran"]}, indent=2, sort_keys=True))
    if summary["engine_ran"] and (summary["null"]["confirmed"] or not summary["detector_baseline_ran"]):
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
