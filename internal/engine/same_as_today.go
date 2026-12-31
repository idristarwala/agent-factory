package engine

import (
	"math"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

// seriesNames are the case fields that usually hold the history a forecast reads.
var seriesNames = []string{"history", "values", "sales", "series", "demand", "units"}

// todayNames are the case fields that hold the latest known value on its own.
var todayNames = []string{"today", "current", "last", "latest", "previous", "last_value", "yesterday", "now"}

// scoreSameAsToday scores repeating each case's latest known value. A case with
// no prior value is left out, because the baseline is undefined for it.
func scoreSameAsToday(d model.Domain, cases []LabeledCase) (model.SwarmScore, int) {
	d = domainWithNumbers(d, cases)
	fields := numberFields(d)
	score := model.SwarmScore{Near: map[string]float64{}}
	if len(fields) == 0 {
		return score, 0
	}
	for _, item := range cases {
		answer, ok := sameAsTodayAnswer(d, item, fields)
		if !ok {
			continue
		}
		near, exact := closeness(d, asNumberAnswer(d, answer), asNumberAnswer(d, item.Expected))
		score.Total++
		score.Numbers += len(fields)
		score.Fields += len(fields)
		score.Closeness += near
		score.NumbersExact += exact
		score.FieldsCorrect += matchingFields(asNumberAnswer(d, answer), asNumberAnswer(d, item.Expected))
		if pastAnswerMatches(d, asNumberAnswer(d, answer), item.Expected) {
			score.Correct++
		} else {
			score.Misses = append(score.Misses, model.SwarmMiss{CaseID: item.ID, Input: caseInput(item), Expected: item.Expected, Got: answer})
		}
		score.Near[item.ID] = near
	}
	return score, score.Total
}

func numericExpected(cases []LabeledCase) bool {
	if len(cases) == 0 {
		return false
	}
	for _, item := range cases {
		if _, ok := numericValue(item.Expected); !ok {
			if fields, structured := asStructuredMap(item.Expected); structured {
				found := false
				for _, value := range fields {
					if _, ok := numericValue(value); ok {
						found = true
						break
					}
				}
				if !found {
					return false
				}
				continue
			}
			return false
		}
	}
	return true
}

func sameAsTodayAnswer(d model.Domain, item LabeledCase, fields []string) (any, bool) {
	if len(fields) == 1 && len(d.AnswerFields) <= 1 {
		value, ok := latestKnownValue(item, fields[0])
		if !ok {
			return nil, false
		}
		if len(d.AnswerFields) == 1 {
			return map[string]any{fields[0]: value}, true
		}
		return value, true
	}
	out := map[string]any{}
	for _, name := range fields {
		value, ok := latestKnownValue(item, name)
		if !ok {
			return nil, false
		}
		out[name] = value
	}
	return out, true
}

// latestKnownValue is the last number the case already knew for this field.
// Unknown or failed evidence is not a value.
func latestKnownValue(item LabeledCase, field string) (float64, bool) {
	input := caseInput(item)
	if len(input) == 0 {
		input = item.Input
	}
	if value, ok := lastNumber(input[field]); ok {
		return value, true
	}
	if value, ok := lastNumber(input[field+"_history"]); ok {
		return value, true
	}
	for _, name := range todayNames {
		if value, ok := plainNumber(input[name]); ok {
			return value, true
		}
	}
	for _, name := range seriesNames {
		if value, ok := lastNumber(input[name]); ok {
			return value, true
		}
	}
	var found []float64
	for _, name := range sortedKeys(input) {
		if skipBaselineField(name) {
			continue
		}
		if value, ok := seriesLast(input[name]); ok {
			found = append(found, value)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return 0, false
}

func skipBaselineField(name string) bool {
	switch strings.ToLower(name) {
	case "id", "sku", "item_id", "case_id", "name":
		return true
	}
	return false
}

func lastNumber(value any) (float64, bool) {
	if n, ok := seriesLast(value); ok {
		return n, true
	}
	return plainNumber(value)
}

func seriesLast(value any) (float64, bool) {
	if value == nil {
		return 0, false
	}
	if state, ok := value.(map[string]any); ok {
		if _, marked := state["evidence_status"]; marked {
			return 0, false
		}
	}
	parsed, err := seriesNumbers(value)
	if err != nil {
		return 0, false
	}
	switch numbers := parsed.(type) {
	case []any:
		if len(numbers) == 0 {
			return 0, false
		}
		return plainNumber(numbers[len(numbers)-1])
	case []float64:
		if len(numbers) == 0 {
			return 0, false
		}
		return numbers[len(numbers)-1], true
	default:
		return 0, false
	}
}

func plainNumber(value any) (float64, bool) {
	if value == nil {
		return 0, false
	}
	if state, ok := value.(map[string]any); ok {
		if _, marked := state["evidence_status"]; marked {
			return 0, false
		}
	}
	switch value.(type) {
	case float64, float32, int, int64:
		n, ok := numericValue(value)
		return n, ok && !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	n, ok := numericValue(value)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	// A lone number written as text is a value. A word is not.
	text, isText := value.(string)
	if isText {
		text = strings.TrimSpace(text)
		if text == "" {
			return 0, false
		}
		for _, r := range text {
			if (r < '0' || r > '9') && r != '.' && r != '-' && r != '+' {
				return 0, false
			}
		}
	}
	return n, true
}

func domainWithNumbers(d model.Domain, cases []LabeledCase) model.Domain {
	if len(numberFields(d)) > 0 {
		return d
	}
	if !numericExpected(cases) {
		return d
	}
	d.AnswerFields = append(append([]model.AnswerField{}, d.AnswerFields...), model.AnswerField{Name: "answer", Type: "number"})
	return d
}

func asNumberAnswer(d model.Domain, value any) any {
	if _, structured := asStructuredMap(value); structured {
		return value
	}
	if fields := numberFields(d); len(fields) == 1 {
		return map[string]any{fields[0]: value}
	}
	return value
}

func comparedIDs(d model.Domain, cases []LabeledCase) []string {
	d = domainWithNumbers(d, cases)
	fields := numberFields(d)
	var ids []string
	for _, item := range cases {
		if _, ok := sameAsTodayAnswer(d, item, fields); ok {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

func closenessOn(score model.SwarmScore, ids []string) float64 {
	if len(ids) == 0 {
		return 0
	}
	sum := 0.0
	for _, id := range ids {
		sum += score.Near[id]
	}
	numbers := score.Numbers
	if score.Total > 0 && numbers > 0 {
		per := float64(numbers) / float64(score.Total)
		return sum / (float64(len(ids)) * per)
	}
	return sum / float64(len(ids))
}

// skillOver is 1 - designError/baselineError. Error is 1 - closeness.
// When repeating today is already perfect, skill is 0 if the design is also
// perfect, because nobody can beat a perfect baseline, and negative otherwise.
func skillOver(designRate, baselineRate float64) float64 {
	designErr := math.Max(0, 1-designRate)
	baseErr := math.Max(0, 1-baselineRate)
	if baseErr <= 1e-12 {
		if designErr <= 1e-12 {
			return 0
		}
		return -1
	}
	return 1 - designErr/baseErr
}
