"""Hand-written baselines for the live-domain proof."""

from __future__ import annotations

import re
from collections import Counter
from typing import Any

from .metrics import evidence_map

SUPPORT_KEYWORDS = {
    "card_arrival": ("arrive", "arrived", "delivery", "posted", "haven't received"),
    "card_linking": ("link", "linking", "connect my card"),
    "exchange_rate": ("exchange rate", "fx", "currency"),
    "activate_my_card": ("activate", "activation"),
    "lost_or_stolen_card": ("lost", "stolen", "steal"),
    "pin_blocked": ("pin", "blocked"),
    "transfer_timing": ("how long", "timing", "when will", "transfer take"),
    "beneficiary_not_allowed": ("beneficiary", "not allowed", "cannot add"),
}

ROUTE_WORDS = {
    "ORAL": ("oral", "by mouth", "tablet", "capsule"),
    "INTRAVENOUS": ("intravenous", "infusion", " iv"),
    "TOPICAL": ("topical", "skin", "cream", "ointment"),
    "OPHTHALMIC": ("ophthalmic", "eye"),
    "SUBCUTANEOUS": ("subcutaneous",),
    "RESPIRATORY (INHALATION)": ("inhal", "respiratory"),
    "NASAL": ("nasal", "nose"),
    "TRANSDERMAL": ("transdermal", "patch", "adhesive"),
    "INTRAMUSCULAR": ("intramuscular",),
    "EPIDURAL": ("epidural",),
}

FORM_WORDS = (
    "tablet",
    "capsule",
    "injection",
    "cream",
    "ointment",
    "solution",
    "suspension",
    "patch",
    "spray",
    "drops",
    "inhaler",
    "gel",
    "lotion",
)


def majority_label(train: list[dict[str, Any]]) -> Any:
    counts = Counter(str(case.get("expected")) for case in train)
    return counts.most_common(1)[0][0] if counts else ""


def incident_baseline(case: dict[str, Any], fallback: str, train: list[dict[str, Any]] | None = None) -> str:
    category = str(evidence_map(case).get("category") or "")
    counts: dict[str, int] = {}
    for row in train or []:
        if str(evidence_map(row).get("category") or "") != category:
            continue
        label = str(row.get("expected") or "")
        counts[label] = counts.get(label, 0) + 1
    if counts:
        return max(counts, key=counts.get)
    return fallback or "3 - Moderate"


def retail_baseline(case: dict[str, Any]) -> float:
    facts = evidence_map(case)
    today = facts.get("today")
    history = facts.get("history") or []
    try:
        if today is not None:
            return float(today)
        if history:
            return float(history[-1])
    except (TypeError, ValueError):
        return 0.0
    return 0.0


def support_baseline(case: dict[str, Any], fallback: str) -> str:
    text = str(evidence_map(case).get("text") or "").lower()
    best = fallback
    best_hits = 0
    for label, words in SUPPORT_KEYWORDS.items():
        hits = sum(1 for word in words if word in text)
        if hits > best_hits:
            best = label
            best_hits = hits
    return best


def extraction_baseline(case: dict[str, Any]) -> dict[str, str]:
    text = str(evidence_map(case).get("label_text") or "")
    lowered = text.lower()
    brand = ""
    match = re.search(r"([A-Z][A-Za-z0-9®+\- ]{2,40}?)\s+(?:is|tablets|capsules|injection)", text)
    if match:
        brand = match.group(1).replace("®", "").strip()
    route = "ORAL"
    for label, words in ROUTE_WORDS.items():
        if any(word in lowered for word in words):
            route = label
            break
    return {"brand_name": brand, "route": route}


def predict_baseline(domain_id: str, case: dict[str, Any], train: list[dict[str, Any]]) -> Any:
    fallback = majority_label(train) if train else ""
    if domain_id == "incident-triage":
        return incident_baseline(case, fallback, train)
    if domain_id == "retail-demand":
        return retail_baseline(case)
    if domain_id == "support-routing":
        return support_baseline(case, fallback)
    if domain_id == "document-extraction":
        return extraction_baseline(case)
    return fallback
