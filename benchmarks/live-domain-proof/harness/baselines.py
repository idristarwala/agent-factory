"""Hand-written baselines for the live-domain proof."""

from __future__ import annotations

import math
import re
from collections import Counter, defaultdict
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


INCIDENT_FIELDS = ("category", "subcategory", "symptom", "contact_type", "location")


def _majority(labels: list[str], fallback: str) -> str:
    if not labels:
        return fallback
    return Counter(labels).most_common(1)[0][0]


def incident_baseline(case: dict[str, Any], fallback: str, train: list[dict[str, Any]] | None = None) -> str:
    """Majority priority among training cases that share the most recorded fields."""
    facts = evidence_map(case)
    rows = train or []
    best_width = 0
    labels: list[str] = []
    for row in rows:
        other = evidence_map(row)
        width = sum(1 for name in INCIDENT_FIELDS if str(other.get(name) or "") == str(facts.get(name) or "") and str(facts.get(name) or ""))
        if width > best_width:
            best_width = width
            labels = [str(row.get("expected") or "")]
        elif width == best_width and width > 0:
            labels.append(str(row.get("expected") or ""))
    if labels:
        return _majority(labels, fallback or "3 - Moderate")
    return fallback or "3 - Moderate"


def retail_baseline(case: dict[str, Any]) -> float:
    """Holt linear exponential smoothing, a pure-Python ETS fallback."""
    facts = evidence_map(case)
    history = facts.get("history") or []
    series: list[float] = []
    for item in history:
        try:
            series.append(float(item))
        except (TypeError, ValueError):
            continue
    if not series:
        try:
            return float(facts.get("today") or 0.0)
        except (TypeError, ValueError):
            return 0.0
    alpha, beta = 0.4, 0.3
    level = series[0]
    trend = series[1] - series[0] if len(series) > 1 else 0.0
    for value in series[1:]:
        previous = level
        level = alpha * value + (1.0 - alpha) * (level + trend)
        trend = beta * (level - previous) + (1.0 - beta) * trend
    return max(0.0, level + trend)


def _tokens(text: str) -> list[str]:
    return re.findall(r"[a-z0-9']+", text.lower())


def _tfidf_logistic(train: list[dict[str, Any]]) -> tuple[dict[str, float], dict[str, dict[str, float]], dict[str, float], list[str]]:
    docs = []
    labels = []
    for row in train:
        docs.append(_tokens(str(evidence_map(row).get("text") or "")))
        labels.append(str(row.get("expected") or ""))
    df: dict[str, int] = defaultdict(int)
    for doc in docs:
        for token in set(doc):
            df[token] += 1
    n = max(1, len(docs))
    idf = {token: math.log((1 + n) / (1 + count)) + 1.0 for token, count in df.items()}
    classes = sorted(set(labels))
    weights = {label: defaultdict(float) for label in classes}
    bias = {label: 0.0 for label in classes}
    vectors = []
    for doc in docs:
        counts = Counter(doc)
        total = sum(counts.values()) or 1
        vectors.append({token: (count / total) * idf.get(token, 0.0) for token, count in counts.items()})
    for _ in range(40):
        for vector, label in zip(vectors, labels):
            for klass in classes:
                score = bias[klass] + sum(weights[klass][token] * value for token, value in vector.items())
                prob = 1.0 / (1.0 + math.exp(-max(-20.0, min(20.0, score))))
                target = 1.0 if klass == label else 0.0
                error = target - prob
                bias[klass] += 0.4 * error
                for token, value in vector.items():
                    weights[klass][token] += 0.4 * error * value
    return idf, {label: dict(weights[label]) for label in classes}, bias, classes


def support_baseline(case: dict[str, Any], fallback: str, train: list[dict[str, Any]] | None = None) -> str:
    text = str(evidence_map(case).get("text") or "")
    if train:
        idf, weights, bias, classes = _tfidf_logistic(train)
        tokens = _tokens(text)
        counts = Counter(tokens)
        total = sum(counts.values()) or 1
        vector = {token: (count / total) * idf.get(token, 0.0) for token, count in counts.items()}
        best = fallback
        best_score = None
        for klass in classes:
            score = bias[klass] + sum(weights[klass].get(token, 0.0) * value for token, value in vector.items())
            if best_score is None or score > best_score:
                best = klass
                best_score = score
        if best:
            return best
    lowered = text.lower()
    best = fallback
    best_hits = 0
    for label, words in SUPPORT_KEYWORDS.items():
        hits = sum(1 for word in words if word in lowered)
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
        return support_baseline(case, fallback, train)
    if domain_id == "document-extraction":
        return extraction_baseline(case)
    return fallback
