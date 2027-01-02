// Package answerkey removes answer keys from data before an evaluated system sees it.
package answerkey

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var keys = map[string]bool{
	"truth": true, "ground_truth": true, "label": true, "labels": true,
	"latent_demand": true, "expected": true, "expected_answer": true,
	"answer_key": true, "gold": true, "gold_answer": true, "oracle": true,
	"confirmed_answer": true, "correct": true, "is_correct": true,
}

// Key reports whether name holds an answer that only the scorer may read.
func Key(name string) bool {
	return keys[normal(name)]
}

func normal(name string) string {
	return strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(strings.TrimSpace(name)))
}

// heldOut names more fields that must not leave the domain that holds them back.
// The data of an evaluated system may have such a column for another reason, so Key
// leaves them alone.
var heldOut = regexp.MustCompile(`^(holdout|holdout_labels?|holdout_records|sealed_labels?)$`)

// Find returns the first answer key or held-out field at any depth of a JSON
// document, also inside text that is itself JSON. It refuses a document it cannot
// parse.
func Find(raw []byte) (string, error) {
	v, err := decode(raw)
	if err != nil {
		return "", err
	}
	return find(v), nil
}

func find(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for name, item := range t {
			if Key(name) || heldOut.MatchString(normal(name)) {
				return name
			}
			if inner := find(item); inner != "" {
				return inner
			}
		}
	case []any:
		for _, item := range t {
			if inner := find(item); inner != "" {
				return inner
			}
		}
	case string:
		text := strings.TrimSpace(t)
		if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") || strings.HasPrefix(text, `"`) {
			if inner, err := decode([]byte(text)); err == nil {
				return find(inner)
			}
		}
	}
	return ""
}

// Strip returns a copy of v without sealed keys at any depth.
func Strip(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for name, item := range t {
			if !Key(name) {
				out[name] = Strip(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = Strip(item)
		}
		return out
	case []map[string]any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = Strip(item)
		}
		return out
	default:
		return v
	}
}

// StripJSON removes sealed keys from a JSON document or from JSON Lines. It
// refuses text it cannot parse, because that text may still hold an answer.
func StripJSON(raw []byte) ([]byte, error) {
	if json.Valid(raw) {
		v, err := decode(raw)
		if err != nil {
			return nil, err
		}
		return json.Marshal(Strip(v))
	}
	var out bytes.Buffer
	for i, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		v, err := decode(line)
		if err != nil {
			return nil, fmt.Errorf("line %d is not JSON: %w", i+1, err)
		}
		clean, err := json.Marshal(Strip(v))
		if err != nil {
			return nil, err
		}
		out.Write(clean)
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}

// decode keeps numbers exactly as written.
func decode(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected text after the value")
	}
	return v, nil
}
