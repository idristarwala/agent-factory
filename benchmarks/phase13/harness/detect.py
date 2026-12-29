"""Generic detectors bound by pack-declared columns. No field-specific branches."""

from __future__ import annotations

from collections import defaultdict
from typing import Any

from .adapters import parse_ts, read_csv
from .schema import default_vocab


def _metric(row: dict[str, str], name: str) -> float | None:
    if not name or name not in row or row[name] in ("", None):
        return None
    try:
        return float(row[name])
    except ValueError:
        return None


def _group_key(row: dict[str, str], keys: list[str]) -> tuple[str, ...]:
    return tuple(str(row.get(key) or "") for key in keys)


def detect_rows(rows: list[dict[str, str]], vocab: dict[str, Any] | None = None) -> list[dict[str, Any]]:
    vocab = vocab or default_vocab()
    detectors = list(vocab.get("detectors") or [])
    if not detectors:
        return []
    time_fields = list(vocab.get("time_fields") or ["ts"])
    found: list[dict[str, Any]] = []
    for detector in detectors:
        rule = str(detector.get("rule") or "")
        group_by = [str(x) for x in (detector.get("group_by") or vocab.get("slice_keys") or [])]
        metric = str(detector.get("metric") or (vocab.get("data_mappings") or {}).get("value") or "")
        mechanism = str(detector.get("mechanism") or "")
        threshold = float(detector.get("threshold") or 0)
        min_run = int(detector.get("min_run") or 3)
        grouped: dict[tuple[str, ...], list[dict[str, str]]] = defaultdict(list)
        for row in rows:
            grouped[_group_key(row, group_by)].append(row)
        for key, items in grouped.items():
            items = sorted(items, key=lambda row: _stamp(row, time_fields))
            hit = _apply_rule(rule, items, metric, threshold, min_run)
            if not hit:
                continue
            slice_vals = {group_by[i]: key[i] for i in range(len(group_by)) if key[i]}
            found.append(
                {
                    "mechanism": mechanism,
                    "slice": slice_vals,
                    "onset": hit.get("onset"),
                    "confirmed": True,
                    "support": hit.get("support"),
                }
            )
    return found


def _stamp(row: dict[str, str], time_fields: list[str]) -> str:
    for field in time_fields:
        if row.get(field):
            return str(row[field])
    return ""


def _apply_rule(rule: str, items: list[dict[str, str]], metric: str, threshold: float, min_run: int) -> dict[str, Any] | None:
    values = [_metric(row, metric) for row in items]
    known = [(items[i], values[i]) for i in range(len(items)) if values[i] is not None]
    if rule == "zero_run":
        run = 0
        onset = ""
        for row, value in known:
            if value == 0:
                if run == 0:
                    onset = _stamp(row, ["ts", "timestamp", "opened_at"])
                run += 1
                if run >= max(min_run, 1):
                    return {"onset": onset, "support": run}
            else:
                run = 0
        return None
    if rule == "threshold_cross":
        hits = [(row, value) for row, value in known if value >= threshold]
        if len(hits) >= max(min_run, 1):
            return {"onset": _stamp(hits[0][0], ["ts", "timestamp", "opened_at"]), "support": len(hits)}
        return None
    if rule == "mean_shift":
        if len(known) < max(min_run * 2, 4):
            return None
        split = len(known) // 2
        first = sum(value for _, value in known[:split]) / split
        last = sum(value for _, value in known[split:]) / (len(known) - split)
        if abs(last - first) >= threshold:
            return {"onset": _stamp(known[split][0], ["ts", "timestamp", "opened_at"]), "support": len(known)}
        return None
    if rule == "cluster_count":
        if len(items) >= max(int(threshold) if threshold else min_run, 1):
            return {"onset": _stamp(items[0], ["ts", "timestamp", "opened_at"]), "support": len(items)}
        return None
    if rule == "residual_bias":
        if len(known) < max(min_run, 3):
            return None
        mean = sum(value for _, value in known) / len(known)
        if abs(mean) >= threshold:
            return {"onset": _stamp(known[0][0], ["ts", "timestamp", "opened_at"]), "support": len(known)}
        return None
    return None


def detect_fixture(agent_dir, vocab: dict[str, Any] | None = None) -> list[dict[str, Any]]:
    from pathlib import Path

    root = Path(agent_dir)
    rows: list[dict[str, str]] = []
    if root.is_file():
        rows = read_csv(root)
    elif root.is_dir():
        for path in sorted(root.glob("*.csv")):
            rows.extend(read_csv(path))
    return detect_rows(rows, vocab)
