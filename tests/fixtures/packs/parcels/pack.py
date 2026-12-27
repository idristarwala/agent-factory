def handle(request):
    if request.get("operation") == "check":
        return {"finding": "passed", "detail": "pack check"}
    return {"handled": True}
