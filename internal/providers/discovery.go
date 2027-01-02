package providers

// offlineDiscoveryStarlark is the deterministic specialist script emitted by the
// offline provider. It compares slices and knows nothing about the checks a pack
// ships with.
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

findings = []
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
