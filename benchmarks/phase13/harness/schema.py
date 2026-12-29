"""Shared Phase 13 pattern, slice, and mechanism vocabulary."""

from __future__ import annotations

SLICE_KEYS = (
    "store_id",
    "category",
    "supplier_id",
    "service_node",
    "pos_version",
    "sku",
    "region",
    "shipping_mode",
    "hierarchy_level",
    "series_id",
)

MECHANISMS = (
    "phantom_inventory",
    "supplier_lead_time_creep",
    "ticket_burst_pos_version",
    "promo_spike",
    "regime_shift",
    "stockout_censoring",
    "true_zero_demand",
    "lead_time_drift",
    "misconfigured_safety_stock",
    "late_delivery_slice",
    "cancellation_spike",
    "anomalous_order",
    "shrinkage_injected",
    "root_cause_service",
    "downstream_symptom",
    "ping_pong_routing",
    "sla_breach_bottleneck",
    "recurring_failure_cluster",
    "duplicate_cluster",
    "emerging_issue",
    "local_store_anomaly",
    "chain_wide_promo",
    "seasonality_break",
    "variance_spike",
    "trend_shift",
    "intermittent_demand",
    "temperature_threshold",
    "holiday_bridge",
    "no_pattern",
)

FORBIDDEN_AGENT_FIELDS = (
    "mechanism",
    "planted",
    "ground_truth",
    "gold_label",
    "injection",
    "failure_mode",
    "root_cause_label",
    "is_anomaly_label",
)


def normalize_slice(raw: dict | None) -> dict[str, str]:
    if not raw:
        return {}
    out: dict[str, str] = {}
    for key in SLICE_KEYS:
        if key in raw and raw[key] not in (None, ""):
            out[key] = str(raw[key])
    return out


def slice_tuple(raw: dict | None) -> tuple[tuple[str, str], ...]:
    return tuple(sorted(normalize_slice(raw).items()))
