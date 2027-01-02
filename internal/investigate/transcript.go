package investigate

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Call is one recorded investigation tool call.
type Call struct {
	Tool   string         `json:"tool"`
	Args   map[string]any `json:"args,omitempty"`
	Result any            `json:"result,omitempty"`
	Error  string         `json:"error,omitempty"`
	// Untrusted marks an answer that came from an outside tool.
	Untrusted bool `json:"untrusted,omitempty"`
}

// AuditTranscript scans tool calls and results for label leakage. It looks
// for caller-declared hidden columns, answer-file paths, and canaries.
// Ordinary business columns such as label or answer are not treated as leaks.
// #857's sealed-run audit can reuse this check.
func AuditTranscript(calls []Call, canaries []string, hidden ...[]string) error {
	needles := append([]string{}, canaries...)
	needles = append(needles, "heldout/labels", "holdout/labels", "labels.jsonl", "answer_file")
	hiddenCols := map[string]bool{}
	for _, group := range hidden {
		for _, name := range group {
			name = strings.ToLower(strings.TrimSpace(name))
			if name != "" {
				hiddenCols[name] = true
			}
		}
	}
	for i, call := range calls {
		blob, _ := json.Marshal(call)
		text := strings.ToLower(string(blob))
		for _, needle := range needles {
			needle = strings.ToLower(strings.TrimSpace(needle))
			if needle == "" {
				continue
			}
			if strings.Contains(text, needle) {
				return fmt.Errorf("transcript call %d leaked %q", i+1, needle)
			}
		}
		if err := leakInValue(call.Result, hiddenCols); err != nil {
			return fmt.Errorf("transcript call %d result: %w", i+1, err)
		}
	}
	return nil
}

func leakInValue(value any, hidden map[string]bool) error {
	switch v := value.(type) {
	case map[string]any:
		if _, schema := v["hidden_columns"]; schema {
			for key, item := range v {
				if key == "hidden_columns" || key == "columns" || key == "name" || key == "rows" {
					continue
				}
				if err := leakInValue(item, hidden); err != nil {
					return err
				}
			}
			return nil
		}
		for key, item := range v {
			if hidden[strings.ToLower(strings.TrimSpace(key))] && item != nil && strings.TrimSpace(fmt.Sprint(item)) != "" {
				return fmt.Errorf("hidden column %q", key)
			}
			if err := leakInValue(item, hidden); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := leakInValue(item, hidden); err != nil {
				return err
			}
		}
	case []map[string]any:
		for _, item := range v {
			if err := leakInValue(item, hidden); err != nil {
				return err
			}
		}
	case QueryResult:
		for _, row := range v.Rows {
			if err := leakInValue(row, hidden); err != nil {
				return err
			}
		}
	}
	return nil
}
