package governance

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var moneyText = regexp.MustCompile(`^(\()?\s*([+\-−])?\s*(?:[A-Za-z]{1,3}\s*)?\p{Sc}?\s*([+\-−])?\s*(\d[\d.,'’_\s\x{00A0}\x{202F}]*|\.\d+)\s*(?:\p{Sc}|([A-Za-z]+)\b.*|\)|%)*\s*$`)

var moneyScale = map[string]float64{
	"k": 1e3, "thousand": 1e3, "m": 1e6, "mm": 1e6, "mn": 1e6, "million": 1e6, "b": 1e9, "bn": 1e9, "billion": 1e9,
}

// SpendAmount reads how much money an action's content moves, from the first key
// that holds an amount. The result is never negative, so a refund or a credit
// counts for its full size and cannot offset other spend. An amount that is
// present but cannot be read counts as more than any limit.
func SpendAmount(content map[string]any, keys ...string) float64 {
	for _, key := range keys {
		v, ok := content[key]
		if !ok || v == nil {
			continue
		}
		if text, isText := v.(string); isText && strings.TrimSpace(text) == "" {
			continue
		}
		n, readable := moneyValue(v, 0)
		if !readable {
			if key == "value" {
				// "value" often names something other than money.
				continue
			}
			return math.Inf(1)
		}
		if n != 0 {
			return math.Abs(n)
		}
	}
	return 0
}

func moneyValue(v any, depth int) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, !math.IsNaN(t)
	case float32:
		return float64(t), !math.IsNaN(float64(t))
	case int:
		return float64(t), true
	case int32:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		return parseMoney(t.String())
	case string:
		return parseMoney(t)
	case map[string]any:
		if depth > 2 {
			return 0, false
		}
		for _, key := range []string{"amount", "value"} {
			if inner, ok := t[key]; ok {
				return moneyValue(inner, depth+1)
			}
		}
	}
	return 0, false
}

func parseMoney(text string) (float64, bool) {
	text = strings.TrimSpace(text)
	if n, err := strconv.ParseFloat(text, 64); err == nil && !math.IsNaN(n) {
		return n, true
	}
	m := moneyText.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(plainDigits(m[4]), 64)
	if err != nil {
		return 0, false
	}
	if scale, ok := moneyScale[strings.ToLower(m[5])]; ok {
		n *= scale
	}
	if m[1] != "" || m[2] == "-" || m[2] == "−" || m[3] == "-" || m[3] == "−" {
		n = -n
	}
	return n, true
}

// plainDigits turns "1,234.50", "1.234,50" and "1 234,50" into "1234.50".
func plainDigits(text string) string {
	text = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '.' || r == ',' {
			return r
		}
		return -1
	}, text)
	dot, comma := strings.LastIndex(text, "."), strings.LastIndex(text, ",")
	decimal := ""
	switch {
	case dot >= 0 && comma >= 0:
		decimal = "."
		if comma > dot {
			decimal = ","
		}
	case dot >= 0 && strings.Count(text, ".") == 1:
		decimal = "."
	case comma >= 0 && strings.Count(text, ",") == 1 && len(text)-comma-1 != 3:
		decimal = ","
	}
	if decimal == "" {
		return strings.NewReplacer(".", "", ",", "").Replace(text)
	}
	at := strings.LastIndex(text, decimal)
	strip := strings.NewReplacer(".", "", ",", "")
	return strip.Replace(text[:at]) + "." + strip.Replace(text[at+1:])
}
