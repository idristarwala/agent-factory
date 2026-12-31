package engine

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
)

// answerColumns are the names tried, in order, when the caller does not name the answer column.
var answerColumns = []string{"expected", "answer", "decision", "outcome", "label", "result"}

// LoadPastCases reads past cases from CSV, JSON, or JSONL. Rows may be labeled
// cases, or plain records in which one column holds the answer a person gave.
func LoadPastCases(path, answerColumn string) ([]LabeledCase, error) {
	rows, err := LoadRecords(path)
	if err != nil {
		return nil, err
	}
	return PastCases(rows, answerColumn)
}

// LoadRecords reads plain records from CSV, JSON, or JSONL.
func LoadRecords(path string) ([]map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	if strings.EqualFold(filepath.Ext(path), ".csv") {
		rows, err = csvRows(string(raw))
	} else {
		rows, err = jsonRows(raw)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return rows, nil
}

// PastCases turns plain records into labeled cases.
func PastCases(rows []map[string]any, answerColumn string) ([]LabeledCase, error) {
	if len(rows) == 0 {
		return nil, fmt.Errorf("past cases are empty")
	}
	out := make([]LabeledCase, 0, len(rows))
	column := strings.TrimSpace(answerColumn)
	for i, row := range rows {
		if _, ok := row["expected"]; ok && column == "" && (row["evidence"] != nil || row["observations"] != nil || row["input"] != nil) {
			blob, err := json.Marshal(row)
			if err != nil {
				return nil, err
			}
			var item LabeledCase
			if err := json.Unmarshal(blob, &item); err != nil {
				return nil, fmt.Errorf("past case %d: %w", i+1, err)
			}
			out = append(out, withEvidence(item))
			continue
		}
		if column == "" {
			for _, name := range answerColumns {
				if _, ok := row[name]; ok {
					column = name
					break
				}
			}
			if column == "" {
				return nil, fmt.Errorf("past cases need to say which column holds the answer; columns are %s", strings.Join(sortedKeys(row), ", "))
			}
		}
		expected, ok := row[column]
		if !ok || isEmpty(expected) {
			return nil, fmt.Errorf("past case %d has no value in the answer column %q; columns are %s", i+1, column, strings.Join(sortedKeys(row), ", "))
		}
		input := map[string]any{}
		for key, value := range row {
			if key != column {
				input[key] = value
			}
		}
		out = append(out, withEvidence(LabeledCase{ID: fmt.Sprintf("past-%d", i+1), Input: input, Expected: expected}))
	}
	return out, nil
}

// withEvidence gives a case one evidence item per input field when it has none.
func withEvidence(item LabeledCase) LabeledCase {
	if len(item.Evidence) == 0 {
		item.Evidence = item.Observations
	}
	if len(item.Evidence) > 0 {
		return item
	}
	for _, key := range sortedKeys(item.Input) {
		status, value := model.EvidencePresent, item.Input[key]
		if value == nil || value == "" {
			status, value = model.EvidenceAbsent, nil
		}
		item.Evidence = append(item.Evidence, InlineEvidence{Name: key, Status: status, Value: value, Source: "past_cases", Sensitivity: model.SensitivityInternal})
	}
	return item
}

func caseInput(item LabeledCase) map[string]any {
	out := map[string]any{}
	for _, ev := range item.Evidence {
		out[ev.Name] = ev.Value
	}
	if len(out) == 0 {
		return item.Input
	}
	return out
}

func csvRows(text string) ([]map[string]any, error) {
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\ufeff"))).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("the CSV file needs a header row and at least one case")
	}
	rows := make([]map[string]any, 0, len(records)-1)
	for _, record := range records[1:] {
		row := map[string]any{}
		for i, name := range records[0] {
			row[strings.TrimSpace(name)] = csvValue(record[i])
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// csvValue reads a number only when writing it back gives the same text, so
// codes such as 00123 stay text.
func csvValue(text string) any {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if number, err := strconv.ParseFloat(text, 64); err == nil && strconv.FormatFloat(number, 'f', -1, 64) == text {
		return number
	}
	switch strings.ToLower(text) {
	case "true":
		return true
	case "false":
		return false
	}
	return text
}

func jsonRows(raw []byte) ([]map[string]any, error) {
	text := strings.TrimSpace(string(raw))
	var rows []map[string]any
	if strings.HasPrefix(text, "[") {
		err := json.Unmarshal([]byte(text), &rows)
		return rows, err
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	for decoder.More() {
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func sortedKeys(row map[string]any) []string {
	keys := make([]string, 0, len(row))
	for key := range row {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// splitPastCases keeps about a third of the cases away from the steward. Every
// answer keeps at least one example on the steward's side, unless most answers
// are unique, as extracted attributes are. Cases with the same input stay on one
// side so a held-back case is never a repeat.
func splitPastCases(cases []LabeledCase) (practice, heldOut []LabeledCase) {
	type group struct {
		key   string
		cases []LabeledCase
	}
	byInput := map[string]*group{}
	var groups []*group
	for _, item := range cases {
		key, _ := canonical.Hash(caseInput(item))
		if byInput[key] == nil {
			byInput[key] = &group{key: key}
			groups = append(groups, byInput[key])
		}
		byInput[key].cases = append(byInput[key].cases, item)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].key < groups[j].key })
	want := 0
	if len(groups) >= 6 {
		want = len(groups) / 3
	}
	distinct := map[string]bool{}
	for _, g := range groups {
		distinct[fmt.Sprint(g.cases[0].Expected)] = true
	}
	open := len(distinct)*2 > len(groups)
	seen := map[string]bool{}
	held := 0
	for _, g := range groups {
		answer := fmt.Sprint(g.cases[0].Expected)
		if !open && !seen[answer] || held >= want {
			seen[answer] = true
			practice = append(practice, g.cases...)
			continue
		}
		held++
		heldOut = append(heldOut, g.cases...)
	}
	return practice, heldOut
}

// answerShape works out what an answer looks like from the answers people gave.
func answerShape(cases []LabeledCase) ([]string, []model.AnswerField, error) {
	if len(cases) == 0 {
		return nil, nil, nil
	}
	if _, structured := asStructuredMap(cases[0].Expected); structured {
		values := map[string][]any{}
		for _, item := range cases {
			answer, ok := asStructuredMap(item.Expected)
			if !ok {
				return nil, nil, fmt.Errorf("past cases mix single answers with answers that have named fields")
			}
			for key, value := range answer {
				values[key] = append(values[key], value)
			}
		}
		var fields []model.AnswerField
		for _, name := range sortedAnyKeys(values) {
			fields = append(fields, fieldShape(name, values[name], len(cases)))
		}
		return nil, fields, nil
	}
	seen := map[string]bool{}
	var answers []string
	var values []any
	for _, item := range cases {
		values = append(values, item.Expected)
		text := fmt.Sprint(item.Expected)
		if !seen[text] {
			seen[text] = true
			answers = append(answers, text)
		}
	}
	sort.Strings(answers)
	if len(answers) <= 25 && (len(answers) <= 5 || len(answers)*2 <= len(cases)) {
		return answers, nil, nil
	}
	return nil, []model.AnswerField{fieldShape("answer", values, len(cases))}, nil
}

func fieldShape(name string, values []any, cases int) model.AnswerField {
	field := model.AnswerField{Name: name, Type: "string", Required: len(values) == cases}
	numbers, bools := 0, 0
	distinct := map[string]bool{}
	for _, value := range values {
		switch value.(type) {
		case float64, int:
			numbers++
		case bool:
			bools++
		}
		distinct[fmt.Sprint(value)] = true
	}
	switch {
	case numbers == len(values):
		field.Type = "number"
	case bools == len(values):
		field.Type = "boolean"
	case len(distinct) <= 25 && len(distinct)*2 <= len(values):
		field.Type = "enum"
		for value := range distinct {
			field.Enum = append(field.Enum, value)
		}
		sort.Strings(field.Enum)
	}
	return field
}

func sortedAnyKeys(in map[string][]any) []string {
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
