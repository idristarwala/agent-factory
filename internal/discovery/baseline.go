package discovery

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/model"
)

// RunDetectorBaseline runs the checks a pack ships with and nothing else. It is
// the score to beat, for benchmarks and scorecards. Discovery never calls it, and
// its output never reaches an agent. Every finding is tagged pack_detector.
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
		found = append(found, hits...)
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
