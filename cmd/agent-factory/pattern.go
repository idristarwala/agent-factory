package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/rca"
	"github.com/idristarwala/agent-factory/internal/timeseries"
)

func runPattern(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprintln(stderr, "usage: agent-factory pattern score-anomalies|detect-changepoints|score-subsequences|localize-rca|causal-graph|causal-effect|vus|eval --input FILE")
		return 2
	}
	fs := flag.NewFlagSet("pattern "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "", "JSON input path")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	payload := map[string]any{}
	if *input != "" {
		raw, err := os.ReadFile(*input)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	var (
		out any
		err error
	)
	switch args[0] {
	case "score-anomalies":
		values, convErr := jsonFloats(payload["values"])
		if convErr != nil {
			err = convErr
			break
		}
		out = timeseries.ScoreAnomalies(values, jsonInts(payload["periods"]), jsonFloat(payload["threshold"], 3.5)).ScoreMap()
	case "detect-changepoints":
		values, convErr := jsonFloats(payload["values"])
		if convErr != nil {
			err = convErr
			break
		}
		method, _ := payload["method"].(string)
		cps := timeseries.DetectChangepoints(values, method, jsonFloat(payload["penalty"], 0))
		out = map[string]any{"change_points": cps, "n": len(values)}
	case "score-subsequences":
		values, convErr := jsonFloats(payload["values"])
		if convErr != nil {
			err = convErr
			break
		}
		out = timeseries.ScoreSubsequences(values, int(jsonFloat(payload["window"], 0)))
	case "localize-rca":
		out, err = localizeFromJSON(payload)
	case "causal-graph":
		series, convErr := jsonSeries(payload["series"])
		if convErr != nil {
			err = convErr
			break
		}
		graph, gerr := causal.DiscoverGraph(series, int(jsonFloat(payload["max_lag"], 3)), jsonFloat(payload["alpha"], 0.05))
		if gerr != nil {
			err = gerr
			break
		}
		mapped := graph.GraphMap()
		if target, _ := payload["target"].(string); strings.TrimSpace(target) != "" {
			mapped["ranked_causes"] = causal.RankRootCauses(series, graph, target)
			mapped["correlation_baseline"] = causal.CorrelationBaseline(series, target)
		}
		out = mapped
	case "causal-effect":
		series, convErr := jsonSeries(payload["series"])
		if convErr != nil {
			err = convErr
			break
		}
		treatment, _ := payload["treatment"].(string)
		outcome, _ := payload["outcome"].(string)
		effect, eerr := causal.EstimateEffectLag(series, treatment, outcome, jsonStrings(payload["controls"]), int(jsonFloat(payload["lag"], -1)))
		if eerr != nil {
			err = eerr
			break
		}
		out = effect.EffectMap()
	case "vus":
		scores, convErr := jsonFloats(payload["scores"])
		if convErr != nil {
			err = convErr
			break
		}
		labelsF, convErr := jsonFloats(payload["labels"])
		if convErr != nil {
			err = convErr
			break
		}
		labels := make([]int, len(labelsF))
		for i, v := range labelsF {
			if v != 0 {
				labels[i] = 1
			}
		}
		out = timeseries.VUS(scores, labels, int(jsonFloat(payload["max_buffer"], 0)))
	case "eval":
		out, err = runPatternEval()
	default:
		fmt.Fprintf(stderr, "unknown pattern command %s\n", args[0])
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func localizeFromJSON(payload map[string]any) (any, error) {
	raw, _ := payload["records"].([]any)
	recs := make([]rca.Record, 0, len(raw))
	for i, item := range raw {
		row, _ := item.(map[string]any)
		recs = append(recs, rca.Record{ID: fmt.Sprintf("r%d", i+1), Fields: row})
	}
	got, err := rca.Localize(recs, rca.Options{
		Dimensions:  jsonStrings(payload["dimensions"]),
		KPI:         jsonString(payload["kpi"]),
		Numerator:   jsonString(payload["numerator"]),
		Denominator: jsonString(payload["denominator"]),
	})
	if err != nil {
		return nil, err
	}
	return got.ResultMap(), nil
}

func jsonFloats(raw any) ([]float64, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("expected numeric array")
	}
	out := make([]float64, 0, len(list))
	for _, item := range list {
		f := jsonFloat(item, math.NaN())
		if math.IsNaN(f) {
			return nil, fmt.Errorf("item %d is not a number", len(out)+1)
		}
		out = append(out, f)
	}
	return out, nil
}

func jsonInts(raw any) []int {
	list, _ := raw.([]any)
	out := make([]int, 0, len(list))
	for _, item := range list {
		out = append(out, int(jsonFloat(item, 0)))
	}
	return out
}

func jsonStrings(raw any) []string {
	list, _ := raw.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func jsonSeries(raw any) (map[string][]float64, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("series object is required")
	}
	out := map[string][]float64{}
	for k, v := range obj {
		xs, err := jsonFloats(v)
		if err != nil {
			return nil, err
		}
		out[k] = xs
	}
	return out, nil
}

func jsonFloat(v any, fallback float64) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case json.Number:
		f, err := n.Float64()
		if err == nil {
			return f
		}
	}
	return fallback
}

func jsonString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
