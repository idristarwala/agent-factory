package steward

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

func AddScores(parts ...model.SwarmScore) model.SwarmScore {
	total := model.SwarmScore{}
	for _, part := range parts {
		total.Correct += part.Correct
		total.Fields += part.Fields
		total.FieldsCorrect += part.FieldsCorrect
		total.Numbers += part.Numbers
		total.NumbersExact += part.NumbersExact
		total.Closeness += part.Closeness
		total.Total += part.Total
		total.Errors += part.Errors
		total.Tokens += part.Tokens
		total.CostUSD += part.CostUSD
		total.Misses = append(total.Misses, part.Misses...)
		if len(part.Near) > 0 {
			if total.Near == nil {
				total.Near = map[string]float64{}
			}
			for id, near := range part.Near {
				total.Near[id] = near
			}
		}
	}
	return total
}

func PastAnswerMatches(d model.Domain, got, want any) bool {
	if domainHasFields(d) {
		if _, structured := asStructuredMap(want); !structured && len(d.AnswerFields) == 1 {
			want = map[string]any{d.AnswerFields[0].Name: want}
		}
	}
	got, want = withoutBlanks(got), withoutBlanks(want)
	return answersEqual(got, want) || sameText(got, want)
}

// withoutBlanks drops the fields that were left blank, so a missing field and an
// empty one are the same answer.
func withoutBlanks(answer any) any {
	fields, ok := asStructuredMap(answer)
	if !ok {
		return answer
	}
	out := map[string]any{}
	for name, value := range fields {
		if !noAnswer(value) {
			out[name] = value
		}
	}
	return out
}

var spaceAroundSeparator = regexp.MustCompile(`\s*([;,:|+/=])\s*`)

// SameText ignores spacing around separators, so "a+b;c" is as right as
// "a+b; c". A space between two words still counts: "1 2" is not "12".
func SameText(got, want any) bool {
	return sameText(got, want)
}

func sameText(got, want any) bool {
	plain := func(value any) string {
		return strings.Join(strings.Fields(spaceAroundSeparator.ReplaceAllString(fmt.Sprint(value), "$1")), " ")
	}
	return plain(got) == plain(want)
}

func MatchingFields(got, want any) int {
	expected, _ := asStructuredMap(want)
	given, _ := asStructuredMap(got)
	right := 0
	for name, value := range expected {
		answer, ok := given[name]
		if given != nil && noAnswer(value) && noAnswer(answer) || ok && (answersEqual(answer, value) || sameText(answer, value)) {
			right++
		}
	}
	return right
}

func NumberFields(d model.Domain) []string {
	var names []string
	for _, field := range d.AnswerFields {
		if field.Type == "number" {
			names = append(names, field.Name)
		}
	}
	return names
}

// Closeness adds up how near each number came to the known one.
func Closeness(d model.Domain, got, want any) (float64, int) {
	expected, structured := asStructuredMap(want)
	if !structured {
		expected = map[string]any{}
		if len(d.AnswerFields) == 1 {
			expected[d.AnswerFields[0].Name] = want
		}
	}
	given, _ := asStructuredMap(got)
	sum, exact := 0.0, 0
	for _, name := range NumberFields(d) {
		answer, ok := numericValue(given[name])
		known, wanted := numericValue(expected[name])
		switch {
		case noAnswer(given[name]) && noAnswer(expected[name]) && given != nil:
			sum++
			exact++
		case !ok || !wanted || math.IsNaN(answer):
		case answer == known:
			sum++
			if answersEqual(given[name], expected[name]) || sameText(given[name], expected[name]) {
				exact++ // As MatchingFields counts it.
			}
		case known != 0:
			sum += math.Max(0, 1-math.Abs(answer-known)/math.Abs(known))
		}
	}
	return sum, exact
}
