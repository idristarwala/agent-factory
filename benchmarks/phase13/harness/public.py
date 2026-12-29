#!/usr/bin/env python3
"""Public benchmark exporters, metrics, and local submission records. Never auto-submits."""

from __future__ import annotations

import csv
import json
import math
import subprocess
import sys
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]


def finite(value: float) -> bool:
    return not (math.isnan(value) or math.isinf(value))


def validate_tsb_ad(rows: list[dict[str, Any]]) -> None:
    if not rows:
        raise ValueError("missing series")
    seen = set()
    last = {}
    for row in rows:
        series = str(row.get("series_id") or "")
        ts = str(row.get("timestamp") or "")
        score = float(row.get("score"))
        if not series:
            raise ValueError("missing series")
        if not finite(score):
            raise ValueError("NaN values")
        key = (series, ts)
        if key in seen:
            raise ValueError("duplicate IDs")
        seen.add(key)
        if series in last and ts < last[series]:
            raise ValueError("mismatched timestamps")
        last[series] = ts


def export_tsb_ad(out_dir: Path, rows: list[dict[str, Any]], synthetic: bool) -> Path:
    if synthetic:
        raise ValueError("synthetic fixture results cannot be exported as official TSB-AD submissions")
    validate_tsb_ad(rows)
    out_dir.mkdir(parents=True, exist_ok=True)
    path = out_dir / "tsb_ad_scores.csv"
    with path.open("w", encoding="utf-8", newline="") as handle:
        writer = csv.writer(handle)
        writer.writerow(["series_id", "timestamp", "score"])
        for row in sorted(rows, key=lambda r: (r["series_id"], str(r["timestamp"]))):
            writer.writerow([row["series_id"], row["timestamp"], f"{float(row['score']):.8f}"])
    return path


def auroc(scores: list[float], labels: list[int]) -> float:
    pos = [s for s, y in zip(scores, labels) if y == 1]
    neg = [s for s, y in zip(scores, labels) if y != 1]
    if not pos or not neg:
        return 0.5
    wins = 0.0
    for p in pos:
        for n in neg:
            if p > n:
                wins += 1
            elif p == n:
                wins += 0.5
    return wins / (len(pos) * len(neg))


def expand(labels: list[int], window: int) -> list[int]:
    out = list(labels)
    for i, y in enumerate(labels):
        if y != 1:
            continue
        for d in range(1, window + 1):
            if i - d >= 0:
                out[i - d] = 1
            if i + d < len(out):
                out[i + d] = 1
    return out


def vus_roc(scores: list[float], labels: list[int], max_window: int = 2) -> float:
    return sum(auroc(scores, expand(labels, w)) for w in range(max_window + 1)) / (max_window + 1)


def pass_hat_k(task_trials: list[list[bool]]) -> float:
    if not task_trials:
        return 0.0
    passed = 0
    for trials in task_trials:
        if trials and all(trials):
            passed += 1
    return passed / len(task_trials)


def run_tau_mock(trials: int = 2) -> dict[str, Any]:
    mock = ROOT / "harness" / "tau_mock.py"
    proc = subprocess.Popen(
        [sys.executable, str(mock)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    assert proc.stdin and proc.stdout

    def rpc(method: str, params: dict | None = None, req_id: int = 1) -> dict:
        msg = {"jsonrpc": "2.0", "id": req_id, "method": method}
        if params is not None:
            msg["params"] = params
        proc.stdin.write(json.dumps(msg) + "\n")
        proc.stdin.flush()
        return json.loads(proc.stdout.readline())

    rpc("initialize", {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {"name": "ci", "version": "0"}})
    proc.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n")
    proc.stdin.flush()
    results: dict[str, list[bool]] = {"cancel": []}
    for i in range(trials):
        rpc("tools/call", {"name": "reset_task", "arguments": {"task_id": "cancel"}}, 10 + i)
        rpc("tools/call", {"name": "cancel_pending_order", "arguments": {"order_id": "o1"}}, 20 + i)
        got = rpc("tools/call", {"name": "get_db_hash", "arguments": {}}, 30 + i)
        gold = rpc("tools/call", {"name": "get_golden_hash", "arguments": {}}, 40 + i)
        results["cancel"].append(got["result"]["content"][0]["text"] == gold["result"]["content"][0]["text"])
    proc.stdin.close()
    if proc.stdout:
        proc.stdout.close()
    if proc.stderr:
        proc.stderr.close()
    proc.terminate()
    proc.wait(timeout=5)
    return {
        "tasks": ["cancel"],
        "trials": trials,
        "results": results,
        "pass_hat_k": pass_hat_k(list(results.values())),
        "pass_1": pass_hat_k([[row[0]] for row in results.values()]),
        "synthetic": True,
        "network": False,
    }


def local_status_record(benchmark: str, synthetic: bool) -> dict[str, Any]:
    notes = {
        "tsb-ad": "TSB-AD remains a public evaluation set. Local artifacts follow series_id,timestamp,score. No automatic upload.",
        "m5-style": "The original M5 competition is closed. Publish a reproducible M5-style WRMSSE/WSPL comparison; do not claim a live leaderboard place.",
        "tau-bench": "tau-bench Retail uses the committed mock or the public tau-retail MCP harness. Local pass^k is not an official leaderboard placement.",
    }
    return {
        "benchmark": benchmark,
        "status": "local",
        "synthetic": synthetic,
        "official": False,
        "auto_submitted": False,
        "notes": notes[benchmark],
    }


def write_status(path: Path, rows: list[dict[str, Any]]) -> None:
    path.write_text(json.dumps({"auto_submit": False, "items": rows}, indent=2) + "\n", encoding="utf-8")
