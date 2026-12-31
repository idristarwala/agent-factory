package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

// seriesNames are the case fields that usually hold a history of numbers.
var seriesNames = []string{"history", "values", "series"}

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
	for i, item := range cases {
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
			score.Misses = append(score.Misses, model.SwarmMiss{CaseID: item.ID, Input: caseFacts(item), Expected: item.Expected, Got: answer})
		}
		score.Near[caseNearKey(item, i)] = near
	}
	return score, score.Total
}

func numericFieldNames(cases []LabeledCase) []string {
	seen := map[string]bool{}
	var names []string
	scalar := false
	for _, item := range cases {
		if fields, structured := asStructuredMap(item.Expected); structured {
			for name, value := range fields {
				if _, ok := strictNumber(value); ok && !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
			continue
		}
		if _, ok := strictNumber(item.Expected); ok {
			scalar = true
		}
	}
	sort.Strings(names)
	if scalar && len(names) == 0 {
		return []string{"answer"}
	}
	return names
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

// caseFacts is the evidence the baseline may read. Observations stand in when
// there is no evidence list. Input is used only when neither list is present.
// Failed, unknown, and absent facts stay marked, so they are not treated as values.
// An omitted status is unknown, the same default the rest of the engine uses.
func caseFacts(item LabeledCase) map[string]any {
	evidence := item.Evidence
	if len(evidence) == 0 {
		evidence = item.Observations
	}
	if len(evidence) == 0 {
		return item.Input
	}
	out := map[string]any{}
	for _, ev := range evidence {
		if ev.Status == model.EvidencePresent {
			out[ev.Name] = ev.Value
			continue
		}
		status := ev.Status
		if status == "" {
			status = model.EvidenceUnknown
		}
		out[ev.Name] = map[string]any{"evidence_status": status}
	}
	return out
}

// latestKnownValue is the last number the case already knew for this field.
// Unknown or failed evidence is not a value.
func latestKnownValue(item LabeledCase, field string) (float64, bool) {
	input := caseFacts(item)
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
	case "id", "item_id", "case_id", "name":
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
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			return 0, false
		}
		if !strings.HasPrefix(text, "[") && !strings.ContainsAny(text, ",;| \t\n") {
			// A lone numeric string such as a postal code is not a series.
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
		n := numbers[len(numbers)-1]
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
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
	return strictNumber(value)
}

// strictNumber accepts a real number or a string that is only a number.
// Digit-prefixed text such as "1-day" or "2026-12-31" is not a number.
func strictNumber(value any) (float64, bool) {
	if value == nil {
		return 0, false
	}
	if state, ok := value.(map[string]any); ok {
		if _, marked := state["evidence_status"]; marked {
			return 0, false
		}
	}
	switch t := value.(type) {
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case float32:
		n := float64(t)
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		n, err := t.Float64()
		return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	case string:
		text := strings.TrimSpace(t)
		if text == "" {
			return 0, false
		}
		n, err := strconv.ParseFloat(text, 64)
		return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	default:
		return 0, false
	}
}

func domainWithNumbers(d model.Domain, cases []LabeledCase) model.Domain {
	if len(numberFields(d)) > 0 {
		return d
	}
	names := numericFieldNames(cases)
	if len(names) == 0 {
		return d
	}
	d.AnswerFields = append([]model.AnswerField{}, d.AnswerFields...)
	for _, name := range names {
		d.AnswerFields = append(d.AnswerFields, model.AnswerField{Name: name, Type: "number"})
	}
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

func comparedIndexes(d model.Domain, cases []LabeledCase) []int {
	d = domainWithNumbers(d, cases)
	fields := numberFields(d)
	var indexes []int
	for i, item := range cases {
		if _, ok := sameAsTodayAnswer(d, item, fields); ok {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

// comparedScored is comparedIndexes on the cases that are still in use, keeping
// each case's index in the slice that was scored.
func comparedScored(d model.Domain, scored []LabeledCase, checks []model.AnswerCheck) []int {
	d = domainWithNumbers(d, scored)
	fields := numberFields(d)
	var indexes []int
	for _, i := range stillScored(scored, checks) {
		if _, ok := sameAsTodayAnswer(d, scored[i], fields); ok {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

func nearKeyIn(cases []LabeledCase, caseID string) (string, bool) {
	if caseID == "" {
		return "", false
	}
	for i, item := range cases {
		if item.ID == caseID {
			return caseNearKey(item, i), true
		}
	}
	return "", false
}

func caseNearKey(_ LabeledCase, index int) string {
	return fmt.Sprintf("#%d", index)
}

// stillScored keeps the indexes of scored cases that are still in use.
func stillScored(scored []LabeledCase, checks []model.AnswerCheck) []int {
	var indexes []int
	for i, item := range scored {
		if check := findCheck(checks, item.ID); check != nil && check.LeftOut() {
			continue
		}
		indexes = append(indexes, i)
	}
	return indexes
}

func closenessOn(score model.SwarmScore, cases []LabeledCase, indexes []int) float64 {
	if len(indexes) == 0 {
		return 0
	}
	sum := 0.0
	for _, i := range indexes {
		if i >= 0 && i < len(cases) {
			sum += score.Near[caseNearKey(cases[i], i)]
		}
	}
	numbers := score.Numbers
	if score.Total > 0 && numbers > 0 {
		per := float64(numbers) / float64(score.Total)
		return sum / (float64(len(indexes)) * per)
	}
	return sum / float64(len(indexes))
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
