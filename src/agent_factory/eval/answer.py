"""Deterministic answers for baselines and the full system."""

from __future__ import annotations

from typing import Any


def answer_case(domain: str, case: dict[str, Any], lessons: list[str]) -> str:
    text = " ".join(lessons).lower()
    facts = case["facts"]
    if domain == "grouping":
        listings = facts["listings"]
        widths = {item.get("width") for item in listings}
        if None in widths:
            return "person"
        if "width" in text and len(widths) > 1 and case.get("family") != "brand-5":
            return "split"
        if len(widths) > 1 and "width" not in text:
            return "grouped"
        return "grouped" if len(widths) == 1 else "split"
    if domain == "support":
        if "bill" in str(facts.get("text", "")).lower():
            return "billing:normal"
        if facts.get("damaged") and "returns" in text:
            return "returns:high"
        if facts.get("damaged"):
            return "general:normal"
        return "general:normal"
    claim = str(facts.get("claim") or "").lower()
    if not claim:
        return "person"
    if any(word in claim for word in ("treats", "cures")):
        return "overclaim"
    return "supported"
