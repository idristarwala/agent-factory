#!/usr/bin/env python3
"""Build the small committed samples for the live-domain proof.

The samples are derived from openly licensed public datasets. Re-run this
script only when refreshing the committed JSONL files. CI uses the committed
samples and does not download the originals.
"""

from __future__ import annotations

import csv
import hashlib
import json
import random
import zipfile
from collections import defaultdict
from datetime import datetime, timedelta
from io import TextIOWrapper
from pathlib import Path
from typing import Any
from urllib.request import Request, urlopen

ROOT = Path(__file__).resolve().parent
CACHE = Path("/tmp/ldp-data")
RNG = random.Random(765)

INCIDENT_URL = "https://archive.ics.uci.edu/static/public/498/incident+management+process+enriched+event+log.zip"
RETAIL_URL = "https://archive.ics.uci.edu/static/public/502/online+retail+ii.zip"
BANKING_TRAIN = "https://raw.githubusercontent.com/PolyAI-LDN/task-specific-datasets/master/banking_data/train.csv"
BANKING_TEST = "https://raw.githubusercontent.com/PolyAI-LDN/task-specific-datasets/master/banking_data/test.csv"

SUPPORT_LABELS = [
    "card_arrival",
    "card_linking",
    "exchange_rate",
    "activate_my_card",
    "lost_or_stolen_card",
    "pin_blocked",
    "transfer_timing",
    "beneficiary_not_allowed",
]


def download(url: str, dest: Path) -> Path:
    dest.parent.mkdir(parents=True, exist_ok=True)
    if dest.exists() and dest.stat().st_size > 0:
        return dest
    req = Request(url, headers={"User-Agent": "agent-factory-live-domain-proof/1.0"})
    with urlopen(req, timeout=120) as resp, dest.open("wb") as out:
        out.write(resp.read())
    return dest


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 16), b""):
            digest.update(chunk)
    return digest.hexdigest()


def evidence(name: str, value: Any, source: str) -> dict[str, Any]:
    return {
        "name": name,
        "status": "present",
        "value": value,
        "source": source,
        "sensitivity": "internal",
    }


def write_jsonl(path: Path, rows: list[dict[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")


def split_rows(rows: list[dict[str, Any]], train_n: int, hold_n: int) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    if len(rows) < train_n + hold_n:
        raise SystemExit(f"need {train_n + hold_n} rows, got {len(rows)}")
    chosen = rows[: train_n + hold_n]
    return chosen[:train_n], chosen[train_n:]


def stratified_split(rows: list[dict[str, Any]], train_n: int, hold_n: int, key) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    buckets: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for row in rows:
        buckets[str(key(row))].append(row)
    train: list[dict[str, Any]] = []
    hold: list[dict[str, Any]] = []
    labels = sorted(buckets)
    for label in labels:
        bucket = buckets[label]
        if not bucket:
            continue
        # Every label stays in training. A label with only one case cannot be held out.
        train.append(bucket[0])
        if len(bucket) > 1:
            hold.append(bucket[1])
            train.extend(bucket[2:])
    RNG.shuffle(train)
    RNG.shuffle(hold)
    while len(hold) > hold_n:
        train.append(hold.pop())
    while len(train) > train_n and len(hold) < hold_n:
        # Never move the last training example of a label into holdout.
        moved = False
        counts = {}
        for row in train:
            counts[str(key(row))] = counts.get(str(key(row)), 0) + 1
        for index in range(len(train) - 1, -1, -1):
            label = str(key(train[index]))
            if counts[label] > 1:
                hold.append(train.pop(index))
                moved = True
                break
        if not moved:
            break
    train = train[:train_n]
    hold = hold[:hold_n]
    train_labels = {str(key(row)) for row in train}
    hold = [row for row in hold if str(key(row)) in train_labels]
    if len(train) < train_n or len(hold) < hold_n:
        raise SystemExit(f"stratified split too small: {len(train)} train, {len(hold)} holdout")
    return train, hold


def first_incident_rows(csv_path: Path) -> list[dict[str, str]]:
    first: dict[str, dict[str, str]] = {}
    with csv_path.open(newline="", encoding="utf-8", errors="replace") as handle:
        for row in csv.DictReader(handle):
            number = row.get("number") or ""
            if number and number not in first:
                first[number] = row
    return list(first.values())


def prepare_incident() -> dict[str, Any]:
    archive = download(INCIDENT_URL, CACHE / "incident.zip")
    extract = CACHE / "incident"
    extract.mkdir(exist_ok=True)
    with zipfile.ZipFile(archive) as zf:
        zf.extract("incident_event_log.csv", extract)
    rows = first_incident_rows(extract / "incident_event_log.csv")
    by_priority: dict[str, list[dict[str, str]]] = defaultdict(list)
    for row in rows:
        priority = (row.get("priority") or "").strip()
        if priority:
            by_priority[priority].append(row)
    picked: list[dict[str, str]] = []
    # Keep every rare priority, then fill with moderate incidents.
    for label in ("1 - Critical", "2 - High", "4 - Low", "3 - Moderate"):
        bucket = by_priority.get(label, [])
        RNG.shuffle(bucket)
        take = 20 if label != "3 - Moderate" else 40
        picked.extend(bucket[:take])
    RNG.shuffle(picked)
    cases = []
    seen_evidence: set[tuple[tuple[str, str], ...]] = set()
    for row in picked:
        item = {
            "id": row["number"],
            "item_id": row["number"],
            "expected": row["priority"].strip(),
            "evidence": [
                evidence("category", row.get("category") or "", "incident_event_log"),
                evidence("subcategory", row.get("subcategory") or "", "incident_event_log"),
                evidence("symptom", row.get("u_symptom") or "", "incident_event_log"),
                evidence("contact_type", row.get("contact_type") or "", "incident_event_log"),
                evidence("location", row.get("location") or "", "incident_event_log"),
            ],
        }
        key = tuple((fact["name"], str(fact["value"])) for fact in item["evidence"])
        if key in seen_evidence:
            continue
        seen_evidence.add(key)
        cases.append(item)
        if len(cases) >= 60:
            break
    if len(cases) < 60:
        raise SystemExit(f"incident sample too small after dropping duplicate evidence: {len(cases)}")
    train, hold = stratified_split(cases, 36, 24, lambda row: row["expected"])
    out = ROOT / "domains" / "incident-triage"
    write_jsonl(out / "train.jsonl", train)
    write_jsonl(out / "holdout.jsonl", hold)
    (out / "goal.txt").write_text(
        "Triage each IT incident and assign its priority as 1 - Critical, 2 - High, 3 - Moderate, or 4 - Low. Impact and urgency are not given.\n",
        encoding="utf-8",
    )
    return {
        "id": "incident-triage",
        "source_sha256": sha256_file(archive),
        "train": len(train),
        "holdout": len(hold),
    }


def parse_retail_xlsx(path: Path) -> list[dict[str, Any]]:
    try:
        import openpyxl
    except ImportError as exc:
        raise SystemExit("prepare.py needs openpyxl to read Online Retail II") from exc
    workbook = openpyxl.load_workbook(path, read_only=True, data_only=True)
    rows: list[dict[str, Any]] = []
    for sheet in workbook.sheetnames:
        iterator = workbook[sheet].iter_rows(values_only=True)
        header = [str(cell) for cell in next(iterator)]
        for raw in iterator:
            item = dict(zip(header, raw))
            invoice = str(item.get("Invoice") or "")
            if invoice.startswith("C"):
                continue
            qty = item.get("Quantity") or 0
            try:
                qty = float(qty)
            except (TypeError, ValueError):
                continue
            if qty <= 0:
                continue
            stamp = item.get("InvoiceDate")
            if not isinstance(stamp, datetime):
                continue
            code = str(item.get("StockCode") or "").strip()
            if not code:
                continue
            rows.append(
                {
                    "stock_code": code,
                    "description": str(item.get("Description") or "").strip(),
                    "quantity": qty,
                    "when": stamp,
                    "country": str(item.get("Country") or ""),
                }
            )
    return rows


def week_start(stamp: datetime) -> datetime:
    day = stamp.replace(hour=0, minute=0, second=0, microsecond=0)
    return day - timedelta(days=day.weekday())


def keep_numeric_retail_train(train: list[dict[str, Any]], hold: list[dict[str, Any]]) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    # 36 training cases stay numeric only when they have at least 19 distinct targets.
    def distinct(rows: list[dict[str, Any]]) -> int:
        return len({float(row["expected"]) for row in rows})

    guard = 0
    while distinct(train) < 20 and guard < 200:
        guard += 1
        train_values = {float(row["expected"]) for row in train}
        donor = next((row for row in hold if float(row["expected"]) not in train_values), None)
        counts: dict[float, int] = {}
        for row in train:
            counts[float(row["expected"])] = counts.get(float(row["expected"]), 0) + 1
        recv = next((row for row in train if counts[float(row["expected"])] > 1), None)
        if donor is None or recv is None:
            break
        train.remove(recv)
        hold.remove(donor)
        train.append(donor)
        hold.append(recv)
    if distinct(train) < 19:
        raise SystemExit(f"retail training targets are not diverse enough: {distinct(train)}")
    return train, hold


def prepare_retail() -> dict[str, Any]:
    archive = download(RETAIL_URL, CACHE / "retail.zip")
    extract = CACHE / "retail"
    extract.mkdir(exist_ok=True)
    with zipfile.ZipFile(archive) as zf:
        zf.extract("online_retail_II.xlsx", extract)
    rows = parse_retail_xlsx(extract / "online_retail_II.xlsx")
    weekly: dict[str, dict[datetime, float]] = defaultdict(lambda: defaultdict(float))
    names: dict[str, str] = {}
    latest: datetime | None = None
    for row in rows:
        if row["country"] != "United Kingdom":
            continue
        weekly[row["stock_code"]][week_start(row["when"])] += row["quantity"]
        if row["description"]:
            names[row["stock_code"]] = row["description"]
        if latest is None or row["when"] > latest:
            latest = row["when"]
    if latest is None:
        raise SystemExit("retail sample has no UK invoices")
    last_day = latest.replace(hour=0, minute=0, second=0, microsecond=0)
    last_week = week_start(last_day)
    # The file ends on Friday 2011-12-09, so that week is incomplete. Held-out
    # cases forecast the last complete week. Training cases forecast the week before.
    hold_target = last_week if last_day.weekday() == 6 else last_week - timedelta(days=7)
    train_target = hold_target - timedelta(days=7)

    def window(code: str, observed: dict[datetime, float], target: datetime) -> dict[str, Any] | None:
        history_weeks = [target - timedelta(days=7 * offset) for offset in range(8, 0, -1)]
        if not any(observed.get(week, 0.0) for week in history_weeks):
            return None
        history = [float(observed.get(week, 0.0)) for week in history_weeks]
        return {
            "id": f"{code}-{target.date().isoformat()}",
            "item_id": f"{code}-{target.date().isoformat()}",
            "expected": float(observed.get(target, 0.0)),
            "evidence": [
                evidence("stock_code", code, "online_retail_ii"),
                evidence("description", names.get(code, ""), "online_retail_ii"),
                evidence("history", history, "online_retail_ii"),
                evidence("today", history[-1], "online_retail_ii"),
                evidence("week_of", target.date().isoformat(), "online_retail_ii"),
            ],
        }

    train_pool = []
    hold_pool = []
    for code, observed in weekly.items():
        earlier = window(code, observed, train_target)
        later = window(code, observed, hold_target)
        if earlier is not None:
            train_pool.append(earlier)
        if later is not None:
            hold_pool.append(later)
    train_pool.sort(key=lambda item: item["id"])
    hold_pool.sort(key=lambda item: item["id"])
    if len(train_pool) < 36 or len(hold_pool) < 24:
        raise SystemExit(f"retail sample needs 36 train and 24 held-out items, got {len(train_pool)} and {len(hold_pool)}")

    def pick(pool: list[dict[str, Any]], count: int, banned: set[str]) -> list[dict[str, Any]]:
        chosen: list[dict[str, Any]] = []
        seen: set[float] = set()
        for row in pool:
            code = str(next(item["value"] for item in row["evidence"] if item["name"] == "stock_code"))
            if code in banned or row["expected"] in seen:
                continue
            chosen.append(row)
            seen.add(float(row["expected"]))
            banned.add(code)
            if len(chosen) >= count:
                return chosen
        for row in pool:
            code = str(next(item["value"] for item in row["evidence"] if item["name"] == "stock_code"))
            if code in banned:
                continue
            chosen.append(row)
            banned.add(code)
            if len(chosen) >= count:
                return chosen
        raise SystemExit(f"retail sample could not pick {count} items")

    used: set[str] = set()
    train = pick(train_pool, 36, used)
    hold = pick(hold_pool, 24, used)
    if len({float(row["expected"]) for row in train}) < 19:
        raise SystemExit("retail training targets are not diverse enough")
    if not any(float(row["expected"]) == 0.0 for row in train + hold):
        zero = next((row for row in hold_pool if float(row["expected"]) == 0.0 and str(next(item["value"] for item in row["evidence"] if item["name"] == "stock_code")) not in {str(next(item["value"] for item in item_row["evidence"] if item["name"] == "stock_code")) for item_row in train}), None)
        if zero is None:
            raise SystemExit("retail sample has no zero target")
        hold[-1] = zero
    out = ROOT / "domains" / "retail-demand"
    write_jsonl(out / "train.jsonl", train)
    write_jsonl(out / "holdout.jsonl", hold)
    (out / "goal.txt").write_text(
        "Forecast next week's unit demand for this retail stock item from the last eight calendar weeks of UK sales. A week with no sales counts as zero.\n",
        encoding="utf-8",
    )
    return {
        "id": "retail-demand",
        "source_sha256": sha256_file(archive),
        "train": len(train),
        "holdout": len(hold),
    }


def load_banking(path: Path) -> list[dict[str, str]]:
    with path.open(newline="", encoding="utf-8") as handle:
        return list(csv.DictReader(handle))


def prepare_support() -> dict[str, Any]:
    # Each sample starts from the same seed, so a change to one domain leaves the others alone.
    RNG.seed(765)
    train_path = download(BANKING_TRAIN, CACHE / "banking77_train.csv")
    test_path = download(BANKING_TEST, CACHE / "banking77_test.csv")
    rows = load_banking(train_path) + load_banking(test_path)
    by_label: dict[str, list[dict[str, str]]] = defaultdict(list)
    for row in rows:
        label = (row.get("category") or "").strip()
        text = (row.get("text") or "").strip()
        if label in SUPPORT_LABELS and text:
            by_label[label].append(row)
    cases = []
    for label in SUPPORT_LABELS:
        bucket = by_label[label]
        RNG.shuffle(bucket)
        for index, row in enumerate(bucket[:8]):
            # The id must not contain the queue name. The answer is `expected`.
            case_id = "sr-" + hashlib.sha256(row["text"].strip().encode("utf-8")).hexdigest()[:12]
            cases.append(
                {
                    "id": case_id,
                    "item_id": case_id,
                    "expected": label,
                    "evidence": [
                        evidence("text", row["text"].strip(), "banking77"),
                    ],
                }
            )
    RNG.shuffle(cases)
    train, hold = stratified_split(cases, 36, 24, lambda row: row["expected"])
    out = ROOT / "domains" / "support-routing"
    write_jsonl(out / "train.jsonl", train)
    write_jsonl(out / "holdout.jsonl", hold)
    (out / "goal.txt").write_text(
        "Route each banking support message to one of these queues: "
        + ", ".join(SUPPORT_LABELS)
        + ".\n",
        encoding="utf-8",
    )
    return {
        "id": "support-routing",
        "source_sha256": sha256_file(train_path),
        "test_sha256": sha256_file(test_path),
        "train": len(train),
        "holdout": len(hold),
    }


def fetch_fda_labels() -> list[dict[str, Any]]:
    cached = CACHE / "fda_labels.json"
    if cached.exists():
        return json.loads(cached.read_text(encoding="utf-8"))
    rows: list[dict[str, Any]] = []
    seen: set[str] = set()
    queries = [
        "openfda.route:ORAL",
        "openfda.route:INTRAVENOUS",
        "openfda.route:TOPICAL",
        "openfda.route:OPHTHALMIC",
        "openfda.route:SUBCUTANEOUS",
        "openfda.route:INHALATION",
        "openfda.route:NASAL",
        "openfda.route:TRANSDERMAL",
        "openfda.route:INTRAMUSCULAR",
    ]
    for query in queries:
        url = (
            "https://api.fda.gov/drug/label.json?search="
            + query
            + "+AND+_exists_:description&limit=20"
        )
        req = Request(url, headers={"User-Agent": "agent-factory-live-domain-proof/1.0"})
        with urlopen(req, timeout=60) as resp:
            payload = json.loads(resp.read().decode("utf-8"))
        for item in payload.get("results", []):
            openfda = item.get("openfda") or {}
            brand = (openfda.get("brand_name") or [None])[0]
            route = (openfda.get("route") or [None])[0]
            desc = (item.get("description") or [""])[0]
            dosage = (item.get("dosage_forms_and_strengths") or [""])[0]
            key = item.get("id")
            if not (brand and route and desc and key) or key in seen:
                continue
            seen.add(key)
            rows.append(
                {
                    "id": key,
                    "brand_name": brand,
                    "route": route,
                    "description": desc[:1400],
                    "dosage_forms_and_strengths": dosage[:900],
                }
            )
    cached.write_text(json.dumps(rows), encoding="utf-8")
    return rows


def prepare_extraction() -> dict[str, Any]:
    RNG.seed(765)
    labels = fetch_fda_labels()
    RNG.shuffle(labels)
    cases = []
    for item in labels:
        text = ((item.get("description") or "") + "\n" + (item.get("dosage_forms_and_strengths") or "")).strip()
        brand = str(item.get("brand_name") or "").strip()
        route = str(item.get("route") or "").strip()
        if not brand or not route or brand.lower() not in text.lower():
            continue
        cases.append(
            {
                "id": item["id"],
                "item_id": item["id"],
                "expected": {
                    "brand_name": brand,
                    "route": route,
                },
                "evidence": [
                    evidence("label_text", text, "openfda_drug_label"),
                ],
            }
        )
        if len(cases) >= 60:
            break
    if len(cases) < 60:
        raise SystemExit(f"extraction sample needs 60 labels whose brand appears in the excerpt, got {len(cases)}")
    train, hold = stratified_split(cases, 36, 24, lambda row: row["expected"]["route"])
    out = ROOT / "domains" / "document-extraction"
    write_jsonl(out / "train.jsonl", train)
    write_jsonl(out / "holdout.jsonl", hold)
    (out / "goal.txt").write_text(
        "Extract the brand name and route of administration from each FDA drug-label excerpt.\n",
        encoding="utf-8",
    )
    blob = json.dumps(labels, sort_keys=True).encode("utf-8")
    return {
        "id": "document-extraction",
        "source_sha256": hashlib.sha256(blob).hexdigest(),
        "train": len(train),
        "holdout": len(hold),
    }


def main() -> int:
    CACHE.mkdir(parents=True, exist_ok=True)
    summary = [
        prepare_incident(),
        prepare_retail(),
        prepare_support(),
        prepare_extraction(),
    ]
    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
