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

// ApplyCutoff drops observations after as_of / cutoff_index. Future points are
// never used for fitting. If refuseFuture is true, any future point is an error.
func ApplyCutoff(values []float64, stamps []string, asOf string, cutoffIndex int, refuseFuture bool) (CutoffResult, error) {
	out := CutoffResult{Cutoff: asOf, Values: append([]float64{}, values...), Stamps: append([]string{}, stamps...)}
	if cutoffIndex > 0 && cutoffIndex < len(values) {
		dropped := len(values) - cutoffIndex
		out.DroppedFuture = dropped
		if refuseFuture && dropped > 0 {
			out.LeakageEvents = dropped
			return out, fmt.Errorf("point-in-time cutoff refused %d future observations", dropped)
		}
		out.Values = append([]float64{}, values[:cutoffIndex]...)
		if len(stamps) == len(values) {
			out.Stamps = append([]string{}, stamps[:cutoffIndex]...)
		}
		out.Used = len(out.Values)
		return out, nil
	}
	if strings.TrimSpace(asOf) == "" || len(stamps) != len(values) {
		out.Used = len(out.Values)
		return out, nil
	}
	cut, err := parseTime(asOf)
	if err != nil {
		return out, fmt.Errorf("invalid as_of cutoff: %w", err)
	}
	vals := make([]float64, 0, len(values))
	kept := make([]string, 0, len(values))
	for i, ts := range stamps {
		if ts == "" {
			vals = append(vals, values[i])
			kept = append(kept, ts)
			continue
		}
		t, err := parseTime(ts)
		if err != nil {
			vals = append(vals, values[i])
			kept = append(kept, ts)
			continue
		}
		if t.After(cut) {
			out.DroppedFuture++
			continue
		}
		vals = append(vals, values[i])
		kept = append(kept, ts)
	}
	if refuseFuture && out.DroppedFuture > 0 {
		out.LeakageEvents = out.DroppedFuture
		return out, fmt.Errorf("point-in-time cutoff refused %d future observations", out.DroppedFuture)
	}
	out.Values = vals
	out.Stamps = kept
	out.Used = len(vals)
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
