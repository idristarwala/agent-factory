"""Common Phase 13 adapter interface and dataset-group graders."""

from __future__ import annotations

import csv
import json
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

from .eoq import grade_eoq
from .forecast import baseline_forecast, choose_strategy, mase, wrmsse
from .grade import grade_predictions
from .schema import slice_tuple, vocab_from_labels


def read_csv(path: Path) -> list[dict[str, str]]:
    if not path.exists() or path.stat().st_size == 0:
        return []
    with path.open(encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def parse_ts(value: str) -> datetime:
    value = value.replace("Z", "+00:00")
    try:
        return datetime.fromisoformat(value)
    except ValueError:
        return datetime.strptime(value[:19], "%Y-%m-%dT%H:%M:%S").replace(tzinfo=timezone.utc)


class Adapter:
    dataset_id: str = ""

    def convert(self, raw_dir: Path, out_dir: Path, *, sample: int | None = None) -> dict[str, Any]:
        raise NotImplementedError

    def grade(self, labels: dict[str, Any], predictions: list[dict[str, Any]]) -> dict[str, Any]:
        return grade_predictions(labels, predictions)


def cutoff_filter(rows: list[dict[str, str]], cutoff: str, field: str = "ts", time_fields: list[str] | None = None) -> list[dict[str, str]]:
    limit = parse_ts(cutoff)
    fields = list(time_fields or [])
    if field and field not in fields:
        fields.insert(0, field)
    for extra in ("timestamp", "opened_at"):
        if extra not in fields:
            fields.append(extra)
    kept = []
    for row in rows:
        stamp = ""
        for name in fields:
            if row.get(name):
                stamp = row.get(name) or ""
                break
        if not stamp:
            kept.append(row)
            continue
        if parse_ts(stamp) <= limit:
            kept.append(row)
    return kept


def grade_rca(labels: dict[str, Any], predictions: list[dict[str, Any]]) -> dict[str, Any]:
    vocab = vocab_from_labels(labels)
    base = grade_predictions(labels, predictions, vocab)
    symptom_as_cause = 0
    gold_causes = {slice_tuple(p.get("slice"), vocab) for p in labels.get("patterns") or []}
    symptoms = {slice_tuple(s, vocab) for s in labels.get("downstream_symptoms") or []}
    for pred in predictions:
        pred_slice = slice_tuple(pred.get("slice") if isinstance(pred.get("slice"), dict) else pred, vocab)
        if pred_slice in symptoms and pred_slice not in gold_causes:
            symptom_as_cause += 1
    clusters_gold = labels.get("duplicate_clusters") or []
    clusters_pred = []
    for pred in predictions:
        if pred.get("cluster"):
            clusters_pred.append(set(pred["cluster"]))
    dup_tp = dup_fp = dup_fn = 0
    gold_pairs = _pairs(clusters_gold)
    pred_pairs = _pairs(clusters_pred)
    dup_tp = len(gold_pairs & pred_pairs)
    dup_fp = len(pred_pairs - gold_pairs)
    dup_fn = len(gold_pairs - pred_pairs)
    precision = dup_tp / (dup_tp + dup_fp) if (dup_tp + dup_fp) else 1.0
    recall = dup_tp / (dup_tp + dup_fn) if (dup_tp + dup_fn) else 1.0
    base.update(
        {
            "downstream_symptom_as_cause": symptom_as_cause,
            "duplicate_precision": round(precision, 4),
            "duplicate_recall": round(recall, 4),
        }
    )
    return base


def _pairs(clusters: list[Any]) -> set[tuple[str, str]]:
    pairs: set[tuple[str, str]] = set()
    for cluster in clusters:
        items = sorted(str(x) for x in cluster)
        for i, left in enumerate(items):
            for right in items[i + 1 :]:
                pairs.add((left, right))
    return pairs


def grade_inventory(labels: dict[str, Any], predictions: list[dict[str, Any]]) -> dict[str, Any]:
    base = grade_predictions(labels, predictions)
    stockout_gold = {p["id"]: p for p in labels.get("patterns") or [] if p.get("mechanism") == "stockout_censoring"}
    stockout_hits = 0
    latent_errors: list[float] = []
    pred_by_id = {p.get("id"): p for p in predictions if p.get("id")}
    for gold in labels.get("patterns") or []:
        pred = pred_by_id.get(gold.get("id"))
        if gold.get("mechanism") == "stockout_censoring" and pred and pred.get("mechanism") == "stockout_censoring":
            stockout_hits += 1
        if "latent_demand" in gold and pred and pred.get("latent_demand") is not None:
            latent_errors.append(abs(float(pred["latent_demand"]) - float(gold["latent_demand"])))
    base.update(
        {
            "stockout_classification_hits": stockout_hits,
            "stockout_classification_n": len(stockout_gold),
            "latent_demand_mae": round(sum(latent_errors) / len(latent_errors), 4) if latent_errors else None,
        }
    )
    return base


def grade_forecast(labels: dict[str, Any], predictions: list[dict[str, Any]]) -> dict[str, Any]:
    base = grade_predictions(labels, predictions)
    delays = []
    wape_num = 0.0
    wape_den = 0.0
    strategy_hits = 0
    strategy_n = 0
    gold_by_id = {p.get("id"): p for p in labels.get("patterns") or []}
    for pred in predictions:
        gold = gold_by_id.get(pred.get("id"))
        if not gold:
            continue
        if gold.get("onset") and pred.get("onset"):
            delays.append(abs((parse_ts(pred["onset"]) - parse_ts(gold["onset"])).total_seconds()) / 3600.0)
        if gold.get("forecast") is not None and pred.get("forecast") is not None:
            actual = float(gold.get("actual", gold["forecast"]))
            wape_num += abs(float(pred["forecast"]) - actual)
            wape_den += abs(actual)
        if gold.get("strategy"):
            strategy_n += 1
            if pred.get("strategy") == gold.get("strategy"):
                strategy_hits += 1
    history = [float(x) for x in labels.get("history") or []]
    actual = [float(x) for x in labels.get("actual") or []]
    forecast_vals = [float(x) for x in labels.get("forecast") or []]
    seasonal = baseline_forecast(history, len(actual) or 1, "seasonal_naive")
    croston_fc = baseline_forecast(history, len(actual) or 1, "croston")
    mase_model = mase(actual, forecast_vals, history) if actual and forecast_vals else None
    mase_snaive = mase(actual, seasonal["forecast"][: len(actual)], history) if actual else None
    mase_croston = mase(actual, croston_fc["forecast"][: len(actual)], history) if actual else None
    hierarchy = labels.get("wrmsse_levels") or []
    base.update(
        {
            "detection_delay_hours": round(sum(delays) / len(delays), 4) if delays else None,
            "wape": round(wape_num / wape_den, 4) if wape_den else None,
            "strategy_accuracy": round(strategy_hits / strategy_n, 4) if strategy_n else None,
            "point_adjusted_only": False,
            "mase": mase_model,
            "mase_seasonal_naive": mase_snaive,
            "mase_croston": mase_croston,
            "wrmsse": wrmsse(hierarchy) if hierarchy else None,
            "selected_strategy": choose_strategy(history) if history else None,
        }
    )
    return base


def align_modalities(logs: list[dict[str, str]], metrics: list[dict[str, str]], traces: list[dict[str, str]]) -> list[dict[str, Any]]:
    buckets: dict[tuple[str, str], dict[str, Any]] = {}
    for kind, rows in (("logs", logs), ("metrics", metrics), ("traces", traces)):
        for row in rows:
            service = row.get("service_node") or row.get("service") or ""
            stamp = (row.get("ts") or row.get("timestamp") or "")[:13]
            key = (stamp, service)
            buckets.setdefault(key, {"hour": stamp, "service_node": service, "logs": 0, "metrics": 0, "traces": 0})
            buckets[key][kind] += 1
    aligned = []
    for item in buckets.values():
        missing = [name for name in ("logs", "metrics", "traces") if item[name] == 0]
        item["missing_modalities"] = missing
        aligned.append(item)
    aligned.sort(key=lambda r: (r["hour"], r["service_node"]))
    return aligned


def itsm_patterns(events: list[dict[str, str]]) -> dict[str, Any]:
    by_case: dict[str, list[dict[str, str]]] = defaultdict(list)
    for row in events:
        by_case[row.get("number") or row.get("incident_id") or ""].append(row)
    ping_pong = []
    sla = []
    clusters: dict[str, list[str]] = defaultdict(list)
    for case_id, rows in by_case.items():
        groups = [r.get("assignment_group") or "" for r in rows]
        reversals = 0
        for i in range(2, len(groups)):
            if groups[i] == groups[i - 2] and groups[i] != groups[i - 1]:
                reversals += 1
        if reversals >= 2:
            ping_pong.append(case_id)
        if any((r.get("made_sla") or "").lower() in {"false", "0"} for r in rows):
            sla.append(case_id)
        category = rows[-1].get("subcategory") or rows[-1].get("category") or "unknown"
        clusters[category].append(case_id)
    recurring = {k: v for k, v in clusters.items() if len(v) >= 3}
    return {"ping_pong": ping_pong, "sla_breaches": sla, "recurring": recurring}


def cancellation_stats(rows: list[dict[str, str]]) -> dict[str, Any]:
    cancels = []
    anomalies = []
    for row in rows:
        invoice = str(row.get("InvoiceNo") or row.get("invoice") or "")
        qty = float(row.get("Quantity") or row.get("quantity") or 0)
        if invoice.upper().startswith("C") or qty < 0:
            cancels.append(invoice or row.get("StockCode") or "")
        if abs(qty) >= 100:
            anomalies.append(invoice or row.get("StockCode") or "")
    return {"cancellations": cancels, "anomalous_orders": anomalies}


def leakage_guard(history: list[dict[str, str]], future: list[dict[str, str]], origin: str, time_fields: list[str] | None = None) -> list[dict[str, str]]:
    visible = cutoff_filter(history + future, origin, time_fields=time_fields)
    return visible


ADAPTERS = {
    "rca": grade_rca,
    "inventory": grade_inventory,
    "forecast": grade_forecast,
}
