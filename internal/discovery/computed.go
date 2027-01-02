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
	minPeers     = 3
	burstSpread  = 2
	// trimPeers is how many peers it takes to leave one with the same problem out, so
	// that two such slices do not hide each other.
	trimPeers = 5
	// trimMost is how many such peers are left out at most.
	trimMost = 2
	// fewPeersRatio is how many times higher or lower a slice has to be when there are
	// too few others to show how much they usually differ.
	// Otherwise the gap has to be this many times the usual movement.
	fewPeersRatio  = 2
	fewPeersSpread = 3
	// changeForOthers is how clear a change has to be before the difference from the
	// other slices counts as evidence for the same problem.
	changeForOthers = 0.001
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
	if !later && hit.PValue <= changeForOthers {
		hit.PValue = math.Min(hit.PValue, 2*differsFromOthers(*hit, rows, d.PatternVocab.TimeFields))
	}
	return nil
}

// differsFromOthers tests a slice that changed against the other slices. When it
// also lies outside their normal spread, both comparisons are evidence that
// something is wrong in it, and the caller pays for taking the better one.
func differsFromOthers(hit Pattern, rows []map[string]any, timeFields []string) float64 {
	hit.LevelShift, hit.QueryKind, hit.Query = false, discoveryKindClaim, ""
	hit.Basis = &Basis{Kind: hit.Basis.Kind, Query: hit.Basis.Query, SQLSchema: hit.Basis.SQLSchema}
	hit.readings = rows
	if _, apart := peerSpread(hit, rows, hit.Measure); !apart {
		return 1
	}
	p, effect := basisTest(hit, timeFields)
	if effect == 0 {
		return 1
	}
	return p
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
	if later && hit.peers != nil {
		// The last days of a period often have only a few of the other slices.
		full := order[:0]
		for _, at := range order {
			if rest[at].n >= serialMinPeers {
				full = append(full, at)
			}
		}
		order = full
	}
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
	compared, apart := peerSpread(hit, records, measure)
	return strings.Join(compared, ", "), len(compared) > 0 && !apart
}

// peerSpread compares a slice with its peers along each of its columns. It returns
// the columns that had peers, and whether the slice stands apart. It has to do so
// clearly on one column and at least somewhat on every other. If not, a slice such
// as one lab and one test would pass only because that test is slow in every lab.
func peerSpread(hit Pattern, records []map[string]any, measure string) ([]string, bool) {
	hit.Slice = neededColumns(hit.Slice, records, measure)
	compared, clear, all := []string{}, false, true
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
		for _, slice := range hit.alsoWrong {
			if value, ok := slice[col]; ok && len(slice) == len(hit.Slice) && sliceContains(slice, fixed) && !sliceValueEqual(asString(value), hit.Slice[col]) {
				delete(groups, asString(value))
			}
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
		if len(mine) == 0 || len(peers) == 0 {
			continue
		}
		if len(peers) < minPeers {
			if hit.QueryKind != discoveryKindClaim && hit.Mechanism != "slice_difference" {
				continue
			}
			clear = clear || farFromFew(meanOf(mine), peers, 1)
			all = all && farFromFew(meanOf(mine), peers, 0.5)
			compared = append(compared, col)
			continue
		}
		// An average hides a short burst or a gap, so the ends are compared too.
		usual := make([]float64, len(peers))
		for i, values := range peers {
			usual[i] = spreadOf(values)
		}
		somewhat := false
		for n, stat := range []func([]float64) float64{meanOf, topMean, bottomMean} {
			others := make([]float64, len(peers))
			for i, values := range peers {
				others[i] = stat(values)
			}
			// The ends of any two slices differ a little. Only a value far outside the
			// usual movement is a burst or a gap.
			if n > 0 && math.Abs(stat(mine)-medianOf(others)) < burstSpread*medianOf(usual) {
				continue
			}
			clear = clear || standsApart(stat(mine), others)
			somewhat = somewhat || drawP(stat(mine), others) <= learning.DefaultAlpha
		}
		all = all && somewhat
		compared = append(compared, col)
	}
	if !(clear && all) && len(hit.Slice) > 1 && len(compared) > 0 && onlyTogether(hit, records, measure) {
		return compared, true
	}
	return compared, clear && all
}

// neededColumns leaves out the columns that the others already settle, such as the
// store of a shelf that is in no other store. Holding one of those fixed would hide
// most of the peers.
func neededColumns(slice map[string]any, records []map[string]any, measure string) map[string]any {
	needed := make(map[string]any, len(slice))
	for col, value := range slice {
		needed[col] = value
	}
	count := func(slice map[string]any) int {
		n := 0
		for _, rec := range records {
			if _, ok := measureValue(rec, measure); ok && SliceMatches(slice, rec) {
				n++
			}
		}
		return n
	}
	// The column with the fewest values goes first, because it has the fewest peers.
	cols := sortedColumns(slice)
	values := map[string]int{}
	for _, col := range cols {
		seen := map[string]bool{}
		for _, rec := range records {
			if value, ok := recordField(rec, col); ok {
				seen[asString(value)] = true
			}
		}
		values[col] = len(seen)
	}
	sort.SliceStable(cols, func(i, j int) bool { return values[cols[i]] < values[cols[j]] })
	rows := count(slice)
	for _, col := range cols {
		if len(needed) < 2 {
			break
		}
		value := needed[col]
		delete(needed, col)
		if count(needed) != rows {
			needed[col] = value
		}
	}
	return needed
}

// onlyTogether asks whether the columns of a slice make a value together that none
// of them makes alone. What each part usually adds is taken out of every
// combination, and what is left of this one is compared with what is left of all
// the others. That says more than three vans or four products beside it can.
func onlyTogether(hit Pattern, records []map[string]any, measure string) bool {
	type cell struct {
		a, b string
		sum  float64
		n    int
	}
	cols := sortedColumns(hit.Slice)
	for _, col := range cols {
		cells, order := map[string]*cell{}, []string{}
		for _, rec := range records {
			v, ok := measureValue(rec, measure)
			if !ok {
				continue
			}
			a, b, whole := "", "", true
			for _, name := range cols {
				value, ok := recordField(rec, name)
				whole = whole && ok && asString(value) != ""
				if name == col {
					a = asString(value)
				} else {
					b += asString(value) + "\x00"
				}
			}
			if !whole {
				continue
			}
			key := a + "\x01" + b
			if SliceMatches(hit.Slice, rec) {
				key = "mine"
			}
			if cells[key] == nil {
				cells[key] = &cell{a: a, b: b}
				order = append(order, key)
			}
			cells[key].sum, cells[key].n = cells[key].sum+v, cells[key].n+1
		}
		mine := cells["mine"]
		if mine == nil {
			return false
		}
		left := func(level func(*cell) float64) (float64, []float64) {
			rows, columns, total := map[string][2]float64{}, map[string][2]float64{}, [2]float64{}
			for _, key := range order {
				if c := cells[key]; key != "mine" && c.n >= 2 {
					v := level(c)
					rows[c.a] = [2]float64{rows[c.a][0] + v, rows[c.a][1] + 1}
					columns[c.b] = [2]float64{columns[c.b][0] + v, columns[c.b][1] + 1}
					total = [2]float64{total[0] + v, total[1] + 1}
				}
			}
			// own is taken out of its row and column, so that it does not explain itself.
			rest := func(c *cell, v, own float64) (float64, bool) {
				r, k := rows[c.a], columns[c.b]
				if r[1]-own < 2 || k[1]-own < 2 {
					return 0, false
				}
				return v - (r[0]-own*v)/(r[1]-own) - (k[0]-own*v)/(k[1]-own) + (total[0]-own*v)/(total[1]-own), true
			}
			at, ok := rest(mine, level(mine), 0)
			if !ok {
				return 0, nil
			}
			others := []float64{}
			for _, key := range order {
				if c := cells[key]; key != "mine" && c.n >= 2 {
					if v, ok := rest(c, level(c), 1); ok {
						others = append(others, v)
					}
				}
			}
			return at, others
		}
		average := func(c *cell) float64 { return c.sum / float64(c.n) }
		value, others := left(average)
		if len(others) < trimPeers {
			return false
		}
		tries, p := float64(len(others)+1), plainDrawP(value, others)
		positive := average(mine) > 0
		for _, key := range order {
			positive = positive && (cells[key].n < 2 || average(cells[key]) > 0)
		}
		if positive {
			value, others = left(func(c *cell) float64 { return math.Log(average(c)) })
			p = math.Max(p, plainDrawP(value, others))
		}
		if p*tries > learning.DefaultAlpha {
			return false
		}
	}
	return true
}

// farFromFew judges a slice that has only one or two others beside it. They cannot
// show what a normal difference is, so only a large one counts. Strictness below 1 asks for that part of it.
func farFromFew(value float64, peers [][]float64, strictness float64) bool {
	for _, values := range peers {
		other := meanOf(values)
		double := value >= 0 && other >= 0 && math.Max(value, other) >= (1+strictness*(fewPeersRatio-1))*math.Min(value, other)
		if !double && math.Abs(value-other) < strictness*fewPeersSpread*spreadOf(values) {
			return false
		}
	}
	return true
}

func standsApart(value float64, others []float64) bool {
	if !outlier(value, others) {
		return false
	}
	middle := medianOf(others)
	gaps := make([]float64, len(others))
	for i, v := range others {
		gaps[i] = math.Abs(v - middle)
	}
	spread := math.Max(1.4826*medianOf(gaps), 0.01*math.Abs(middle))
	return math.Abs(value-middle) > normalSpread*spread
}

// outlier asks whether a value could be one more draw from where its peers came
// from. Sizes of places, products, and people differ in proportion, which makes a
// high value more usual than the plain spread says, so positive values have to
// stand out in proportion too. The agent picks the slice that looks worst, so the p-value is multiplied by
// the number of slices it could have picked and by the three ways they are compared.
func outlier(value float64, others []float64) bool {
	tries := float64(len(others)+1) * 3
	for cut := 0; cut < trimMost && len(others)-cut >= trimPeers; cut++ {
		far := 0
		for i, v := range others {
			if (v > others[far]) == (value > medianOf(others)) {
				far = i
			}
		}
		rest := append(append([]float64{}, others[:far]...), others[far+1:]...)
		if drawP(others[far], rest)*tries > learning.DefaultAlpha {
			break
		}
		others = rest
	}
	return drawP(value, others)*tries <= learning.DefaultAlpha
}

// drawP is the chance that one more draw from where the others came from lies as
// far out as value.
func drawP(value float64, others []float64) float64 {
	p := plainDrawP(value, others)
	logs := make([]float64, 0, len(others))
	for _, v := range others {
		if v > 0 {
			logs = append(logs, math.Log(v))
		}
	}
	if value > 0 && len(logs) == len(others) {
		// The three ways of comparing are paid for once, in the plain test.
		p = math.Max(p, plainDrawP(math.Log(value), logs)/3)
	}
	return p
}

func plainDrawP(value float64, others []float64) float64 {
	n := float64(len(others))
	if n < 2 {
		return 1
	}
	middle := meanOf(others)
	spread := spreadOf(others) * math.Sqrt(n/(n-1))
	if spread < 1e-12 {
		if math.Abs(value-middle) > 1e-9 {
			return 0
		}
		return 1
	}
	return learning.StudentTTwoSided((value-middle)/(spread*math.Sqrt(1+1/n)), n-1)
}

// outsidePeers tests the average of a slice against the averages of its peers, each
// of which counts once. It needs few readings of the slice, which is what a short
// holdout has, such as six Mondays.
func outsidePeers(hit Pattern, records []map[string]any, measure string) float64 {
	best, tries := 1.0, 0.0
	for _, col := range sortedColumns(hit.Slice) {
		groups := map[string][]float64{}
		mine := []float64{}
		for _, rec := range records {
			v, ok := measureValue(rec, measure)
			if !ok {
				continue
			}
			if SliceMatches(hit.Slice, rec) {
				mine = append(mine, v)
				continue
			}
			fits := true
			for key, want := range hit.Slice {
				if key != col {
					fits = fits && SliceMatches(map[string]any{key: want}, rec)
				}
			}
			if value, ok := recordField(rec, col); fits && ok && asString(value) != "" {
				groups[asString(value)] = append(groups[asString(value)], v)
			}
		}
		others := []float64{}
		for _, values := range groups {
			if len(values)*2 >= len(mine) {
				others = append(others, meanOf(values))
			}
		}
		if len(mine) < 2 || len(others) <= minPeers {
			continue
		}
		tries++
		best = math.Min(best, drawP(meanOf(mine), others))
	}
	return math.Min(1, best*math.Max(tries, 1))
}

// farOutside reports whether a computed value lies far outside what is usual for
// it, with enough other slices to know. The effect size divides a gap by the
// movement between single records, which is large for a share or a count, so it calls
// a real gap small when the value is almost the same everywhere else.
func farOutside(hit Pattern, records []map[string]any, measure string) bool {
	if hit.Basis == nil || hit.LevelShift || hit.PValue > changeForOthers || outsidePeers(hit, records, measure) > learning.DefaultAlpha {
		return false
	}
	_, apart := peerSpread(hit, records, measure)
	return apart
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
