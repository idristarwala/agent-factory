package discovery

import (
	"fmt"
	"strings"
	"time"
)

// TimeWindow is the period a question is about. A zero bound is open.
type TimeWindow struct {
	Field      string
	Start, End time.Time
	// endExclusive is set when End is the first moment after the window, which
	// is how an end given as a day covers that whole day.
	endExclusive bool
}

// ParseTimeWindow reads a time range: field, and start and end, also accepted
// as from and to. Anything it cannot read is an error, because a range that is
// silently ignored answers a different question.
func ParseTimeWindow(timeRange map[string]any) (TimeWindow, error) {
	var w TimeWindow
	for key, value := range timeRange {
		if value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
			continue
		}
		var bound *time.Time
		switch key {
		case "field":
			name, ok := value.(string)
			if !ok {
				return w, fmt.Errorf("time_range field must be a column name")
			}
			w.Field = strings.TrimSpace(name)
			continue
		case "start", "from":
			bound = &w.Start
		case "end", "to":
			bound = &w.End
		default:
			return w, fmt.Errorf("time_range does not know %q; use field, start, and end", key)
		}
		if !bound.IsZero() {
			return w, fmt.Errorf("time_range gives the same bound twice")
		}
		at, ok := parseHoldoutTime(value)
		if !ok {
			return w, fmt.Errorf("time_range %s %v is not a date or time", key, value)
		}
		if text, isText := value.(string); isText && bound == &w.End {
			if day, err := time.Parse("2006-01-02", strings.TrimSpace(text)); err == nil {
				at, w.endExclusive = day.AddDate(0, 0, 1), true
			}
		}
		*bound = at
	}
	if !w.Start.IsZero() && !w.End.IsZero() && w.End.Before(w.Start) {
		return w, fmt.Errorf("time_range ends before it starts")
	}
	return w, nil
}

// Bounded reports whether the window leaves anything out.
func (w TimeWindow) Bounded() bool { return !w.Start.IsZero() || !w.End.IsZero() }

func (w TimeWindow) contains(at time.Time) bool {
	if !w.Start.IsZero() && at.Before(w.Start) {
		return false
	}
	if w.End.IsZero() {
		return true
	}
	return at.Before(w.End) || at.Equal(w.End) && !w.endExclusive
}

// Apply keeps the rows inside the window. undated counts rows left out because
// their time is missing or cannot be read: whether they belong is unknown. A
// named table that has no such column, such as a list of stores, is kept whole,
// because it has no time to be outside of.
func (w TimeWindow) Apply(rows []map[string]any, domainFields []string) (kept []map[string]any, undated int, err error) {
	if !w.Bounded() || len(rows) == 0 {
		return rows, 0, nil
	}
	records := make([]Record, len(rows))
	for i, row := range rows {
		records[i] = Record{Fields: row}
	}
	field := w.Field
	for _, name := range domainFields {
		if field == "" && hasColumn(records, name) {
			field = name
		}
	}
	if field == "" {
		field = detectTimeField(records)
	}
	if field == "" || !hasColumn(records, field) {
		return nil, 0, fmt.Errorf("time_range needs a time column, and %s", missingColumn(field))
	}
	dated := map[string]bool{}
	for _, rec := range records {
		if hasColumn([]Record{rec}, field) {
			dated[tableOf(rec)] = true
		}
	}
	for i, rec := range records {
		if table := tableOf(rec); table != "" && !dated[table] {
			kept = append(kept, rows[i])
			continue
		}
		at, ok := recordTime(rec, field)
		switch {
		case !ok:
			undated++
		case w.contains(at):
			kept = append(kept, rows[i])
		}
	}
	return kept, undated, nil
}

func missingColumn(field string) string {
	if field == "" {
		return "the records have none; name it as field"
	}
	return fmt.Sprintf("no record has %q", field)
}

func tableOf(rec Record) string {
	name, _ := rec.Fields["table"].(string)
	return strings.TrimSpace(name)
}

func hasColumn(records []Record, field string) bool {
	for _, rec := range records {
		if _, ok := rec.Fields[field]; ok {
			return true
		}
		for name := range rec.Fields {
			if strings.EqualFold(name, field) {
				return true
			}
		}
	}
	return false
}
