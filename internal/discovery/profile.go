package discovery

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/source"
)

const (
	profileMaxTables    = 12
	profileMaxDims      = 6
	profileMaxValues    = 8
	profileMaxLevels    = 64
	profileMinRows      = 8
	profileMinPast      = 12
	profileLasting      = 4
	profileMaxSignals   = 24
	profilePerMeasure   = 6
	profileMinScore     = 0.5
	profileSeriesPoints = 96
)

// timeMechanisms are changes that any series can show, so they are always
// available. sliceMechanisms are plain names for a goal without a pack.
var (
	timeMechanisms  = []string{"regime_shift", "trend_shift", "seasonality_break", "variance_spike"}
	sliceMechanisms = []string{"slice_difference", "zero_run", "spike"}
)

// DiscoveryTable describes one kind of row: its label columns, its numeric
// columns, and its time column. All of it is read from the records, so a user
// states a goal and does not have to list columns.
type DiscoveryTable struct {
	Name     string
	Time     string
	Dims     []string
	Measures []string
	Values   map[string][]string
	Rows     []map[string]any
}

// profileDiscoveryTables splits records into kinds of row and finds the columns
// worth searching. Rows without a table name are grouped by the columns they carry.
func profileDiscoveryTables(records []map[string]any, timeFields []string) []DiscoveryTable {
	timeFields = uniqueNonEmpty(append(append([]string{}, timeFields...), "ts", "timestamp"))
	isTime := map[string]bool{}
	for _, field := range timeFields {
		isTime[field] = true
	}
	order := []string{}
	groups := map[string][]map[string]any{}
	for _, rec := range records {
		name := strings.TrimSpace(asString(rec["table"]))
		if name == "" {
			cols := make([]string, 0, len(rec))
			for col, value := range rec {
				if value != nil {
					cols = append(cols, col)
				}
			}
			sort.Strings(cols)
			name = strings.Join(cols, "+")
		}
		if _, ok := groups[name]; !ok {
			order = append(order, name)
		}
		groups[name] = append(groups[name], rec)
	}
	sort.SliceStable(order, func(i, j int) bool { return len(groups[order[i]]) > len(groups[order[j]]) })
	if len(order) > profileMaxTables {
		order = order[:profileMaxTables]
	}
	out := make([]DiscoveryTable, 0, len(order))
	for _, name := range order {
		table := DiscoveryTable{Name: name, Rows: groups[name], Values: map[string][]string{}}
		present, numeric, levels := map[string]int{}, map[string]int{}, map[string]map[string]bool{}
		for _, rec := range table.Rows {
			for col, value := range rec {
				if col == "table" || col == "id" || value == nil || strings.TrimSpace(asString(value)) == "" {
					continue
				}
				present[col]++
				if _, ok := measureValue(rec, col); ok {
					numeric[col]++
				}
				if levels[col] == nil {
					levels[col] = map[string]bool{}
				}
				if len(levels[col]) <= profileMaxLevels {
					levels[col][asString(value)] = true
				}
			}
		}
		for _, field := range timeFields {
			if present[field] > 0 {
				table.Time = field
				break
			}
		}
		cols := make([]string, 0, len(present))
		for col := range present {
			cols = append(cols, col)
		}
		sort.Strings(cols)
		for _, col := range cols {
			switch {
			case isTime[col]:
			case numeric[col] == present[col]:
				table.Measures = append(table.Measures, col)
			case len(levels[col]) <= profileMaxLevels:
				table.Dims = append(table.Dims, col)
				vals := make([]string, 0, len(levels[col]))
				for v := range levels[col] {
					vals = append(vals, v)
				}
				sort.Strings(vals)
				table.Values[col] = vals
			}
		}
		if table.Time != "" {
			rows := append([]map[string]any{}, table.Rows...)
			sort.SliceStable(rows, func(i, j int) bool { return asString(rows[i][table.Time]) < asString(rows[j][table.Time]) })
			table.Rows = rows
		}
		out = append(out, table)
	}
	return out
}

// tableMaps is the data dictionary the model reads.
func tableMaps(tables []DiscoveryTable) []map[string]any {
	out := make([]map[string]any, 0, len(tables))
	for _, table := range tables {
		dims := map[string]any{}
		for _, dim := range table.Dims {
			vals := table.Values[dim]
			if len(vals) > profileMaxValues {
				vals = append(append([]string{}, vals[:profileMaxValues]...), fmt.Sprintf("... %d values", len(table.Values[dim])))
			}
			dims[dim] = vals
		}
		row := map[string]any{"table": table.Name, "rows": len(table.Rows), "time_column": table.Time, "slice_columns": dims, "measures": table.Measures}
		if schema := inferredTableSchema(table); schema.Name != "" {
			row["timestamp_column"] = schema.TimestampColumn
			row["timestamp_known"] = schema.TimestampKnown
			if schema.TimestampWarning != "" {
				row["timestamp_warning"] = schema.TimestampWarning
			}
			row["entity_keys"] = schema.EntityKeys
			row["entity_keys_known"] = schema.EntityKeysKnown
			if schema.EntityKeysWarning != "" {
				row["entity_keys_warning"] = schema.EntityKeysWarning
			}
			row["column_types"] = schema.Columns
			if len(schema.Warnings) > 0 {
				row["schema_warnings"] = schema.Warnings
			}
		}
		if len(table.Rows) > 0 {
			row["example"] = table.Rows[0]
		}
		if series := tableSeries(table); len(series) > 0 {
			row["series_over_time"] = series
		}
		out = append(out, row)
	}
	return out
}

func inferredTableSchema(table DiscoveryTable) source.TableSchema {
	name := table.Name
	if name == "" {
		name = "records"
	}
	return source.InferTable(name, table.Rows, nil)
}

// tableSeries shows the values of a table that holds one series, in time order,
// so the model can see the shape of a change and name it.
func tableSeries(table DiscoveryTable) map[string][]float64 {
	if table.Time == "" || len(table.Rows) < profileMinRows {
		return nil
	}
	stamps := map[string]bool{}
	for _, rec := range table.Rows {
		stamps[asString(rec[table.Time])] = true
	}
	if len(stamps) < len(table.Rows) {
		return nil
	}
	out := map[string][]float64{}
	for _, measure := range table.Measures {
		values := seriesFromRecords(table.Rows, measure)
		size := (len(values) + profileSeriesPoints - 1) / profileSeriesPoints
		if size < 1 {
			continue
		}
		for _, v := range blockMeans(values, size) {
			out[measure] = append(out[measure], math.Round(v*10)/10)
		}
	}
	return out
}

type DiscoverySignal struct {
	Table, Measure, Shape, Onset string
	Slice                        map[string]any
	Rows                         int
	Score, Effect                float64
	members                      string
}

// scanDiscoverySignals measures every small slice of every table on every
// numeric column, against the other rows and against its own past. The signals
// are leads for the model. They are not findings and carry no p-value, so
// everything still has to pass the discovery and holdout tests.
func scanDiscoverySignals(tables []DiscoveryTable) []DiscoverySignal {
	return scanSignals(tables, newTestFamily())
}

// scanSignals also counts what it looked at, because the agent picks its ideas
// from the strongest of all of them.
func scanSignals(tables []DiscoveryTable, family *testFamily) []DiscoverySignal {
	looked := map[string]int{}
	defer func() {
		for key, n := range looked {
			family.addGroups(key, n)
		}
	}()
	out := []DiscoverySignal{}
	for _, table := range tables {
		for _, measure := range table.Measures {
			best := []DiscoverySignal{}
			seen := map[string]int{}
			for _, dims := range dimSets(table.Dims) {
				signals, groups := tableSignals(table, dims, measure)
				looked[familyKey(dims, measure, false)] += groups
				for _, sig := range signals {
					// Two slices can hold the same rows, such as a product and the
					// product within its only category. Keep the fuller name.
					key := sig.Shape + "|" + sig.members
					if at, ok := seen[key]; ok {
						if len(sig.Slice) > len(best[at].Slice) {
							best[at] = sig
						}
						continue
					}
					seen[key] = len(best)
					best = append(best, sig)
				}
			}
			sort.SliceStable(best, func(i, j int) bool { return best[i].Score > best[j].Score })
			if len(best) > profilePerMeasure {
				best = best[:profilePerMeasure]
			}
			out = append(out, best...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > profileMaxSignals {
		out = out[:profileMaxSignals]
	}
	return out
}

// dimSets lists every combination of one, two, or three slice columns.
func dimSets(dims []string) [][]string {
	if len(dims) > profileMaxDims {
		dims = dims[:profileMaxDims]
	}
	out := [][]string{}
	for i := range dims {
		out = append(out, []string{dims[i]})
		for j := i + 1; j < len(dims); j++ {
			out = append(out, []string{dims[i], dims[j]})
			for k := j + 1; k < len(dims); k++ {
				out = append(out, []string{dims[i], dims[j], dims[k]})
			}
		}
	}
	return out
}

func tableSignals(table DiscoveryTable, dims []string, measure string) ([]DiscoverySignal, int) {
	type group struct {
		slice map[string]any
		rows  []int
		vals  []float64
	}
	groups, order := map[string]*group{}, []string{}
	sum, sq, n, zeros := 0.0, 0.0, 0, 0
	for i, rec := range table.Rows {
		val, ok := measureValue(rec, measure)
		if !ok {
			continue
		}
		sum, sq, n = sum+val, sq+val*val, n+1
		if val == 0 {
			zeros++
		}
		slice := map[string]any{}
		for _, dim := range dims {
			slice[dim] = rec[dim]
		}
		if !sliceHasValues(slice) {
			continue
		}
		key := fmt.Sprint(slice)
		if groups[key] == nil {
			groups[key] = &group{slice: slice}
			order = append(order, key)
		}
		g := groups[key]
		g.rows, g.vals = append(g.rows, i), append(g.vals, val)
	}
	if n < profileMinRows {
		return nil, 0
	}
	sd := math.Sqrt(math.Max(sq/float64(n)-(sum/float64(n))*(sum/float64(n)), 0))
	if sd == 0 {
		return nil, 0
	}
	out, looked := []DiscoverySignal{}, 0
	for _, key := range order {
		g := groups[key]
		if len(g.vals) < profileMinRows {
			continue
		}
		looked++
		members := fmt.Sprint(g.rows)
		add := func(shape string, score, effect float64, at int) {
			if score < profileMinScore {
				return
			}
			onset := ""
			if table.Time != "" {
				onset = asString(table.Rows[g.rows[at]][table.Time])
			}
			out = append(out, DiscoverySignal{Table: table.Name, Measure: measure, Shape: shape, Onset: onset, Slice: g.slice, Rows: len(g.vals), Score: score, Effect: effect, members: members})
		}
		total := 0.0
		for _, v := range g.vals {
			total += v
		}
		mean := total / float64(len(g.vals))
		weight := math.Sqrt(float64(len(g.vals)))
		if rest := n - len(g.vals); rest > 0 {
			gap := mean - (sum-total)/float64(rest)
			add("differs_from_rest", abs(gap)/sd, gap, 0)
		}
		if table.Time == "" {
			continue
		}
		// The split that separates the past from the present best.
		left, bestScore, bestGap, bestAt := 0.0, 0.0, 0.0, 0
		for i := 1; i < len(g.vals); i++ {
			left += g.vals[i-1]
			if i < 4 || len(g.vals)-i < 4 {
				continue
			}
			gap := (total-left)/float64(len(g.vals)-i) - left/float64(i)
			score := abs(gap) * math.Sqrt(float64(i)*float64(len(g.vals)-i)) / float64(len(g.vals))
			if score > bestScore {
				bestScore, bestGap, bestAt = score, gap, i
			}
		}
		if at := breakPoint(g.vals); at > 0 && n == len(g.vals) {
			// One series on its own: tell a jump in level from a change in its swings.
			gap, swing, moved, swings := describeBreak(g.vals, at)
			if moved {
				add("level_change_over_time", abs(gap)/sd, gap, at)
			}
			if swings {
				add("swing_change_over_time", math.Max(1, abs(swing)/sd), swing, at)
			}
			continue
		}
		add("level_change_over_time", 2*bestScore/sd, bestGap, bestAt)
		// The longest run of zeros. In a column that is mostly zero, such as a
		// flag, a run of zeros is the normal state.
		if zeros*2 > n {
			continue
		}
		run, longest, runAt := 0, 0, 0
		for i, v := range g.vals {
			if v != 0 {
				run = 0
				continue
			}
			run++
			if run > longest {
				longest, runAt = run, i-run+1
			}
		}
		if longest >= 4 && longest < len(g.vals) {
			add("run_of_zeros", float64(longest)/weight, float64(longest), runAt)
		}
	}
	return out, looked
}

func signalMaps(signals []DiscoverySignal) []map[string]any {
	out := make([]map[string]any, 0, len(signals))
	for _, sig := range signals {
		out = append(out, map[string]any{
			"table": sig.Table, "measure": sig.Measure, "shape": sig.Shape, "slice": sig.Slice,
			"onset": sig.Onset, "rows": sig.Rows, "effect": math.Round(sig.Effect*1000) / 1000, "strength": math.Round(sig.Score*100) / 100,
		})
	}
	return out
}

// DiscoveryTest is an event test the model fills in instead of writing code.
type DiscoveryTest struct {
	Mechanism string         `json:"mechanism"`
	GroupBy   []string       `json:"group_by"`
	Metric    string         `json:"metric"`
	Rule      string         `json:"rule"`
	Threshold float64        `json:"threshold"`
	MinRun    int            `json:"min_run"`
	Slice     map[string]any `json:"slice"`
}

var DiscoveryTestRules = map[string]bool{"zero_run": true, "threshold_cross": true, "mean_shift": true}

func parseDiscoveryTests(raw any) []DiscoveryTest {
	out := []DiscoveryTest{}
	for _, row := range findingsFromAny(raw) {
		test := DiscoveryTest{
			Mechanism: asString(row["mechanism"]), Metric: first(asString(row["measure"]), asString(row["metric"])), Rule: asString(row["rule"]),
			Threshold: asFloatVal(row["threshold"]), MinRun: int(asFloatVal(row["min_run"])), Slice: map[string]any{},
		}
		for key, value := range nestedPlanMap(row["slice"]) {
			test.Slice[key] = asString(value)
			test.GroupBy = append(test.GroupBy, key)
		}
		sort.Strings(test.GroupBy)
		if test.Mechanism == "" || test.Metric == "" || !DiscoveryTestRules[test.Rule] || !sliceHasValues(test.Slice) {
			continue
		}
		out = append(out, test)
		if len(out) == discoveryFindingCap {
			break
		}
	}
	return out
}

// discoveryTestScript turns event tests into the detector script, so a test runs
// in the same sandbox and repeats on the holdout like any other query.
func discoveryTestScript(tests []DiscoveryTest) (string, error) {
	encoded, err := json.Marshal(tests)
	if err != nil {
		return "", err
	}
	body, ok := strings.CutSuffix(packDiscoveryStarlark(), "result = findings\nreturn result")
	if !ok {
		return "", fmt.Errorf("the detector script no longer ends the way event tests expect")
	}
	return "detectors = " + string(encoded) + "\n" + body + `wanted = [(d["mechanism"], sorted(d["slice"].items())) for d in detectors]
result = [f for f in findings if (f["mechanism"], sorted(f["slice"].items())) in wanted]
return result
`, nil
}

// seriesChangeTest asks whether a slice changed over time, either in its level
// or by a sudden break in its usual movement. It is the only evidence available
// when no other rows carry the measure. Rows without a time order cannot show a
// change. timeFields are the pack's time columns, tried before ts and timestamp.
func seriesChangeTest(hit Pattern, records []map[string]any, measure string, timeFields ...string) (float64, float64) {
	values, ok := sliceSeries(hit, records, measure, timeFields...)
	if !ok || len(values) < profileMinRows {
		return 1, 0
	}
	p, effect := levelShiftTest(values, bestSplit(values))
	if at := breakPoint(values); at > 0 {
		// A name for a change has to match what changed.
		_, swing, moved, swings := describeBreak(values, at)
		kind := changeKind(hit.Mechanism)
		if kind == "swing" && !swings {
			return 1, effect
		}
		if kind == "level" && !moved {
			// One odd step in noisy readings says nothing about the level. Only the
			// level itself does.
			return math.Min(1, 2*math.Min(p, trendTest(values))), effect
		}
		if kind == "swing" && effect == 0 {
			effect = swing
		}
	}
	return math.Min(1, 3*min(p, suddenBreakTest(values), trendTest(values))), effect
}

// trendTest asks whether a series rises or falls from its start to its end. It
// tries one line and not every position, so it sees a slow change that the search
// for a step pays too much to see.
func trendTest(values []float64) float64 {
	n := float64(len(values))
	if len(values) < profileMinRows {
		return 1
	}
	at := make([]float64, len(values))
	for i := range at {
		at[i] = float64(i)
	}
	slope, start, ok := linearFit(at, values)
	if !ok || slope == 0 {
		return 1
	}
	total, cross, last := 0.0, 0.0, 0.0
	for i, v := range values {
		left := v - start - slope*at[i]
		total, cross = total+left*left, cross+left*last
		last = left
	}
	if total == 0 {
		return 1e-300
	}
	r := math.Max(cross/total, 0)
	r = math.Min(r+(1+3*r)*2/n, serialMaxCorr)
	worth := readingsInRowWorth(len(values), r)
	if worth <= 3 {
		return 1
	}
	spread := (n*n - 1) / 12
	t := slope * math.Sqrt(spread*worth/(total/n*worth/(worth-2)))
	return math.Max(learning.StudentTTwoSided(t, worth-2), 1e-300)
}

// suddenBreakTest looks for a step that is too large for the steps before it and
// that lasts. Steps are used instead of levels because a series that drifts still
// has steady steps, so drift alone does not look like a break. Every position is
// tested against its own past, and the p-value is multiplied by their number.
func suddenBreakTest(values []float64) float64 {
	p, _ := suddenBreak(values)
	return p
}

// breakPoint is where a sudden break happened, or zero when there was none.
func breakPoint(values []float64) int {
	if p, at := suddenBreak(values); p <= learning.DefaultAlpha {
		return at
	}
	return 0
}

// describeBreak says what changed at a break. The level moved when the jump is
// larger than the swings around it. The swings changed when they doubled or halved.
func describeBreak(values []float64, at int) (gap, swing float64, moved, swings bool) {
	before, after := values[:at], values[at:]
	was, is := spreadOf(before), spreadOf(after)
	gap, swing = meanOf(after)-meanOf(before), is-was
	return gap, swing, abs(gap) >= math.Max(was, is), is >= 2*was || was >= 2*is
}

// changeKind groups the names for a change over time by what must have changed.
func changeKind(mechanism string) string {
	switch mechanism {
	case "regime_shift", "trend_shift":
		return "level"
	case "seasonality_break", "variance_spike":
		return "swing"
	}
	return ""
}

func spreadOf(values []float64) float64 {
	mean, total := meanOf(values), 0.0
	for _, v := range values {
		total += (v - mean) * (v - mean)
	}
	return math.Sqrt(total / float64(len(values)))
}

func suddenBreak(values []float64) (float64, int) {
	best, at := 1.0, 0
	n, mean, sq := 0.0, 0.0, 0.0
	for i := 1; i+profileLasting <= len(values); i++ {
		step := values[i] - values[i-1]
		if n >= profileMinPast {
			sd := math.Sqrt(sq / (n - 1))
			before, after := meanOf(values[i-profileLasting:i]), meanOf(values[i:i+profileLasting])
			lasts := (after-before)*step > 0 && abs(after-before) >= abs(step)/2
			if lasts && sd > 0 {
				// The first break sets the point. Later steps are judged against a past
				// that already contains it.
				if p := learning.StudentTTwoSided((step-mean)/(sd*math.Sqrt(1+1/n)), n-1); p < best {
					best, at = p, i
				}
			}
		}
		n++
		delta := step - mean
		mean += delta / n
		sq += delta * (step - mean)
	}
	// Zero means "not computed" to the callers.
	return math.Min(1, math.Max(best*float64(len(values)), 1e-300)), at
}

func bestSplit(values []float64) int {
	total, left, best, at := 0.0, 0.0, -1.0, 0
	for _, v := range values {
		total += v
	}
	for i := 1; i < len(values); i++ {
		left += values[i-1]
		if i < 4 || len(values)-i < 4 {
			continue
		}
		n, m := float64(i), float64(len(values)-i)
		if score := abs((total-left)/m-left/n) * math.Sqrt(n*m); score > best {
			best, at = score, i
		}
	}
	return at
}

// dropRedundantSlices keeps one finding when two describe the same rows at
// different widths. A narrow slice goes when it looks like the rest of a broad
// one, so a pattern split into pieces is reported once, whole. After that, a broad
// slice goes when it is ordinary without the narrower ones left inside it.
func dropRedundantSlices(found []Pattern, records []map[string]any, fallbackMeasure string, timeFields ...string) []Pattern {
	measureOf := func(hit Pattern) string { return first(hit.Measure, fallbackMeasure) }
	inside := func(narrow, broad Pattern) bool {
		return narrow.Basis.identity() == broad.Basis.identity() && (broad.Basis == nil || !broad.Basis.Past) && measureOf(narrow) == measureOf(broad) && len(narrow.Slice) > len(broad.Slice) && sliceContains(narrow.Slice, broad.Slice)
	}
	// comparable is false when one side has too few rows to say anything.
	differs := func(hit Pattern, rows []map[string]any) (different, comparable bool) {
		in, rest := splitMeasure(hit, rows, measureOf(hit))
		if len(in) < 2 || len(rest) < 2 {
			return false, false
		}
		return learning.WelchTTest(in, rest) <= learning.DefaultAlpha && learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff), true
	}
	dropped := make([]bool, len(found))
	for i, narrow := range found {
		for _, broad := range found {
			if dropped[i] || !inside(narrow, broad) {
				continue
			}
			within := []map[string]any{}
			for _, rec := range broad.over(records) {
				if SliceMatches(broad.Slice, rec) {
					within = append(within, rec)
				}
			}
			different, comparable := differs(narrow, within)
			// A short event barely moves an average, so look for it separately.
			in, rest := splitMeasure(narrow, within, measureOf(narrow))
			dropped[i] = comparable && !different && extremeSharePValue(in, rest) > learning.DefaultAlpha
		}
	}
	for i, broad := range found {
		rest, narrower := []map[string]any{}, []Pattern{}
		for j, other := range found {
			if !dropped[j] && inside(other, broad) {
				narrower = append(narrower, other)
			}
		}
		if dropped[i] || len(narrower) == 0 {
			continue
		}
		for _, rec := range broad.over(records) {
			covered := false
			for _, hit := range narrower {
				covered = covered || SliceMatches(hit.Slice, rec)
			}
			if !covered {
				rest = append(rest, rec)
			}
		}
		left, others := splitMeasure(broad, rest, measureOf(broad))
		if len(left) >= 2 && (broad.LevelShift || len(others) < 2) {
			// It was measured against its own past, so ask that again of what is left.
			p, _ := seriesChangeTest(broad, rest, measureOf(broad), timeFields...)
			dropped[i] = p > learning.DefaultAlpha
			continue
		}
		different, _ := differs(broad, rest)
		dropped[i] = !different
	}
	out := make([]Pattern, 0, len(found))
	for i, hit := range found {
		if !dropped[i] {
			out = append(out, hit)
		}
	}
	return out
}
