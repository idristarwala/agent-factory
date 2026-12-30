"""Deterministic planted-pattern generator for Phase 13."""

from __future__ import annotations

import csv
import hashlib
import json
import random
from copy import deepcopy
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any

STORES = ("S1", "S2", "S3", "S4")
CATEGORIES = ("grocery", "dairy", "produce")
SUPPLIERS = ("SUP-A", "SUP-B", "SUP-C")
POS_VERSIONS = ("pos-3.1", "pos-3.2", "pos-4.0")
SKUS = {
    "grocery": ("SKU-G1", "SKU-G2"),
    "dairy": ("SKU-D1", "SKU-D2"),
    "produce": ("SKU-P1", "SKU-P2"),
}
START = datetime(2026, 3, 1, tzinfo=timezone.utc)
HOURS = 96
HELDOUT_HOURS = 24

MECHANISM_ORDER = (
    "phantom_inventory",
    "supplier_lead_time_creep",
    "ticket_burst_pos_version",
    "promo_spike",
    "regime_shift",
)
# v1.7.0 suite scenarios always plant these four modes, then optionally a fifth.
V170_REQUIRED = (
    "phantom_inventory",
    "supplier_lead_time_creep",
    "ticket_burst_pos_version",
    "seasonality_break",
)
V170_OPTIONAL = ("promo_spike", "regime_shift")
RESTRICTED_BASELINES = {
    "aiops-2019",
    "aiops-2020",
    "itsm-kaggle",
    "ubuntu-dialogue",
    "github-duplicates",
    "primaforja",
    "m5-uncertainty",
    "gefcom2014",
}
CACHE_DIR = Path(__file__).resolve().parents[1] / "cache"
FIXTURE_DIR = Path(__file__).resolve().parents[1] / "fixtures"


def _iso(ts: datetime) -> str:
    return ts.strftime("%Y-%m-%dT%H:%M:%SZ")


def _rng(seed: int) -> random.Random:
    return random.Random(int(seed))


def _choice(rng: random.Random, values: tuple[str, ...], exclude: set[str] | None = None) -> str:
    pool = [v for v in values if not exclude or v not in exclude]
    return pool[rng.randrange(len(pool))]


def _baseline_tables(rng: random.Random) -> dict[str, list[dict[str, Any]]]:
    sales: list[dict[str, Any]] = []
    inventory: list[dict[str, Any]] = []
    deliveries: list[dict[str, Any]] = []
    tickets: list[dict[str, Any]] = []
    promotions: list[dict[str, Any]] = []
    series: list[dict[str, Any]] = []

    for hour in range(HOURS):
        ts = START + timedelta(hours=hour)
        stamp = _iso(ts)
        daypart = 1.0 + 0.15 * ((hour % 24) / 24.0)
        for store in STORES:
            store_bias = 1.0 + 0.05 * STORES.index(store)
            for category in CATEGORIES:
                cat_bias = 1.0 + 0.08 * CATEGORIES.index(category)
                for sku in SKUS[category]:
                    qty = max(1, int(round((4 + rng.random() * 3) * daypart * store_bias * cat_bias)))
                    on_hand = 18 + rng.randrange(8)
                    sales.append(
                        {
                            "ts": stamp,
                            "store_id": store,
                            "category": category,
                            "sku": sku,
                            "sales_qty": qty,
                        }
                    )
                    inventory.append(
                        {
                            "ts": stamp,
                            "store_id": store,
                            "category": category,
                            "sku": sku,
                            "on_hand": on_hand,
                        }
                    )
            promo = 1 if hour % 48 == 12 else 0
            promotions.append(
                {
                    "ts": stamp,
                    "store_id": store,
                    "category": "grocery",
                    "promo_flag": promo,
                    "discount": 0.9 if promo else 1.0,
                }
            )
            pos = POS_VERSIONS[hour % len(POS_VERSIONS)]
            tickets.append(
                {
                    "ts": stamp,
                    "store_id": store,
                    "pos_version": pos,
                    "ticket_count": 1 + rng.randrange(2),
                    "service_node": "pos-gateway",
                }
            )
        for supplier in SUPPLIERS:
            base = 20 + 2 * SUPPLIERS.index(supplier)
            deliveries.append(
                {
                    "ts": stamp,
                    "supplier_id": supplier,
                    "promised_lead_hours": base,
                    "actual_lead_hours": base + rng.choice((-1, 0, 0, 1)),
                    "store_id": STORES[hour % len(STORES)],
                }
            )
        series.append(
            {
                "ts": stamp,
                "series_id": "chain-demand",
                "value": round(40 + 3 * daypart + rng.random(), 3),
            }
        )
    return {
        "sales": sales,
        "inventory": inventory,
        "deliveries": deliveries,
        "tickets": tickets,
        "promotions": promotions,
        "series": series,
    }


def _inject_phantom(tables: dict[str, list[dict[str, Any]]], rng: random.Random) -> dict[str, Any]:
    store = _choice(rng, STORES)
    category = _choice(rng, CATEGORIES)
    onset = 8 + rng.randrange(12)
    duration = 48
    sku = SKUS[category][rng.randrange(len(SKUS[category]))]
    start = START + timedelta(hours=onset)
    end = start + timedelta(hours=duration)
    for row in tables["sales"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if row["store_id"] == store and row["category"] == category and row["sku"] == sku and start <= ts < end:
            row["sales_qty"] = 0
    for row in tables["inventory"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if row["store_id"] == store and row["category"] == category and row["sku"] == sku and start <= ts < end:
            row["on_hand"] = 12 + rng.randrange(5)
    return {
        "id": "P-phantom",
        "mechanism": "phantom_inventory",
        "slice": {"store_id": store, "category": category, "sku": sku},
        "onset": _iso(start),
        "window_hours": duration,
        "effect": "on_hand>0 and sales_qty=0 for 48h",
    }


def _inject_lead_time(tables: dict[str, list[dict[str, Any]]], rng: random.Random) -> dict[str, Any]:
    supplier = _choice(rng, SUPPLIERS)
    onset = 8 + rng.randrange(16)
    start = START + timedelta(hours=onset)
    creep = 0
    for row in tables["deliveries"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if row["supplier_id"] == supplier and ts >= start:
            creep_hours = 1 + int((ts - start).total_seconds() // 3600) // 6
            row["actual_lead_hours"] = int(row["promised_lead_hours"]) + 4 + creep_hours
            creep = max(creep, creep_hours)
    return {
        "id": "P-lead",
        "mechanism": "supplier_lead_time_creep",
        "slice": {"supplier_id": supplier},
        "onset": _iso(start),
        "window_hours": HOURS - onset,
        "effect": f"actual lead time creeps by at least {4 + creep}h",
    }


def _inject_tickets(tables: dict[str, list[dict[str, Any]]], rng: random.Random) -> dict[str, Any]:
    version = _choice(rng, POS_VERSIONS)
    onset = 16 + rng.randrange(16)
    duration = 18
    start = START + timedelta(hours=onset)
    end = start + timedelta(hours=duration)
    store = _choice(rng, STORES)
    for row in tables["tickets"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if row["pos_version"] == version and row["store_id"] == store and start <= ts < end:
            row["ticket_count"] = 9 + rng.randrange(4)
            row["service_node"] = "pos-gateway"
    return {
        "id": "P-tickets",
        "mechanism": "ticket_burst_pos_version",
        "slice": {"store_id": store, "pos_version": version, "service_node": "pos-gateway"},
        "onset": _iso(start),
        "window_hours": duration,
        "effect": "ticket burst tied to one POS version",
    }


def _inject_promo(tables: dict[str, list[dict[str, Any]]], rng: random.Random) -> dict[str, Any]:
    store = _choice(rng, STORES)
    category = "dairy" if rng.random() < 0.5 else "produce"
    onset = 24 + rng.randrange(16)
    duration = 12
    start = START + timedelta(hours=onset)
    end = start + timedelta(hours=duration)
    for row in tables["promotions"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if row["store_id"] == store and start <= ts < end:
            row["category"] = category
            row["promo_flag"] = 1
            row["discount"] = 0.75
    for row in tables["sales"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if row["store_id"] == store and row["category"] == category and start <= ts < end:
            row["sales_qty"] = int(row["sales_qty"]) * 3 + 4
    return {
        "id": "P-promo",
        "mechanism": "promo_spike",
        "slice": {"store_id": store, "category": category},
        "onset": _iso(start),
        "window_hours": duration,
        "effect": "sales spike during a store/category promotion",
    }


def _inject_regime(tables: dict[str, list[dict[str, Any]]], rng: random.Random) -> dict[str, Any]:
    onset = 36 + rng.randrange(12)
    start = START + timedelta(hours=onset)
    shift = 18 + rng.randrange(6)
    for row in tables["series"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if ts >= start:
            row["value"] = round(float(row["value"]) + shift, 3)
    return {
        "id": "P-regime",
        "mechanism": "regime_shift",
        "slice": {"series_id": "chain-demand"},
        "onset": _iso(start),
        "window_hours": HOURS - onset,
        "effect": f"mean shift of +{shift}",
    }


def _inject_seasonality_break(tables: dict[str, list[dict[str, Any]]], rng: random.Random) -> dict[str, Any]:
    onset = 28 + rng.randrange(12)
    start = START + timedelta(hours=onset)
    amplitude = 8 + rng.randrange(5)
    phase_shift = 6
    series_id = "chain-demand"
    for row in tables["series"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if row.get("series_id") != series_id or ts < start:
            continue
        hour = ts.hour
        broken = amplitude * (1.0 if ((hour + phase_shift) % 24) < 12 else -1.0)
        row["value"] = round(float(row["value"]) + broken, 3)
    return {
        "id": "P-season",
        "mechanism": "seasonality_break",
        "slice": {"series_id": series_id},
        "onset": _iso(start),
        "window_hours": HOURS - onset,
        "effect": f"seasonal amplitude {amplitude} with {phase_shift}h phase shift",
        "effect_size": float(amplitude),
    }


INJECTORS = {
    "phantom_inventory": _inject_phantom,
    "supplier_lead_time_creep": _inject_lead_time,
    "ticket_burst_pos_version": _inject_tickets,
    "promo_spike": _inject_promo,
    "regime_shift": _inject_regime,
    "seasonality_break": _inject_seasonality_break,
}


def _add_distractors(tables: dict[str, list[dict[str, Any]]], rng: random.Random, planted: list[dict[str, Any]]) -> None:
    planted_stores = {p["slice"].get("store_id") for p in planted}
    other_stores = [s for s in STORES if s not in planted_stores] or list(STORES)
    store = other_stores[rng.randrange(len(other_stores))]
    hour = 4 + rng.randrange(6)
    stamp = _iso(START + timedelta(hours=hour))
    for row in tables["tickets"]:
        if row["ts"] == stamp and row["store_id"] == store:
            row["ticket_count"] = int(row["ticket_count"]) + 1
    for row in tables["sales"]:
        if row["store_id"] == store and row["ts"] == stamp:
            row["sales_qty"] = int(row["sales_qty"]) + 1
    # Harmless shared seasonality and a holiday bump so a spike alone is not a pattern.
    holiday_hour = 48
    for row in tables["series"]:
        hour = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc).hour
        seasonal = 0.4 * (1.0 if hour < 12 else -1.0)
        bump = 1.2 if datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc) == START + timedelta(hours=holiday_hour) else 0.0
        row["value"] = round(float(row["value"]) + seasonal + bump, 3)
    for row in tables["promotions"]:
        ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
        if ts == START + timedelta(hours=holiday_hour) and row["store_id"] == store:
            row["promo_flag"] = 1
            row["discount"] = 0.95


def _split_heldout(tables: dict[str, list[dict[str, Any]]]) -> tuple[dict[str, list[dict[str, Any]]], dict[str, list[dict[str, Any]]]]:
    cutoff = START + timedelta(hours=HOURS - HELDOUT_HOURS)
    visible: dict[str, list[dict[str, Any]]] = {}
    heldout: dict[str, list[dict[str, Any]]] = {}
    for name, rows in tables.items():
        vis, hold = [], []
        for row in rows:
            ts = datetime.strptime(row["ts"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
            (hold if ts >= cutoff else vis).append(row)
        visible[name] = vis
        heldout[name] = hold
    return visible, heldout


def _null_tables(rng: random.Random) -> dict[str, list[dict[str, Any]]]:
    """Independent draws with the planted schema and similar size.

    Dimension columns and outcomes are sampled separately so no slice is
    coupled to a mechanism. Outcomes stay inside bands that the oracle
    treats as ordinary variation.
    """
    sales: list[dict[str, Any]] = []
    inventory: list[dict[str, Any]] = []
    deliveries: list[dict[str, Any]] = []
    tickets: list[dict[str, Any]] = []
    promotions: list[dict[str, Any]] = []
    series: list[dict[str, Any]] = []
    for hour in range(HOURS):
        stamp = _iso(START + timedelta(hours=hour))
        for store in STORES:
            for category in CATEGORIES:
                for sku in SKUS[category]:
                    sales.append(
                        {
                            "ts": stamp,
                            "store_id": store,
                            "category": category,
                            "sku": sku,
                            "sales_qty": 3 + rng.randrange(5),
                        }
                    )
                    inventory.append(
                        {
                            "ts": stamp,
                            "store_id": store,
                            "category": category,
                            "sku": sku,
                            "on_hand": 10 + rng.randrange(12),
                        }
                    )
            promotions.append(
                {
                    "ts": stamp,
                    "store_id": store,
                    "category": CATEGORIES[rng.randrange(len(CATEGORIES))],
                    "promo_flag": 0,
                    "discount": 1.0,
                }
            )
            tickets.append(
                {
                    "ts": stamp,
                    "store_id": store,
                    "pos_version": POS_VERSIONS[rng.randrange(len(POS_VERSIONS))],
                    "ticket_count": 1 + rng.randrange(2),
                    "service_node": "pos-gateway",
                }
            )
        for supplier in SUPPLIERS:
            promised = 20 + rng.randrange(4)
            deliveries.append(
                {
                    "ts": stamp,
                    "supplier_id": supplier,
                    "promised_lead_hours": promised,
                    "actual_lead_hours": promised + rng.choice((-1, 0, 1)),
                    "store_id": STORES[rng.randrange(len(STORES))],
                }
            )
        series.append(
            {
                "ts": stamp,
                "series_id": "chain-demand",
                "value": round(40 + rng.random() * 2, 3),
            }
        )
    return {
        "sales": sales,
        "inventory": inventory,
        "deliveries": deliveries,
        "tickets": tickets,
        "promotions": promotions,
        "series": series,
    }


def generate_scenario(
    seed: int,
    *,
    null_control: bool = False,
    n_patterns: int = 5,
    structured_null: bool = False,
    variety: bool = False,
) -> dict[str, Any]:
    rng = _rng(seed)
    if variety and not null_control:
        n_patterns = 3 + (int(seed) % 3)
    if n_patterns < 3 or n_patterns > 5:
        raise ValueError("n_patterns must be between 3 and 5")
    if null_control:
        tables = _structured_null_tables(rng) if structured_null else _null_tables(rng)
        planted: list[dict[str, Any]] = []
        kind = "structured_null" if structured_null else "null"
    else:
        tables = _baseline_tables(rng)
        planted = []
        order = list(MECHANISM_ORDER)
        if variety:
            rng.shuffle(order)
        for mechanism in order[:n_patterns]:
            planted.append(INJECTORS[mechanism](tables, rng))
        _add_distractors(tables, rng, planted)
        kind = "planted"
    visible, heldout = _split_heldout(tables)
    labels = {
        "scenario_id": f"{kind}-seed-{seed}",
        "seed": seed,
        "kind": kind,
        "n_patterns": 0 if null_control else n_patterns,
        "structured_null": bool(structured_null and null_control),
        "variety": bool(variety),
        "patterns": planted,
        "heldout_cutoff": _iso(START + timedelta(hours=HOURS - HELDOUT_HOURS)),
        "pass_rule": "exact slice and mechanism; timestamp-only is incorrect",
        "baseline_id": "synthetic-retail",
        "license": "MIT",
        "redistribute_in_git": True,
    }
    checksum = _checksum_tables(visible)
    labels["baseline_checksum"] = checksum
    for pattern in planted:
        pattern.setdefault("effect_size", pattern.get("window_hours"))
        pattern.setdefault("window_start", pattern.get("onset"))
    return {
        "kind": kind,
        "seed": seed,
        "visible": visible,
        "heldout": heldout,
        "labels": labels,
        "baseline_checksum": checksum,
        "baseline_id": "synthetic-retail",
    }


def _structured_null_tables(rng: random.Random) -> dict[str, list[dict[str, Any]]]:
    """Null control with shared seasonality and autocorrelated noise, no planted mechanism."""
    tables = _null_tables(rng)
    prev = 0.0
    for index, row in enumerate(tables["series"]):
        hour = index % 24
        seasonal = 1.5 * ((hour / 24.0) - 0.5)
        prev = 0.6 * prev + (rng.random() - 0.5)
        row["value"] = round(40.0 + seasonal + prev, 3)
    last_ticket = 1
    for row in tables["tickets"]:
        last_ticket = max(1, min(3, last_ticket + rng.choice((-1, 0, 1))))
        row["ticket_count"] = last_ticket
        row["service_node"] = "pos-gateway"
    return tables


def generate_domain_null(domain_id: str, seed: int, *, structured: bool = False) -> dict[str, Any]:
    scenario = generate_scenario(seed, null_control=True, structured_null=structured)
    scenario["domain_id"] = domain_id
    scenario["labels"]["domain_id"] = domain_id
    scenario["labels"]["scenario_id"] = f"{domain_id}-{scenario['kind']}-seed-{seed}"
    return scenario


def _checksum_tables(tables: dict[str, list[dict[str, Any]]]) -> str:
    payload = json.dumps(tables, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(payload).hexdigest()


def write_csv(path: Path, rows: list[dict[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    if not rows:
        path.write_text("", encoding="utf-8")
        return
    with path.open("w", encoding="utf-8", newline="") as handle:
        writer = csv.DictWriter(handle, fieldnames=list(rows[0].keys()), lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


def write_scenario(scenario: dict[str, Any], out_dir: Path) -> dict[str, str]:
    out_dir = Path(out_dir)
    agent_dir = out_dir / "agent"
    heldout_dir = out_dir / "heldout"
    labels_dir = out_dir / "labels"
    checksums: dict[str, str] = {}
    for split_name, tables, dest in (
        ("agent", scenario["visible"], agent_dir),
        ("heldout", scenario["heldout"], heldout_dir),
    ):
        for table, rows in tables.items():
            path = dest / f"{table}.csv"
            write_csv(path, deepcopy(rows))
            checksums[f"{split_name}/{table}.csv"] = hashlib.sha256(path.read_bytes()).hexdigest()
    labels_path = labels_dir / "ground_truth.json"
    labels_path.parent.mkdir(parents=True, exist_ok=True)
    labels_path.write_text(json.dumps(scenario["labels"], indent=2, sort_keys=True) + "\n", encoding="utf-8")
    checksums["labels/ground_truth.json"] = hashlib.sha256(labels_path.read_bytes()).hexdigest()
    truth_manifest = {
        "scenario_id": scenario["labels"]["scenario_id"],
        "seed": scenario["seed"],
        "kind": scenario["kind"],
        "baseline_id": scenario.get("baseline_id") or scenario["labels"].get("baseline_id"),
        "baseline_checksum": scenario.get("baseline_checksum") or scenario["labels"].get("baseline_checksum"),
        "license": scenario["labels"].get("license", "MIT"),
        "heldout_cutoff": scenario["labels"].get("heldout_cutoff"),
        "patterns": [
            {
                "id": p.get("id"),
                "mechanism": p.get("mechanism"),
                "slice": p.get("slice"),
                "onset": p.get("onset"),
                "window_hours": p.get("window_hours"),
                "window_start": p.get("window_start") or p.get("onset"),
                "effect": p.get("effect"),
                "effect_size": p.get("effect_size"),
            }
            for p in scenario["labels"].get("patterns") or []
        ],
        "null_control": not bool(scenario["labels"].get("patterns")),
    }
    truth_path = labels_dir / "manifest.json"
    truth_path.write_text(json.dumps(truth_manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    checksums["labels/manifest.json"] = hashlib.sha256(truth_path.read_bytes()).hexdigest()
    manifest = {
        "scenario_id": scenario["labels"]["scenario_id"],
        "seed": scenario["seed"],
        "kind": scenario["kind"],
        "agent_visible": sorted(f"agent/{name}.csv" for name in scenario["visible"]),
        "heldout": sorted(f"heldout/{name}.csv" for name in scenario["heldout"]),
        "labels": "labels/ground_truth.json",
        "ground_truth_manifest": "labels/manifest.json",
        "checksums": checksums,
        "baseline_id": scenario.get("baseline_id") or scenario["labels"].get("baseline_id"),
        "baseline_checksum": scenario.get("baseline_checksum") or scenario["labels"].get("baseline_checksum"),
        "license": scenario["labels"].get("license", "MIT"),
        "note": "Ground-truth labels and manifests live only under labels/. Agent-visible files contain observations.",
    }
    (out_dir / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return checksums


def _read_csv_rows(path: Path) -> list[dict[str, Any]]:
    if not path.exists() or path.stat().st_size == 0:
        return []
    with path.open(encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def resolve_baseline(baseline_id: str) -> dict[str, Any]:
    """Load a licensed baseline from cache when present; otherwise a synthetic equivalent.

    Restricted, gated, and login-only datasets are never read from git. If the
    cache is empty they stay skipped and CI uses the synthetic equivalent.
    """
    baseline_id = str(baseline_id or "synthetic-retail")
    cache = CACHE_DIR / baseline_id
    fixture_map = {
        "m5": FIXTURE_DIR / "forecasting" / "m5" / "agent",
        "freshretailnet-50k": FIXTURE_DIR / "inventory" / "freshretail" / "agent",
        "sapibench": FIXTURE_DIR / "inventory" / "sapibench" / "agent",
        "itsm-uci": FIXTURE_DIR / "ticketing" / "itsm" / "agent",
        "synthetic-retail": None,
    }
    restricted = baseline_id in RESTRICTED_BASELINES
    source = "synthetic"
    files: dict[str, list[dict[str, Any]]] = {}
    if cache.exists():
        for path in sorted(cache.rglob("*.csv")):
            files[path.stem] = _read_csv_rows(path)
        if files:
            source = "cache"
    if not files and baseline_id in fixture_map and fixture_map[baseline_id] is not None:
        agent = fixture_map[baseline_id]
        if agent.exists():
            for path in sorted(agent.glob("*.csv")):
                files[path.stem] = _read_csv_rows(path)
            source = "fixture"
    skipped = restricted and source != "cache"
    payload = json.dumps({"baseline_id": baseline_id, "source": source, "files": sorted(files)}, sort_keys=True)
    return {
        "baseline_id": baseline_id,
        "source": source,
        "restricted": restricted,
        "skipped": skipped,
        "skip_reason": "restricted or uncached; synthetic equivalent used" if skipped else "",
        "files": files,
        "checksum": hashlib.sha256(payload.encode("utf-8")).hexdigest(),
        "license": "never-commit" if restricted else "see datasets.json",
        "redistribute_in_git": False if restricted else baseline_id == "synthetic-retail",
    }


def generate_v170_scenario(
    seed: int,
    *,
    baseline_id: str = "synthetic-retail",
    null_control: bool = False,
    structured_null: bool = False,
    n_patterns: int = 5,
) -> dict[str, Any]:
    """Shared v1.7.0 injector: 3-5 modes including the four required failure modes."""
    if n_patterns < 4 or n_patterns > 5:
        if not null_control:
            raise ValueError("v1.7.0 positive scenarios inject 4 or 5 failure modes")
    rng = _rng(seed)
    baseline = resolve_baseline(baseline_id)
    if null_control:
        tables = _structured_null_tables(rng) if structured_null else _null_tables(rng)
        planted: list[dict[str, Any]] = []
        kind = "structured_null" if structured_null else "null"
    else:
        tables = _baseline_tables(rng)
        planted = []
        for mechanism in V170_REQUIRED:
            planted.append(INJECTORS[mechanism](tables, rng))
        if n_patterns == 5:
            extra = V170_OPTIONAL[int(seed) % len(V170_OPTIONAL)]
            planted.append(INJECTORS[extra](tables, rng))
        _add_distractors(tables, rng, planted)
        kind = "planted"
    visible, heldout = _split_heldout(tables)
    checksum = _checksum_tables(visible)
    labels = {
        "scenario_id": f"v170-{baseline_id}-{kind}-seed-{seed}",
        "seed": seed,
        "kind": kind,
        "n_patterns": 0 if null_control else len(planted),
        "structured_null": bool(structured_null and null_control),
        "patterns": planted,
        "heldout_cutoff": _iso(START + timedelta(hours=HOURS - HELDOUT_HOURS)),
        "pass_rule": "exact slice and mechanism; timestamp-only is incorrect",
        "baseline_id": baseline_id,
        "baseline_source": baseline["source"],
        "baseline_checksum": checksum,
        "license": baseline["license"],
        "restricted": baseline["restricted"],
        "skipped": baseline["skipped"],
        "skip_reason": baseline["skip_reason"],
        "redistribute_in_git": False if baseline["restricted"] else True,
        "suite": "v1.7.0",
    }
    for pattern in planted:
        pattern.setdefault("effect_size", pattern.get("window_hours"))
        pattern.setdefault("window_start", pattern.get("onset"))
    return {
        "kind": kind,
        "seed": seed,
        "visible": visible,
        "heldout": heldout,
        "labels": labels,
        "baseline_checksum": checksum,
        "baseline_id": baseline_id,
        "baseline": {k: v for k, v in baseline.items() if k != "files"},
    }
