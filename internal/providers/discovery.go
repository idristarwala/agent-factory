package providers

// offlineDiscoveryStarlark is the deterministic specialist script emitted by the
// offline provider. It reads pack slice_keys, detectors, and measure from globals.
func offlineDiscoveryStarlark() string {
	return `def abs(v):
    return v if v >= 0 else -v

def as_float(v):
    out = 0.0
    if v != None:
        t = type(v)
        if t == "int" or t == "float":
            out = float(v)
        else:
            s = str(v)
            if s != "" and s != "None":
                out = float(s)
    return out

def stamp_of(rec):
    out = ""
    for field in time_fields:
        if out == "" and field in rec and rec[field] != None and str(rec[field]) != "":
            out = str(rec[field])
    return out

def group_key(rec, keys):
    parts = []
    for field in keys:
        if field in rec:
            parts.append(str(rec[field]))
        else:
            parts.append("")
    return "|".join(parts)

def slice_of(key, keys):
    parts = key.split("|")
    out = {}
    for i, field in enumerate(keys):
        if i < len(parts) and parts[i] != "":
            out[field] = parts[i]
    return out

def apply_rule(rule, items, metric, threshold, min_run):
    rows = []
    for item in items:
        if metric != "" and metric in item:
            rows.append({"row": item, "value": as_float(item[metric])})
    if min_run <= 0:
        min_run = 3
    hit = None
    if rule == "zero_run":
        run = 0
        onset = ""
        saw = False
        for item in rows:
            if item["value"] == 0:
                if saw:
                    if run == 0:
                        onset = stamp_of(item["row"])
                    run += 1
                    if run >= min_run and hit == None:
                        hit = {"onset": onset, "support": run, "effect": float(run)}
            else:
                saw = True
                run = 0
    elif rule == "threshold_cross":
        hits = 0
        onset = ""
        for item in rows:
            if item["value"] >= threshold:
                if hits == 0:
                    onset = stamp_of(item["row"])
                hits += 1
        if hits >= min_run:
            hit = {"onset": onset, "support": hits, "effect": float(hits)}
    elif rule == "mean_shift":
        need = threshold
        if need <= 0:
            need = 1.0
        if len(rows) >= max(min_run * 2, 4):
            split = len(rows) // 2
            first = 0.0
            last = 0.0
            for item in rows[:split]:
                first += item["value"]
            for item in rows[split:]:
                last += item["value"]
            first /= float(split)
            last /= float(len(rows) - split)
            delta = last - first
            if abs(delta) >= need:
                hit = {"onset": stamp_of(rows[split]["row"]), "support": len(rows), "effect": delta}
    elif rule == "cluster_count":
        need = min_run
        if threshold > 0:
            need = int(threshold)
        if len(items) >= need:
            hit = {"onset": stamp_of(items[0]), "support": len(items), "effect": float(len(items))}
    elif rule == "residual_bias":
        if len(rows) >= max(min_run, 3):
            total = 0.0
            for item in rows:
                total += item["value"]
            mean = total / float(len(rows))
            if abs(mean) >= threshold:
                hit = {"onset": stamp_of(rows[0]["row"]), "support": len(rows), "effect": mean}
    return hit

findings = []
if detectors:
    for det in detectors:
        group_by = det.get("group_by") or slice_keys
        metric = det.get("metric") or measure
        rule = det.get("rule") or ""
        mech = det.get("mechanism") or "slice_difference"
        threshold = as_float(det.get("threshold"))
        min_run = int(as_float(det.get("min_run")))
        grouped = {}
        for rec in records:
            key = group_key(rec, group_by)
            grouped.setdefault(key, []).append(rec)
        for key, items in grouped.items():
            items = sorted(items, key=stamp_of)
            hit = apply_rule(rule, items, metric, threshold, min_run)
            if hit == None:
                continue
            findings.append({
                "mechanism": mech,
                "slice": slice_of(key, group_by),
                "onset": hit["onset"],
                "support": hit["support"],
                "effect": hit["effect"],
                "measure": metric,
            })
else:
    keys = slice_keys
    if not keys:
        keys = group_by
    if len(keys) > 6:
        keys = keys[:6]
    metric = measure
    searches = []
    if keys:
        for key in keys:
            searches.append([key])
        if len(keys) >= 2:
            for other in keys[1:]:
                searches.append([keys[0], other])
    else:
        searches.append([])
    rest_sum = 0.0
    rest_n = 0
    for rec in records:
        if metric != "" and metric in rec:
            rest_sum += as_float(rec[metric])
            rest_n += 1
    rest_mean = rest_sum / float(rest_n) if rest_n else 0.0
    for group_fields in searches:
        grouped = {}
        for rec in records:
            key = group_key(rec, group_fields) if group_fields else "all"
            grouped.setdefault(key, []).append(rec)
        for key, items in grouped.items():
            vals = []
            zeros = 0
            for rec in items:
                if metric != "" and metric in rec:
                    value = as_float(rec[metric])
                    vals.append(value)
                    if value == 0:
                        zeros += 1
            if len(vals) < 2:
                continue
            total = 0.0
            for v in vals:
                total += v
            mean = total / float(len(vals))
            effect = mean - rest_mean
            if zeros >= 8:
                effect = float(zeros)
            if abs(effect) <= 0:
                continue
            findings.append({
                "mechanism": mechanism or "slice_difference",
                "slice": slice_of(key, group_fields) if group_fields else {},
                "onset": stamp_of(items[0]),
                "support": zeros if zeros >= 8 else len(vals),
                "effect": effect,
                "measure": metric,
            })
result = findings
return result
`
}
