package learning

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var (
	percentAdjust = regexp.MustCompile(`(?i)(?:increase|raise|add|up|decrease|lower|reduce|cut)?\s*(?:the\s+)?(?:forecast|value|quantity|demand|price)?\s*(?:by\s+)?([+-]?\d+(?:\.\d+)?)\s*%`)
	signedPercent = regexp.MustCompile(`([+-]\d+(?:\.\d+)?)\s*%`)
	multiplyAdj   = regexp.MustCompile(`(?i)(?:x|×|\*|multiply(?:\s+by)?)\s*([+-]?\d+(?:\.\d+)?)`)
	offsetAdj     = regexp.MustCompile(`(?i)([+-]\d+(?:\.\d+)?)\s*(?:units?|unit)?`)
	fieldHint     = regexp.MustCompile(`(?i)\b(sale_price|list_price|forecast|demand|quantity|price|answer)\b`)
)

// NumericAdjustment is a typed relative or absolute change to a numeric answer.
type NumericAdjustment struct {
	Field    string   `json:"field,omitempty"`
	Percent  *float64 `json:"percent,omitempty"`
	Multiply *float64 `json:"multiply,omitempty"`
	Offset   *float64 `json:"offset,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
}

// AdjustmentTrace records one applied numeric change.
type AdjustmentTrace struct {
	LessonID string  `json:"lesson_id,omitempty"`
	Field    string  `json:"field,omitempty"`
	Before   any     `json:"before"`
	After    any     `json:"after"`
	Applied  bool    `json:"applied"`
	Reason   string  `json:"reason,omitempty"`
	Value    float64 `json:"value,omitempty"`
}

func floatPtr(v float64) *float64 { return &v }

// ParseNumericAdjustments extracts typed adjustments from an effect map or words.
func ParseNumericAdjustments(effect map[string]any, words string) []NumericAdjustment {
	var out []NumericAdjustment
	if effect != nil {
		out = append(out, adjustmentsFromAny(effect["adjustments"])...)
		out = append(out, adjustmentsFromAny(effect["numeric"])...)
		if adj, ok := adjustmentFromMap(effect); ok {
			out = append(out, adj)
		}
		if fields, ok := effect["fields"].(map[string]any); ok {
			for name, raw := range fields {
				if adj, ok := adjustmentFromValue(name, raw); ok {
					out = append(out, adj)
				}
			}
		}
	}
	if len(out) == 0 {
		if adj, ok := ParseAdjustmentWords(words); ok {
			out = append(out, adj)
		}
	}
	return normalizeAdjustments(out)
}

// ParseAdjustmentWords reads +15%, x1.1, or -3 units from plain language.
func ParseAdjustmentWords(words string) (NumericAdjustment, bool) {
	text := strings.TrimSpace(words)
	if text == "" {
		return NumericAdjustment{}, false
	}
	adj := NumericAdjustment{}
	if m := fieldHint.FindStringSubmatch(text); len(m) == 2 {
		adj.Field = strings.ToLower(m[1])
		if adj.Field == "answer" {
			adj.Field = ""
		}
	}
	lowered := strings.ToLower(text)
	if m := signedPercent.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil && finite(n) {
			adj.Percent = floatPtr(n)
			return adj, true
		}
	}
	if m := percentAdjust.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil && finite(n) {
			if n > 0 && (strings.Contains(lowered, "decrease") || strings.Contains(lowered, "lower") || strings.Contains(lowered, "reduce") || strings.Contains(lowered, "cut")) {
				n = -n
			}
			adj.Percent = floatPtr(n)
			return adj, true
		}
	}
	if m := multiplyAdj.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil && finite(n) {
			adj.Multiply = floatPtr(n)
			return adj, true
		}
	}
	if strings.Contains(lowered, "unit") || strings.HasPrefix(strings.TrimSpace(text), "+") || strings.HasPrefix(strings.TrimSpace(text), "-") {
		if m := offsetAdj.FindStringSubmatch(text); len(m) == 2 {
			if n, err := strconv.ParseFloat(m[1], 64); err == nil && finite(n) {
				adj.Offset = floatPtr(n)
				return adj, true
			}
		}
	}
	return NumericAdjustment{}, false
}

func adjustmentsFromAny(raw any) []NumericAdjustment {
	switch t := raw.(type) {
	case []NumericAdjustment:
		return t
	case []any:
		var out []NumericAdjustment
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				if adj, ok := adjustmentFromMap(m); ok {
					out = append(out, adj)
				}
			}
		}
		return out
	case map[string]any:
		if adj, ok := adjustmentFromMap(t); ok {
			return []NumericAdjustment{adj}
		}
	}
	return nil
}

func adjustmentFromValue(field string, raw any) (NumericAdjustment, bool) {
	switch t := raw.(type) {
	case string:
		adj, ok := ParseAdjustmentWords(t)
		if ok {
			adj.Field = field
		}
		return adj, ok
	case map[string]any:
		adj, ok := adjustmentFromMap(t)
		if ok && adj.Field == "" {
			adj.Field = field
		}
		return adj, ok
	default:
		return NumericAdjustment{}, false
	}
}

func adjustmentFromMap(m map[string]any) (NumericAdjustment, bool) {
	if m == nil {
		return NumericAdjustment{}, false
	}
	adj := NumericAdjustment{}
	if field, _ := m["field"].(string); field != "" {
		adj.Field = field
	}
	if n, ok := firstNumber(m, "percent", "pct", "percentage"); ok {
		adj.Percent = floatPtr(n)
	}
	if n, ok := firstNumber(m, "multiply", "factor", "times"); ok {
		adj.Multiply = floatPtr(n)
	}
	if n, ok := firstNumber(m, "offset", "add", "delta"); ok {
		adj.Offset = floatPtr(n)
	}
	if n, ok := firstNumber(m, "min", "minimum"); ok {
		adj.Min = floatPtr(n)
	}
	if n, ok := firstNumber(m, "max", "maximum"); ok {
		adj.Max = floatPtr(n)
	}
	if adj.Percent == nil && adj.Multiply == nil && adj.Offset == nil {
		return NumericAdjustment{}, false
	}
	return adj, true
}

func firstNumber(m map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		if raw, ok := m[key]; ok {
			if n, ok := ParseScoreNumber(raw); ok {
				return n, true
			}
		}
	}
	return 0, false
}

func normalizeAdjustments(in []NumericAdjustment) []NumericAdjustment {
	out := make([]NumericAdjustment, 0, len(in))
	for _, adj := range in {
		if adj.Percent != nil && !finite(*adj.Percent) {
			continue
		}
		if adj.Multiply != nil && !finite(*adj.Multiply) {
			continue
		}
		if adj.Offset != nil && !finite(*adj.Offset) {
			continue
		}
		if adj.Percent == nil && adj.Multiply == nil && adj.Offset == nil {
			continue
		}
		out = append(out, adj)
	}
	return out
}

// HasNumericAdjustment reports whether an effect carries a relative numeric change.
func HasNumericAdjustment(effect map[string]any) bool {
	return len(ParseNumericAdjustments(effect, "")) > 0
}

// HasFixedEffect reports whether an effect replaces an answer or field value.
func HasFixedEffect(effect map[string]any) bool {
	if effect == nil {
		return false
	}
	if _, ok := effect["answer"]; ok && effect["answer"] != nil {
		return true
	}
	fields, _ := effect["fields"].(map[string]any)
	for _, raw := range fields {
		if _, isAdj := adjustmentFromValue("", raw); isAdj {
			continue
		}
		if raw != nil {
			return true
		}
	}
	return false
}

// ApplyNumericAdjustments applies multiply/percent, then offset, then clamps.
// Invalid or non-numeric targets are left unchanged and flagged.
func ApplyNumericAdjustments(answer any, adjustments []NumericAdjustment) (any, []AdjustmentTrace) {
	if len(adjustments) == 0 {
		return answer, nil
	}
	traces := make([]AdjustmentTrace, 0, len(adjustments))
	current := answer
	for _, adj := range orderAdjustments(adjustments) {
		next, trace := applyOneAdjustment(current, adj)
		traces = append(traces, trace)
		if trace.Applied {
			current = next
		}
	}
	return current, traces
}

func orderAdjustments(in []NumericAdjustment) []NumericAdjustment {
	var mul, add []NumericAdjustment
	for _, adj := range in {
		if adj.Percent != nil || adj.Multiply != nil {
			mul = append(mul, adj)
		} else {
			add = append(add, adj)
		}
	}
	return append(mul, add...)
}

func applyOneAdjustment(answer any, adj NumericAdjustment) (any, AdjustmentTrace) {
	trace := AdjustmentTrace{Field: adj.Field, Before: answer}
	if adj.Field != "" {
		m, ok := answer.(map[string]any)
		if !ok {
			// Scalar answers are the named target itself, so a field tag still applies.
			return applyScalarAdjustment(answer, adj)
		}
		copied := map[string]any{}
		for k, v := range m {
			copied[k] = v
		}
		_, fieldTrace := applyScalarAdjustment(copied[adj.Field], adj)
		fieldTrace.Field = adj.Field
		fieldTrace.Before = copied[adj.Field]
		if fieldTrace.Applied {
			copied[adj.Field] = fieldTrace.After
			fieldTrace.After = copied
			return copied, fieldTrace
		}
		fieldTrace.After = answer
		return answer, fieldTrace
	}
	if m, ok := answer.(map[string]any); ok {
		copied := map[string]any{}
		applied := false
		for k, v := range m {
			_, fieldTrace := applyScalarAdjustment(v, adj)
			if fieldTrace.Applied {
				copied[k] = fieldTrace.After
				applied = true
			} else {
				copied[k] = v
			}
		}
		if !applied {
			trace.Reason = "no numeric fields to adjust"
			trace.After = answer
			return answer, trace
		}
		trace.Applied = true
		trace.After = copied
		return copied, trace
	}
	return applyScalarAdjustment(answer, adj)
}

func applyScalarAdjustment(value any, adj NumericAdjustment) (any, AdjustmentTrace) {
	trace := AdjustmentTrace{Field: adj.Field, Before: value, After: value}
	n, ok := ParseScoreNumber(value)
	if !ok {
		trace.Reason = "non-numeric target"
		return value, trace
	}
	next := n
	if adj.Percent != nil {
		next = next * (1 + *adj.Percent/100)
	}
	if adj.Multiply != nil {
		next = next * *adj.Multiply
	}
	if adj.Offset != nil {
		next = next + *adj.Offset
	}
	if adj.Min != nil && next < *adj.Min {
		next = *adj.Min
	}
	if adj.Max != nil && next > *adj.Max {
		next = *adj.Max
	}
	if !finite(next) {
		trace.Reason = "non-finite result"
		return value, trace
	}
	next = math.Round(next*1e9) / 1e9
	trace.Applied = true
	trace.After = next
	trace.Value = next
	return next, trace
}

// AdjustmentsConflict reports incompatible numeric or mixed fixed/numeric effects.
func AdjustmentsConflict(left, right map[string]any) bool {
	leftAdj := ParseNumericAdjustments(left, "")
	rightAdj := ParseNumericAdjustments(right, "")
	leftFixed := HasFixedEffect(left)
	rightFixed := HasFixedEffect(right)
	if (leftFixed && len(rightAdj) > 0) || (rightFixed && len(leftAdj) > 0) {
		if overlappingAdjustmentFields(left, right, leftAdj, rightAdj) {
			return true
		}
	}
	for _, a := range leftAdj {
		for _, b := range rightAdj {
			if a.Field != "" && b.Field != "" && a.Field != b.Field {
				continue
			}
			if sameAdjustment(a, b) {
				continue
			}
			if opposing(a, b) || differentSameKind(a, b) {
				return true
			}
		}
	}
	return false
}

func overlappingAdjustmentFields(left, right map[string]any, leftAdj, rightAdj []NumericAdjustment) bool {
	fields := map[string]bool{}
	collectFixedFields(left, fields)
	collectFixedFields(right, fields)
	if len(fields) == 0 {
		return true
	}
	for _, adj := range append(leftAdj, rightAdj...) {
		if adj.Field == "" || fields[adj.Field] {
			return true
		}
	}
	return false
}

func collectFixedFields(effect map[string]any, into map[string]bool) {
	if effect == nil {
		return
	}
	if _, ok := effect["answer"]; ok {
		into[""] = true
	}
	fields, _ := effect["fields"].(map[string]any)
	for name, raw := range fields {
		if _, isAdj := adjustmentFromValue(name, raw); isAdj {
			continue
		}
		into[name] = true
	}
}

func sameAdjustment(a, b NumericAdjustment) bool {
	return ptrEq(a.Percent, b.Percent) && ptrEq(a.Multiply, b.Multiply) && ptrEq(a.Offset, b.Offset) && a.Field == b.Field
}

func ptrEq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func opposing(a, b NumericAdjustment) bool {
	if a.Percent != nil && b.Percent != nil && (*a.Percent)*(*b.Percent) < 0 {
		return true
	}
	if a.Offset != nil && b.Offset != nil && (*a.Offset)*(*b.Offset) < 0 {
		return true
	}
	if a.Multiply != nil && b.Multiply != nil && ((*a.Multiply-1)*(*b.Multiply-1) < 0) {
		return true
	}
	return false
}

func differentSameKind(a, b NumericAdjustment) bool {
	if a.Percent != nil && b.Percent != nil && *a.Percent != *b.Percent {
		return true
	}
	if a.Multiply != nil && b.Multiply != nil && *a.Multiply != *b.Multiply {
		return true
	}
	if a.Offset != nil && b.Offset != nil && *a.Offset != *b.Offset {
		return true
	}
	return false
}

// FormatAdjustment renders a compact description for lesson statements.
func FormatAdjustment(adj NumericAdjustment) string {
	parts := []string{}
	if adj.Percent != nil {
		parts = append(parts, fmt.Sprintf("%+g%%", *adj.Percent))
	}
	if adj.Multiply != nil {
		parts = append(parts, fmt.Sprintf("x%g", *adj.Multiply))
	}
	if adj.Offset != nil {
		parts = append(parts, fmt.Sprintf("%+g", *adj.Offset))
	}
	if adj.Field != "" {
		return adj.Field + " " + strings.Join(parts, " ")
	}
	return strings.Join(parts, " ")
}

// ClampFinite keeps a value inside optional bounds without producing NaN.
func ClampFinite(v float64, min, max *float64) float64 {
	if !finite(v) {
		return 0
	}
	if min != nil && v < *min {
		v = *min
	}
	if max != nil && v > *max {
		v = *max
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return 0
	}
	return v
}
