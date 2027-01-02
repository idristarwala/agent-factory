// Package forecast provides labeled forecasting engines. Pure-Go models are
// always named go-fallback-*. They are never reported as statsforecast,
// LightGBM, Chronos, or TimesFM.
package forecast

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	EngineGoFallback     = "go-fallback"
	EngineStatsforecast  = "statsforecast"
	EngineLightGBM       = "lightgbm"
	EngineChronos        = "chronos"
	EngineTimesFM        = "timesfm"
	EngineHTTPAdapter    = "http-adapter"
	maxSeriesPoints      = 20000
	defaultQuantilesText = "0.1,0.5,0.9"
)

// Point is one timestamped observation.
type Point struct {
	TS    string  `json:"ts,omitempty"`
	Value float64 `json:"value"`
}

// CutoffResult is a PIT-truncated series plus leakage accounting.
type CutoffResult struct {
	Values        []float64 `json:"values"`
	Stamps        []string  `json:"stamps,omitempty"`
	Cutoff        string    `json:"cutoff,omitempty"`
	Used          int       `json:"used"`
	DroppedFuture int       `json:"dropped_future"`
	LeakageEvents int       `json:"leakage_events"`
	// ImputedStockouts are the periods filled in because nothing was in stock.
	ImputedStockouts []StockoutWindow `json:"imputed_stockouts,omitempty"`
}

// ParseSeries accepts []float64, []any numbers, or []{ts,value} objects.
func ParseSeries(raw any) ([]float64, []string, error) {
	if raw == nil {
		return nil, nil, fmt.Errorf("values are required")
	}
	switch v := raw.(type) {
	case []float64:
		if len(v) > maxSeriesPoints {
			return nil, nil, fmt.Errorf("series longer than %d", maxSeriesPoints)
		}
		for _, f := range v {
			if _, err := toFloat(f); err != nil {
				return nil, nil, err
			}
		}
		return append([]float64{}, v...), nil, nil
	case []any:
		if len(v) > maxSeriesPoints {
			return nil, nil, fmt.Errorf("series longer than %d", maxSeriesPoints)
		}
		vals := make([]float64, 0, len(v))
		stamps := make([]string, 0, len(v))
		anyStamp := false
		for _, item := range v {
			switch row := item.(type) {
			case map[string]any:
				f, err := toFloat(firstPresent(row, "value", "y", "sales", "demand"))
				if err != nil {
					return nil, nil, err
				}
				vals = append(vals, f)
				ts := strings.TrimSpace(fmt.Sprint(firstPresent(row, "ts", "timestamp", "ds", "date")))
				if ts == "<nil>" {
					ts = ""
				}
				if ts != "" {
					anyStamp = true
				}
				stamps = append(stamps, ts)
			default:
				f, err := toFloat(item)
				if err != nil {
					return nil, nil, err
				}
				vals = append(vals, f)
				stamps = append(stamps, "")
			}
		}
		if !anyStamp {
			stamps = nil
		}
		return vals, stamps, nil
	default:
		return nil, nil, fmt.Errorf("values must be an array")
	}
}

// ApplyCutoff drops observations after as_of and cutoff_index, whichever is
// earlier. Future points are never used for fitting. If refuseFuture is true,
// any future point is an error. With as_of every value needs a time that can be
// read, because nothing else shows that it is not from the future.
func ApplyCutoff(values []float64, stamps []string, asOf string, cutoffIndex int, refuseFuture bool) (CutoffResult, error) {
	out := CutoffResult{Cutoff: asOf, Values: append([]float64{}, values...), Stamps: append([]string{}, stamps...)}
	keep := make([]bool, len(values))
	for i := range keep {
		keep[i] = cutoffIndex <= 0 || i < cutoffIndex
	}
	if strings.TrimSpace(asOf) != "" {
		cut, err := parseTime(asOf)
		if err != nil {
			return out, fmt.Errorf("invalid as_of cutoff: %w", err)
		}
		if len(stamps) != len(values) {
			return out, fmt.Errorf("as_of needs a timestamp for every value; pass timestamps with one entry per value, or use cutoff_index")
		}
		for i, ts := range stamps {
			t, err := parseTime(ts)
			if err != nil {
				return out, fmt.Errorf("as_of cannot be checked: value %d has the timestamp %q, which is missing or cannot be read", i+1, ts)
			}
			keep[i] = keep[i] && !t.After(cut)
		}
	}
	vals := make([]float64, 0, len(values))
	kept := make([]string, 0, len(stamps))
	for i, v := range values {
		if !keep[i] {
			out.DroppedFuture++
			continue
		}
		vals = append(vals, v)
		if len(stamps) == len(values) {
			kept = append(kept, stamps[i])
		}
	}
	if refuseFuture && out.DroppedFuture > 0 {
		out.LeakageEvents = out.DroppedFuture
		return out, fmt.Errorf("point-in-time cutoff refused %d future observations", out.DroppedFuture)
	}
	out.Values, out.Stamps, out.Used = vals, kept, len(vals)
	return out, nil
}

func parseTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z", "2006-01-02 15:04:05", "2006-01-02", "2006-01-02T15:04:05"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparsed time")
}

// toFloat refuses NaN and infinity. They would pass through a model and come
// out as "nothing found".
func toFloat(v any) (float64, error) {
	f, err := parseFloat(v)
	if err == nil && (math.IsNaN(f) || math.IsInf(f, 0)) {
		return 0, fmt.Errorf("values must be finite numbers")
	}
	return f, err
}

func parseFloat(v any) (float64, error) {
	switch n := v.(type) {
	case float64:
		return n, nil
	case float32:
		return float64(n), nil
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	case jsonNumber:
		return n.Float64()
	case string:
		return strconv.ParseFloat(n, 64)
	default:
		return 0, fmt.Errorf("non-numeric value")
	}
}

type jsonNumber interface{ Float64() (float64, error) }

func firstPresent(row map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := row[k]; ok {
			return v
		}
	}
	return nil
}

func mean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range values {
		s += v
	}
	return s / float64(len(values))
}

func variance(values []float64) float64 {
	if len(values) < 2 {
		return 0
	}
	m := mean(values)
	s := 0.0
	for _, v := range values {
		d := v - m
		s += d * d
	}
	return s / float64(len(values)-1)
}

func stdev(values []float64) float64 { return math.Sqrt(variance(values)) }

func clipNonNeg(values []float64) []float64 {
	out := make([]float64, len(values))
	for i, v := range values {
		if v < 0 {
			out[i] = 0
		} else {
			out[i] = v
		}
	}
	return out
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func copyFloats(v []float64) []float64 { return append([]float64{}, v...) }
