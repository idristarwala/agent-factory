package discovery

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/economics"
)

const (
	ledgerOpen      = "open"
	ledgerSupported = "supported"
	ledgerRejected  = "rejected"
	ledgerDropped   = "dropped"

	ledgerMaxOpen      = 24
	ledgerMaxStatement = 300
)

// discoveryLedgerEntry is one idea and where it stands. Open ideas have not been
// tested yet. Everything else carries the numbers it was judged on.
type discoveryLedgerEntry struct {
	ID         string
	Hypothesis string
	Slice      map[string]any
	Mechanism  string
	Measure    string
	Status     string
	PValue     float64
	Effect     float64
	Support    int
	Path       string
	Impact     *economics.Impact
	Round      int
	Reasons    []string
}

func (e discoveryLedgerEntry) view() map[string]any {
	out := map[string]any{"hypothesis": e.Hypothesis, "status": e.Status, "round": e.Round}
	if e.ID != "" {
		out["id"] = e.ID
	}
	if len(e.Slice) > 0 {
		out["slice"] = e.Slice
	}
	if e.Measure != "" {
		out["measure"] = e.Measure
	}
	if len(e.Reasons) > 0 {
		out["reasons"] = e.Reasons
	}
	if e.Status != ledgerOpen && e.Status != ledgerDropped {
		out["mechanism"], out["p_value"], out["effect"], out["support"], out["path"] = e.Mechanism, e.PValue, e.Effect, e.Support, e.Path
		if e.Impact.Known() {
			out["impact"] = e.Impact
		}
	}
	return out
}

// short is one line about an idea that is settled.
func (e discoveryLedgerEntry) short() string {
	text := strings.TrimSpace(e.Hypothesis + " " + e.Measure)
	if len(e.Reasons) > 0 {
		text += ": " + e.Reasons[0]
	}
	return clipDiscoveryText(text, 160)
}

type discoveryLedger struct {
	entries []discoveryLedgerEntry
	opened  int
}

func (l *discoveryLedger) add(entry discoveryLedgerEntry) {
	l.entries = append(l.entries, entry)
}

// settle records a tested idea and closes the open ideas it answers.
func (l *discoveryLedger) settle(hit Pattern, status string, round int, reasons []string) {
	entry := ledgerFromPattern(hit, status, round)
	entry.Reasons = reasons
	kept := l.entries[:0]
	for _, old := range l.entries {
		if old.Status == ledgerOpen && len(old.Slice) > 0 && sameSlice(old.Slice, hit.Slice) && (old.Measure == "" || old.Measure == hit.Measure) {
			if entry.ID == "" {
				entry.ID, entry.Hypothesis = old.ID, old.Hypothesis
			}
			continue
		}
		kept = append(kept, old)
	}
	l.entries = append(kept, entry)
}

// open records the ideas an answer wants to follow up. It returns how many are new.
func (l *discoveryLedger) open(raw any, round int) int {
	added := 0
	for _, row := range hypothesisRows(raw) {
		statement := clipDiscoveryText(asString(row["statement"]), ledgerMaxStatement)
		slice := nestedPlanMap(row["slice"])
		if statement == "" && len(slice) == 0 {
			continue
		}
		if statement == "" {
			statement = fmt.Sprint(slice)
		}
		known := false
		for i, old := range l.entries {
			known = known || strings.EqualFold(old.Hypothesis, statement)
			if old.Status == ledgerOpen && pinsDown(slice) && sameSlice(old.Slice, slice) {
				// The same place in new words is the same idea, and the newer words win.
				l.entries[i].Hypothesis, l.entries[i].Measure = statement, first(asString(row["measure"]), old.Measure)
				known = true
			}
		}
		if known || l.count(ledgerOpen) >= ledgerMaxOpen {
			continue
		}
		l.opened++
		l.add(discoveryLedgerEntry{ID: fmt.Sprintf("H%d", l.opened), Hypothesis: statement, Slice: slice, Measure: asString(row["measure"]), Status: ledgerOpen, Round: round})
		added++
	}
	return added
}

// pinsDown reports whether a slice names a part of the data and not a whole table.
func pinsDown(slice map[string]any) bool {
	for col := range slice {
		if !strings.EqualFold(col, "table") && !strings.EqualFold(col, "sql_table") {
			return true
		}
	}
	return false
}

// drop closes open ideas the agent gave up on, when it names a query that ran and
// that looked at the idea's slice. Anything else would let it wave a right idea away
// on a comparison nobody made. It returns how many it closed.
func (l *discoveryLedger) drop(raw any, round int, ran func(string) bool) (int, error) {
	closed, errs := 0, []error{}
	for _, row := range hypothesisRows(raw) {
		id := first(asString(row["id"]), asString(row["statement"]))
		for i := range l.entries {
			entry := &l.entries[i]
			if entry.Status != ledgerOpen || !(strings.EqualFold(entry.ID, id) || strings.EqualFold(entry.Hypothesis, id)) {
				continue
			}
			query := asString(row["query"])
			missing := ""
			for _, col := range sortedColumns(entry.Slice) {
				if !strings.Contains(strings.ToLower(query), strings.ToLower(col)) {
					missing = col
				}
			}
			if strings.TrimSpace(query) == "" || !ran(query) || missing != "" {
				why := "give the query that shows it, exactly as you ran it"
				if missing != "" && query != "" {
					why = "that query does not break the data down by " + missing
				}
				errs = append(errs, fmt.Errorf("%s stays open: %s, or test it", entry.ID, why))
				continue
			}
			entry.Status, entry.Round = ledgerDropped, round
			if reason := clipDiscoveryText(asString(row["reason"]), ledgerMaxStatement); reason != "" {
				entry.Reasons = []string{reason}
			}
			closed++
		}
	}
	return closed, errors.Join(errs...)
}

func (l *discoveryLedger) count(status string) int {
	n := 0
	for _, entry := range l.entries {
		if entry.Status == status {
			n++
		}
	}
	return n
}

// hypothesisRows accepts objects and plain sentences.
func hypothesisRows(raw any) []map[string]any {
	items, ok := raw.([]any)
	if !ok {
		return findingsFromAny(raw)
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		switch t := item.(type) {
		case map[string]any:
			out = append(out, t)
		case string:
			out = append(out, map[string]any{"statement": t})
		}
	}
	return out
}

func sameSlice(a, b map[string]any) bool {
	return len(a) == len(b) && sliceContains(a, b)
}

func ledgerFromPattern(hit Pattern, status string, round int) discoveryLedgerEntry {
	return discoveryLedgerEntry{Hypothesis: first(hit.Statement, hit.Mechanism+" "+fmt.Sprint(hit.Slice)), Slice: hit.Slice, Mechanism: hit.Mechanism, Measure: hit.Measure, Status: status, PValue: hit.PValue, Effect: hit.Effect, Support: hit.Support, Path: hit.Path, Impact: hit.Impact, Round: round}
}

// testFamily counts every comparison a run made or could have picked its
// findings from. Looking at 300 slices and reporting the best three is 300 tests,
// not three. Slices are counted by kind: the columns that name them, the measure,
// and whether the test was against other rows or against the slice's own past.
type testFamily struct {
	sizes map[string]int
}

func newTestFamily() *testFamily { return &testFamily{sizes: map[string]int{}} }

func familyKey(cols []string, measure string, change bool) string {
	cols = append([]string{}, cols...)
	sort.Strings(cols)
	return fmt.Sprint(strings.Join(cols, "\x00"), "\x01", measure, "\x01", change)
}

func (f *testFamily) add(hits []Pattern, records []map[string]any, measure string) {
	for _, hit := range hits {
		if !sliceHasValues(hit.Slice) {
			continue
		}
		cols := make([]string, 0, len(hit.Slice))
		for col := range hit.Slice {
			cols = append(cols, col)
		}
		sort.Strings(cols)
		of := first(hit.Measure, measure)
		key := familyKey(cols, of+hit.Basis.identity(), hit.LevelShift)
		if _, ok := f.sizes[key]; ok {
			continue
		}
		groups := map[string]bool{}
		for _, rec := range hit.pool(records) {
			if _, ok := measureValue(rec, of); !ok {
				continue
			}
			name := ""
			for _, col := range cols {
				value, _ := recordField(rec, col)
				name += asString(value) + "\x00"
			}
			groups[name] = true
		}
		f.sizes[key] = max(1, len(groups))
	}
}

// addLook counts what a query showed: one comparison for each group and each value
// beside it. The days of one series are one look at that series.
func (f *testFamily) addLook(result any, rows int, query string) {
	groups, cols := map[string]bool{}, map[string]bool{}
	values := map[string]bool{}
	for _, row := range findingsFromAny(result) {
		name := ""
		for _, col := range sortedColumns(row) {
			value := row[col]
			if _, isNumber := measureValue(row, col); isNumber {
				values[col] = true
				continue
			}
			if _, timed := parseHoldoutTime(value); timed || looksLikePeriod(asString(value)) {
				continue
			}
			cols[col] = true
			name += col + "=" + asString(value) + "\x00"
		}
		groups[name] = true
	}
	if len(groups) == 0 {
		f.addGroups("explore\x00"+strings.Join(strings.Fields(query), " "), rows)
		return
	}
	for _, value := range sortedFlags(values) {
		f.addGroups("explore\x00"+familyKey(sortedFlags(cols), value, false), len(groups))
	}
}

func (f *testFamily) addGroups(key string, n int) {
	f.sizes[key] = max(f.sizes[key], n)
}

func (f *testFamily) total() int {
	total := 0
	for _, n := range f.sizes {
		total += n
	}
	return total
}
