package discovery

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// RunDetectorBaseline runs what needs no agent: the checks a pack ships with and
// the general scan for changes over time, which also sees climbs and changed cycles
// that no pack check names. It is the score to beat, for benchmarks and scorecards. Discovery
// never calls it, and its output never reaches an agent. Every finding is tagged
// pack_detector.
func (l *Loop) RunDetectorBaseline(ctx context.Context, d model.Domain, req Request, records []map[string]any) (DiscoveryQueryPlan, []Pattern, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	plan := DiscoveryQueryPlan{
		Kind: "starlark", Path: discoveryPathDetector, SliceKeys: discoverySliceKeys(d, req, records),
		Measure: detectorMeasure(d.PatternVocab), TimeFields: d.PatternVocab.TimeFields,
		Valuer: economics.NewValuer(records, req.Economics),
	}
	if len(d.PatternVocab.Detectors) == 0 {
		return plan, nil, nil
	}
	script, err := detectorScript(d.PatternVocab)
	if err != nil {
		return plan, nil, err
	}
	plan.Starlark = script
	// One check at a time, so that many checks on many rows stay within what one
	// script may do, and each finding carries only the check it came from.
	found := []Pattern{}
	measure := inferMeasure(req, records, d.PatternVocab)
	scanned, _ := l.scanDiscoveryTools(ctx, d, req, records, plan.SliceKeys, measure)
	for _, hit := range scanned {
		// A plain difference between slices is usual. Only a change says that something
		// happened.
		if hit.LevelShift {
			hit.Measure = first(hit.Measure, measure)
			found = append(found, hit)
		}
	}
	for _, det := range d.PatternVocab.Detectors {
		one := d.PatternVocab
		one.Detectors = []model.PatternDetector{det}
		single := plan
		if single.Starlark, err = detectorScript(one); err != nil {
			return plan, nil, err
		}
		hits, err := l.ExecuteDiscoveryPlan(ctx, single, d, req, records)
		if err != nil {
			return plan, nil, fmt.Errorf("detector baseline: %w", err)
		}
		for _, hit := range filterDiscoveryFindings(hits, records, single) {
			hit.Measure, hit.Path = first(hit.Measure, plan.Measure), discoveryPathDetector
			hit = scoreDiscoveryFindings([]Pattern{hit}, records, single)[0]
			found = addEvent(found, hit, records)
		}
	}
	family := newTestFamily()
	family.add(found, records, plan.Measure)
	plan.HypothesesTested = family.total()
	kept, _ := verifyDiscoveryFindings(filterDiscoveryFindings(found, records, plan), records, plan)
	for i := range kept {
		kept[i].Path = discoveryPathDetector
	}
	return plan, kept, nil
}

// addEvent adds what a pack check found and keeps one name for each event in a
// slice. A name from the field, such as a shelf that stopped selling, is better
// than a general one, such as a lower level, and a check is better than the scan.
// Whether a level stepped or climbed is settled later, by oneNamePerChange.
func addEvent(found []Pattern, hit Pattern, records []map[string]any) []Pattern {
	if hit.PValue > learning.DefaultAlpha || !DiscoveryEffectPasses(hit, records, hit.Measure) {
		// It will not pass the final gates, so it must not replace anything.
		return append(found, hit)
	}
	kept := make([]Pattern, 0, len(found)+1)
	for _, old := range found {
		if old.Measure != hit.Measure || fmt.Sprint(old.Slice) != fmt.Sprint(hit.Slice) {
			kept = append(kept, old)
			continue
		}
		is, was := changeKind(hit.Mechanism), changeKind(old.Mechanism)
		switch {
		case is != "" && was == "" && old.Path == discoveryPathDetector && old.PValue <= learning.DefaultAlpha:
			return found
		case is == "" || was == "":
		case is != was, is == "level" && old.LevelShift && old.QueryKind == "tool":
			kept = append(kept, old)
		}
	}
	return append(kept, hit)
}

func detectorMeasure(vocab model.PatternVocab) string {
	if v := vocab.DataMappings["value"]; v != "" {
		return v
	}
	for _, det := range vocab.Detectors {
		if det.Metric != "" {
			return det.Metric
		}
	}
	return "value"
}

// detectorScript writes the detectors into the script, so the holdout can repeat
// the query without being handed anything else.
func detectorScript(vocab model.PatternVocab) (string, error) {
	encoded, err := json.Marshal(detectorMaps(vocab))
	if err != nil {
		return "", err
	}
	return "detectors = " + string(encoded) + "\n" + packDiscoveryStarlark(), nil
}
