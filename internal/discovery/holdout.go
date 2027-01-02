package discovery

import (
	"hash/fnv"
	"sort"
	"strings"
	"time"
)

const (
	holdoutShare           = 0.3
	HoldoutKindChronologic = "chronological"
	HoldoutKindEntity      = "entity"
	HoldoutKindStratified  = "entity_stratified"
)

// HoldoutSplit is one honest discovery/holdout partition. Kind is chronological
// when later time windows are held out, or entity when whole groups are held out.
type HoldoutSplit struct {
	Kind         string
	TimeField    string
	EntityKey    string
	Discovery    []Record
	Holdout      []Record
	DiscoveryIDs []string
	HoldoutIDs   []string
}

// SplitInvestigationHoldout holds out later time windows when the records carry
// timestamps, and otherwise holds out whole entities. It never interleaves
// neighbouring rows of the same series.
func SplitInvestigationHoldout(records []Record) HoldoutSplit {
	return SplitInvestigationHoldoutFor(records, nil)
}

// SplitInvestigationHoldoutFor prefers the domain's time fields, then any
// detected time column. Without time, rows are held out inside each entity so a
// finding about that entity can still be checked. Whole-entity holdout stays
// available through SplitEntityHoldout.
func SplitInvestigationHoldoutFor(records []Record, timeFields []string) HoldoutSplit {
	for _, field := range timeFields {
		if split, ok := splitChronological(records, field); ok {
			return split
		}
	}
	if split, ok := splitChronological(records, ""); ok {
		return split
	}
	if split, ok := splitEntityStratified(records, ""); ok {
		return split
	}
	return splitByRecordID(records)
}

// SplitChronologicalHoldout holds out the latest time window. Equal timestamps
// stay on the same side. ok is false when the records have no usable time column.
func SplitChronologicalHoldout(records []Record, timeField string) (HoldoutSplit, bool) {
	return splitChronological(records, timeField)
}

// SplitEntityHoldout holds out whole values of entityKey. ok is false when that
// key does not name at least two groups.
func SplitEntityHoldout(records []Record, entityKey string) (HoldoutSplit, bool) {
	return splitEntityGrouped(records, entityKey)
}

func splitChronological(records []Record, timeField string) (HoldoutSplit, bool) {
	if timeField == "" {
		timeField = detectTimeField(records)
	}
	if timeField == "" {
		return HoldoutSplit{}, false
	}
	type stamped struct {
		rec Record
		at  time.Time
		ok  bool
	}
	rows := make([]stamped, 0, len(records))
	unique := map[int64]time.Time{}
	timed := 0
	for _, rec := range records {
		at, ok := recordTime(rec, timeField)
		rows = append(rows, stamped{rec: rec, at: at, ok: ok})
		if ok {
			unique[at.UnixNano()] = at
			timed++
		}
	}
	if timed < 2 || len(unique) < 2 {
		return HoldoutSplit{}, false
	}
	stamps := make([]time.Time, 0, len(unique))
	for _, at := range unique {
		stamps = append(stamps, at)
	}
	sort.Slice(stamps, func(i, j int) bool { return stamps[i].Before(stamps[j]) })
	cut := int(float64(len(stamps)) * (1 - holdoutShare))
	if cut < 1 {
		cut = 1
	}
	if cut >= len(stamps) {
		cut = len(stamps) - 1
	}
	cutoff := stamps[cut]
	out := HoldoutSplit{Kind: HoldoutKindChronologic, TimeField: timeField}
	for _, row := range rows {
		if row.ok && !row.at.Before(cutoff) {
			out.Holdout = append(out.Holdout, row.rec)
			out.HoldoutIDs = append(out.HoldoutIDs, row.rec.ID)
			continue
		}
		out.Discovery = append(out.Discovery, row.rec)
		out.DiscoveryIDs = append(out.DiscoveryIDs, row.rec.ID)
	}
	if len(out.Discovery) == 0 || len(out.Holdout) == 0 {
		return HoldoutSplit{}, false
	}
	return out, true
}

func splitEntityGrouped(records []Record, entityKey string) (HoldoutSplit, bool) {
	if entityKey == "" {
		entityKey = detectEntityKey(records)
	}
	if entityKey == "" {
		return HoldoutSplit{}, false
	}
	groups := map[string][]Record{}
	var missing []Record
	for _, rec := range records {
		key := entityValue(rec, entityKey)
		if key == "" {
			missing = append(missing, rec)
			continue
		}
		groups[key] = append(groups[key], rec)
	}
	if len(groups) < 2 {
		return HoldoutSplit{}, false
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	holdN := int(float64(len(names)) * holdoutShare)
	if holdN < 1 {
		holdN = 1
	}
	if holdN >= len(names) {
		holdN = len(names) - 1
	}
	held := map[string]bool{}
	for _, name := range names[len(names)-holdN:] {
		held[name] = true
	}
	out := HoldoutSplit{Kind: HoldoutKindEntity, EntityKey: entityKey}
	for _, rec := range missing {
		out.Discovery = append(out.Discovery, rec)
		out.DiscoveryIDs = append(out.DiscoveryIDs, rec.ID)
	}
	for _, name := range names {
		side := &out.Discovery
		ids := &out.DiscoveryIDs
		if held[name] {
			side = &out.Holdout
			ids = &out.HoldoutIDs
		}
		for _, rec := range groups[name] {
			*side = append(*side, rec)
			*ids = append(*ids, rec.ID)
		}
	}
	if len(out.Discovery) == 0 || len(out.Holdout) == 0 {
		return HoldoutSplit{}, false
	}
	return out, true
}

func splitEntityStratified(records []Record, entityKey string) (HoldoutSplit, bool) {
	if entityKey == "" {
		entityKey = detectEntityKey(records)
	}
	if entityKey == "" {
		return HoldoutSplit{}, false
	}
	groups := map[string][]Record{}
	var missing []Record
	for _, rec := range records {
		key := entityValue(rec, entityKey)
		if key == "" {
			missing = append(missing, rec)
			continue
		}
		groups[key] = append(groups[key], rec)
	}
	if len(groups) < 2 {
		return HoldoutSplit{}, false
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := HoldoutSplit{Kind: HoldoutKindStratified, EntityKey: entityKey}
	place := func(rec Record, hold bool) {
		if hold {
			out.Holdout = append(out.Holdout, rec)
			out.HoldoutIDs = append(out.HoldoutIDs, rec.ID)
			return
		}
		out.Discovery = append(out.Discovery, rec)
		out.DiscoveryIDs = append(out.DiscoveryIDs, rec.ID)
	}
	for _, rec := range missing {
		place(rec, false)
	}
	for _, name := range names {
		rows := append([]Record{}, groups[name]...)
		sort.SliceStable(rows, func(i, j int) bool {
			hi, hj := hashID(rows[i].ID), hashID(rows[j].ID)
			if hi == hj {
				return rows[i].ID < rows[j].ID
			}
			return hi < hj
		})
		holdN := int(float64(len(rows)) * holdoutShare)
		if len(rows) >= 2 && holdN < 1 {
			holdN = 1
		}
		if holdN >= len(rows) && len(rows) > 1 {
			holdN = len(rows) - 1
		}
		cut := len(rows) - holdN
		for i, rec := range rows {
			place(rec, i >= cut)
		}
	}
	if len(out.Discovery) == 0 || len(out.Holdout) == 0 {
		return HoldoutSplit{}, false
	}
	return out, true
}

func splitByRecordID(records []Record) HoldoutSplit {
	// No time column and no repeating entity: treat each record id as its own
	// group so neighbouring file positions are not mixed across the split.
	out := HoldoutSplit{Kind: HoldoutKindEntity, EntityKey: "id"}
	if len(records) < 2 {
		out.Discovery = append([]Record{}, records...)
		for _, rec := range records {
			out.DiscoveryIDs = append(out.DiscoveryIDs, rec.ID)
		}
		return out
	}
	type keyed struct {
		rec  Record
		hash uint64
	}
	rows := make([]keyed, 0, len(records))
	for _, rec := range records {
		rows = append(rows, keyed{rec: rec, hash: hashID(rec.ID)})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].hash == rows[j].hash {
			return rows[i].rec.ID < rows[j].rec.ID
		}
		return rows[i].hash < rows[j].hash
	})
	cut := int(float64(len(rows)) * (1 - holdoutShare))
	if cut < 1 {
		cut = 1
	}
	if cut >= len(rows) {
		cut = len(rows) - 1
	}
	for i, row := range rows {
		if i >= cut {
			out.Holdout = append(out.Holdout, row.rec)
			out.HoldoutIDs = append(out.HoldoutIDs, row.rec.ID)
			continue
		}
		out.Discovery = append(out.Discovery, row.rec)
		out.DiscoveryIDs = append(out.DiscoveryIDs, row.rec.ID)
	}
	return out
}

func detectTimeField(records []Record) string {
	preferred := []string{"ts", "timestamp", "time", "date", "datetime", "day", "opened_at", "observed_at"}
	scores := map[string]int{}
	seen := map[string]int{}
	for _, rec := range records {
		for key, value := range rec.Fields {
			if skipHoldoutColumn(key) {
				continue
			}
			seen[key]++
			if _, ok := parseHoldoutTime(value); ok {
				scores[key]++
			}
		}
	}
	best, bestScore := "", 0
	for _, key := range preferred {
		if scores[key] > bestScore && scores[key]*2 >= seen[key] {
			best, bestScore = key, scores[key]
		}
	}
	if best != "" {
		return best
	}
	keys := make([]string, 0, len(scores))
	for key := range scores {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		score := scores[key]
		if score > bestScore && score*2 >= seen[key] && looksLikeTimeKey(key) {
			best, bestScore = key, score
		}
	}
	if best != "" {
		return best
	}
	for _, key := range keys {
		score := scores[key]
		if score > bestScore && score*2 >= seen[key] {
			best, bestScore = key, score
		}
	}
	return best
}

func detectEntityKey(records []Record) string {
	counts := map[string]map[string]int{}
	numeric := map[string]int{}
	for _, rec := range records {
		for key, value := range rec.Fields {
			if skipHoldoutColumn(key) || looksLikeTimeKey(key) {
				continue
			}
			if _, ok := parseHoldoutTime(value); ok {
				continue
			}
			if _, err := parseMaybeFloat(value); err == nil && looksNumeric(value) {
				numeric[key]++
				continue
			}
			if counts[key] == nil {
				counts[key] = map[string]int{}
			}
			counts[key][asString(value)]++
		}
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	best, bestN := "", 0
	for _, key := range keys {
		if numeric[key] > 0 {
			continue
		}
		n := 0
		for name := range counts[key] {
			if name != "" {
				n++
			}
		}
		if n < 2 || n > 64 {
			continue
		}
		if n > bestN || (n == bestN && (best == "" || key < best)) {
			best, bestN = key, n
		}
	}
	return best
}

func skipHoldoutColumn(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "", "id", "table":
		return true
	}
	return false
}

func looksLikeTimeKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "ts", "timestamp", "time", "date", "datetime", "day":
		return true
	}
	return strings.HasSuffix(k, "_at") || strings.HasSuffix(k, "_date") || strings.HasSuffix(k, "_time") || strings.HasSuffix(k, "_ts")
}

func recordTime(rec Record, field string) (time.Time, bool) {
	if rec.Fields == nil {
		return time.Time{}, false
	}
	if field != "" {
		if v, ok := rec.Fields[field]; ok {
			return parseHoldoutTime(v)
		}
		for key, value := range rec.Fields {
			if strings.EqualFold(key, field) {
				return parseHoldoutTime(value)
			}
		}
	}
	return time.Time{}, false
}

func parseHoldoutTime(v any) (time.Time, bool) {
	if ts, ok := asTime(v); ok {
		return ts, true
	}
	s := asString(v)
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", time.RFC3339Nano} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func entityValue(rec Record, key string) string {
	if rec.Fields == nil {
		if key == "id" {
			return rec.ID
		}
		return ""
	}
	if v, ok := rec.Fields[key]; ok {
		return asString(v)
	}
	for name, value := range rec.Fields {
		if strings.EqualFold(name, key) {
			return asString(value)
		}
	}
	if key == "id" {
		return rec.ID
	}
	return ""
}

func hashID(id string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	return h.Sum64()
}

// ChronologicalHoldoutLeaks reports whether any holdout timestamp is earlier
// than a training timestamp of the same entity series, or sits between them.
func ChronologicalHoldoutLeaks(split HoldoutSplit, entityKey string) bool {
	if split.Kind != HoldoutKindChronologic || split.TimeField == "" {
		return split.Kind != HoldoutKindChronologic
	}
	type span struct {
		trainMin, trainMax, holdMin, holdMax time.Time
		trainN, holdN                        int
	}
	series := map[string]*span{}
	add := func(rec Record, hold bool) {
		at, ok := recordTime(rec, split.TimeField)
		if !ok {
			return
		}
		key := "_"
		if entityKey != "" {
			if v := entityValue(rec, entityKey); v != "" {
				key = v
			}
		}
		item := series[key]
		if item == nil {
			item = &span{}
			series[key] = item
		}
		if hold {
			if item.holdN == 0 || at.Before(item.holdMin) {
				item.holdMin = at
			}
			if item.holdN == 0 || at.After(item.holdMax) {
				item.holdMax = at
			}
			item.holdN++
			return
		}
		if item.trainN == 0 || at.Before(item.trainMin) {
			item.trainMin = at
		}
		if item.trainN == 0 || at.After(item.trainMax) {
			item.trainMax = at
		}
		item.trainN++
	}
	for _, rec := range split.Discovery {
		add(rec, false)
	}
	for _, rec := range split.Holdout {
		add(rec, true)
	}
	for _, item := range series {
		if item.trainN == 0 || item.holdN == 0 {
			continue
		}
		if !item.holdMin.After(item.trainMax) {
			return true
		}
	}
	return false
}

// EntityHoldoutLeaks reports whether any entity value appears on both sides.
func EntityHoldoutLeaks(split HoldoutSplit, entityKey string) bool {
	if entityKey == "" {
		entityKey = split.EntityKey
	}
	if entityKey == "" {
		return true
	}
	seen := map[string]string{}
	mark := func(rec Record, side string) bool {
		key := entityValue(rec, entityKey)
		if key == "" {
			return false
		}
		if prev, ok := seen[key]; ok && prev != side {
			return true
		}
		seen[key] = side
		return false
	}
	for _, rec := range split.Discovery {
		if mark(rec, "discovery") {
			return true
		}
	}
	for _, rec := range split.Holdout {
		if mark(rec, "holdout") {
			return true
		}
	}
	return false
}

// RecordsToHoldout converts discovery records to the map rows the loop uses.
func RecordsToHoldout(records []Record) []map[string]any {
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		row := map[string]any{}
		for k, v := range rec.Fields {
			row[k] = v
		}
		if _, ok := row["id"]; !ok && rec.ID != "" {
			row["id"] = rec.ID
		}
		out = append(out, row)
	}
	return out
}

// MapsToRecords converts loop rows into holdout records.
func MapsToRecords(records []map[string]any) []Record {
	out := make([]Record, 0, len(records))
	for i, row := range records {
		id := asString(row["id"])
		if id == "" {
			id = asString(i + 1)
		}
		fields := map[string]any{}
		for k, v := range row {
			fields[k] = v
		}
		out = append(out, Record{ID: id, Fields: fields})
	}
	return out
}
