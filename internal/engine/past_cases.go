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

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/steward"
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

func caseInput(item LabeledCase) map[string]any { return steward.CaseInput(item) }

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

func extendSplit(practice, heldOut, cases []LabeledCase) ([]LabeledCase, []LabeledCase) {
	return steward.ExtendSplit(practice, heldOut, cases)
}

func answerShape(cases []LabeledCase) ([]string, []model.AnswerField, error) {
	return steward.AnswerShape(cases)
}
