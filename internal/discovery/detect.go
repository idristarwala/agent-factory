package discovery

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/changepoint"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func detectRecords(records []map[string]any, vocab model.PatternVocab) []Pattern {
	var found []Pattern
	found = append(found, DetectDeclared(records, vocab)...)
	if len(found) == 0 {
		found = append(found, DetectCompared(records)...)
	}
	if len(found) == 0 {
		found = append(found, detectSeriesShifts(records)...)
	}
	return found
}

func detectSeriesShifts(records []map[string]any) []Pattern {
	if len(records) == 0 {
		return nil
	}
	cats := map[string]map[string]int{}
	nums := map[string]int{}
	for _, rec := range records {
		for key, value := range rec {
			if key == "id" || key == "table" || key == "ts" || key == "timestamp" {
				continue
			}
			if _, err := parseMaybeFloat(value); err == nil && asString(value) != "" {
				if _, isNum := value.(float64); isNum || looksNumeric(value) {
					nums[key]++
					continue
				}
			}
			if cats[key] == nil {
				cats[key] = map[string]int{}
			}
			cats[key][asString(value)]++
		}
	}
	groupBy := []string{}
	for key := range cats {
		groupBy = append(groupBy, key)
	}
	if len(groupBy) == 0 {
		groupBy = []string{"table"}
	}
	var found []Pattern
	for metric := range nums {
		vocab := model.PatternVocab{
			TimeFields: []string{"ts", "timestamp"},
			Detectors: []model.PatternDetector{
				{Mechanism: "zero_run", GroupBy: groupBy, Metric: metric, Rule: "zero_run", MinRun: 24},
				{Mechanism: "mean_shift", GroupBy: groupBy, Metric: metric, Rule: "mean_shift", Threshold: 3, MinRun: 8},
			},
		}
		found = append(found, DetectDeclared(records, vocab)...)
	}
	return found
}

func looksNumeric(v any) bool {
	_, err := parseMaybeFloat(v)
	return err == nil
}

func DetectCompared(records []map[string]any) []Pattern {
	recs := recordsFromAny(records)
	opt := Options{MinSupport: 2, Measure: comparedMeasure(records)}
	if opt.Measure == "" {
		opt.Outcome = comparedOutcome(recs)
	}
	if opt.Measure == "" && opt.Outcome == "" {
		return nil
	}
	compared, err := Compare(recs, opt)
	if err != nil {
		return nil
	}
	out := make([]Pattern, 0, len(compared.Candidates))
	for _, cand := range compared.Candidates {
		slice := map[string]any{}
		for k, v := range cand.Slice.Dimensions {
			slice[k] = v
		}
		out = append(out, Pattern{
			Mechanism: first(cand.Mechanism, "slice_difference"),
			Slice:     slice,
			Support:   cand.Support,
			PValue:    cand.PValue,
			Effect:    cand.EffectSize,
			Measure:   first(opt.Measure, opt.Outcome),
		})
	}
	return out
}

// comparedMeasure is the numeric column with the strongest lead, or none.
func comparedMeasure(records []map[string]any) string {
	measure := inferMeasure(Request{}, records, model.PatternVocab{})
	if len(seriesFromRecords(records, measure)) == 0 {
		return ""
	}
	return measure
}

// comparedOutcome is the first column that holds only yes-or-no values.
func comparedOutcome(records []Record) string {
	good, bad := map[string]map[bool]bool{}, map[string]bool{}
	for _, rec := range records {
		for key, value := range rec.Fields {
			if value == nil || key == "id" {
				continue
			}
			hit, ok := truthy(value)
			if !ok {
				bad[key] = true
				continue
			}
			if good[key] == nil {
				good[key] = map[bool]bool{}
			}
			good[key][hit] = true
		}
	}
	names := []string{}
	for key, seen := range good {
		if !bad[key] && len(seen) == 2 {
			names = append(names, key)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func DetectDeclared(records []map[string]any, vocab model.PatternVocab) []Pattern {
	if len(vocab.Detectors) == 0 {
		return nil
	}
	timeFields := vocab.TimeFields
	if len(timeFields) == 0 {
		timeFields = []string{"ts", "timestamp"}
	}
	var found []Pattern
	for _, det := range vocab.Detectors {
		groupBy := det.GroupBy
		if len(groupBy) == 0 {
			groupBy = vocab.SliceKeys
		}
		metric := det.Metric
		if metric == "" {
			metric = vocab.DataMappings["value"]
		}
		grouped := map[string][]map[string]any{}
		for _, rec := range records {
			keyParts := make([]string, 0, len(groupBy))
			for _, field := range groupBy {
				keyParts = append(keyParts, asString(rec[field]))
			}
			key := strings.Join(keyParts, "|")
			grouped[key] = append(grouped[key], rec)
		}
		keys := make([]string, 0, len(grouped))
		for key := range grouped {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			items := grouped[key]
			sort.SliceStable(items, func(i, j int) bool {
				return stampOf(items[i], timeFields) < stampOf(items[j], timeFields)
			})
			hit := applyGenericRule(det.Rule, items, metric, det.Threshold, det.MinRun, timeFields)
			if hit == nil {
				continue
			}
			hit.pValue = detectorPValue(det, metric, key, grouped, hit)
			slice := map[string]any{}
			parts := strings.Split(key, "|")
			for i, field := range groupBy {
				if i < len(parts) && parts[i] != "" {
					slice[field] = parts[i]
				}
			}
			found = append(found, Pattern{
				Mechanism: det.Mechanism,
				Slice:     slice,
				Onset:     hit.onset,
				Support:   hit.support,
				PValue:    hit.pValue,
				Effect:    hit.effect,
			})
		}
	}
	return found
}

type ruleHit struct {
	onset   string
	support int
	// at is the row the change starts on, for rules that find one.
	at     int
	pValue float64
	effect float64
}

func applyGenericRule(rule string, items []map[string]any, metric string, threshold float64, minRun int, timeFields []string) *ruleHit {
	if minRun <= 0 {
		minRun = 3
	}
	type known struct {
		row   map[string]any
		value float64
	}
	var rows []known
	for _, item := range items {
		if metric == "" {
			continue
		}
		if _, ok := item[metric]; !ok {
			continue
		}
		rows = append(rows, known{row: item, value: asFloatVal(item[metric])})
	}
	switch rule {
	case "zero_run":
		run := 0
		onset := ""
		sawNonZero := false
		for _, item := range rows {
			if item.value == 0 {
				if !sawNonZero {
					continue
				}
				if run == 0 {
					onset = stampOf(item.row, timeFields)
				}
				run++
				if run >= minRun {
					return &ruleHit{onset: onset, support: run, effect: float64(run)}
				}
			} else {
				sawNonZero = true
				run = 0
			}
		}
	case "threshold_cross":
		hits := 0
		onset := ""
		for _, item := range rows {
			if item.value >= threshold {
				if hits == 0 {
					onset = stampOf(item.row, timeFields)
				}
				hits++
			}
		}
		if hits >= minRun {
			return &ruleHit{onset: onset, support: hits, effect: float64(hits)}
		}
	case "mean_shift":
		if len(rows) < max(minRun*2, 4) {
			return nil
		}
		split := len(rows) / 2
		first, last := 0.0, 0.0
		for _, item := range rows[:split] {
			first += item.value
		}
		for _, item := range rows[split:] {
			last += item.value
		}
		first /= float64(split)
		last /= float64(len(rows) - split)
		delta := last - first
		need := threshold
		if need <= 0 {
			need = 1
		}
		if abs(delta) >= need {
			// The halves say that the level moved. It seldom moved in the middle, so
			// the start is the best change point. The p-value pays for that search.
			values := make([]float64, len(rows))
			for i, item := range rows {
				values[i] = item.value
			}
			if at := bestSplit(values); at > 0 {
				split, delta = at, meanOf(values[at:])-meanOf(values[:at])
			}
			return &ruleHit{at: split, onset: stampOf(rows[split].row, timeFields), support: len(rows), effect: delta}
		}
	case "cluster_count":
		need := minRun
		if threshold > 0 {
			need = int(threshold)
		}
		if len(items) >= need {
			return &ruleHit{onset: stampOf(items[0], timeFields), support: len(items), effect: float64(len(items))}
		}
	case "pelt_level", "pelt_slope", "pelt_seasonality", "pelt_variance", "pelt_intermittency":
		values := make([]float64, len(rows))
		for i, item := range rows {
			values[i] = item.value
		}
		period := 7
		regs := changepoint.DetectRegimes(values, period, 4)
		want := strings.TrimPrefix(rule, "pelt_")
		for _, reg := range regs {
			if want == "level" && reg.Kind != "level" {
				continue
			}
			if want != "level" && reg.Kind != want {
				continue
			}
			onset := ""
			if reg.Index >= 0 && reg.Index < len(rows) {
				onset = stampOf(rows[reg.Index].row, timeFields)
			}
			return &ruleHit{at: reg.Index, onset: onset, support: len(rows) - reg.Index, effect: reg.Effect}
		}
		return nil
	case "residual_bias":
		if len(rows) < max(minRun, 3) {
			return nil
		}
		sum := 0.0
		for _, item := range rows {
			sum += item.value
		}
		mean := sum / float64(len(rows))
		if abs(mean) >= threshold {
			return &ruleHit{onset: stampOf(rows[0].row, timeFields), support: len(rows), effect: mean}
		}
	}
	return nil
}

func stampOf(row map[string]any, timeFields []string) string {
	for _, field := range timeFields {
		if v := asString(row[field]); v != "" {
			return v
		}
	}
	return ""
}

func holdoutSupports(p Pattern, holdout []map[string]any) bool {
	return holdoutSupportsVocab(p, holdout, model.PatternVocab{})
}

func holdoutSupportsVocab(p Pattern, holdout []map[string]any, vocab model.PatternVocab) bool {
	return holdoutSupportsFound(p, holdout, detectRecords(holdout, vocab))
}

func holdoutSupportsFound(p Pattern, holdout []map[string]any, found []Pattern) bool {
	if len(holdout) == 0 {
		return false
	}
	for _, hit := range found {
		if hit.Mechanism != p.Mechanism {
			continue
		}
		if sliceContains(hit.Slice, p.Slice) || sliceContains(p.Slice, hit.Slice) {
			if !queryHitSignificant(hit) {
				continue
			}
			if p.Effect != 0 && hit.Effect != 0 && (p.Effect > 0) != (hit.Effect > 0) {
				continue
			}
			if holdoutFindingConfirms(p, holdout) {
				return true
			}
		}
	}
	if holdoutFindingConfirms(p, holdout) {
		return true
	}
	return p.Mechanism == "zero_run" && holdoutHasZeroRun(p, holdout)
}

// holdoutHasZeroRun looks for an unbroken run of zeros in the measure itself. A
// zero in another column, or text that does not parse, says nothing about it.
func holdoutHasZeroRun(p Pattern, holdout []map[string]any) bool {
	measure := strings.TrimSpace(p.Measure)
	if measure == "" || !holdoutHasField(holdout, measure) {
		measure = inferHoldoutMeasure(p, holdout)
	}
	if measure == "" {
		return false
	}
	values, _ := sliceSeries(p, holdout, measure)
	run, longest := 0, 0
	for _, v := range values {
		if v != 0 {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest >= 8 && longest*2 >= len(values)
}

func HoldoutEffectAgrees(p Pattern, holdout []map[string]any) bool {
	if len(p.Slice) == 0 {
		return false
	}
	if p.LevelShift && p.readings == nil && changeKind(p.Mechanism) == "swing" {
		return swingAgrees(p, holdout)
	}
	in, out := []float64{}, []float64{}
	measure := strings.TrimSpace(p.Measure)
	if measure == "" || !holdoutHasField(holdout, measure) {
		measure = inferHoldoutMeasure(p, holdout)
	}
	if measure == "" {
		return false
	}
	for _, rec := range holdout {
		val, ok := measureValue(rec, measure)
		if !ok {
			continue
		}
		match := true
		for k, v := range p.Slice {
			if asString(rec[k]) != asString(v) {
				match = false
				break
			}
		}
		if match {
			in = append(in, val)
		} else {
			out = append(out, val)
		}
	}
	if len(in) < 2 {
		return false
	}
	if p.LevelShift || len(out) < 2 {
		return levelShiftHoldoutConfirms(p, holdout)
	}
	// Two ordinary averages always differ a little, and half the time in the right
	// direction. The difference must be significant and large enough to matter.
	tested := p
	tested.Measure = measure
	if discoverySlicePValue(tested, holdout, measure) > learning.DefaultAlpha || !learning.PassesEffectSize(in, out, learning.DefaultEffectD, learning.DefaultCliff) {
		return false
	}
	effect := meanOf(in) - meanOf(out)
	if effect == 0 {
		return false
	}
	if p.Effect != 0 && (effect > 0) != (p.Effect > 0) {
		return false
	}
	return true
}

func holdoutHasField(holdout []map[string]any, field string) bool {
	for _, rec := range holdout {
		if _, ok := rec[field]; ok {
			return true
		}
	}
	return false
}

func inferHoldoutMeasure(p Pattern, holdout []map[string]any) string {
	preferred := []string{"sales_qty", "value", "actual_lead_hours", "ticket_count", "delay_days", "on_hand"}
	for _, key := range preferred {
		if _, sliced := p.Slice[key]; sliced {
			continue
		}
		if holdoutHasField(holdout, key) {
			return key
		}
	}
	keys := map[string]bool{}
	for _, rec := range holdout {
		for key, value := range rec {
			if key == "id" || key == "table" || key == "ts" || key == "timestamp" {
				continue
			}
			if _, ok := p.Slice[key]; ok {
				continue
			}
			if _, err := parseMaybeFloat(value); err == nil {
				keys[key] = true
			}
		}
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	if len(ordered) == 0 {
		return ""
	}
	return ordered[0]
}

// parseMaybeFloat reads a whole cell as a finite number. "2026-01-15" and
// "1001-RED" start with digits but are not numbers.
func parseMaybeFloat(v any) (float64, error) {
	switch t := v.(type) {
	case float64, int, int64:
		return finiteFloat(asFloatVal(t))
	default:
		f, err := strconv.ParseFloat(asString(v), 64)
		if err != nil {
			return 0, err
		}
		return finiteFloat(f)
	}
}

func finiteFloat(f float64) (float64, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("not a finite number")
	}
	return f, nil
}

// codeLikeNumber reports text that parses as a number but would lose digits or
// meaning as one, such as "007" or "1e3".
func codeLikeNumber(v any) bool {
	text, ok := v.(string)
	return ok && !plainNumericText(strings.TrimSpace(text))
}

func sliceContains(have, want map[string]any) bool {
	for k, v := range want {
		if asString(have[k]) != asString(v) {
			return false
		}
	}
	return true
}
