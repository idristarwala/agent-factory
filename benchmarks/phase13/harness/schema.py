"""Shared Phase 13 pattern, slice, and mechanism vocabulary.

Historical defaults keep existing retail packs scoring as before. A domain pack
may declare `pattern_vocab` with its own slice keys, mechanisms, time fields,
and data mappings. The generic harness reads that contract and does not grow a
new hard-coded vocabulary when a field is added.
"""

from __future__ import annotations

from pathlib import Path
from typing import Any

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
    "vendor_id",
    "item_id",
    "assignment_group",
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
    "eoq_quantity",
    "reorder_point",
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

DEFAULT_TIME_FIELDS = ("ts", "timestamp", "opened_at", "onset")


def default_vocab() -> dict[str, Any]:
    return {
        "slice_keys": list(SLICE_KEYS),
        "mechanisms": list(MECHANISMS),
        "time_fields": list(DEFAULT_TIME_FIELDS),
        "data_mappings": {},
        "retail": True,
        "field": "retail",
        "tasks": ["discovery"],
        "detectors": [],
    }


def _as_list(value: Any) -> list[str]:
    if not value:
        return []
    if isinstance(value, str):
        return [value]
    return [str(item) for item in value if str(item).strip()]


def vocab_from_mapping(raw: dict[str, Any] | None) -> dict[str, Any]:
    base = default_vocab()
    if not raw:
        return base
    slice_keys = _as_list(raw.get("slice_keys"))
    mechanisms = _as_list(raw.get("mechanisms"))
    time_fields = _as_list(raw.get("time_fields"))
    if slice_keys:
        base["slice_keys"] = slice_keys
    if mechanisms:
        if "no_pattern" not in mechanisms:
            mechanisms.append("no_pattern")
        base["mechanisms"] = mechanisms
    if time_fields:
        base["time_fields"] = time_fields
    mappings = raw.get("data_mappings") or {}
    if isinstance(mappings, dict):
        base["data_mappings"] = {str(k): str(v) for k, v in mappings.items()}
    if "retail" in raw:
        base["retail"] = bool(raw.get("retail"))
    if raw.get("field"):
        base["field"] = str(raw["field"])
    tasks = _as_list(raw.get("tasks"))
    if tasks:
        base["tasks"] = tasks
    if raw.get("fixture"):
        base["fixture"] = str(raw["fixture"])
    if raw.get("null_fixture"):
        base["null_fixture"] = str(raw["null_fixture"])
    detectors = raw.get("detectors") or []
    if isinstance(detectors, list):
        base["detectors"] = [item for item in detectors if isinstance(item, dict)]
    return base


def load_pack_vocab(pack_dir: Path | str | None) -> dict[str, Any]:
    if not pack_dir:
        return default_vocab()
    path = Path(pack_dir)
    manifest = path / "domain.yaml"
    if not manifest.exists():
        manifest = path / "domain.yml"
    if not manifest.exists():
        return default_vocab()
    try:
        import yaml  # type: ignore
    except ImportError:
        return _load_vocab_without_yaml(manifest)
    data = yaml.safe_load(manifest.read_text(encoding="utf-8")) or {}
    if not isinstance(data, dict):
        return default_vocab()
    raw = data.get("pattern_vocab")
    if not isinstance(raw, dict):
        return default_vocab()
    vocab = vocab_from_mapping(raw)
    vocab["pack_id"] = str(data.get("id") or path.name)
    vocab["pack_dir"] = str(path)
    return vocab


def _load_vocab_without_yaml(manifest: Path) -> dict[str, Any]:
    """Minimal parser so CI does not require PyYAML for pack vocab."""
    text = manifest.read_text(encoding="utf-8")
    if "pattern_vocab:" not in text:
        return default_vocab()
    raw: dict[str, Any] = {}
    lines = text.splitlines()
    in_vocab = False
    current_list = ""
    current_map = ""
    detectors: list[dict[str, Any]] = []
    current_det: dict[str, Any] | None = None
    for line in lines:
        if line.startswith("pattern_vocab:"):
            in_vocab = True
            continue
        if in_vocab and line and not line.startswith(" ") and not line.startswith("\t"):
            break
        if not in_vocab:
            continue
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        indent = len(line) - len(line.lstrip(" "))
        if indent <= 2 and stripped.endswith(":") and not stripped.startswith("-"):
            current_list = stripped[:-1]
            current_map = current_list if current_list == "data_mappings" else ""
            if current_list == "detectors":
                current_det = None
            raw.setdefault(current_list, [] if current_list != "data_mappings" else {})
            continue
        if current_list == "detectors" and stripped.startswith("- "):
            current_det = {}
            detectors.append(current_det)
            rest = stripped[2:]
            if ":" in rest:
                key, value = rest.split(":", 1)
                current_det[key.strip()] = _scalar(value.strip())
            continue
        if current_list == "detectors" and current_det is not None and ":" in stripped:
            key, value = stripped.split(":", 1)
            current_det[key.strip()] = _scalar(value.strip())
            continue
        if current_map == "data_mappings" and ":" in stripped:
            key, value = stripped.split(":", 1)
            raw.setdefault("data_mappings", {})[key.strip()] = str(_scalar(value.strip()))
            continue
        if stripped.startswith("- ") and current_list:
            raw.setdefault(current_list, []).append(stripped[2:].strip().strip("'\""))
            continue
        if ":" in stripped and indent <= 2:
            key, value = stripped.split(":", 1)
            raw[key.strip()] = _scalar(value.strip())
            current_list = ""
            current_map = ""
    if detectors:
        raw["detectors"] = detectors
    vocab = vocab_from_mapping(raw)
    vocab["pack_dir"] = str(manifest.parent)
    return vocab


def _scalar(value: str) -> Any:
    value = value.strip()
    if value.startswith("[") and value.endswith("]"):
        inner = value[1:-1].strip()
        if not inner:
            return []
        return [_scalar(part.strip()) for part in inner.split(",")]
    value = value.strip("'\"")
    if value.lower() in {"true", "false"}:
        return value.lower() == "true"
    try:
        if "." in value:
            return float(value)
        return int(value)
    except ValueError:
        return value


def vocab_from_labels(labels: dict[str, Any] | None, fallback: dict[str, Any] | None = None) -> dict[str, Any]:
    vocab = dict(fallback or default_vocab())
    if not labels:
        return vocab
    raw = labels.get("pattern_vocab") or labels.get("vocab")
    if isinstance(raw, dict):
        merged = vocab_from_mapping({**vocab, **raw})
        merged.update({k: vocab[k] for k in ("pack_id", "pack_dir") if k in vocab})
        return merged
    keys: list[str] = []
    mechanisms: list[str] = []
    for pattern in labels.get("patterns") or []:
        slice_vals = pattern.get("slice") if isinstance(pattern.get("slice"), dict) else {}
        for key in slice_vals:
            if key not in keys:
                keys.append(str(key))
        mech = str(pattern.get("mechanism") or "").strip()
        if mech and mech not in mechanisms:
            mechanisms.append(mech)
    if keys:
        vocab["slice_keys"] = keys
    if mechanisms:
        if "no_pattern" not in mechanisms:
            mechanisms.append("no_pattern")
        vocab["mechanisms"] = mechanisms
    return vocab


def normalize_slice(raw: dict | None, vocab: dict[str, Any] | None = None) -> dict[str, str]:
    if not raw:
        return {}
    keys = tuple((vocab or default_vocab()).get("slice_keys") or SLICE_KEYS)
    out: dict[str, str] = {}
    for key in keys:
        if key in raw and raw[key] not in (None, ""):
            out[key] = str(raw[key])
    if not out:
        # Preserve unknown declared keys that arrived on the prediction itself.
        for key, value in raw.items():
            if key in {"mechanism", "confirmed", "onset", "timestamp", "id", "forecast", "actual", "strategy", "answer", "pattern_found"}:
                continue
            if value not in (None, "") and not isinstance(value, (dict, list)):
                out[str(key)] = str(value)
    return out


def slice_tuple(raw: dict | None, vocab: dict[str, Any] | None = None) -> tuple[tuple[str, str], ...]:
    return tuple(sorted(normalize_slice(raw, vocab).items()))
