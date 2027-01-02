package discovery

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	computedMinRows = 8
	// holdoutMinReadings is how many later readings can confirm a change. The
	// holdout is the shorter part of the data, so weekly values leave few.
	holdoutMinReadings = 4
	biasDraws          = 5
	// normalSpread is how many robust standard deviations from its peers a value
	// may lie and still count as one of them.
	normalSpread = 3.5
	minPeers     = 5
)

// Basis says which readings a finding is about when they are not simply one
// column of the rows. Query computes the readings from the rows, such as a rate
// made of two columns or of two tables. Past compares a slice with its own past
// instead of with the other rows.
type Basis struct {
	Kind      string
	Query     string
	SQLSchema SQLSchema
	Past      bool
}

// over returns the readings a finding is tested on. A finding about a plain
// column is tested on the rows themselves.
func (p Pattern) over(records []map[string]any) []map[string]any {
	if p.Basis == nil || p.readings == nil {
		return records
	}
	return p.readings
}

// pool returns every reading the finding was picked from.
func (p Pattern) pool(records []map[string]any) []map[string]any {
	if p.Basis == nil || p.computed == nil {
		return records
	}
	return p.computed
}

// identity tells two ways to measure the same column apart.
func (b *Basis) identity() string {
	if b == nil {
		return ""
	}
	return b.Kind + "|" + strings.Join(strings.Fields(b.Query), " ") + "|" + fmt.Sprint(b.Past)
}

// EvidenceQuery is the query that reproduces the numbers behind a finding.
func (p Pattern) EvidenceQuery() (kind, query string) {
	if p.Basis != nil && p.Basis.Query != "" {
		return p.Basis.Kind, p.Basis.Query
	}
	return p.QueryKind, p.Query
}

// parseBasis reads how a finding wants to be measured. It returns nil for a plain
// column compared with the other rows.
func parseBasis(row map[string]any) *Basis {
	basis := Basis{}
	switch values := row["values"].(type) {
	case map[string]any:
		if q := strings.TrimSpace(asString(values["sql"])); q != "" {
			basis.Kind, basis.Query = "sql", q
		} else if q := strings.TrimSpace(asString(values["starlark"])); q != "" {
			basis.Kind, basis.Query = "starlark", q
		}
	case string:
		if q := strings.TrimSpace(values); q != "" {
			basis.Kind, basis.Query = "sql", q
		}
	}
	basis.Past = strings.EqualFold(strings.TrimSpace(asString(row["compare_with"])), "past")
	if basis.Query == "" && !basis.Past {
		return nil
	}
	return &basis
}

// measureBasis works out the readings of a finding on these rows. Running it on
// the holdout rows repeats the same measurement there. A comparison with the past
// keeps the adjustment for the other rows that the discovery rows settled, because
// a new one would hide or invent a change between the two.
func (l *Loop) measureBasis(ctx context.Context, hit *Pattern, d model.Domain, req Request, records []map[string]any, later bool) error {
	if hit.Basis == nil {
		return nil
	}
	basis := *hit.Basis
	hit.Basis = &basis
	rows := records
	if basis.Query != "" {
		plan := DiscoveryQueryPlan{Kind: basis.Kind, Measure: hit.Measure, SliceKeys: hit.SliceKeys, SQLSchema: basis.SQLSchema}
		if basis.Kind == "sql" {
			plan.SQL = basis.Query
		} else {
			plan.Starlark = basis.Query
		}
		raw, ran, err := l.queryDiscovery(ctx, plan, d, req, records)
		if err != nil {
			return fmt.Errorf("values query: %w", err)
		}
		basis.SQLSchema = ran.SQLSchema
		if rows, err = computedRows(raw, *hit); err != nil {
			return err
		}
	} else if !anyMeasure(records, hit.Measure) {
		return fmt.Errorf("no row has a number in the column %q", hit.Measure)
	}
	fields := basisTimeFields(rows, hit.Measure, d.PatternVocab.TimeFields)
	hit.computed, hit.readings = rows, rows
	if basis.Query != "" {
		orderByTime(rows, fields, d.PatternVocab.TimeFields)
	}
	if !basis.Past {
		return nil
	}
	least := computedMinRows
	if later {
		least = holdoutMinReadings
	}
	series, err := pastSeries(hit, rows, fields, d.PatternVocab.TimeFields, later)
	if err != nil {
		return err
	}
	if len(series) < least {
		return fmt.Errorf("the slice has %d points in time for %q and a comparison with its past needs %d: use days", len(series), hit.Measure, least)
	}
	hit.readings, hit.LevelShift = series, true
	hit.PValue, hit.Effect = seriesChangeTest(*hit, series, hit.Measure, d.PatternVocab.TimeFields...)
	hit.Support = len(series)
	return nil
}

// MeasureFinding works out the readings of a finding that was stored without them.
func (l *Loop) MeasureFinding(ctx context.Context, hit *Pattern, d model.Domain, req Request, records []map[string]any) error {
	if hit.Basis == nil || hit.readings != nil {
		return nil
	}
	return l.measureBasis(ctx, hit, d, req, records, false)
}

// computedRows checks what a values query returned. Every problem is reported in
// words the agent can act on.
func computedRows(raw any, hit Pattern) ([]map[string]any, error) {
	rows := findingsFromAny(raw)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if _, ok := measureValue(row, hit.Measure); !ok {
			continue
		}
		own := make(map[string]any, len(row)+1)
		for key, value := range row {
			own[key] = value
		}
		out = append(out, own)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the values query returned no number in a column named %q", hit.Measure)
	}
	matched := 0
	for _, row := range out {
		if SliceMatches(hit.Slice, row) {
			matched++
		}
	}
	if matched < 2 {
		cols := make([]string, 0, len(hit.Slice))
		for col := range hit.Slice {
			cols = append(cols, col)
		}
		sort.Strings(cols)
		return nil, fmt.Errorf("the values query returned %d rows for the slice: return the columns %s and one row for each period or record, not one total", matched, strings.Join(cols, ", "))
	}
	return out, nil
}

func anyMeasure(records []map[string]any, measure string) bool {
	for _, rec := range records {
		if _, ok := measureValue(rec, measure); ok {
			return true
		}
	}
	return false
}

// basisTimeFields finds the time column of the rows that carry the measure. The
// name can be the pack's or one the agent's query chose.
func basisTimeFields(rows []map[string]any, measure string, known []string) []string {
	carry := []map[string]any{}
	for _, row := range rows {
		if _, ok := measureValue(row, measure); ok {
			carry = append(carry, row)
		}
	}
	if len(carry) == 0 {
		return nil
	}
	fields := uniqueNonEmpty(append(append([]string{}, known...), "ts", "timestamp"))
	if stampOf(carry[0], fields) != "" {
		return fields
	}
	if field := detectTimeField(MapsToRecords(carry)); field != "" {
		return []string{field}
	}
	// A period such as 2026-03 or 2026-W09 sorts like a date.
	for _, col := range sortedColumns(carry[0]) {
		periods := 0
		for _, row := range carry {
			if looksLikePeriod(asString(row[col])) {
				periods++
			}
		}
		if periods == len(carry) {
			return []string{col}
		}
	}
	return nil
}

// timeColumn is where the tests look for the time of a row.
func timeColumn(known []string) string {
	for _, name := range known {
		if name != "" {
			return name
		}
	}
	return "ts"
}

func looksLikePeriod(text string) bool {
	if len(text) < 6 || len(text) > 10 || text[4] != '-' {
		return false
	}
	for i, r := range text {
		if (r < '0' || r > '9') && r != '-' && !(i == 5 && (r == 'W' || r == 'Q')) {
			return false
		}
	}
	return true
}

func sortedColumns(row map[string]any) []string {
	cols := make([]string, 0, len(row))
	for col := range row {
		cols = append(cols, col)
	}
	sort.Strings(cols)
	return cols
}

// orderByTime sorts computed rows and gives them the pack's time column, which is
// where every later test looks for the order.
func orderByTime(rows []map[string]any, fields, known []string) {
	if len(fields) == 0 {
		return
	}
	name := timeColumn(known)
	for _, row := range rows {
		stamp := stampOf(row, fields)
		row[name] = stamp
		if _, ok := row["ts"]; !ok {
			row["ts"] = stamp
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return asString(rows[i][name]) < asString(rows[j][name]) })
}

// pastSeries is one reading for each moment of a slice. Movement the other rows
// share, such as a weekly cycle or a busy season, is taken out when there are
// enough of them, so that what is left is the slice's own.
func pastSeries(hit *Pattern, rows []map[string]any, fields, known []string, later bool) ([]map[string]any, error) {
	if len(fields) == 0 {
		return nil, fmt.Errorf("the rows with %q have no time column, so nothing shows a change", hit.Measure)
	}
	type cell struct {
		sum float64
		n   int
	}
	stamps := map[string]bool{}
	byDay := map[string]bool{}
	inside := 0
	for _, row := range rows {
		if _, ok := measureValue(row, hit.Measure); !ok || !SliceMatches(hit.Slice, row) {
			continue
		}
		stamp := stampOf(row, fields)
		stamps[stamp], byDay[dayOf(stamp)] = true, true
		inside++
	}
	moment := func(stamp string) string { return stamp }
	if len(byDay) >= 2*computedMinRows && len(byDay)*2 <= len(stamps) {
		// Each record has a time of its own. A day is then the moment.
		moment = dayOf
	}
	own, rest := map[string]cell{}, map[string]cell{}
	for _, row := range rows {
		v, ok := measureValue(row, hit.Measure)
		stamp := stampOf(row, fields)
		if !ok || stamp == "" {
			continue
		}
		into := rest
		if SliceMatches(hit.Slice, row) {
			into = own
		}
		at := into[moment(stamp)]
		at.sum, at.n = at.sum+v, at.n+1
		into[moment(stamp)] = at
	}
	order := make([]string, 0, len(own))
	for at := range own {
		order = append(order, at)
	}
	sort.Strings(order)
	values, peers, shared := make([]float64, len(order)), make([]float64, len(order)), len(order) > 0
	for i, at := range order {
		values[i] = own[at].sum / float64(own[at].n)
		if other := rest[at]; other.n >= serialMinPeers {
			peers[i] = other.sum / float64(other.n)
		} else {
			shared = false
		}
	}
	if !later {
		hit.peers = nil
		if shared {
			if slope, _, ok := linearFit(peers, values); ok && slope > 0 {
				hit.peers = &peerFit{slope: slope, middle: meanOf(peers)}
			}
		}
	}
	if fit := hit.peers; fit != nil {
		if !shared {
			return nil, fmt.Errorf("the later rows do not have the other slices to compare with")
		}
		for i := range values {
			values[i] -= fit.slope * (peers[i] - fit.middle)
		}
	}
	name := timeColumn(known)
	out := make([]map[string]any, len(order))
	for i, at := range order {
		row := map[string]any{"ts": at, name: at, hit.Measure: values[i]}
		for col, value := range hit.Slice {
			row[col] = value
		}
		out[i] = row
	}
	return out, nil
}

// peerFit is how a slice moves with the other rows.
type peerFit struct{ slope, middle float64 }

func dayOf(stamp string) string {
	if len(stamp) > 10 && looksLikePeriod(stamp[:10]) {
		return stamp[:10]
	}
	return stamp
}

// basisHoldout measures a finding again on later rows and asks whether they show
// the same thing.
func (l *Loop) basisHoldout(ctx context.Context, cand Pattern, d model.Domain, req Request, holdout []map[string]any) (bool, Pattern, error) {
	later := cand
	if err := l.measureBasis(ctx, &later, d, req, holdout, true); err != nil {
		return false, cand, err
	}
	out := cand
	out.Support = later.Support
	plain := cand
	plain.Basis = nil
	if !cand.Basis.Past {
		out.Support = sliceSupport(cand, later.readings)
		return holdoutFindingConfirms(plain, later.readings), out, nil
	}
	if !cand.EventOver {
		return levelShiftHoldoutConfirms(plain, later.readings), out, nil
	}
	// The event ended, so later readings must be back at the slice's usual level.
	usual, peak := medianOf(seriesFromRecords(cand.readings, cand.Measure)), 0.0
	for _, v := range seriesFromRecords(cand.readings, cand.Measure) {
		peak = math.Max(peak, math.Abs(v-usual))
	}
	return math.Abs(meanOf(seriesFromRecords(later.readings, cand.Measure))-usual) < 0.5*peak, out, nil
}

// queryMakesTheDifference runs a values query on rows whose slices and times were
// dealt out at random. Nothing real is left in them, so a difference that is still
// there was written into the query: a filter on the result, a case for one slice,
// or a running total that always rises.
func (l *Loop) queryMakesTheDifference(ctx context.Context, hit Pattern, d model.Domain, req Request, records []map[string]any) bool {
	if hit.Basis == nil || hit.Basis.Query == "" {
		return false
	}
	_, effect := basisTest(hit, d.PatternVocab.TimeFields)
	same, ran := 0, 0
	for draw := int64(1); draw <= biasDraws; draw++ {
		if ctx.Err() != nil {
			break
		}
		mixed := hit
		if err := (&Loop{}).measureBasis(ctx, &mixed, d, req, dealRows(records, hit.Slice, d.PatternVocab.TimeFields, draw), false); err != nil {
			continue
		}
		ran++
		p, got := basisTest(mixed, d.PatternVocab.TimeFields)
		if p <= learning.DefaultAlpha && (got > 0) == (effect > 0) && DiscoveryEffectPasses(mixed, nil, mixed.Measure) {
			same++
		}
	}
	return ran >= 3 && same*2 > ran
}

func basisTest(hit Pattern, timeFields []string) (float64, float64) {
	scored := scoreDiscoveryFindings([]Pattern{hit}, nil, DiscoveryQueryPlan{Measure: hit.Measure, TimeFields: timeFields})
	return scored[0].PValue, scored[0].Effect
}

// dealRows gives every row a random slice and a random time from the ones its
// table has. Each is equally likely, so no slice or period has more rows either.
// A column with a different value on every row is shuffled, because it is a key.
func dealRows(records []map[string]any, slice map[string]any, timeFields []string, seed int64) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	out := make([]map[string]any, len(records))
	tables := map[string][]int{}
	for i, rec := range records {
		row := make(map[string]any, len(rec))
		for key, value := range rec {
			row[key] = value
		}
		out[i] = row
		table := asString(rec["table"])
		tables[table] = append(tables[table], i)
	}
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rows := tables[name]
		cols := map[string]bool{}
		for _, i := range rows {
			for col, value := range records[i] {
				if strings.EqualFold(col, "table") || cols[col] {
					continue
				}
				_, timed := parseHoldoutTime(value)
				for key := range slice {
					timed = timed || strings.EqualFold(key, col)
				}
				for _, field := range timeFields {
					timed = timed || strings.EqualFold(field, col)
				}
				cols[col] = timed
			}
		}
		for _, col := range sortedFlags(cols) {
			dealColumn(out, rows, col, rng)
		}
	}
	return out
}

func sortedFlags(flags map[string]bool) []string {
	var out []string
	for name, on := range flags {
		if on {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func dealColumn(rows []map[string]any, which []int, col string, rng *rand.Rand) {
	groups, order, filled := map[string][]any{}, []string{}, []int{}
	timed := false
	for _, i := range which {
		value, ok := rows[i][col]
		if !ok || value == nil {
			continue
		}
		filled = append(filled, i)
		key := asString(value)
		if _, isTime := parseHoldoutTime(value); isTime {
			timed = true
			key = dayOf(key)
		}
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], value)
	}
	if !timed && len(order) == len(filled) {
		values := make([]any, len(filled))
		for n, i := range filled {
			values[n] = rows[i][col]
		}
		rng.Shuffle(len(values), func(a, b int) { values[a], values[b] = values[b], values[a] })
		for n, i := range filled {
			rows[i][col] = values[n]
		}
		return
	}
	for _, i := range filled {
		group := groups[order[rng.Intn(len(order))]]
		rows[i][col] = group[rng.Intn(len(group))]
	}
}

// insideNormalSpread reports whether a slice differs from the others no more than
// they differ from each other. With enough rows any two stores differ for certain,
// so a small p-value does not make one of them abnormal. A slice with several
// columns is normal only when it is for every one of them, each compared with the
// others held fixed.
func insideNormalSpread(hit Pattern, records []map[string]any, measure string) (string, bool) {
	if hit.LevelShift || hit.EventOver || len(hit.Slice) == 0 {
		return "", false
	}
	compared := []string{}
	for _, col := range sortedColumns(hit.Slice) {
		fixed := map[string]any{}
		for key, value := range hit.Slice {
			if key != col {
				fixed[key] = value
			}
		}
		groups := map[string][]float64{}
		for _, rec := range records {
			v, ok := measureValue(rec, measure)
			if !ok || !SliceMatches(fixed, rec) {
				continue
			}
			value, ok := recordField(rec, col)
			if !ok || asString(value) == "" {
				continue
			}
			groups[asString(value)] = append(groups[asString(value)], v)
		}
		mine, peers := []float64{}, [][]float64{}
		for name, values := range groups {
			switch {
			case sliceValueEqual(name, hit.Slice[col]):
				mine = append(mine, values...)
			case len(values) >= 2:
				peers = append(peers, values)
			}
		}
		if len(mine) == 0 || len(peers) < minPeers {
			continue
		}
		// An average hides a short burst or a gap, so the ends are compared too.
		for _, stat := range []func([]float64) float64{meanOf, topMean, bottomMean} {
			others := make([]float64, len(peers))
			for i, values := range peers {
				others[i] = stat(values)
			}
			if standsApart(stat(mine), others) {
				return "", false
			}
		}
		compared = append(compared, col)
	}
	return strings.Join(compared, ", "), len(compared) > 0
}

func standsApart(value float64, others []float64) bool {
	middle := medianOf(others)
	gaps := make([]float64, len(others))
	for i, v := range others {
		gaps[i] = math.Abs(v - middle)
	}
	spread := math.Max(1.4826*medianOf(gaps), 0.01*math.Abs(middle))
	return math.Abs(value-middle) > normalSpread*spread
}

func medianOf(values []float64) float64 {
	sorted := append([]float64{}, values...)
	sort.Float64s(sorted)
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func topMean(values []float64) float64 { return endMean(values, true) }

func bottomMean(values []float64) float64 { return endMean(values, false) }

// endMean averages the highest or lowest twentieth of the values.
func endMean(values []float64, top bool) float64 {
	sorted := append([]float64{}, values...)
	sort.Float64s(sorted)
	n := max(1, len(sorted)/20)
	if top {
		return meanOf(sorted[len(sorted)-n:])
	}
	return meanOf(sorted[:n])
}
