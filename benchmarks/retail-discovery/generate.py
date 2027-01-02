#!/usr/bin/env python3
"""Seeded multi-table retail data with problems that only show across joins.

The agents get `agent/<id>/`: CSV tables, `schema.json`, and `task.json`.
Everything that would give an answer away goes to a separate sealed folder.
"""

from __future__ import annotations

import argparse
import csv
import datetime as dt
import hashlib
import json
import math
import os
import random
import secrets
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
START = dt.date.fromisoformat(MANIFEST["start_date"])
DAYS = int(MANIFEST["days"])
REGIONS = ("north", "south", "east", "west")
CATEGORIES = ("bakery", "beverages", "dairy", "household", "produce", "snacks")
RELATIONSHIPS = ("rises", "falls", "diverges")
LATE_ORDER_COST = 6.0
TASK = {
    "goal": "Find the problems that cost this retailer money, and say where, since when, why, and how much.",
    "how_dollars_are_counted": [
        "Lost sales count at price paid minus unit cost.",
        "Stock that is gone or never recorded counts at unit cost.",
        "Goods sent back and prices set wrong count at the price difference or price paid.",
        f"An online order delivered later than promised costs ${LATE_ORDER_COST:.0f}.",
    ],
    "rules": [
        "Some businesses have nothing wrong. An empty list is a valid answer.",
        "Holidays, seasons, and promotions that work as intended are not problems.",
        "Report each problem once. Every finding that is not a real problem lowers the score.",
    ],
    "answer_format": {
        "context": "columns from stores, products, or suppliers with one value or a list of values; {} when it is everywhere",
        "from": "first date of the problem as YYYY-MM-DD, or null",
        "variables": "list of table.column",
        "relationship": list(RELATIONSHIPS),
        "cause": {"table": "table where the cause shows", "entity": "same form as context"},
        "impact_usd": "dollars lost in the period covered by the data",
        "summary": "one sentence",
    },
}


def day(index: int) -> str:
    return (START + dt.timedelta(days=index)).isoformat()


def poisson(rng: random.Random, mean: float) -> int:
    if mean <= 0:
        return 0
    if mean > 40:
        return max(0, round(rng.gauss(mean, math.sqrt(mean))))
    limit, count, product = math.exp(-mean), 0, rng.random()
    while product > limit:
        count += 1
        product *= rng.random()
    return count


class World:
    """One business. `build` runs it day by day with the planted problems in place."""

    def __init__(self, rng: random.Random, kind: str, problems: tuple[str, ...]):
        self.rng = rng
        self.kind = kind
        self.truths: list[dict] = []
        self.loss: dict[str, float] = {}
        self.effects: dict[str, dict] = {}
        self._dimensions()
        self._calendar()
        self._prices_and_promotions()
        self._plan(problems)

    def _ids(self, prefix: str, count: int, width: int = 3) -> list[str]:
        numbers = self.rng.sample(range(10 ** (width - 1), 10**width), count)
        return [f"{prefix}{number}" for number in numbers]

    def _dimensions(self) -> None:
        rng = self.rng
        dcs = self._ids("D", 2, 2)
        self.stores = {}
        for index, store in enumerate(self._ids("S", 12)):
            region = REGIONS[index % 4]
            self.stores[store] = {
                "region": region,
                "format": rng.choice(("city", "suburb", "large")),
                "dc_id": dcs[0] if region in ("north", "east") else dcs[1],
                "size": rng.uniform(0.7, 1.5),
            }
        self.suppliers = {
            name: {"country": rng.choice(("US", "MX", "CA", "VN", "PL")), "agreed_lead_days": rng.randint(5, 9)}
            for name in self._ids("V", 8)
        }
        slots = [name for name in self.suppliers for _ in range(3)]
        rng.shuffle(slots)
        self.products = {}
        for index, product in enumerate(self._ids("P", 24, 4)):
            cost = round(rng.uniform(2, 14), 2)
            self.products[product] = {
                "category": CATEGORIES[index % 6],
                "supplier_id": slots[index],
                "pack_size": rng.choice((6, 8, 12, 24)),
                "unit_cost": cost,
                "price": round(cost * rng.uniform(1.4, 1.9), 2),
                "demand": rng.uniform(3.5, 9.0),
                "season": rng.uniform(0.0, 0.25),
                "phase": rng.uniform(0, 2 * math.pi),
            }

    def _calendar(self) -> None:
        rng = self.rng
        first = rng.randint(18, 100)
        self.holidays = {first, first + 1}
        if self.kind == "holiday":
            second = first - 45 if first > 60 else first + 45
            self.holidays |= {second, second + 1}
        self.holiday_lift = 1.9 if self.kind == "holiday" else 1.35
        self.holiday_run = {h - back for h in self.holidays for back in range(6)} | self.holidays
        self.after_holiday = {h + ahead for h in self.holidays for ahead in range(1, 11)} - self.holiday_run
        self.temps = [round(12 + 12 * math.sin(i / 126 * math.pi) + rng.gauss(0, 3), 1) for i in range(DAYS)]

    def _prices_and_promotions(self) -> None:
        rng = self.rng
        self.list_price = {}
        self.price_rows = []
        for product, info in self.products.items():
            price, change = info["price"], rng.randint(20, 105)
            raised = round(price * rng.uniform(1.03, 1.12), 2)
            for channel in ("store", "online"):
                self.list_price[product, channel] = [(0, price), (change, raised)]
        self.promos = []
        for product in self.products:
            starts = sorted(rng.sample(range(0, DAYS - 12, 14), 3))
            for begin in starts:
                self._promo(product, rng.choice(REGIONS), begin + rng.randint(0, 3), rng.randint(7, 9), rng.choice((10, 15, 20, 25)))

    def _promo(self, product: str, region: str, begin: int, length: int, discount: int) -> None:
        self.promos.append({"product_id": product, "region": region, "begin": begin, "end": begin + length - 1, "discount": discount})

    def price(self, product: str, channel: str, index: int) -> float:
        return [value for since, value in self.list_price[product, channel] if since <= index][-1]

    def _plan(self, problems: tuple[str, ...]) -> None:
        rng = self.rng
        categories = rng.sample(CATEGORIES, len(CATEGORIES))
        suppliers = rng.sample(list(self.suppliers), len(self.suppliers))
        stores = rng.sample(list(self.stores), len(self.stores))
        for name in problems:
            since = 7 * rng.randint(7, 10)
            self.loss[name] = 0.0
            getattr(self, "_plan_" + name)(since, categories, suppliers, stores)

    def _truth(self, name: str, kind: str, context: dict, since: int | None, facets: list, cause_tables: list, entity: dict) -> None:
        self.truths.append({
            "problem": name,
            "class": kind,
            "context": context,
            "from": None if since is None else day(since),
            "facets": [{"variables": f[0], "relationships": f[1], "primary": f[2], "context": f[3] if len(f) > 3 else context} for f in facets],
            "cause": {"tables": cause_tables, "entity": entity},
        })

    def _plan_phantom_stock(self, since, categories, suppliers, stores) -> None:
        where = {"store_id": stores.pop(), "category": categories.pop()}
        self.effects["phantom_stock"] = {**where, "since": since}
        self._truth("phantom_stock", "relational", where, since, [
            (["sales.units", "stock_book.on_hand_units", "cycle_counts.counted_units"], ["diverges"], True),
            (["sales.units"], ["falls"], False),
        ], ["stock_book", "cycle_counts"], where)

    def _plan_shrink_short_staffed(self, since, categories, suppliers, stores) -> None:
        where = {"store_id": stores.pop(), "category": categories.pop()}
        self.effects["shrink_short_staffed"] = {**where, "since": since}
        self._truth("shrink_short_staffed", "slice", where, since, [
            (["stock_book.on_hand_units", "cycle_counts.counted_units", "shifts.hours_worked"], ["diverges"], True),
            (["cycle_counts.counted_units"], ["falls"], False),
            (["shifts.hours_worked", "shifts.hours_scheduled"], ["falls"], False, {"store_id": where["store_id"]}),
        ], ["shifts"], {"store_id": where["store_id"]})

    def _plan_promotion_takes_sales(self, since, categories, suppliers, stores) -> None:
        rng = self.rng
        category, region = categories.pop(), rng.choice(REGIONS)
        promoted, hurt = rng.sample([p for p, info in self.products.items() if info["category"] == category], 2)
        for promo in self.promos:  # Moved, never added, so the number and form of promotions say nothing.
            if promo["product_id"] == promoted:
                promo["region"] = region
            elif promo["product_id"] == hurt and promo["region"] == region:
                promo["region"] = rng.choice([other for other in REGIONS if other != region])
        self.effects["promotion_takes_sales"] = {"promoted": promoted, "hurt": hurt, "region": region}
        self._truth("promotion_takes_sales", "relational", {"product_id": hurt, "region": region}, None, [
            (["sales.units", "promotions.discount_pct"], ["falls"], True),
            (["sales.units"], ["falls"], True),
        ], ["promotions"], {"product_id": promoted})

    def _plan_supplier_slows(self, since, categories, suppliers, stores) -> None:
        where = {"supplier_id": suppliers.pop()}
        self.effects["supplier_slows"] = {**where, "since": since}
        self._truth("supplier_slows", "range", where, since, [
            (["purchase_orders.ordered_on", "shipments.received_on"], ["rises"], True),
            (["sales.units", "deliveries.units"], ["falls"], False),
        ], ["shipments", "suppliers"], where)

    def _plan_faulty_goods(self, since, categories, suppliers, stores) -> None:
        where = {"supplier_id": suppliers.pop()}
        self.effects["faulty_goods"] = {**where, "since": since}
        self._truth("faulty_goods", "slice", where, since, [
            (["returns.units", "sales.units"], ["rises"], True),
        ], ["suppliers", "products", "shipments"], where)

    def _plan_late_inbound_delays_orders(self, since, categories, suppliers, stores) -> None:
        where = {"dc_id": self.rng.choice(sorted({s["dc_id"] for s in self.stores.values()})), "category": categories.pop()}
        self.effects["late_inbound_delays_orders"] = {**where, "since": since}
        self._truth("late_inbound_delays_orders", "slice", where, since, [
            (["online_orders.delivered_days", "online_orders.promised_days", "shipments.received_on"], ["rises"], True),
            (["purchase_orders.ordered_on", "shipments.received_on"], ["rises"], False),
        ], ["shipments", "purchase_orders"], where)

    def _plan_cases_booked_as_units(self, since, categories, suppliers, stores) -> None:
        where = {"supplier_id": suppliers.pop()}
        self.effects["cases_booked_as_units"] = {**where, "since": since}
        self._truth("cases_booked_as_units", "parametric", where, since, [
            (["shipments.units_received", "purchase_orders.cases_ordered", "products.pack_size"], ["diverges"], True),
            (["shipments.units_received"], ["falls"], True),
        ], ["shipments"], where)

    def _plan_online_price_not_updated(self, since, categories, suppliers, stores) -> None:
        where = {"category": categories.pop()}
        self.effects["online_price_not_updated"] = {**where, "since": since}
        for product, info in self.products.items():
            if info["category"] == where["category"]:
                base = self.list_price[product, "online"][0][1]
                self.list_price[product, "online"] = [(0, base), (since, round(base * 1.12, 2))]
        self._truth("online_price_not_updated", "relational", where, since, [
            (["online_orders.price_paid", "price_history.list_price"], ["diverges"], True),
        ], ["online_orders", "price_history"], where)

    def _plan_discount_taken_twice(self, since, categories, suppliers, stores) -> None:
        self.effects["discount_taken_twice"] = {"since": since}
        self._truth("discount_taken_twice", "systemic", {}, since, [
            (["sales.net_price", "promotions.discount_pct", "price_history.list_price"], ["diverges"], True),
            (["sales.net_price"], ["falls"], True),
        ], ["sales", "promotions"], {})

    def _hit(self, name: str, index: int, **values) -> bool:
        effect = self.effects.get(name)
        if effect is None or index < effect.get("since", 0):
            return False
        return all(effect[key] == value for key, value in values.items() if key in effect)

    def build(self) -> dict[str, list[tuple]]:
        rng = self.rng
        tables: dict[str, list[tuple]] = {name: [] for name in MANIFEST["tables"]}
        tables["stores"] = sorted((s, i["region"], i["format"], i["dc_id"]) for s, i in self.stores.items())
        tables["products"] = sorted((p, i["category"], i["supplier_id"], i["pack_size"], i["unit_cost"]) for p, i in self.products.items())
        tables["suppliers"] = sorted((s, i["country"], i["agreed_lead_days"]) for s, i in self.suppliers.items())
        tables["calendar"] = [(day(i), int(i in self.holidays), self.temps[i]) for i in range(DAYS)]
        for (product, channel), steps in sorted(self.list_price.items()):
            tables["price_history"] += [(product, channel, day(since), value) for since, value in steps]
        discounts = {}
        for promo in self.promos:
            for index in range(promo["begin"], min(promo["end"], DAYS - 1) + 1):
                discounts[promo["product_id"], promo["region"], index] = promo["discount"] / 100
        promo_ids = self._ids("M", len(self.promos), 4)
        tables["promotions"] = sorted(
            (pid, p["product_id"], p["region"], day(p["begin"]), day(p["end"]), p["discount"]) for pid, p in zip(promo_ids, self.promos)
        )
        self._stores_day_by_day(tables, discounts)
        self._inbound(tables)
        self._online(tables)
        returns = tables["returns"]
        ids = self._ids("R", len(returns), 6)
        tables["returns"] = [(rid, *row) for rid, row in zip(ids, returns)]
        return tables

    def _stores_day_by_day(self, tables, discounts) -> None:
        rng = self.rng
        mean = {(s, p): self.stores[s]["size"] * self.products[p]["demand"] for s in self.stores for p in self.products}
        target = {key: round(21 * value) for key, value in mean.items()}
        actual = dict(target)
        book = dict(target)
        keys = sorted(mean)
        weekday = (0.9, 0.85, 0.9, 1.0, 1.15, 1.25, 0.95)
        takes = self.effects.get("promotion_takes_sales")
        for index in range(DAYS):
            date = day(index)
            for store in sorted(self.stores):
                planned = round(70 * self.stores[store]["size"] * weekday[index % 7], 1)
                share = rng.gauss(0.98, 0.03) - (0.3 if self._hit("shrink_short_staffed", index, store_id=store) else 0)
                tables["shifts"].append((date, store, planned, round(planned * share, 1)))
            for slot, (store, product) in enumerate(keys):
                shop, item = self.stores[store], self.products[product]
                place = {"store_id": store, "category": item["category"], "supplier_id": item["supplier_id"]}
                key = (store, product)
                if index % 7 == 0:
                    wanted = max(0, target[key] - book[key])
                    if self._hit("supplier_slows", index - 10, **place):
                        wanted = round(wanted * 0.15)
                    actual[key] += wanted
                    book[key] += wanted
                    tables["deliveries"].append((date, store, product, wanted))
                    if self._hit("phantom_stock", index, **place):
                        actual[key] = 0
                    tables["stock_book"].append((date, store, product, book[key]))
                    if (index // 7 + slot) % 3 == 0:
                        counted = max(0, actual[key] + (rng.choice((-1, 1)) if rng.random() < 0.15 else 0))
                        tables["cycle_counts"].append((date, store, product, counted))
                discount = discounts.get((product, shop["region"], index), 0.0)
                demand = mean[key] * weekday[index % 7] * (1 + item["season"] * math.sin(index / 60 + item["phase"]))
                demand *= (1 + 2.5 * discount) * (self.holiday_lift if index in self.holiday_run else 1)
                lowered = demand
                if takes and product == takes["hurt"] and shop["region"] == takes["region"] and (takes["promoted"], shop["region"], index) in discounts:
                    lowered = demand * 0.35
                listed = self.price(product, "store", index)
                margin = listed * (1 - discount) - item["unit_cost"]
                wanted = poisson(rng, lowered)
                sold = min(wanted, actual[key])
                if lowered < demand:
                    self.loss["promotion_takes_sales"] += (demand - lowered) * margin
                paid = listed * (1 - discount)
                if discount and self._hit("discount_taken_twice", index):
                    paid *= 1 - discount
                    self.loss["discount_taken_twice"] += sold * (listed * (1 - discount) - paid)
                for name in ("phantom_stock", "supplier_slows"):
                    if self._hit(name, index, **place):
                        self.loss[name] += (wanted - sold) * max(0.0, margin)
                actual[key] -= sold
                book[key] -= sold
                if self._hit("shrink_short_staffed", index, **place):
                    gone = min(actual[key], poisson(rng, 0.25 * mean[key]))
                    actual[key] -= gone
                    self.loss["shrink_short_staffed"] += gone * item["unit_cost"]
                tables["sales"].append((date, store, product, sold, round(paid, 2)))
                rate = 0.03 * (2.2 if index in self.after_holiday else 1)
                extra = 0.13 if self._hit("faulty_goods", index, **place) else 0
                back = poisson(rng, sold * (rate + extra))
                if back:
                    tables["returns"].append((date, store, product, back))
                    self.loss["faulty_goods"] = self.loss.get("faulty_goods", 0) + back * paid * extra / (rate + extra)

    def _inbound(self, tables) -> None:
        rng = self.rng
        orders = []
        for index in range(0, DAYS - 21, 7):
            for dc in sorted({s["dc_id"] for s in self.stores.values()}):
                size = sum(s["size"] for s in self.stores.values() if s["dc_id"] == dc)
                for product, item in sorted(self.products.items()):
                    cases = max(1, round(7 * size * item["demand"] * rng.uniform(0.9, 1.1) / item["pack_size"]))
                    lead = self.suppliers[item["supplier_id"]]["agreed_lead_days"] + rng.choice((-1, 0, 0, 0, 1, 1))
                    place = {"dc_id": dc, "category": item["category"], "supplier_id": item["supplier_id"]}
                    if self._hit("supplier_slows", index, **place):
                        lead += min(9, 4 + (index - self.effects["supplier_slows"]["since"]) // 7 * 2)
                    if self._hit("late_inbound_delays_orders", index + 7, **place):
                        lead += rng.randint(4, 7)
                    units = cases * item["pack_size"]
                    if self._hit("cases_booked_as_units", index + lead, **place):
                        self.loss["cases_booked_as_units"] += (units - cases) * item["unit_cost"]
                        units = cases
                    orders.append((index, dc, product, cases, index + lead, units))
        for po, shipment, (index, dc, product, cases, received, units) in zip(self._ids("O", len(orders), 5), self._ids("H", len(orders), 5), orders):
            tables["purchase_orders"].append((po, day(index), dc, product, cases))
            tables["shipments"].append((shipment, po, day(received), units))
        tables["shipments"].sort(key=lambda row: (row[2], row[0]))

    def _online(self, tables) -> None:
        rng = self.rng
        products = sorted(self.products)
        dc_of = {s["region"]: s["dc_id"] for s in self.stores.values()}
        orders = []
        for index in range(DAYS):
            for _ in range(40):
                region, product = rng.choice(REGIONS), rng.choice(products)
                item, dc = self.products[product], dc_of[region]
                units = rng.choice((1, 1, 1, 2, 2, 3))
                promised = rng.choice((3, 3, 4, 5))
                took = max(1, promised + rng.choice((-2, -1, -1, -1, 0, 0, 0, 1)))
                place = {"dc_id": dc, "category": item["category"]}
                if self._hit("late_inbound_delays_orders", index, **place):
                    late = rng.randint(2, 4)
                    if took <= promised < took + late:
                        self.loss["late_inbound_delays_orders"] += LATE_ORDER_COST
                    took += late
                paid = self.price(product, "online", index)
                if self._hit("online_price_not_updated", index, **place):
                    old = self.list_price[product, "online"][0][1]
                    self.loss["online_price_not_updated"] += (paid - old) * units
                    paid = old
                orders.append((day(index), region, dc, product, units, paid, promised, took))
        tables["online_orders"] = [(oid, *row) for oid, row in zip(self._ids("E", len(orders), 6), orders)]


PROBLEMS = tuple(name[len("_plan_"):] for name in vars(World) if name.startswith("_plan_"))


def scenarios(seed: str) -> list[tuple[str, str, tuple[str, ...]]]:
    """Every problem is planted equally often, and the order of the datasets says nothing."""
    rng = random.Random(f"{seed}:plan")
    counts, each = MANIFEST["scenarios"], MANIFEST["problems_per_planted"]
    for _ in range(1000):
        deck: list[str] = []
        while len(deck) < counts["planted"] * each:
            deck += rng.sample(PROBLEMS, len(PROBLEMS))
        groups = [tuple(deck[i * each : (i + 1) * each]) for i in range(counts["planted"])]
        if all(len(set(group)) == each for group in groups):
            break
    else:
        raise RuntimeError("could not spread the problems over the datasets")
    plan = [("planted", group) for group in groups]
    plan += [(kind, ()) for kind in ("quiet", "holiday") for _ in range(counts[kind])]
    rng.shuffle(plan)
    return [(f"{rng.getrandbits(40):010x}", kind, group) for kind, group in plan]


def canary(seed: str, dataset: str) -> str:
    return "cnry-" + hashlib.sha256(f"{seed}:{dataset}:canary".encode()).hexdigest()[:24]


def make_dataset(seed: str, dataset: str, kind: str, problems: tuple[str, ...]) -> tuple[dict, dict]:
    world = World(random.Random(f"{seed}:{dataset}"), kind, problems)
    tables = world.build()
    truths = [dict(truth, impact_usd=round(world.loss[truth["problem"]], 2)) for truth in world.truths]
    return tables, {"id": dataset, "kind": kind, "canary": canary(seed, dataset), "truths": truths}


def write_private(path: Path, text: str) -> None:
    handle = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(handle, "w", encoding="utf-8") as out:
        out.write(text)


def check_apart(agent_dir: Path, sealed_dir: Path, practice: bool) -> None:
    agent, sealed = agent_dir.resolve(), sealed_dir.resolve()
    if agent == sealed or agent in sealed.parents or sealed in agent.parents:
        raise SystemExit("the sealed folder and the agents' folder must not contain each other")
    if not practice and (sealed == REPO or REPO in sealed.parents):
        raise SystemExit("sealed answers must stay outside the repository")


def generate(agent_dir: Path, sealed_dir: Path, seed: str | None) -> dict:
    """Write both folders. Without a seed, draw a secret one and keep it with the answers."""
    practice = seed == MANIFEST["practice_seed"]
    check_apart(agent_dir, sealed_dir, practice)
    seed = seed or secrets.token_hex(16)
    for folder in (agent_dir, sealed_dir):
        if folder.exists() and any(folder.iterdir()):
            raise SystemExit(f"{folder} is not empty")
        folder.mkdir(parents=True, exist_ok=True)
    os.chmod(sealed_dir, 0o700)
    write_private(sealed_dir / "seed", seed + "\n")
    digest = hashlib.sha256(seed.encode())
    plan = scenarios(seed)
    for dataset, kind, problems in plan:
        tables, sealed = make_dataset(seed, dataset, kind, problems)
        folder = agent_dir / dataset
        folder.mkdir()
        for name, rows in tables.items():
            with (folder / f"{name}.csv").open("w", newline="", encoding="utf-8") as handle:
                writer = csv.writer(handle, lineterminator="\n")
                writer.writerow(MANIFEST["tables"][name])
                writer.writerows(rows)
        (folder / "schema.json").write_text(json.dumps(MANIFEST["tables"], indent=1) + "\n", encoding="utf-8")
        (folder / "task.json").write_text(json.dumps(TASK, indent=1) + "\n", encoding="utf-8")
        text = json.dumps(sealed, indent=1, sort_keys=True) + "\n"
        digest.update(text.encode())
        write_private(sealed_dir / f"{dataset}.json", text)
    return {"datasets": [dataset for dataset, _, _ in plan], "practice": practice, "commitment": digest.hexdigest()}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--agent-dir", type=Path, required=True)
    parser.add_argument("--sealed-dir", type=Path, required=True)
    parser.add_argument("--practice", action="store_true", help="use the public practice seed; its results are never published")
    args = parser.parse_args(argv)
    result = generate(args.agent_dir, args.sealed_dir, MANIFEST["practice_seed"] if args.practice else None)
    print(json.dumps(result, indent=1))
    return 0


if __name__ == "__main__":
    sys.exit(main())
