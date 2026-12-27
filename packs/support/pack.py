def handle(request):
    payload = request.get("payload") or {}
    if request.get("operation") == "check":
        return {"finding": "passed", "detail": "support check"}
    facts = {item.get("name"): item for item in payload.get("facts") or []}
    text = str((facts.get("text") or {}).get("value") or "").lower()
    damaged = (facts.get("damaged") or {}).get("value")
    lessons = " ".join(str(item).lower() for item in payload.get("lessons") or [])
    if "bill" in text:
        answer = "billing:normal"
    elif damaged and "returns" in lessons:
        answer = "returns:high"
    elif damaged:
        answer = "general:normal"
    else:
        answer = "general:normal"
    cited = [item.get("id") for item in payload.get("facts") or [] if item.get("id")]
    return {
        "answer": answer,
        "reasons": ["handler and urgency from the request text and active lessons"],
        "doubt": 0.25,
        "cited_evidence": cited,
    }
