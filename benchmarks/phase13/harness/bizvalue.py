#!/usr/bin/env python3
"""Retail business-value scoring. Modeled dollars, never measured production savings."""

from __future__ import annotations

import csv
import io
import json
from pathlib import Path
from typing import Any

POLICY = "replenish_to_forecast_investigate_confirmed"
ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
MANIFEST = ROOT / "manifests" / "datasets.json"

RETAIL_IDS = [
    "freshretailnet-50k",
    "sapibench",
    "dataco",
    "online-retail-ii",
    "m5",
    "planted",
    "null",
    "phase1-retail",
    "phase3-freshretail",
    "phase6-tau-retail",
    "phase10-lia",
]


def load_json(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def validate_manifest(repo: Path = REPO) -> None:
    manifest = load_json(repo / "benchmarks/phase13/manifests/datasets.json")
    by_id = {row["id"]: row for row in manifest["datasets"]}
    for dataset_id in RETAIL_IDS:
        row = by_id.get(dataset_id)
        if not row or not row.get("cost_assumptions"):
            raise ValueError(f"missing cost configuration for {dataset_id}")
        path = repo / row["cost_assumptions"]
        if not path.exists():
            raise ValueError(f"missing cost configuration {path}")
        load_assumptions(path)


def load_assumptions(path: Path) -> dict[str, Any]:
    if not path.exists():
        raise ValueError(f"missing cost configuration {path}")
    cfg = load_json(path)
    if not cfg.get("id") or not cfg.get("version") or not cfg.get("currency"):
        raise ValueError(f"invalid cost configuration {path}")
    assumed = cfg.get("assumed") or {}
    for key, value in assumed.items():
        if key == "censored_demand_field":
            continue
        if not isinstance(value, (int, float)) or value < 0:
            raise ValueError(f"negative or invalid rate {key} in {path}")
    return cfg


def apply_scenario(cfg: dict[str, Any], scenario: str) -> dict[str, Any]:
    out = json.loads(json.dumps(cfg))
    if scenario in ("", "default"):
        return out
    over = (cfg.get("sensitivity") or {}).get(scenario)
    if not over:
        raise ValueError(f"unknown sensitivity scenario {scenario}")
    out["assumed"].update(over)
    return out


def apply_policy(period: dict[str, Any], method: str) -> dict[str, Any]:
    out = dict(period)
    if method == "no_action":
        out["replenishment"] = 0.0
        return out
    need = float(period.get("forecast") or 0)
    on_hand = float(period.get("on_hand") or 0)
    gap = need - on_hand
    out["replenishment"] = gap if gap > 0 else 0.0
    out["available"] = on_hand + out["replenishment"]
    return out


def demand_of(period: dict[str, Any]) -> float:
    if period.get("censored") and float(period.get("latent_demand") or 0) > 0:
        return float(period["latent_demand"])
    demand = float(period.get("demand") or 0)
    return demand if demand > 0 else 0.0


def score(payload: dict[str, Any], cfg: dict[str, Any], scenario: str = "default") -> dict[str, Any]:
    cfg = apply_scenario(cfg, scenario)
    if payload.get("currency") and payload["currency"] != cfg["currency"]:
        raise ValueError("mismatched currencies")
    compute = float(payload.get("compute_cost") or 0)
    if compute < 0:
        raise ValueError("compute cost cannot be negative")
    rates = cfg["assumed"]
    method = payload.get("method") or "agent_factory"
    stockout = 0.0
    carrying = 0.0
    for raw in payload.get("periods") or []:
        period = apply_policy(raw, method)
        demand = demand_of(period)
        available = float(period.get("available") or 0)
        if available == 0 and float(period.get("on_hand") or 0) + float(period.get("replenishment") or 0) > 0:
            available = float(period.get("on_hand") or 0) + float(period.get("replenishment") or 0)
        unmet = demand - available
        if unmet < 0:
            unmet = 0.0
        if unmet == 0 and period.get("censored") and float(period.get("latent_demand") or 0) > available:
            unmet = float(period["latent_demand"]) - available
        if unmet > 0:
            stockout += unmet * float(rates["lost_margin_per_unit"]) + float(rates["stockout_penalty_per_event"])
        excess = float(period.get("on_hand") or 0) + float(period.get("replenishment") or 0) - demand
        if excess < 0:
            excess = 0.0
        carrying += excess * float(rates["unit_cost"]) * float(rates["annual_carrying_rate"]) * (float(rates["holding_days"]) / 365.0)
    alerts = int(payload.get("alert_count") or len(payload.get("periods") or []))
    correct = false_disc = reviewed = 0
    if method != "no_action":
        for finding in payload.get("findings") or []:
            if not finding.get("confirmed") and method != "oracle":
                continue
            reviewed += 1
            if finding.get("correct"):
                correct += 1
            else:
                false_disc += 1
    review = reviewed * float(rates["review_minutes_per_finding"]) / 60.0 + false_disc * float(rates["false_discovery_minutes"]) / 60.0
    # Only a correct finding spares an analyst the manual triage of one alert.
    saved = min(correct, alerts) * float(rates["manual_minutes_per_alert"]) / 60.0 - review
    saved_usd = saved * float(rates["analyst_hourly_usd"])
    cost_per = None if correct == 0 else round(compute / correct, 4)
    total = stockout + carrying + compute - saved_usd
    return {
        "stockout_dollars": round(stockout, 4),
        "overstock_carrying_cost": round(carrying, 4),
        "analyst_hours_saved": round(saved, 4),
        "analyst_savings_usd": round(saved_usd, 4),
        "cost_per_correct_finding": cost_per,
        "correct_findings": correct,
        "false_discoveries": false_disc,
        "compute_cost": round(compute, 4),
        "total_cost": round(total, 4),
        "net_value": round(-total, 4),
    }


def score_report(payload: dict[str, Any], cfg: dict[str, Any]) -> dict[str, Any]:
    return {
        "dataset_id": payload.get("dataset_id"),
        "method": payload.get("method") or "agent_factory",
        "currency": cfg["currency"],
        "cost_version": cfg["version"],
        "decision_policy": POLICY,
        "modeled": True,
        "label": "modeled results, not measured production savings",
        "default": score(payload, cfg, "default"),
        "sensitivity": {
            "low": score(payload, cfg, "low"),
            "high": score(payload, cfg, "high"),
        },
    }


def to_csv(reports: list[dict[str, Any]]) -> str:
    reports = sorted(reports, key=lambda r: (r["dataset_id"], r["method"]))
    buf = io.StringIO()
    writer = csv.writer(buf, lineterminator="\n")
    writer.writerow([
        "dataset_id", "method", "currency", "cost_version", "scenario",
        "stockout_dollars", "overstock_carrying_cost", "analyst_hours_saved",
        "cost_per_correct_finding", "net_value", "modeled",
    ])
    for report in reports:
        for scenario, measures in [("default", report["default"]), ("low", report["sensitivity"]["low"]), ("high", report["sensitivity"]["high"])]:
            cost = "undefined" if measures["cost_per_correct_finding"] is None else f"{measures['cost_per_correct_finding']:.4f}"
            writer.writerow([
                report["dataset_id"], report["method"], report["currency"], report["cost_version"], scenario,
                f"{measures['stockout_dollars']:.4f}", f"{measures['overstock_carrying_cost']:.4f}",
                f"{measures['analyst_hours_saved']:.4f}", cost, f"{measures['net_value']:.4f}", "true",
            ])
    return buf.getvalue()


def fixture_payload(dataset_id: str, method: str) -> dict[str, Any]:
    forecast = 8.0 if method != "no_action" else 0.0
    finding_correct = method in {"oracle", "agent_factory"}
    return {
        "dataset_id": dataset_id,
        "method": method,
        "compute_cost": 0.0 if method in {"oracle", "no_action"} else 0.25,
        "alert_count": 3,
        "periods": [{
            "id": "p1",
            "demand": 0.0 if dataset_id.startswith("fresh") or dataset_id.startswith("phase3") else 8.0,
            "latent_demand": 5.0,
            "on_hand": 1.0,
            "available": 1.0,
            "forecast": 5.0 if dataset_id.startswith("fresh") or dataset_id.startswith("phase3") else forecast or 8.0,
            "censored": dataset_id.startswith("fresh") or dataset_id.startswith("phase3"),
            "stockout_flag": dataset_id.startswith("fresh") or dataset_id.startswith("phase3"),
        }],
        "findings": [{"id": "f1", "confirmed": method != "no_action", "correct": finding_correct}],
    }
