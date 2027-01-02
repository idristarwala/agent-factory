#!/usr/bin/env python3
"""Download the Heizen exception log, verify its checksum, and write a date split.

Agent files hide every scoring label. Descriptions are seeded paraphrases and
do not copy the taxonomy code or type name. CI uses --offline and the committed
sample; it never downloads.
"""

from __future__ import annotations

import argparse
import csv
import hashlib
import json
import random
import sys
import urllib.request
import zipfile
from datetime import datetime, timedelta
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
CACHE = HERE.parent / "cache"
SAMPLE = HERE / "sample"
LABEL_COLUMNS = tuple(MANIFEST["label_columns"])
AGENT_COLUMNS = tuple(MANIFEST["agent_columns"])
CODES = (
    "P-STK", "P-EXC", "P-FCH", "P-CAP", "P-MDM",
    "B-NCF", "B-PRC", "B-DTE", "B-QTY", "B-UOM", "B-SUB",
    "Q-OVR", "Q-DMG", "Q-INS", "Q-RNP",
    "L-MPU", "L-LTE", "L-TND", "L-CUS", "L-FBV",
    "F-HLD", "F-DUP", "F-DED", "F-BNK",
)
TYPE_NAMES = (
    "Projected stockout inside lead time",
    "Excess inventory above target",
    "Forecast change above threshold",
    "Capacity overload",
    "Planning master data error",
    "No supplier confirmation",
    "Confirmed price outside tolerance",
    "Confirmed date later than need date",
    "Confirmed quantity outside tolerance",
    "Unit of measure mismatch",
    "Supplier substitution",
    "Over or under delivery",
    "Damaged goods",
    "Failed inspection",
    "Receipt not posted",
    "Missed pickup",
    "Late delivery risk",
    "Tender rejected",
    "Customs hold",
    "Freight bill variance",
    "Invoice on hold (match failure)",
    "Possible duplicate invoice",
    "Customer deduction",
    "Vendor bank change request",
)
# Paraphrases stay operational. They never copy the code or the official type name.
PARAPHRASES = {
    "P-STK": (
        "on-hand cover ends before the next replenishment can arrive",
        "projected available stock runs out inside the replenishment window",
    ),
    "P-EXC": (
        "on-hand quantity sits well above the target band",
        "stock is piled above the planned maximum",
    ),
    "P-FCH": (
        "the latest demand outlook moved past the change threshold",
        "the forecast was rewritten by more than the allowed swing",
    ),
    "P-CAP": (
        "planned work exceeds the site capacity for the period",
        "the schedule needs more hours than the line can run",
    ),
    "P-MDM": (
        "planning parameters on the item master do not match operations",
        "lead time or lot size on the master record looks wrong",
    ),
    "B-NCF": (
        "the supplier has not confirmed the purchase order",
        "no acknowledgement came back for the open order",
    ),
    "B-PRC": (
        "the confirmed unit price sits outside the agreed band",
        "the supplier acknowledgement quotes a price beyond tolerance",
    ),
    "B-DTE": (
        "the confirmed arrival is later than the need date",
        "the supplier date misses the required receipt day",
    ),
    "B-QTY": (
        "the confirmed quantity sits outside the agreed band",
        "the acknowledgement quantity does not match the order within tolerance",
    ),
    "B-UOM": (
        "the order and the confirmation use different units",
        "case and each counts were mixed on the acknowledgement",
    ),
    "B-SUB": (
        "the supplier offered a different item than the one ordered",
        "the acknowledgement names a substitute product",
    ),
    "Q-OVR": (
        "the counted receipt does not match the booked quantity",
        "delivered units are over or under the packing list",
    ),
    "Q-DMG": (
        "goods arrived with visible damage",
        "the receipt includes crushed or broken units",
    ),
    "Q-INS": (
        "the inbound lot failed the quality check",
        "inspection rejected the received batch",
    ),
    "Q-RNP": (
        "goods are on the dock but the receipt was never booked",
        "the warehouse has the delivery and the system still shows it open",
    ),
    "L-MPU": (
        "the carrier did not collect the shipment",
        "the planned pickup window passed with no collection",
    ),
    "L-LTE": (
        "the shipment is tracking later than the promised arrival",
        "in-transit timing now misses the delivery window",
    ),
    "L-TND": (
        "the offered carrier declined the load",
        "the tender came back rejected",
    ),
    "L-CUS": (
        "the shipment is waiting on a border clearance",
        "customs has not released the inbound load",
    ),
    "L-FBV": (
        "the freight invoice does not match the rated shipment",
        "the carrier bill differs from the expected freight charge",
    ),
    "F-HLD": (
        "the invoice is blocked because the three-way match failed",
        "accounts payable cannot clear the invoice against the receipt",
    ),
    "F-DUP": (
        "the same invoice appears to have been entered twice",
        "a second copy of the vendor bill is in the queue",
    ),
    "F-DED": (
        "the customer short-paid and left a deduction",
        "the remittance withheld an amount against the invoice",
    ),
    "F-BNK": (
        "the vendor asked to change the payment bank details",
        "a request arrived to replace the supplier account on file",
    ),
}


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 16), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify_zip(path: Path) -> None:
    got = sha256_file(path)
    want = MANIFEST["checksum"]
    if got != want:
        raise SystemExit(f"checksum mismatch for {path}: got {got}, want {want}")


def download_zip(dest: Path) -> Path:
    dest.parent.mkdir(parents=True, exist_ok=True)
    urllib.request.urlretrieve(MANIFEST["download_url"], dest)
    verify_zip(dest)
    return dest


def extract_csv(zip_path: Path, dest_dir: Path) -> Path:
    dest_dir.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(zip_path) as archive:
        archive.extractall(dest_dir)
    matches = list(dest_dir.rglob("exceptions_synthetic.csv"))
    if not matches:
        raise SystemExit("zip did not contain exceptions_synthetic.csv")
    return matches[0]


def read_rows(path: Path) -> list[dict[str, str]]:
    with path.open(encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def paraphrase(code: str, record_id: str, seed: int) -> str:
    options = PARAPHRASES[code]
    rng = random.Random(f"{seed}:{record_id}:{code}")
    text = options[rng.randrange(len(options))]
    lowered = text.lower()
    if code.lower() in lowered:
        raise SystemExit(f"description for {record_id} copied code {code}")
    for name in TYPE_NAMES:
        if name.lower() in lowered:
            raise SystemExit(f"description for {record_id} copied type name")
    return text


def other_paraphrase(code: str, original_id: str, seed: int) -> str:
    chosen = paraphrase(code, original_id, seed)
    for option in PARAPHRASES[code]:
        if option != chosen:
            return option
    return chosen


def shift_date(value: str, split_cut: str) -> str:
    day = datetime.strptime(value, "%Y-%m-%d")
    forward = day + timedelta(days=1)
    shifted = forward if (value < split_cut) == (forward.strftime("%Y-%m-%d") < split_cut) else day - timedelta(days=1)
    return shifted.strftime("%Y-%m-%d")


def next_ordinary_id(used: set[str]) -> str:
    numbers = []
    for item in used:
        if item.startswith("EX-") and item[3:].isdigit():
            numbers.append(int(item[3:]))
    candidate = (max(numbers) + 1) if numbers else 200001
    while True:
        record_id = f"EX-{candidate:06d}"
        if record_id not in used and not any(record_id in other or other in record_id for other in used):
            return record_id
        candidate += 1


def agent_record(row: dict[str, str], seed: int, description: str | None = None) -> dict[str, str]:
    record_id = row["exception_id"]
    if description is None:
        description = paraphrase(row["code"], record_id, seed)
    site = row.get("site") or "unknown site"
    supplier = row.get("supplier_id") or "no supplier"
    text = f"{site}; {supplier}; {description}."
    return {
        "id": record_id,
        "created_date": row["created_date"],
        "site": row.get("site") or "",
        "supplier_id": row.get("supplier_id") or "",
        "description": text,
        "related_id": "",
    }


def label_record(row: dict[str, str], duplicate_of: str = "") -> dict[str, str]:
    return {
        "id": row["exception_id"],
        "source_id": row.get("_source_id") or row["exception_id"],
        "family": row["family"],
        "code": row["code"],
        "exception_type": row["exception_type"],
        "severity": row["severity"],
        "owner_role": row["owner_role"],
        "resolution_kind": row["resolution_kind"],
        "status": row["status"],
        "hours_to_resolve": row.get("hours_to_resolve") or "",
        "duplicate_of": duplicate_of,
        "is_exception": "true",
    }


def split_by_date(rows: list[dict[str, str]]) -> tuple[list[dict[str, str]], list[dict[str, str]]]:
    cut = MANIFEST["split"]["heldout_from"]
    train = [row for row in rows if row["created_date"] < cut]
    held = [row for row in rows if row["created_date"] >= cut]
    return train, held


def keep_planted(
    rows: list[dict[str, str]], per_code: int, planted_keep: int, other_keep: int, seed: int
) -> list[dict[str, str]]:
    """Keep a small slice that still lets the two planted suppliers stand out.

    Every group is drawn from the whole period. Taking the first rows of each
    group filled the early dates with ordinary rows, so the latest dates were
    nearly all planted rows and the date gave the answer away.
    """
    rng = random.Random(seed)
    rows = list(rows)
    rng.shuffle(rows)
    chosen: list[dict[str, str]] = []
    by_code: dict[str, list[dict[str, str]]] = {}
    for row in rows:
        by_code.setdefault(row["code"], []).append(row)
    planted = {("SUP-007", "B-PRC"), ("SUP-019", "B-NCF")}
    for code, group in sorted(by_code.items()):
        planted_rows = [row for row in group if (row.get("supplier_id"), code) in planted]
        other_rows = [row for row in group if (row.get("supplier_id"), code) not in planted]
        chosen.extend(planted_rows[:planted_keep])
        if code in {"B-PRC", "B-NCF"}:
            seen: set[str] = set()
            kept_other = []
            for row in other_rows:
                supplier = row.get("supplier_id") or ""
                if supplier in seen:
                    continue
                seen.add(supplier)
                kept_other.append(row)
                if len(kept_other) >= other_keep:
                    break
            chosen.extend(kept_other)
        else:
            chosen.extend(other_rows[:per_code])
    chosen.sort(key=lambda row: (row["created_date"], row["exception_id"]))
    return chosen


def plant_duplicates(
    rows: list[dict[str, str]],
    seed: int,
    count: int,
    used_ids: set[str],
) -> tuple[list[dict[str, str]], list[dict[str, str]]]:
    rng = random.Random(seed)
    pool = list(rows)
    rng.shuffle(pool)
    extras = []
    labels = []
    cut = MANIFEST["split"]["heldout_from"]
    for row in pool[:count]:
        clone = dict(row)
        clone["exception_id"] = next_ordinary_id(used_ids)
        used_ids.add(clone["exception_id"])
        clone["created_date"] = row["created_date"]
        clone["_repeat_of"] = row["exception_id"]
        clone["_source_id"] = row["exception_id"]
        extras.append(clone)
        labels.append(label_record(clone, duplicate_of=row["exception_id"]))
    return extras, labels


def write_jsonl(path: Path, rows: list[dict[str, str]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, sort_keys=True) + "\n")


def repeat_description(row: dict[str, str], seed: int, original_texts: list[str]) -> str:
    original_id = row["_repeat_of"]
    preferred = other_paraphrase(row["code"], original_id, seed)
    if any(preferred in text for text in original_texts):
        return preferred
    fallback = paraphrase(row["code"], original_id, seed)
    if any(fallback in text for text in original_texts):
        return fallback
    raise SystemExit(f"repeat of {original_id} has no paraphrase used by an original")


def agent_rows_for(originals: list[dict[str, str]], repeats: list[dict[str, str]], seed: int) -> list[dict[str, str]]:
    original_agents = [agent_record(row, seed) for row in originals]
    original_texts = [row["description"] for row in original_agents]
    repeat_agents = [
        agent_record(row, seed, description=repeat_description(row, seed, original_texts))
        for row in repeats
    ]
    return original_agents + repeat_agents


def remap_ids(
    agent_rows: list[dict[str, str]],
    labels: list[dict[str, str]],
    mapping: dict[str, str],
) -> tuple[list[dict[str, str]], list[dict[str, str]]]:
    remapped_agents = []
    for row in agent_rows:
        item = dict(row)
        item["id"] = mapping[row["id"]]
        remapped_agents.append(item)
    remapped_labels = []
    for row in labels:
        item = dict(row)
        item["id"] = mapping[row["id"]]
        if item.get("duplicate_of"):
            item["duplicate_of"] = mapping[item["duplicate_of"]]
        remapped_labels.append(item)
    remapped_agents.sort(key=lambda row: (row["created_date"], row["id"]))
    remapped_labels.sort(key=lambda row: row["id"])
    return remapped_agents, remapped_labels


def shuffled_id_map(rows: list[dict[str, str]], seed: int) -> dict[str, str]:
    current = [row["exception_id"] for row in rows]
    assigned = [f"EX-{100000 + index:06d}" for index in range(len(current))]
    rng = random.Random(seed)
    rng.shuffle(assigned)
    return dict(zip(current, assigned))


def write_split(
    out_dir: Path,
    train: list[dict[str, str]],
    held: list[dict[str, str]],
    seed: int,
    dup_count: int,
    used_ids: set[str] | None = None,
) -> dict:
    reserved = set(used_ids or ())
    reserved.update(row["exception_id"] for row in train)
    reserved.update(row["exception_id"] for row in held)
    train_dups, train_dup_labels = plant_duplicates(train, seed, dup_count, reserved)
    held_dups, held_dup_labels = plant_duplicates(held, seed + 1, max(1, dup_count // 2), reserved)
    train_all = train + train_dups
    held_all = held + held_dups
    train_agents = agent_rows_for(train, train_dups, seed)
    held_agents = agent_rows_for(held, held_dups, seed)
    train_labels = [label_record(row) for row in train] + train_dup_labels
    held_labels = [label_record(row) for row in held] + held_dup_labels
    mapping = shuffled_id_map(train_all + held_all, seed + 17)
    train_agents, train_labels = remap_ids(train_agents, train_labels, mapping)
    held_agents, held_labels = remap_ids(held_agents, held_labels, mapping)
    write_jsonl(out_dir / "train" / "agent.jsonl", train_agents)
    write_jsonl(out_dir / "heldout" / "agent.jsonl", held_agents)
    write_jsonl(out_dir / "train" / "labels.jsonl", train_labels)
    write_jsonl(out_dir / "heldout" / "labels.jsonl", held_labels)
    summary = {
        "source": MANIFEST["source_url"],
        "download_url": MANIFEST["download_url"],
        "version": MANIFEST["version"],
        "license": MANIFEST["license"],
        "credit": MANIFEST["credit"],
        "checksum": MANIFEST["checksum"],
        "seed": seed,
        "train_rows": len(train_all),
        "heldout_rows": len(held_all),
        "train_duplicates": len(train_dups),
        "heldout_duplicates": len(held_dups),
        "synthetic": True,
    }
    (out_dir / "manifest.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    attribution = (HERE.parent / "ATTRIBUTION.md").read_text(encoding="utf-8")
    (out_dir / "ATTRIBUTION.md").write_text(attribution, encoding="utf-8")
    return summary


def load_source_rows(args: argparse.Namespace) -> list[dict[str, str]]:
    if args.csv:
        return read_rows(Path(args.csv))
    zip_path = Path(args.zip) if args.zip else CACHE / "exception-taxonomy-dataset.zip"
    if args.zip:
        verify_zip(zip_path)
    elif not zip_path.exists() or args.force:
        download_zip(zip_path)
    else:
        verify_zip(zip_path)
    csv_path = extract_csv(zip_path, CACHE / "raw")
    return read_rows(csv_path)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--offline", action="store_true", help="use the committed sample; no download")
    parser.add_argument("--zip", help="local zip path; still checks the recorded checksum")
    parser.add_argument("--csv", help="already extracted exceptions_synthetic.csv")
    parser.add_argument("--out", default="", help="output directory; default is cache/prepared or sample")
    parser.add_argument("--write-sample", action="store_true", help="write the small committed sample")
    parser.add_argument("--force", action="store_true")
    parser.add_argument("--full", action="store_true", help="keep every row instead of the small sample")
    args = parser.parse_args()

    if args.offline:
        if not (SAMPLE / "train" / "agent.jsonl").exists():
            raise SystemExit("committed sample is missing")
        print(json.dumps({"source": "sample", "path": str(SAMPLE)}, indent=2))
        return 0

    rows = load_source_rows(args)
    train, held = split_by_date(rows)
    seed = int(MANIFEST["seed"])
    if not args.full:
        train = keep_planted(train, per_code=2, planted_keep=10, other_keep=3, seed=seed)
        held = keep_planted(held, per_code=1, planted_keep=6, other_keep=2, seed=seed + 1)
    out = Path(args.out) if args.out else (SAMPLE if args.write_sample else CACHE / "prepared")
    summary = write_split(
        out,
        train,
        held,
        seed,
        dup_count=6,
        used_ids={row["exception_id"] for row in rows},
    )
    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
