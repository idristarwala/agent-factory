"""Planted and null scenarios for each domain pack, in that pack's own fields.

Every pack gets its own tables, entities, metrics, and mechanisms. The random
stream depends on the domain id and the seed, so two domains never share a
scenario. Each pack plants the mechanisms it declares a detector for. Labels
stay in `labels` and never enter the rows that the engine receives.
"""

from __future__ import annotations

import hashlib
import math
import random
from datetime import datetime, timedelta, timezone
from typing import Any, Callable

from . import generate

HOURS = generate.HOURS
CUTOFF_HOUR = HOURS - generate.HELDOUT_HOURS
RETAIL_MECHANISMS = {
    "pattern-discovery": ("phantom_inventory", "supplier_lead_time_creep", "ticket_burst_pos_version", "promo_spike", "regime_shift"),
    "inventory-anomaly": ("phantom_inventory", "supplier_lead_time_creep"),
}
# The catalog's phase rows reuse a pack, with their own seeds.
PACK_OF = {
    "phase-13-incident-cluster": "incident-rca",
    "phase-14-inventory-censor": "inventory-anomaly",
    "phase-15-forecast-hierarchy": "forecast-regime",
}


def pack_id(domain_id: str) -> str:
    return PACK_OF.get(domain_id, domain_id)


def domain_rng(domain_id: str, seed: int, kind: str) -> random.Random:
    digest = hashlib.sha256(f"{domain_id}|{int(seed)}|{kind}".encode("utf-8")).digest()
    return random.Random(int.from_bytes(digest[:8], "big"))


def _stamp(hour: int) -> str:
    return generate._iso(generate.START + timedelta(hours=hour))


def _hour(row: dict[str, Any], field: str) -> int:
    at = datetime.strptime(row[field], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
    return int((at - generate.START).total_seconds() // 3600)


def _pattern(mechanism: str, where: dict[str, str], onset: int, hours: int, effect: str) -> dict[str, Any]:
    return {
        "id": "P-" + mechanism,
        "mechanism": mechanism,
        "slice": where,
        "onset": _stamp(onset),
        "window_start": _stamp(onset),
        "window_hours": hours,
        "effect": effect,
        "effect_size": hours,
    }


def _window(rng: random.Random) -> tuple[int, int]:
    """Start inside the visible rows. Half the events run on into the held-out rows."""
    onset = 24 + rng.randrange(16)
    return onset, (HOURS - onset if rng.random() < 0.5 else 14 + rng.randrange(8))


def _energy(rng: random.Random, plant: bool) -> tuple[dict[str, list[dict[str, Any]]], list[dict[str, Any]]]:
    zones = ("Z1", "Z2", "Z3", "Z4", "Z5", "Z6")
    rows, planted = [], []
    target = zones[rng.randrange(len(zones))]
    onset, hours = _window(rng)
    lift = 1.9 + 0.7 * rng.random()
    for hour in range(HOURS):
        daily = 1.0 + 0.12 * math.sin(2 * math.pi * (hour % 24) / 24)
        for index, zone in enumerate(zones):
            load = (104 + 3 * index) * daily + rng.gauss(0, 4)
            if plant and zone == target and onset <= hour < onset + hours:
                load *= lift
            rows.append({"ts": _stamp(hour), "zone_id": zone, "series_id": "load", "load": round(load, 2), "price": round(30 + rng.gauss(0, 1.5), 2)})
    if plant:
        planted.append(_pattern("zone_load_spike", {"zone_id": target}, onset, hours, f"load multiplied by {lift:.2f}"))
    return {"load": rows}, planted


def _finance(rng: random.Random, plant: bool) -> tuple[dict[str, list[dict[str, Any]]], list[dict[str, Any]]]:
    desks = ("D1", "D2", "D3", "D4", "D5")
    instruments = ("EQ1", "EQ2", "EQ3")
    rows, planted = [], []
    target = desks[rng.randrange(len(desks))]
    onset = rng.randrange(16)
    bias = (0.35 + 0.25 * rng.random()) * (1 if rng.random() < 0.5 else -1)
    for hour in range(HOURS):
        for desk in desks:
            for instrument in instruments:
                residual = rng.gauss(0, 0.08)
                if plant and desk == target and hour >= onset:
                    residual += bias
                rows.append({"ts": _stamp(hour), "desk_id": desk, "instrument_id": instrument, "residual": round(residual, 4), "return": round(rng.gauss(0, 0.01), 4)})
    if plant:
        planted.append(_pattern("desk_anomaly", {"desk_id": target}, onset, HOURS - onset, f"residual biased by {bias:.2f}"))
    return {"residuals": rows}, planted


def _healthcare(rng: random.Random, plant: bool) -> tuple[dict[str, list[dict[str, Any]]], list[dict[str, Any]]]:
    wards = ("W1", "W2", "W3", "W4", "W5")
    rows, planted = [], []
    target = wards[rng.randrange(len(wards))]
    onset, hours = _window(rng)
    delay_low = 7 + rng.randrange(3)
    for hour in range(HOURS):
        for ward in wards:
            delay = 1 + 2.5 * rng.random()
            if plant and ward == target and onset <= hour < onset + hours:
                delay = delay_low + 3 * rng.random()
            rows.append({"opened_at": _stamp(hour), "ward_id": ward, "unit_id": "U" + str(1 + rng.randrange(3)), "delay_hours": round(delay, 2)})
    if plant:
        planted.append(_pattern("ward_delay_cluster", {"ward_id": target}, onset, hours, f"delays of at least {delay_low} hours"))
    return {"wards": rows}, planted


def _incidents(rng: random.Random, plant: bool) -> tuple[dict[str, list[dict[str, Any]]], list[dict[str, Any]]]:
    services = ("auth", "catalog", "checkout", "orders", "payments", "search")
    rows, planted = [], []
    root = services[rng.randrange(len(services))]
    downstream = services[(services.index(root) + 1 + rng.randrange(len(services) - 1)) % len(services)]
    onset, hours = _window(rng)
    for hour in range(HOURS):
        for service in services:
            errors = rng.randrange(3)
            active = plant and onset <= hour < onset + hours
            if active and service == root:
                errors = 7 + rng.randrange(6)
            elif active and service == downstream:
                errors += 1  # a mild knock-on effect, which is not the root cause
            rows.append({"ts": _stamp(hour), "service_node": service, "error_count": errors})
    if plant:
        planted.append(_pattern("root_cause_service", {"service_node": root}, onset, hours, "error burst at the failing service"))
    return {"errors": rows}, planted


def _forecast(rng: random.Random, plant: bool) -> tuple[dict[str, list[dict[str, Any]]], list[dict[str, Any]]]:
    mechanisms = ["regime_shift", "trend_shift", "seasonality_break", "variance_spike", "intermittent_demand"]
    rng.shuffle(mechanisms)
    series = [(f"SKU-{n}", f"S{1 + n % 3}") for n in range(1, 7)]
    rng.shuffle(series)
    chosen = dict(zip([name for name, _ in series], mechanisms[:3])) if plant else {}
    rows, planted = [], []
    for name, store in sorted(series):
        mechanism = chosen.get(name, "")
        level = 30 + 10 * rng.random()
        onset = 32 + rng.randrange(8)
        for hour in range(HOURS):
            seasonal = 3 * math.sin(2 * math.pi * (hour % 7) / 7)
            value = level + seasonal + rng.gauss(0, 1)
            since = hour - onset
            if mechanism and since >= 0:
                if mechanism == "regime_shift":
                    value += 16
                elif mechanism == "trend_shift":
                    value += 0.7 * since
                elif mechanism == "seasonality_break":
                    value += -2 * seasonal + 8 * math.sin(2 * math.pi * ((hour + 3) % 7) / 7)
                elif mechanism == "variance_spike":
                    value += rng.gauss(0, 7)
                elif mechanism == "intermittent_demand" and since % 20 != 0:
                    value = 0.0
            rows.append({"ts": _stamp(hour), "series_id": name, "store_id": store, "hierarchy_level": "sku", "value": round(max(0.0, value), 3)})
        if mechanism:
            planted.append(_pattern(mechanism, {"series_id": name}, onset, HOURS - onset, mechanism.replace("_", " ")))
    return {"series": rows}, planted


def _retail(pack: str) -> Callable[[random.Random, bool], tuple[dict[str, list[dict[str, Any]]], list[dict[str, Any]]]]:
    def build(rng: random.Random, plant: bool) -> tuple[dict[str, list[dict[str, Any]]], list[dict[str, Any]]]:
        if not plant:
            tables = generate._structured_null_tables(rng) if rng.random() < 0.5 else generate._null_tables(rng)
            planted: list[dict[str, Any]] = []
        else:
            tables = generate._baseline_tables(rng)
            order = list(RETAIL_MECHANISMS[pack])
            rng.shuffle(order)
            planted = [generate.INJECTORS[name](tables, rng) for name in order[:4]]
            generate._add_distractors(tables, rng, planted)
        if pack == "inventory-anomaly":
            tables = {name: tables[name] for name in ("sales", "inventory", "deliveries")}
        return tables, planted

    return build


BUILDERS = {
    "pattern-discovery": _retail("pattern-discovery"),
    "inventory-anomaly": _retail("inventory-anomaly"),
    "forecast-regime": _forecast,
    "energy-load": _energy,
    "finance-anomaly": _finance,
    "healthcare-ops": _healthcare,
    "incident-rca": _incidents,
}


def generate_domain_scenario(domain_id: str, seed: int, *, null_control: bool = False) -> dict[str, Any]:
    """Return visible rows, held-out rows, and labels for one domain and seed."""
    pack = pack_id(domain_id)
    builder = BUILDERS.get(pack)
    if builder is None:
        raise ValueError(f"no scenario generator for domain {domain_id}")
    kind = "null" if null_control else "planted"
    tables, planted = builder(domain_rng(domain_id, seed, kind), not null_control)
    visible: dict[str, list[dict[str, Any]]] = {}
    heldout: dict[str, list[dict[str, Any]]] = {}
    for name, rows in tables.items():
        field = "ts" if rows and "ts" in rows[0] else "opened_at"
        visible[name] = [row for row in rows if _hour(row, field) < CUTOFF_HOUR]
        heldout[name] = [row for row in rows if _hour(row, field) >= CUTOFF_HOUR]
    return {
        "domain_id": domain_id,
        "pack": pack,
        "kind": kind,
        "seed": seed,
        "visible": visible,
        "heldout": heldout,
        "labels": {
            "scenario_id": f"{domain_id}-{kind}-seed-{seed}",
            "domain_id": domain_id,
            "seed": seed,
            "kind": kind,
            "patterns": planted,
            "heldout_cutoff": _stamp(CUTOFF_HOUR),
        },
    }
