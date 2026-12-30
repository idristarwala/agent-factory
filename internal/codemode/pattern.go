package codemode

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/rca"
	"github.com/idristarwala/agent-factory/internal/timeseries"
	"go.starlark.net/starlark"
)

type patternModuleValue struct {
	members starlark.StringDict
}

func patternModule(state *evalState) starlark.Value {
	return patternModuleValue{members: patternBuiltins(state)}
}

func (m patternModuleValue) String() string       { return "pattern" }
func (m patternModuleValue) Type() string         { return "module" }
func (m patternModuleValue) Freeze()              { m.members.Freeze() }
func (m patternModuleValue) Truth() starlark.Bool { return starlark.True }
func (m patternModuleValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable: pattern")
}
func (m patternModuleValue) Attr(name string) (starlark.Value, error) {
	if v, ok := m.members[name]; ok {
		return v, nil
	}
	return nil, nil
}
func (m patternModuleValue) AttrNames() []string {
	names := make([]string, 0, len(m.members))
	for name := range m.members {
		names = append(names, name)
	}
	return names
}

func patternBuiltins(state *evalState) starlark.StringDict {
	return starlark.StringDict{
		"score_anomalies":        starlark.NewBuiltin("score_anomalies", state.patternScoreAnomalies),
		"detect_changepoints":    starlark.NewBuiltin("detect_changepoints", state.patternDetectChangepoints),
		"score_subsequences":     starlark.NewBuiltin("score_subsequences", state.patternScoreSubsequences),
		"localize_multidim_rca":  starlark.NewBuiltin("localize_multidim_rca", state.patternLocalize),
		"discover_causal_graph":  starlark.NewBuiltin("discover_causal_graph", state.patternDiscoverCausal),
		"estimate_causal_effect": starlark.NewBuiltin("estimate_causal_effect", state.patternEstimateCausal),
		"vus":                    starlark.NewBuiltin("vus", state.patternVUS),
	}
}

func (s *evalState) patternScoreAnomalies(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("score_anomalies", args, kwargs)
	if err != nil {
		return nil, err
	}
	got := timeseries.ScoreAnomalies(xs, nil, 3.5)
	return toStarlark(got.ScoreMap())
}

func (s *evalState) patternDetectChangepoints(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	method := "both"
	if err := starlark.UnpackArgs("detect_changepoints", args, kwargs, "xs", &series, "method?", &method); err != nil {
		return nil, err
	}
	xs, err := numericList(series)
	if err != nil {
		return nil, err
	}
	if err := s.chargeRows(len(xs)); err != nil {
		return nil, err
	}
	cps := timeseries.DetectChangepoints(xs, method, 0)
	rows := make([]map[string]any, 0, len(cps))
	for _, cp := range cps {
		rows = append(rows, map[string]any{"index": cp.Index, "score": cp.Score, "kind": cp.Kind, "method": cp.Method})
	}
	return toStarlark(map[string]any{"change_points": rows, "n": len(xs), "method": method})
}

func (s *evalState) patternScoreSubsequences(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	xs, err := s.unpackSeries("score_subsequences", args, kwargs)
	if err != nil {
		return nil, err
	}
	got := timeseries.ScoreSubsequences(xs, 0)
	return toStarlark(map[string]any{"scores": got.Scores, "discords": intsToAny(got.Discords), "window": got.Window, "n": got.N})
}

func (s *evalState) patternLocalize(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var records starlark.Value
	var dimensions starlark.Value
	kpi := "kpi"
	if err := starlark.UnpackArgs("localize_multidim_rca", args, kwargs, "records", &records, "dimensions", &dimensions, "kpi?", &kpi); err != nil {
		return nil, err
	}
	recs := starlarkRecords(records)
	if err := s.chargeRows(len(recs)); err != nil {
		return nil, err
	}
	got, err := rca.Localize(recs, rca.Options{Dimensions: starlarkStrings(dimensions), KPI: kpi})
	if err != nil {
		return nil, err
	}
	return toStarlark(got.ResultMap())
}

func (s *evalState) patternDiscoverCausal(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	if err := starlark.UnpackArgs("discover_causal_graph", args, kwargs, "series", &series); err != nil {
		return nil, err
	}
	parsed, err := starlarkSeries(series)
	if err != nil {
		return nil, err
	}
	got, err := causal.DiscoverGraph(parsed, causal.DefaultMaxLag, causal.DefaultAlpha)
	if err != nil {
		return nil, err
	}
	return toStarlark(got.GraphMap())
}

func (s *evalState) patternEstimateCausal(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	treatment, outcome := "", ""
	if err := starlark.UnpackArgs("estimate_causal_effect", args, kwargs, "series", &series, "treatment", &treatment, "outcome", &outcome); err != nil {
		return nil, err
	}
	parsed, err := starlarkSeries(series)
	if err != nil {
		return nil, err
	}
	got, err := causal.EstimateEffect(parsed, treatment, outcome, nil)
	if err != nil {
		return nil, err
	}
	return toStarlark(got.EffectMap())
}

func (s *evalState) patternVUS(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var scores starlark.Value
	var labels starlark.Value
	if err := starlark.UnpackArgs("vus", args, kwargs, "scores", &scores, "labels", &labels); err != nil {
		return nil, err
	}
	xs, err := numericList(scores)
	if err != nil {
		return nil, err
	}
	ysRaw, err := numericList(labels)
	if err != nil {
		return nil, err
	}
	ys := make([]int, len(ysRaw))
	for i, v := range ysRaw {
		if v != 0 {
			ys[i] = 1
		}
	}
	got := timeseries.VUS(xs, ys, 0)
	return toStarlark(map[string]any{"vus_pr": got.VUSPR, "vus_roc": got.VUSROC, "max_buffer": got.MaxBuffer, "n": got.N})
}

func starlarkRecords(v starlark.Value) []rca.Record {
	list, ok := v.(*starlark.List)
	if !ok {
		return nil
	}
	out := make([]rca.Record, 0, list.Len())
	iter := list.Iterate()
	defer iter.Done()
	var item starlark.Value
	i := 0
	for iter.Next(&item) {
		i++
		fields := map[string]any{}
		if dict, ok := item.(*starlark.Dict); ok {
			for _, pair := range dict.Items() {
				fields[strings.Trim(pair[0].String(), `"`)] = fromStarlark(pair[1])
			}
		}
		out = append(out, rca.Record{ID: fmt.Sprintf("r%d", i), Fields: fields})
	}
	return out
}

func starlarkStrings(v starlark.Value) []string {
	list, ok := v.(*starlark.List)
	if !ok {
		return nil
	}
	out := make([]string, 0, list.Len())
	iter := list.Iterate()
	defer iter.Done()
	var item starlark.Value
	for iter.Next(&item) {
		out = append(out, strings.Trim(item.String(), `"`))
	}
	return out
}

func starlarkSeries(v starlark.Value) (map[string][]float64, error) {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("series must be a dict of lists")
	}
	out := map[string][]float64{}
	for _, pair := range dict.Items() {
		name := strings.Trim(pair[0].String(), `"`)
		xs, err := numericList(pair[1])
		if err != nil {
			return nil, err
		}
		out[name] = xs
	}
	return out, nil
}

func intsToAny(in []int) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}
