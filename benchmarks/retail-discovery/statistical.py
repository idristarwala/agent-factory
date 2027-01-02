"""No-model baseline: weekly business measures, every slice, every week a change could start.

It knows the tables, not the planted problems. The limit on p-values is divided by
every comparison made, including every candidate start week and every round.
"""

from __future__ import annotations

import csv
import datetime as dt
import math
from collections import defaultdict
from itertools import product as cross
from pathlib import Path

ALPHA = 0.05
MIN_WEEKS = 4
MIN_CHANGE = 0.10
MAX_ROUNDS = 6
CONTEXTS = (
    (), ("store_id",), ("region",), ("dc_id",), ("category",), ("supplier_id",), ("product_id",),
    ("store_id", "category"), ("dc_id", "category"), ("region", "product_id"),
)


def rows(folder: Path, name: str) -> list[dict]:
    with (folder / f"{name}.csv").open(encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def betacf(a: float, b: float, x: float) -> float:
    tiny, c, d = 1e-300, 1.0, 1.0 - (a + b) * x / (a + 1)
    d = 1 / (d if abs(d) > tiny else tiny)
    h = d
    for m in range(1, 300):
        for step in (m * (b - m) * x / ((a + 2 * m - 1) * (a + 2 * m)), -(a + m) * (a + b + m) * x / ((a + 2 * m) * (a + 2 * m + 1))):
            d = 1 + step * d
            d = 1 / (d if abs(d) > tiny else tiny)
            c = 1 + step / c
            c = c if abs(c) > tiny else tiny
            h *= d * c
        if abs(d * c - 1) < 1e-12:
            break
    return h


def student_p(t: float, df: float) -> float:
    """Two-sided p-value of Student's t."""
    a, b, x = df / 2, 0.5, df / (df + t * t)
    if x >= 1:
        return 1.0
    front = math.exp(math.lgamma(a + b) - math.lgamma(a) - math.lgamma(b) + a * math.log(x) + b * math.log1p(-x))
    return min(1.0, front * betacf(a, b, x) / a if x < (a + 1) / (a + b + 2) else 1 - front * betacf(b, a, 1 - x) / b)


class Measures:
    def __init__(self, folder: Path):
        self.stores = {r["store_id"]: r for r in rows(folder, "stores")}
        self.products = {r["product_id"]: r for r in rows(folder, "products")}
        self.first = dt.date.fromisoformat(rows(folder, "calendar")[0]["date"])
        self.data: dict[str, dict] = {}
        self.names: dict[str, list[str]] = {}
        self._fill(folder)

    def week(self, date: str) -> int:
        return (dt.date.fromisoformat(date) - self.first).days // 7

    def _add(self, name: str, variables: list[str], entries) -> None:
        """Entries are (week, attributes, top, bottom, dollars per unit of top). The measure is top over bottom."""
        cells: dict = defaultdict(lambda: [0.0, 0.0, 0.0])
        for week, attributes, top, bottom, value in entries:
            cell = cells[week, tuple(sorted(attributes.items()))]
            cell[0] += top
            cell[1] += bottom
            cell[2] += bottom * value
        self.data[name], self.names[name] = cells, variables

    def _fill(self, folder: Path) -> None:
        stores, products = self.stores, self.products
        dc_keys = {dc: {"dc_id": dc} for dc in {s["dc_id"] for s in stores.values()}}

        def item(product: str) -> dict:
            return {"product_id": product, "category": products[product]["category"], "supplier_id": products[product]["supplier_id"]}

        def shop(store: str) -> dict:
            return {"store_id": store, "region": stores[store]["region"], "dc_id": stores[store]["dc_id"]}

        places = {(s, p): {**shop(s), **item(p)} for s, p in cross(stores, products)}
        cost = {p: float(r["unit_cost"]) for p, r in products.items()}
        sales = rows(folder, "sales")
        listed = defaultdict(list)
        for r in rows(folder, "price_history"):
            listed[r["product_id"], r["channel"]].append((r["effective_from"], float(r["list_price"])))
        offers = defaultdict(list)
        for r in rows(folder, "promotions"):
            offers[r["product_id"], r["region"]].append((r["start_date"], r["end_date"], 1 - int(r["discount_pct"]) / 100))

        def asked(product: str, channel: str, date: str, region: str = "") -> float:
            """The list price on that day, less the best promotion running there."""
            off = min((share for begin, end, share in offers[product, region] if begin <= date <= end), default=1.0)
            return max(step for step in listed[product, channel] if step[0] <= date)[1] * off

        sold = [(self.week(r["date"]), places[r["store_id"], r["product_id"]], r["product_id"], int(r["units"]), float(r["net_price"])) for r in sales]
        self._add("sales", ["sales.units"], ((w, at, n, 1, max(0.0, paid - cost[p])) for w, at, p, n, paid in sold))
        self._add("price", ["sales.net_price", "price_history.list_price", "promotions.discount_pct"], (
            (self.week(r["date"]), places[r["store_id"], r["product_id"]], float(r["net_price"]) * int(r["units"]),
             asked(r["product_id"], "store", r["date"], stores[r["store_id"]]["region"]) * int(r["units"]), 1) for r in sales))
        back = [(self.week(r["date"]), places[r["store_id"], r["product_id"]], int(r["units"]), 0, 0) for r in rows(folder, "returns")]
        self._add("returns", ["returns.units", "sales.units"], back + [(w, at, 0, n, paid) for w, at, _, n, paid in sold])
        book = {(r["date"], r["store_id"], r["product_id"]): int(r["on_hand_units"]) for r in rows(folder, "stock_book")}
        self._add("counts", ["stock_book.on_hand_units", "cycle_counts.counted_units"], (
            (self.week(r["date"]), places[r["store_id"], r["product_id"]], int(r["counted_units"]), book[r["date"], r["store_id"], r["product_id"]], cost[r["product_id"]])
            for r in rows(folder, "cycle_counts")))
        self._add("hours", ["shifts.hours_worked", "shifts.hours_scheduled"], (
            (self.week(r["date"]), shop(r["store_id"]), float(r["hours_worked"]), float(r["hours_scheduled"]), 0) for r in rows(folder, "shifts")))
        orders = {r["po_id"]: r for r in rows(folder, "purchase_orders")}
        inbound = [(orders[r["po_id"]], r) for r in rows(folder, "shipments")]
        self._add("lead", ["purchase_orders.ordered_on", "shipments.received_on"], (
            (self.week(o["ordered_on"]), {**dc_keys[o["dc_id"]], **item(o["product_id"])},
             (dt.date.fromisoformat(r["received_on"]) - dt.date.fromisoformat(o["ordered_on"])).days, 1, 0) for o, r in inbound))
        self._add("received", ["shipments.units_received", "purchase_orders.cases_ordered"], (
            (self.week(o["ordered_on"]), {**dc_keys[o["dc_id"]], **item(o["product_id"])}, int(r["units_received"]),
             int(o["cases_ordered"]) * int(products[o["product_id"]]["pack_size"]), cost[o["product_id"]]) for o, r in inbound))
        online = [(self.week(r["date"]), {"region": r["region"], "dc_id": r["dc_id"], **item(r["product_id"])}, r) for r in rows(folder, "online_orders")]
        self._add("delivery", ["online_orders.delivered_days", "online_orders.promised_days"], (
            (w, at, int(r["delivered_days"]), int(r["promised_days"]), 1) for w, at, r in online))
        self._add("online_price", ["online_orders.price_paid", "price_history.list_price"], (
            (w, at, float(r["price_paid"]) * int(r["units"]), asked(r["product_id"], "online", r["date"]) * int(r["units"]), 1)
            for w, at, r in online))

    def series(self, name: str, removed: list[dict]) -> dict:
        """Weekly top, bottom, and dollars for every context, without the slices that are already explained."""
        out: dict = defaultdict(lambda: defaultdict(lambda: [0.0, 0.0, 0.0]))
        for (week, attributes), cell in self.data[name].items():
            at = dict(attributes)
            if any(all(at.get(key) == value for key, value in gone.items()) for gone in removed):
                continue
            for context in CONTEXTS:
                if all(key in at for key in context):
                    row = out[tuple((key, at[key]) for key in context)][week]
                    for i in range(3):
                        row[i] += cell[i]
        return out


def level_before(weeks: dict, week: int) -> float:
    early = [cell for w, cell in weeks.items() if w < week]
    return sum(cell[0] for cell in early) / sum(cell[1] for cell in early)


def against_rest(name: str, context: tuple, series: dict) -> list[tuple[int, float]]:
    """Log ratio of the slice to everything else. Sales are compared with the same goods in other places."""
    same_goods = tuple(pair for pair in context if pair[0] in ("category", "product_id")) if name == "sales" else ()
    whole, values = series[same_goods], []
    for week, (top, bottom, _) in sorted(series[context].items()):
        rest = (whole[week][0] - top, whole[week][1] - bottom) if context else (1.0, 1.0)
        if bottom > 0 and min(rest) > 0:
            values.append((week, math.log((top + 0.5) / (bottom + 0.5)) - math.log(rest[0] / rest[1])))
    return values


def best_change(values: list[tuple[int, float]]) -> tuple[float, int, float, int] | None:
    """Smallest p-value over every start week, the week, the size of the change, and how many were tried."""
    best, tried = None, 0
    for split in range(MIN_WEEKS, len(values) - MIN_WEEKS + 1):
        parts = [[v for _, v in values[:split]], [v for _, v in values[split:]]]
        tried += 1
        means = [sum(part) / len(part) for part in parts]
        left = [[v - m for v in part] for part, m in zip(parts, means)]
        squares = sum(v * v for part in left for v in part)
        follow = sum(a * b for part in left for a, b in zip(part, part[1:]))
        lag = min(0.9, max(0.0, follow / squares)) if squares > 0 else 0.0
        inflate = (1 + lag) / (1 - lag)  # Weeks that follow each other count as fewer weeks.
        spread = [sum(v * v for v in part) / (len(part) - 1) / len(part) * inflate + 1e-6 for part in left]
        t = (means[1] - means[0]) / math.sqrt(sum(spread))
        df = max(1.0, sum(spread) ** 2 / sum(s * s / (len(part) - 1) for s, part in zip(spread, left)) / inflate)
        p = student_p(t, df)
        if best is None or p < best[0]:
            best = (p, values[split][0], means[1] - means[0])
    return None if best is None else (*best, tried)


def skip(name: str, context: tuple) -> bool:
    """Comparisons where an ordinary season or holiday looks the same as a problem."""
    keys = {key for key, _ in context}
    return (name == "sales" and not keys & {"store_id", "region"}) or (name == "returns" and not keys)


def tests(name: str, series: dict) -> list[tuple]:
    found = []
    for context in list(series):
        change = None if skip(name, context) else best_change(against_rest(name, context, series))
        if change:
            found.append((*change, context))
    return found


def find(folder: Path) -> dict:
    measures = Measures(folder)
    first = {name: measures.series(name, []) for name in measures.data}
    tested = {name: tests(name, series) for name, series in first.items()}
    family = MAX_ROUNDS * sum(row[3] for found in tested.values() for row in found)
    accepted = []
    for name, series in first.items():
        found, removed = tested[name], []
        for _ in range(MAX_ROUNDS):
            strong = [row for row in found if abs(row[2]) >= MIN_CHANGE and row[0] <= ALPHA / family]
            if not strong:
                break
            # The true slice explains more than a part of it, or a larger group around it.
            p, week, size, _, context = max(strong, key=lambda row: row[2] ** 2 * sum(w[1] for w in series[row[4]].values()))
            expected = level_before(series[context], week)
            lost = sum(abs(expected - top / bottom) * dollars for w, (top, bottom, dollars) in series[context].items() if w >= week and bottom > 0)
            accepted.append((p, name, dict(context), week, size, lost))
            if not context:
                break
            removed.append(dict(context))
            series = measures.series(name, removed)
            found = tests(name, series)
    return {"findings": reports(accepted, measures), "comparisons": family, "cost_usd": 0.0, "turns": 0}


def reports(accepted: list, measures: Measures) -> list[dict]:
    """One report per place: when two measures moved in the same place, the clearer one is reported."""
    kept: list[dict] = []
    cells = [{**s, **p} for s, p in cross(measures.stores.values(), measures.products.values())]
    for p, name, context, week, size, lost in sorted(accepted, key=lambda row: (row[0], row[1])):
        covered = {i for i, cell in enumerate(cells) if all(cell[k] == v for k, v in context.items())}
        if any(len(covered & other["cells"]) / len(covered | other["cells"]) >= 0.5 for other in kept):
            continue
        kept.append({"cells": covered, "finding": {
            "context": context,
            "from": (measures.first + dt.timedelta(days=7 * week)).isoformat(),
            "variables": measures.names[name],
            "relationship": "diverges" if name in ("counts", "received", "price", "online_price") else "rises" if size > 0 else "falls",
            "cause": {"table": measures.names[name][-1].split(".")[0], "entity": context},
            "impact_usd": round(lost, 2),
            "summary": f"{measures.names[name][0]} changed by {100 * (math.exp(size) - 1):.0f}% against the rest (p={p:.1e})",
        }})
    return [entry["finding"] for entry in kept]
