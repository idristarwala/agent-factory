"""Offline Prove It fixtures for anomaly VUS, multi-dim RCA, and causal RCA."""

from __future__ import annotations

import json
import os
import subprocess
from pathlib import Path
from typing import Any

from .runner import _binary


def run_pattern_eval() -> dict[str, Any]:
    binary = _binary()
    proc = subprocess.run(
        [binary, "pattern", "eval"],
        capture_output=True,
        text=True,
        env=os.environ.copy(),
    )
    if proc.returncode != 0:
        raise RuntimeError(f"agent-factory pattern eval failed: {proc.stderr or proc.stdout}")
    text = proc.stdout.strip()
    start = text.find("{")
    if start < 0:
        raise RuntimeError("agent-factory pattern eval produced no JSON")
    payload = json.loads(text[start:])
    anomaly = payload.get("anomaly") or {}
    rca = payload.get("rca") or {}
    causal = payload.get("causal") or {}
    if anomaly.get("point_adjusted_f1"):
        raise RuntimeError("pattern eval reported point-adjusted F1")
    if float(anomaly.get("mean_vus_pr") or 0) < 0.38:
        raise RuntimeError(f"VUS-PR {anomaly.get('mean_vus_pr')} below 0.38 on the offline TSB-AD-style subset")
    if int(anomaly.get("null_anomalies") or 0) != 0:
        raise RuntimeError("null anomaly series was not quiet")
    if float(rca.get("f1") or 0) < 0.85:
        raise RuntimeError(f"RCA F1 {rca.get('f1')} below 0.85")
    if int(rca.get("null_causes") or 0) != 0:
        raise RuntimeError("null RCA fixture reported a cause")
    if float(causal.get("top1") or 0) < 0.70 or float(causal.get("top3") or 0) < 0.85:
        raise RuntimeError(f"causal accuracy top1={causal.get('top1')} top3={causal.get('top3')}")
    if float(causal.get("top1") or 0) + 1e-9 < float(causal.get("correlation_top1") or 0) + 0.20:
        raise RuntimeError("causal top-1 was not 20 points above the correlation baseline")
    payload["invoked"] = True
    payload["binary"] = Path(binary).name
    return payload
