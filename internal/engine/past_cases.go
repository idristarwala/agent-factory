package engine

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	item.Observations = nil
	item, broken := takeImages(item)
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
	item.Evidence = markFailedImages(item.Evidence, broken)
	return item
}

// caseInput is the short form of a case's evidence. Anything other than present
// evidence says so, because a failed or unknown read is not a missing value.
func caseInput(item LabeledCase) map[string]any {
	out := map[string]any{}
	for _, ev := range item.Evidence {
		if ev.Status == "" || ev.Status == model.EvidencePresent {
			out[ev.Name] = ev.Value
			continue
		}
		state := map[string]any{"evidence_status": ev.Status}
		if ev.Value != nil {
			state["value"] = ev.Value
		}
		out[ev.Name] = state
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
	return extendSplit(nil, nil, cases)
}

// extendSplit adds cases to an earlier split. Inputs already on a side stay
// there, and new ones keep the held-back share at about a third of the total.
func extendSplit(practice, heldOut, cases []LabeledCase) ([]LabeledCase, []LabeledCase) {
	practice, heldOut = append([]LabeledCase{}, practice...), append([]LabeledCase{}, heldOut...)
	onPractice, onHeldOut := map[string]bool{}, map[string]bool{}
	seen, distinct := map[string]bool{}, map[string]bool{}
	for _, item := range heldOut {
		onHeldOut[inputKey(item)] = true
		distinct[fmt.Sprint(item.Expected)] = true
	}
	for _, item := range practice {
		onPractice[inputKey(item)] = true
		seen[fmt.Sprint(item.Expected)], distinct[fmt.Sprint(item.Expected)] = true, true
	}
	fresh := map[string][]LabeledCase{}
	for _, item := range cases {
		switch key := inputKey(item); {
		case onHeldOut[key]:
			heldOut = append(heldOut, item)
		case onPractice[key]:
			practice = append(practice, item)
			seen[fmt.Sprint(item.Expected)] = true
		default:
			fresh[key] = append(fresh[key], item)
		}
	}
	keys := make([]string, 0, len(fresh))
	for key, group := range fresh {
		keys = append(keys, key)
		distinct[fmt.Sprint(group[0].Expected)] = true
	}
	sort.Strings(keys)
	total, want := len(onPractice)+len(onHeldOut)+len(keys), 0
	if total >= 6 {
		want = total / 3
	}
	open, held := len(distinct)*2 > total, len(onHeldOut)
	for _, key := range keys {
		answer := fmt.Sprint(fresh[key][0].Expected)
		if !open && !seen[answer] || held >= want {
			seen[answer] = true
			practice = append(practice, fresh[key]...)
			continue
		}
		held++
		heldOut = append(heldOut, fresh[key]...)
	}
	return practice, heldOut
}

func inputKey(item LabeledCase) string {
	input := caseInput(item)
	key, _ := canonical.Hash(input)
	for _, img := range item.Images {
		// A field that holds the image already tells it apart, and still does once
		// the case is settled and the link has become a stored copy.
		if _, ok := input[img.Name]; ok {
			continue
		}
		link, _ := canonical.Hash(img.URL)
		key += link
	}
	return key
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

// noAnswer says whether a field was left blank. A blank is a missing value, so
// it does not make a column of numbers into text.
func noAnswer(value any) bool {
	text, isText := value.(string)
	return value == nil || isText && strings.TrimSpace(text) == ""
}

func fieldShape(name string, values []any, cases int) model.AnswerField {
	values = slices.DeleteFunc(slices.Clone(values), noAnswer)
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
	case len(values) == 0:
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
