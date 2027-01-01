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
}

// AuditTranscript scans tool calls and results for label leakage. It looks
// for forbidden column names, answer-file paths, and caller-supplied canaries.
// #857's sealed-run audit can reuse this check.
func AuditTranscript(calls []Call, canaries []string) error {
	needles := append([]string{}, canaries...)
	needles = append(needles,
		"ground_truth", "gold_label", "planted_truth", "answer_file",
		"heldout/labels", "holdout/labels", "labels.jsonl",
	)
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
		if err := leakInValue(call.Args); err != nil {
			return fmt.Errorf("transcript call %d args: %w", i+1, err)
		}
		if err := leakInValue(call.Result); err != nil {
			return fmt.Errorf("transcript call %d result: %w", i+1, err)
		}
	}
	return nil
}

func leakInValue(value any) error {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if forbiddenColumn(key) {
				return fmt.Errorf("label column %q", key)
			}
			if err := leakInValue(item); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := leakInValue(item); err != nil {
				return err
			}
		}
	case []map[string]any:
		for _, item := range v {
			if err := leakInValue(item); err != nil {
				return err
			}
		}
	case QueryResult:
		for _, row := range v.Rows {
			if err := leakInValue(row); err != nil {
				return err
			}
		}
	}
	return nil
}
