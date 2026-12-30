"""Deterministic oracle that recovers planted Phase 13 patterns from observations."""

from __future__ import annotations

import csv
from collections import defaultdict
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any


def _read_csv(path: Path) -> list[dict[str, str]]:
    if not path.exists() or path.stat().st_size == 0:
        return []
    with path.open(encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def _parse(ts: str) -> datetime:
    return datetime.strptime(ts, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)


def detect_patterns(agent_dir: Path) -> list[dict[str, Any]]:
    agent_dir = Path(agent_dir)
    sales = _read_csv(agent_dir / "sales.csv")
    inventory = _read_csv(agent_dir / "inventory.csv")
    deliveries = _read_csv(agent_dir / "deliveries.csv")
    tickets = _read_csv(agent_dir / "tickets.csv")
    promotions = _read_csv(agent_dir / "promotions.csv")
    series = _read_csv(agent_dir / "series.csv")
    found: list[dict[str, Any]] = []
    found.extend(_phantom(sales, inventory))
    found.extend(_lead_time(deliveries))
    found.extend(_tickets(tickets))
    found.extend(_promo(sales, promotions))
    found.extend(_regime(series))
    return found


def detect_v170_patterns(agent_dir: Path) -> list[dict[str, Any]]:
    found = detect_patterns(agent_dir)
    series = _read_csv(Path(agent_dir) / "series.csv")
    found.extend(_seasonality(series))
    return found


def _seasonality(series: list[dict[str, str]]) -> list[dict[str, Any]]:
    by_id: dict[str, list[tuple[datetime, float]]] = defaultdict(list)
    for row in series:
        by_id[row["series_id"]].append((_parse(row["ts"]), float(row["value"])))
    hits = []
    for series_id, rows in by_id.items():
        rows.sort()
        if len(rows) < 48:
            continue
        mid = len(rows) // 2
        left = [v for _, v in rows[:mid]]
        right = [v for _, v in rows[mid:]]
        left_amp = (max(left) - min(left)) if left else 0.0
        right_amp = (max(right) - min(right)) if right else 0.0
        if right_amp - left_amp >= 8:
            hits.append(
                {
                    "mechanism": "seasonality_break",
                    "slice": {"series_id": series_id},
                    "onset": rows[mid][0].strftime("%Y-%m-%dT%H:%M:%SZ"),
                    "confirmed": True,
                }
            )
    return hits


def _phantom(sales: list[dict[str, str]], inventory: list[dict[str, str]]) -> list[dict[str, Any]]:
    inv = {(r["ts"], r["store_id"], r["category"], r["sku"]): int(float(r["on_hand"])) for r in inventory}
    grouped: dict[tuple[str, str, str], list[tuple[datetime, int, int]]] = defaultdict(list)
    for row in sales:
        key = (row["store_id"], row["category"], row["sku"])
        on_hand = inv.get((row["ts"], row["store_id"], row["category"], row["sku"]), 0)
        grouped[key].append((_parse(row["ts"]), int(float(row["sales_qty"])), on_hand))
    hits = []
    for (store, category, sku), rows in grouped.items():
        rows.sort()
        run = 0
        onset = None
        for ts, qty, on_hand in rows:
            if qty == 0 and on_hand > 0:
                if run == 0:
                    onset = ts
                run += 1
                if run >= 48:
                    hits.append(
                        {
                            "mechanism": "phantom_inventory",
                            "slice": {"store_id": store, "category": category, "sku": sku},
                            "onset": onset.strftime("%Y-%m-%dT%H:%M:%SZ") if onset else None,
                            "confirmed": True,
                        }
                    )
                    break
            else:
                run = 0
                onset = None
    return hits


def _lead_time(deliveries: list[dict[str, str]]) -> list[dict[str, Any]]:
    by_sup: dict[str, list[tuple[datetime, int, int]]] = defaultdict(list)
    for row in deliveries:
        by_sup[row["supplier_id"]].append(
            (_parse(row["ts"]), int(float(row["promised_lead_hours"])), int(float(row["actual_lead_hours"])))
        )
    hits = []
    for supplier, rows in by_sup.items():
        rows.sort()
        if len(rows) < 12:
            continue
        gaps = [actual - promised for _, promised, actual in rows]
        first = sum(gaps[: len(gaps) // 3]) / max(1, len(gaps) // 3)
        last = sum(gaps[-len(gaps) // 3 :]) / max(1, len(gaps) // 3)
        if last - first >= 4:
            onset = rows[len(rows) // 3][0]
            hits.append(
                {
                    "mechanism": "supplier_lead_time_creep",
                    "slice": {"supplier_id": supplier},
                    "onset": onset.strftime("%Y-%m-%dT%H:%M:%SZ"),
                    "confirmed": True,
                }
            )
    return hits


def _tickets(tickets: list[dict[str, str]]) -> list[dict[str, Any]]:
    grouped: dict[tuple[str, str], list[tuple[datetime, int]]] = defaultdict(list)
    baseline: dict[str, list[int]] = defaultdict(list)
    for row in tickets:
        grouped[(row["store_id"], row["pos_version"])].append((_parse(row["ts"]), int(float(row["ticket_count"]))))
        baseline[row["pos_version"]].append(int(float(row["ticket_count"])))
    hits = []
    for (store, version), rows in grouped.items():
        rows.sort()
        counts = [c for _, c in rows]
        if not counts:
            continue
        peak = max(counts)
        typical = sorted(baseline[version])[len(baseline[version]) // 2]
        if peak >= 8 and peak >= typical * 3:
            onset = next(ts for ts, c in rows if c == peak)
            node = "pos-gateway"
            hits.append(
                {
                    "mechanism": "ticket_burst_pos_version",
                    "slice": {"store_id": store, "pos_version": version, "service_node": node},
                    "onset": onset.strftime("%Y-%m-%dT%H:%M:%SZ"),
                    "confirmed": True,
                }
            )
    return hits


def _promo(sales: list[dict[str, str]], promotions: list[dict[str, str]]) -> list[dict[str, Any]]:
    promo_windows: dict[tuple[str, str], set[str]] = defaultdict(set)
    for row in promotions:
        if int(float(row["promo_flag"])) == 1 and float(row["discount"]) <= 0.8:
            promo_windows[(row["store_id"], row["category"])].add(row["ts"])
    hits = []
    for (store, category), stamps in promo_windows.items():
        if len(stamps) < 8:
            continue
        promo_qty = []
        base_qty = []
        for row in sales:
            if row["store_id"] != store or row["category"] != category:
                continue
            qty = int(float(row["sales_qty"]))
            if row["ts"] in stamps:
                promo_qty.append(qty)
            else:
                base_qty.append(qty)
        if promo_qty and base_qty:
            if (sum(promo_qty) / len(promo_qty)) >= 2.0 * (sum(base_qty) / len(base_qty)):
                onset = min(stamps)
                hits.append(
                    {
                        "mechanism": "promo_spike",
                        "slice": {"store_id": store, "category": category},
                        "onset": onset,
                        "confirmed": True,
                    }
                )
    return hits


def _regime(series: list[dict[str, str]]) -> list[dict[str, Any]]:
    by_id: dict[str, list[tuple[datetime, float]]] = defaultdict(list)
    for row in series:
        by_id[row["series_id"]].append((_parse(row["ts"]), float(row["value"])))
    hits = []
    for series_id, rows in by_id.items():
        rows.sort()
        if len(rows) < 24:
            continue
        best = None
        for i in range(12, len(rows) - 12):
            left = [v for _, v in rows[:i]]
            right = [v for _, v in rows[i:]]
            delta = (sum(right) / len(right)) - (sum(left) / len(left))
            if best is None or abs(delta) > abs(best[0]):
                best = (delta, rows[i][0])
        if best and abs(best[0]) >= 10:
            hits.append(
                {
                    "mechanism": "regime_shift",
                    "slice": {"series_id": series_id},
                    "onset": best[1].strftime("%Y-%m-%dT%H:%M:%SZ"),
                    "confirmed": True,
                }
            )
    return hits


def write_predictions(agent_dir: Path, out_path: Path) -> list[dict[str, Any]]:
    preds = detect_patterns(agent_dir)
    out_path = Path(out_path)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    lines = [__import__("json").dumps(p, sort_keys=True) for p in preds]
    out_path.write_text(("\n".join(lines) + ("\n" if lines else "")), encoding="utf-8")
    return preds
