package target

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/idristarwala/agent-factory/internal/canonical"
)

func valuesMatch(observed, expected map[string]any) bool {
	if expected == nil {
		return true
	}
	for k, want := range expected {
		got, ok := observed[k]
		if !ok || !scalarOrJSONEqual(got, want) {
			return false
		}
	}
	return true
}

func scalarOrJSONEqual(got, want any) bool {
	if numericEqual(got, want) {
		return true
	}
	left, leftErr := canonical.JSON(got)
	right, rightErr := canonical.JSON(want)
	if leftErr == nil && rightErr == nil {
		return string(left) == string(right)
	}
	return fmt.Sprint(got) == fmt.Sprint(want)
}

func numericEqual(got, want any) bool {
	gf, gok := asNumber(got)
	wf, wok := asNumber(want)
	if !gok || !wok {
		return false
	}
	return math.Abs(gf-wf) < 1e-9
}

func asNumber(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	default:
		return 0, false
	}
}
