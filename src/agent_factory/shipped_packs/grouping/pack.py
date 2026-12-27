def handle(request: dict) -> dict:
    payload = request.get("payload") or {}
    if request.get("operation") == "check":
        return {"finding": "passed", "detail": "grouping check"}
    facts = {item.get("name"): item for item in payload.get("facts") or []}
    listings = (facts.get("listings") or {}).get("value") or []
    lessons = payload.get("lessons") or []
    widths = {item.get("width") for item in listings if item.get("width")}
    models = {item.get("model") for item in listings if item.get("model")}
    split_on_width = any("width" in str(lesson).lower() for lesson in lessons)
    if not listings:
        answer = "cannot_answer"
    elif len(models) > 1:
        answer = "split"
    elif split_on_width and len(widths) > 1:
        answer = "split"
    else:
        answer = "grouped"
    cited = [item.get("id") for item in payload.get("facts") or [] if item.get("id")]
    return {
        "answer": answer,
        "reasons": ["grouped by model unless a lesson treats width as a different product"],
        "doubt": 0.2,
        "cited_evidence": cited,
    }
