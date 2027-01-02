package discovery

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
)

// FindingCheck is one verification stage and why it passed or failed.
type FindingCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Reason string `json:"reason,omitempty"`
}

// FindingVerdict is the multi-dimensional check run before a finding is kept.
type FindingVerdict struct {
	Passed  bool
	Reasons []string
	Checks  []FindingCheck
}

var leakColumns = map[string]bool{
	"label": true, "labels": true, "planted": true, "ground_truth": true,
	"oracle": true, "answer": true, "expected": true, "gold": true,
}

// VerifyFinding tests a candidate against confounders, data-quality artifacts,
// out-of-sample stability, a placebo shuffle, and query faithfulness. It reads
// only the records the agents were given.
func VerifyFinding(hit Pattern, records []map[string]any, plan DiscoveryQueryPlan) FindingVerdict {
	records = hit.over(records)
	measure := first(hit.Measure, plan.Measure)
	timeFields := plan.TimeFields
	if len(timeFields) == 0 {
		if field := detectTimeField(MapsToRecords(records)); field != "" {
			timeFields = []string{field}
		}
	}
	if !hit.EventOver {
		hit.EventOver = endedEvent(hit, records, measure, timeFields...)
	}
	verdict := FindingVerdict{Passed: true}
	add := func(name string, passed bool, reason string) {
		verdict.Checks = append(verdict.Checks, FindingCheck{Name: name, Passed: passed, Reason: reason})
		if !passed {
			verdict.Passed = false
			if reason != "" {
				verdict.Reasons = append(verdict.Reasons, reason)
			}
		}
	}

	if ok, reason := QueryTestsHypothesis(hit, plan, timeFields); !ok {
		add("faithfulness", false, reason)
	} else {
		add("faithfulness", true, "")
	}
	if ok, reason := dataQualityArtifact(hit, records, measure); !ok {
		add("data_quality", false, reason)
	} else {
		add("data_quality", true, "")
	}
	if testedSeriesChange(hit) && changeKind(hit.Mechanism) == "swing" {
		// The checks below compare averages, which a change in swings leaves alone.
		return verdict
	}
	if ok, reason := confounderExplains(hit, records, measure, timeFields); !ok {
		add("confounder", false, reason)
	} else {
		add("confounder", true, reason)
	}
	if ok, reason := outOfSampleStable(hit, records, measure, timeFields); !ok {
		add("out_of_sample", false, reason)
	} else {
		add("out_of_sample", true, "")
	}
	if ok, reason := placeboSurvives(hit, records, measure); !ok {
		add("placebo", false, reason)
	} else {
		add("placebo", true, "")
	}
	// A pack check says itself what is abnormal in its field, such as no sale for a day.
	if cols, normal := insideNormalSpread(hit, records, measure); normal && hit.Path != discoveryPathDetector {
		add("normal_spread", false, "the others differ from each other as much as this one differs from them (compared by "+cols+"), so it looks like a usual difference; if it changed, compare it with its own past, and if a part of it is much worse, such as one weekday or one value of another column, test that part")
	} else {
		add("normal_spread", true, "")
	}
	return verdict
}

// QueryTestsHypothesis reports whether a generated query actually tests the
// stated slice, measure, and mechanism. A claim with no query is tested by the
// engine itself, so it is faithful by construction.
func QueryTestsHypothesis(hit Pattern, plan DiscoveryQueryPlan, timeFields []string) (bool, string) {
	query := strings.TrimSpace(hit.Query)
	kind := hit.QueryKind
	if query == "" {
		query = strings.TrimSpace(DiscoveryPlanQuery(plan))
		if kind == "" {
			kind = plan.Kind
		}
	}
	if query == "" || kind == discoveryKindClaim || kind == "tool" {
		return true, ""
	}
	lower := strings.ToLower(query)
	measure := strings.ToLower(strings.TrimSpace(first(hit.Measure, plan.Measure)))
	if measure != "" && !strings.Contains(lower, measure) && !strings.Contains(lower, "measure") && !strings.Contains(lower, "metric") {
		return false, "the query never reads the measure " + measure
	}
	if len(hit.Slice) > 0 {
		mentioned := false
		for key, value := range hit.Slice {
			if strings.Contains(lower, strings.ToLower(key)) || strings.Contains(lower, strings.ToLower(asString(value))) {
				mentioned = true
				break
			}
		}
		if !mentioned && (strings.Contains(lower, "slice_keys") || strings.Contains(lower, "group_by") || strings.Contains(lower, "group by")) {
			mentioned = true
		}
		if !mentioned {
			return false, "the query never names the slice it claims to test"
		}
	}
	if kind == "sql" && !strings.Contains(lower, "from") && !strings.Contains(lower, "records") {
		return false, "the SQL does not read the records"
	}
	if kind == "starlark" && !strings.Contains(lower, "records") {
		return false, "the Starlark script does not read the records"
	}
	if changeKind(hit.Mechanism) != "" || hit.LevelShift {
		timed := false
		for _, field := range append(append([]string{}, timeFields...), "ts", "timestamp", "time", "date", "before", "after", "onset") {
			if field != "" && strings.Contains(lower, strings.ToLower(field)) {
				timed = true
				break
			}
		}
		if !timed {
			return false, "a change over time is claimed, but the query never reads time"
		}
	}
	return true, ""
}

func confounderExplains(hit Pattern, records []map[string]any, measure string, timeFields []string) (bool, string) {
	if measure == "" || len(records) == 0 {
		return true, ""
	}
	baseIn, baseRest := splitMeasure(hit, records, measure)
	if len(baseIn) < 2 || len(baseRest) < 2 {
		return true, ""
	}
	base := math.Abs(meanOf(baseIn) - meanOf(baseRest))
	if base == 0 {
		return true, ""
	}
	for _, field := range calendarFields(records, timeFields, measure) {
		if stratifiedEffectVanishes(hit, records, measure, field, base) {
			return false, "the slice difference is explained by the calendar column " + field
		}
	}
	vanished, skip := seasonalEffectVanishes(hit, records, measure, timeFields, base)
	if vanished {
		return false, "the slice difference is explained by seasonality"
	}
	if skip != "" {
		return true, skip
	}
	return true, ""
}

func calendarFields(records []map[string]any, timeFields []string, measure string) []string {
	timeSet := map[string]bool{}
	for _, field := range timeFields {
		timeSet[strings.ToLower(field)] = true
	}
	counts := map[string]map[string]int{}
	for _, rec := range records {
		for key, value := range rec {
			lk := strings.ToLower(key)
			if leakColumns[lk] || skipHoldoutColumn(key) || timeSet[lk] || looksLikeTimeKey(key) {
				continue
			}
			if counts[key] == nil {
				counts[key] = map[string]int{}
			}
			counts[key][asString(value)]++
		}
	}
	var out []string
	for key, vals := range counts {
		if len(vals) < 2 || len(vals) > 8 {
			continue
		}
		if key == measure {
			continue
		}
		if calendarName(key) || (flagLike(vals) && commonShock(records, key, timeFields)) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

func flagLike(vals map[string]int) bool {
	if len(vals) > 3 {
		return false
	}
	for name := range vals {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "0", "1", "true", "false", "yes", "no", "":
		default:
			return false
		}
	}
	return true
}

func calendarName(key string) bool {
	k := strings.ToLower(key)
	for _, token := range []string{"holiday", "promo", "promotion", "season", "weekend", "calendar", "event_flag"} {
		if strings.Contains(k, token) {
			return true
		}
	}
	return false
}

func commonShock(records []map[string]any, field string, timeFields []string) bool {
	if len(timeFields) == 0 {
		return false
	}
	byTime := map[string]map[string]int{}
	for _, rec := range records {
		stamp := stampOf(rec, timeFields)
		if stamp == "" {
			continue
		}
		if byTime[stamp] == nil {
			byTime[stamp] = map[string]int{}
		}
		byTime[stamp][asString(rec[field])]++
	}
	if len(byTime) < 2 {
		return false
	}
	aligned, total := 0, 0
	for _, vals := range byTime {
		total++
		best := 0
		n := 0
		for _, c := range vals {
			n += c
			if c > best {
				best = c
			}
		}
		if n > 0 && float64(best)/float64(n) >= 0.9 {
			aligned++
		}
	}
	return total > 0 && float64(aligned)/float64(total) >= 0.8
}

func stratifiedEffectVanishes(hit Pattern, records []map[string]any, measure, field string, base float64) bool {
	strata := map[string][]map[string]any{}
	for _, rec := range records {
		strata[asString(rec[field])] = append(strata[asString(rec[field])], rec)
	}
	kept, checked := 0, 0
	for _, rows := range strata {
		in, rest := splitMeasure(hit, rows, measure)
		if len(in) < 2 || len(rest) < 2 {
			continue
		}
		checked++
		effect := math.Abs(meanOf(in) - meanOf(rest))
		if effect >= 0.5*base && learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff) {
			kept++
		}
	}
	return checked > 0 && kept == 0
}

func seasonalEffectVanishes(hit Pattern, records []map[string]any, measure string, timeFields []string, base float64) (bool, string) {
	if len(timeFields) == 0 {
		return false, ""
	}
	type point struct {
		in  bool
		val float64
		key string
	}
	var pts []point
	restSum := map[string]float64{}
	restN := map[string]int{}
	sliceN := map[string]int{}
	for _, rec := range records {
		val, ok := measureValue(rec, measure)
		if !ok {
			continue
		}
		stamp := stampOf(rec, timeFields)
		at, parsed := parseHoldoutTime(stamp)
		if !parsed {
			continue
		}
		key := fmt.Sprintf("%d-%d", at.Weekday(), at.Hour())
		in := SliceMatches(hit.Slice, rec)
		pts = append(pts, point{in: in, val: val, key: key})
		if in {
			sliceN[key]++
			continue
		}
		restSum[key] += val
		restN[key]++
	}
	overlap := 0
	for key, n := range sliceN {
		if n > 0 && restN[key] > 0 {
			overlap++
		}
	}
	if overlap < 2 {
		return false, "seasonality check skipped: too few time buckets contain both the slice and the other rows"
	}
	in, rest := []float64{}, []float64{}
	for _, pt := range pts {
		if sliceN[pt.key] == 0 || restN[pt.key] == 0 {
			continue
		}
		resid := pt.val - restSum[pt.key]/float64(restN[pt.key])
		if pt.in {
			in = append(in, resid)
		} else {
			rest = append(rest, resid)
		}
	}
	if len(in) < 2 || len(rest) < 2 {
		return false, "seasonality check skipped: too few overlapping rows remain after the baseline"
	}
	resid := math.Abs(meanOf(in) - meanOf(rest))
	return resid < 0.5*base && !learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff), ""
}

func dataQualityArtifact(hit Pattern, records []map[string]any, measure string) (bool, string) {
	if measure == "" {
		return true, ""
	}
	if unitMismatch(hit, records) {
		return false, "the slice and the rest use different units of measure"
	}
	if duplicateArtifact(hit, records, measure) {
		return false, "duplicate rows create the slice difference"
	}
	if missingnessArtifact(hit, records, measure) {
		return false, "missing measure values create the slice difference"
	}
	return true, ""
}

func unitMismatch(hit Pattern, records []map[string]any) bool {
	unitKey := ""
	for _, rec := range records {
		for key := range rec {
			lk := strings.ToLower(key)
			if lk == "unit" || lk == "uom" || lk == "units" || strings.HasSuffix(lk, "_unit") || strings.HasSuffix(lk, "_uom") {
				unitKey = key
				break
			}
		}
		if unitKey != "" {
			break
		}
	}
	if unitKey != "" {
		inUnits, restUnits := map[string]int{}, map[string]int{}
		for _, rec := range records {
			unit := asString(rec[unitKey])
			if unit == "" {
				continue
			}
			if SliceMatches(hit.Slice, rec) {
				inUnits[unit]++
			} else {
				restUnits[unit]++
			}
		}
		inMaj, restMaj := majorityKey(inUnits), majorityKey(restUnits)
		return inMaj != "" && restMaj != "" && inMaj != restMaj
	}
	return false
}

func duplicateArtifact(hit Pattern, records []map[string]any, measure string) bool {
	seen := map[string]int{}
	dupSlice := 0
	sliceN := 0
	for _, rec := range records {
		fp := rowFingerprint(rec)
		seen[fp]++
		if SliceMatches(hit.Slice, rec) {
			sliceN++
			if seen[fp] > 1 {
				dupSlice++
			}
		}
	}
	if sliceN == 0 || float64(dupSlice)/float64(sliceN) < 0.2 {
		return false
	}
	deduped := dedupeRows(records)
	in, rest := splitMeasure(hit, records, measure)
	din, drest := splitMeasure(hit, deduped, measure)
	if len(in) < 2 || len(rest) < 2 || len(din) < 2 || len(drest) < 2 {
		return len(din) < 2
	}
	before := math.Abs(meanOf(in) - meanOf(rest))
	after := math.Abs(meanOf(din) - meanOf(drest))
	return before > 0 && after < 0.5*before
}

func missingnessArtifact(hit Pattern, records []map[string]any, measure string) bool {
	inMiss, inN, restMiss, restN := 0, 0, 0, 0
	for _, rec := range records {
		_, ok := measureValue(rec, measure)
		if SliceMatches(hit.Slice, rec) {
			inN++
			if !ok {
				inMiss++
			}
			continue
		}
		restN++
		if !ok {
			restMiss++
		}
	}
	if inN == 0 || restN == 0 {
		return false
	}
	inRate := float64(inMiss) / float64(inN)
	restRate := float64(restMiss) / float64(restN)
	if inRate < restRate+0.3 {
		return false
	}
	in, rest := splitMeasure(hit, records, measure)
	return len(in) < 2 || !learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff)
}

func outOfSampleStable(hit Pattern, records []map[string]any, measure string, timeFields []string) (bool, string) {
	if hit.EventOver {
		return true, ""
	}
	rows := MapsToRecords(records)
	if split, ok := splitChronological(rows, firstTimeField(timeFields, rows)); ok {
		hold := RecordsToHoldout(split.Holdout)
		if holdoutHasSlice(hit, hold, measure) && !effectHolds(hit, records, hold, measure) {
			return false, "the slice difference does not hold on the later time window"
		}
	}
	entity := detectEntityKey(rows)
	if entity != "" && hit.Slice[entity] == nil {
		if split, ok := splitEntityGrouped(rows, entity); ok {
			hold := RecordsToHoldout(split.Holdout)
			if holdoutHasSlice(hit, hold, measure) && !effectHolds(hit, records, hold, measure) {
				return false, "the slice difference does not hold on held-out " + entity + " groups"
			}
		}
	}
	return true, ""
}

func placeboSurvives(hit Pattern, records []map[string]any, measure string) (bool, string) {
	in, rest := splitMeasure(hit, records, measure)
	if len(in) < 2 || len(rest) < 2 {
		if hit.LevelShift {
			return true, ""
		}
		return true, ""
	}
	p := learning.PermutationMeanDiff(in, rest, 99, 0)
	if p > learning.DefaultAlpha {
		return false, "a placebo shuffle of the slice labels keeps an effect this large"
	}
	return true, ""
}

func effectHolds(hit Pattern, discovery, holdout []map[string]any, measure string) bool {
	in, rest := splitMeasure(hit, holdout, measure)
	if len(in) < 2 || len(rest) < 2 {
		return false
	}
	baseIn, baseRest := splitMeasure(hit, discovery, measure)
	if len(baseIn) >= 2 && len(baseRest) >= 2 && (meanOf(in) > meanOf(rest)) != (meanOf(baseIn) > meanOf(baseRest)) {
		return false
	}
	return learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff)
}

func holdoutHasSlice(hit Pattern, records []map[string]any, measure string) bool {
	in, rest := splitMeasure(hit, records, measure)
	return len(in) >= 2 && len(rest) >= 2
}

func firstTimeField(timeFields []string, rows []Record) string {
	for _, field := range timeFields {
		if field != "" {
			return field
		}
	}
	return detectTimeField(rows)
}

func majorityKey(counts map[string]int) string {
	best, n := "", 0
	for key, c := range counts {
		if c > n || (c == n && (best == "" || key < best)) {
			best, n = key, c
		}
	}
	return best
}

func rowFingerprint(rec map[string]any) string {
	keys := make([]string, 0, len(rec))
	for key := range rec {
		if leakColumns[strings.ToLower(key)] {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+asString(rec[key]))
	}
	return strings.Join(parts, "|")
}

func dedupeRows(records []map[string]any) []map[string]any {
	seen := map[string]bool{}
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		fp := rowFingerprint(rec)
		if seen[fp] {
			continue
		}
		seen[fp] = true
		out = append(out, rec)
	}
	return out
}

// RedactVerifierView copies records without planted-label columns, so a leak
// test can show the verifier never needed those fields.
func RedactVerifierView(records []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		row := map[string]any{}
		for key, value := range rec {
			if leakColumns[strings.ToLower(key)] {
				continue
			}
			row[key] = value
		}
		out = append(out, row)
	}
	return out
}
