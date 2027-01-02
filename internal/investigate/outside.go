package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

// maxOutsideBytes is how much of one outside answer an agent reads.
const maxOutsideBytes = 16000

// OutsideResult is what an outside tool answered. The text is untrusted.
type OutsideResult struct {
	Text string
	// Failed is set when the tool itself reported an error.
	Failed bool
}

// OutsideTools are the tools of a domain's MCP servers that an agent may use. An
// error from Call is a refusal by the factory, in its own words.
type OutsideTools interface {
	Tools() []Tool
	Call(ctx context.Context, name string, args map[string]any) (OutsideResult, error)
}

func (s *Session) callOutside(ctx context.Context, name string, args map[string]any) (OutsideResult, error) {
	// A server could read a label file, so a path to one never reaches it.
	if err := AuditTranscript([]Call{{Tool: name, Args: args}}, s.Canaries); err != nil {
		return OutsideResult{}, fmt.Errorf("tool %s was not called: %w", name, err)
	}
	got, err := s.Outside.Call(ctx, name, args)
	if err != nil {
		return OutsideResult{}, err
	}
	var hidden []string
	if s.Data != nil {
		hidden = s.Data.HiddenColumns()
	}
	got.Text, err = withoutHidden(got.Text, hidden)
	if err != nil {
		return OutsideResult{}, fmt.Errorf("the answer of tool %s was withheld: %w", name, err)
	}
	got.Text = discovery.ClipText(got.Text, maxOutsideBytes, "the rest of the answer was left out")
	return got, nil
}

// withoutHidden removes the hidden columns from a JSON answer. Any other text that
// names one is withheld, because its values cannot be told apart.
func withoutHidden(text string, hidden []string) (string, error) {
	names := map[string]bool{}
	for _, name := range hidden {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			names[name] = true
		}
	}
	if len(names) == 0 {
		return text, nil
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var doc any
	if dec.Decode(&doc) == nil && !dec.More() {
		clean, removed := dropColumns(doc, names)
		if removed {
			raw, err := json.Marshal(clean)
			if err != nil {
				return "", err
			}
			text = string(raw)
		}
	}
	for name := range names {
		if regexp.MustCompile(`(?i)(^|[^\pL\pN_])` + regexp.QuoteMeta(name) + `($|[^\pL\pN_])`).MatchString(text) {
			return "", fmt.Errorf("it names the hidden column %q", name)
		}
	}
	return text, nil
}

func dropColumns(value any, names map[string]bool) (any, bool) {
	removed := false
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if names[strings.ToLower(strings.TrimSpace(key))] {
				removed = true
				continue
			}
			clean, hit := dropColumns(item, names)
			out[key], removed = clean, removed || hit
		}
		return out, removed
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			clean, hit := dropColumns(item, names)
			out[i], removed = clean, removed || hit
		}
		return out, removed
	}
	return value, false
}

// forPrompt is one tool result as the model reads it. Outside text is fenced.
func forPrompt(raw, shown any, failure string) map[string]any {
	got, outside := raw.(OutsideResult)
	if !outside {
		return map[string]any{"result": shown, "error": failure}
	}
	return map[string]any{"result": untrusted.Fence(got.Text), "tool_failed": got.Failed}
}
