package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/changepoint"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func detectRecords(records []map[string]any, vocab model.PatternVocab) []detectedPattern {
	var found []detectedPattern
	found = append(found, detectDeclared(records, vocab)...)
	if len(found) == 0 {
		found = append(found, detectCompared(records)...)
	}
	if len(found) == 0 {
		found = append(found, detectSeriesShifts(records)...)
	}
	return found
}

func detectSeriesShifts(records []map[string]any) []detectedPattern {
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
	var found []detectedPattern
	for metric := range nums {
		vocab := model.PatternVocab{
			TimeFields: []string{"ts", "timestamp"},
			Detectors: []model.PatternDetector{
				{Mechanism: "zero_run", GroupBy: groupBy, Metric: metric, Rule: "zero_run", MinRun: 24},
				{Mechanism: "mean_shift", GroupBy: groupBy, Metric: metric, Rule: "mean_shift", Threshold: 3, MinRun: 8},
			},
		}
		found = append(found, detectDeclared(records, vocab)...)
	}
	return found
}

func looksNumeric(v any) bool {
	switch v.(type) {
	case float64, int, int64:
		return true
	default:
		_, err := parseMaybeFloat(v)
		return err == nil && asString(v) != ""
	}
}

func detectCompared(records []map[string]any) []detectedPattern {
	recs := recordsFromAny(records)
	compared, err := discovery.Compare(recs, discovery.Options{MinSupport: 2})
	if err != nil {
		return nil
	}
	out := make([]detectedPattern, 0, len(compared.Candidates))
	for _, cand := range compared.Candidates {
		slice := map[string]any{}
		for k, v := range cand.Slice.Dimensions {
			slice[k] = v
		}
		out = append(out, detectedPattern{
			Mechanism: first(cand.Mechanism, "slice_difference"),
			Slice:     slice,
			Support:   cand.Support,
			PValue:    cand.PValue,
			Effect:    cand.EffectSize,
		})
	}
	return out
}

func detectDeclared(records []map[string]any, vocab model.PatternVocab) []detectedPattern {
	if len(vocab.Detectors) == 0 {
		return nil
	}
	timeFields := vocab.TimeFields
	if len(timeFields) == 0 {
		timeFields = []string{"ts", "timestamp"}
	}
	var found []detectedPattern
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
		for key, items := range grouped {
			sort.Slice(items, func(i, j int) bool {
				return stampOf(items[i], timeFields) < stampOf(items[j], timeFields)
			})
			hit := applyGenericRule(det.Rule, items, metric, det.Threshold, det.MinRun, timeFields)
			if hit == nil {
				continue
			}
			slice := map[string]any{}
			parts := strings.Split(key, "|")
			for i, field := range groupBy {
				if i < len(parts) && parts[i] != "" {
					slice[field] = parts[i]
				}
			}
			found = append(found, detectedPattern{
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
	pValue  float64
	effect  float64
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
					return &ruleHit{onset: onset, support: run, pValue: seriesPValue(run, len(rows)), effect: float64(run)}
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
			return &ruleHit{onset: onset, support: hits, pValue: seriesPValue(hits, len(rows)), effect: float64(hits)}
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
			return &ruleHit{onset: stampOf(rows[split].row, timeFields), support: len(rows), pValue: seriesPValue(len(rows)/2, len(rows)), effect: delta}
		}
	case "cluster_count":
		need := minRun
		if threshold > 0 {
			need = int(threshold)
		}
		if len(items) >= need {
			return &ruleHit{onset: stampOf(items[0], timeFields), support: len(items), pValue: seriesPValue(len(items), len(items)), effect: float64(len(items))}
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
			return &ruleHit{onset: onset, support: len(rows) - reg.Index, pValue: seriesPValue(max(1, len(rows)-reg.Index), len(rows)), effect: reg.Effect}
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
			return &ruleHit{onset: stampOf(rows[0].row, timeFields), support: len(rows), pValue: seriesPValue(len(rows), len(rows)), effect: mean}
		}
	}
	return nil
}

func seriesPValue(support, n int) float64 {
	if n < 1 {
		n = 1
	}
	if support < 0 {
		support = 0
	}
	if support > n {
		support = n
	}
	_ = n
	return learning.BinomialTail(support, support)
}

func stampOf(row map[string]any, timeFields []string) string {
	for _, field := range timeFields {
		if v := asString(row[field]); v != "" {
			return v
		}
	}
	return ""
}

func holdoutSupports(p detectedPattern, holdout []map[string]any) bool {
	return holdoutSupportsVocab(p, holdout, model.PatternVocab{})
}

func holdoutSupportsVocab(p detectedPattern, holdout []map[string]any, vocab model.PatternVocab) bool {
	return holdoutSupportsFound(p, holdout, detectRecords(holdout, vocab))
}

func holdoutSupportsFound(p detectedPattern, holdout []map[string]any, found []detectedPattern) bool {
	if len(holdout) == 0 {
		return false
	}
	for _, hit := range found {
		if hit.Mechanism != p.Mechanism {
			continue
		}
		if sliceContains(hit.Slice, p.Slice) || sliceContains(p.Slice, hit.Slice) {
			if p.Effect == 0 || hit.Effect == 0 || (p.Effect > 0) == (hit.Effect > 0) {
				return hit.PValue <= learning.DefaultAlpha || hit.Support >= 2
			}
		}
	}
	if holdoutEffectAgrees(p, holdout) {
		return true
	}
	matched := 0
	zeros := 0
	for _, rec := range holdout {
		ok := true
		for k, v := range p.Slice {
			if asString(rec[k]) != asString(v) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		matched++
		for _, value := range rec {
			if asFloatVal(value) == 0 {
				zeros++
				break
			}
		}
	}
	return p.Mechanism == "zero_run" && matched >= 8 && zeros*2 >= matched
}

func holdoutEffectAgrees(p detectedPattern, holdout []map[string]any) bool {
	if len(p.Slice) == 0 {
		return false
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
	if len(out) < 1 {
		return len(in) >= 8
	}
	// Two ordinary averages always differ a little, and half the time in the right
	// direction. The difference must be significant and large enough to matter.
	if len(out) >= 2 && (learning.WelchTTest(in, out) > learning.DefaultAlpha || !learning.PassesEffectSize(in, out, learning.DefaultEffectD, learning.DefaultCliff)) {
		return false
	}
	effect := meanOf(in) - meanOf(out)
	if p.Effect == 0 {
		return abs(effect) > 0
	}
	return (effect > 0) == (p.Effect > 0) && abs(effect) > 0
}

func holdoutHasField(holdout []map[string]any, field string) bool {
	for _, rec := range holdout {
		if _, ok := rec[field]; ok {
			return true
		}
	}
	return false
}

func inferHoldoutMeasure(p detectedPattern, holdout []map[string]any) string {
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

func parseMaybeFloat(v any) (float64, error) {
	switch t := v.(type) {
	case float64, int, int64:
		return asFloatVal(t), nil
	default:
		var f float64
		_, err := fmt.Sscanf(asString(v), "%f", &f)
		return f, err
	}
}

func sliceContains(have, want map[string]any) bool {
	for k, v := range want {
		if asString(have[k]) != asString(v) {
			return false
		}
	}
	return true
}
