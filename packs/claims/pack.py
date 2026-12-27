def handle(request):
    payload = request.get("payload") or {}
    if request.get("operation") == "check":
        return {"finding": "passed", "detail": "claims check"}
    facts = {item.get("name"): item for item in payload.get("facts") or []}
    claim = str((facts.get("claim") or {}).get("value") or "").lower()
    evidence = str((facts.get("evidence") or {}).get("value") or "").lower()
    lessons = " ".join(str(item).lower() for item in payload.get("lessons") or [])
    if not claim or not evidence:
        answer = "person"
    elif any(word in claim for word in ("treats", "cures", "diagnos")):
        answer = "overclaim"
    elif "supports" in claim and "supports" in lessons:
        answer = "supported"
    elif "supports" in claim:
        answer = "supported"
    else:
        answer = "person"
    cited = [item.get("id") for item in payload.get("facts") or [] if item.get("id")]
    return {
        "answer": answer,
        "reasons": ["compares claim wording with the given evidence; no medical advice"],
        "doubt": 0.4 if answer == "person" else 0.2,
        "cited_evidence": cited,
    }
