"""PrimaForja-shaped EOQ and reorder scoring on synthetic fixtures."""

from __future__ import annotations

import math
from typing import Any


def eoq(demand: float, order_cost: float, holding_cost: float) -> float:
    if demand <= 0 or order_cost <= 0 or holding_cost <= 0:
        return 0.0
    return round(math.sqrt((2.0 * demand * order_cost) / holding_cost), 6)


def reorder_point(daily_demand: float, lead_days: float, safety_stock: float) -> float:
    return round(max(0.0, daily_demand * lead_days + safety_stock), 6)


def grade_eoq(labels: dict[str, Any], predictions: list[dict[str, Any]]) -> dict[str, Any]:
    gold = labels.get("eoq") or {}
    pred = predictions[0] if predictions else {}
    qty_gold = float(gold.get("order_qty") or 0)
    qty_pred = float(pred.get("order_qty") or pred.get("eoq") or 0)
    rop_gold = float(gold.get("reorder_point") or 0)
    rop_pred = float(pred.get("reorder_point") or 0)
    qty_err = abs(qty_pred - qty_gold)
    rop_err = abs(rop_pred - rop_gold)
    mechanism_ok = str(pred.get("mechanism") or "") == str(gold.get("mechanism") or "")
    slice_ok = (pred.get("slice") or {}) == (gold.get("slice") or {})
    return {
        "eoq_abs_error": round(qty_err, 6),
        "reorder_abs_error": round(rop_err, 6),
        "mechanism_match": mechanism_ok,
        "slice_match": slice_ok,
        "passed": mechanism_ok and slice_ok and qty_err <= float(gold.get("qty_tol") or 1.0),
    }
