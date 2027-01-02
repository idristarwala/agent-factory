package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
)

const stewardDetectorToolPrefix = "detector_"

// DetectorToolName returns the read-only investigation tool name for a kept
// steward-written detector module.
func DetectorToolName(detectorID string) string {
	return stewardDetectorToolPrefix + strings.TrimSpace(detectorID)
}

// ListDetectors returns a domain's active detectors and immutable version history.
func (f *Factory) ListDetectors(domainID string) ([]model.PatternDetector, []model.PatternDetector, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, nil, err
	}
	active := append([]model.PatternDetector{}, d.PatternVocab.Detectors...)
	versions := append([]model.PatternDetector{}, d.PatternVocab.DetectorVersions...)
	return active, versions, nil
}

// BacktestAndPromoteDetectors validates and backtests candidate SQL/Starlark
// detector modules on a leak-free chronological or entity-block holdout,
// promotes only those showing positive holdout lift as immutable versions,
// and retires any existing active steward detectors that lost holdout lift.
func (f *Factory) BacktestAndPromoteDetectors(ctx context.Context, domainID string, candidates []model.PatternDetector, records []map[string]any, baselineScore float64) ([]discovery.DetectorBacktestResult, []string, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, nil, err
	}
	visible := discovery.StripHiddenColumns(records, f.storedHiddenColumns(d.ID))
	now := f.Clock.NowISO()
	results := make([]discovery.DetectorBacktestResult, 0, len(candidates))
	changed := false

	for _, cand := range candidates {
		res, err := discovery.BacktestDetectorModule(ctx, cand, d, visible, baselineScore, now)
		if err != nil {
			return nil, nil, err
		}
		if res.Kept {
			promoted, err := discovery.PromoteDetectorVersion(&d.PatternVocab, res.Detector, res.Score, now)
			if err != nil {
				res.Kept = false
				res.Reason = err.Error()
				res.Score.Kept = false
				res.Score.Reason = err.Error()
			} else {
				res.Detector = promoted
				changed = true
				f.event("steward_detector_promoted", map[string]any{
					"domain_id":     d.ID,
					"detector_id":   promoted.ID,
					"version":       promoted.Version,
					"kind":          promoted.Kind,
					"mechanism":     promoted.Mechanism,
					"holdout_split": promoted.HoldoutSplit,
					"holdout_score": res.Score.HoldoutScore,
					"lift":          res.Score.Lift,
				})
			}
		}
		results = append(results, res)
	}

	// Re-evaluate previously active steward detectors that were not just promoted.
	justPromoted := map[string]bool{}
	for _, res := range results {
		if res.Kept {
			justPromoted[res.Detector.ID] = true
		}
	}
	retired, reevalErr := discovery.ReevaluateActiveDetectors(ctx, &d.PatternVocab, d, visible, baselineScore, now, justPromoted)
	if reevalErr == nil && len(retired) > 0 {
		changed = true
		for _, id := range retired {
			f.event("steward_detector_retired", map[string]any{
				"domain_id":   d.ID,
				"detector_id": id,
				"reason":      "lost holdout lift on re-evaluation",
			})
		}
	}

	if changed {
		if err := f.save("domain", d.ID, d); err != nil {
			return results, retired, err
		}
	}
	return results, retired, nil
}

// RetireDetector retires an active steward-written detector module while keeping
// its immutable version history.
func (f *Factory) RetireDetector(actorID, domainID, detectorID, reason string) error {
	if _, err := f.requirePolicyActor(actorID, "RetireDetector"); err != nil {
		return err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return err
	}
	if err := discovery.RetireDetector(&d.PatternVocab, detectorID, reason); err != nil {
		return f.refuse("RetireDetector", err.Error())
	}
	if err := f.save("domain", d.ID, d); err != nil {
		return err
	}
	f.event("steward_detector_retired", map[string]any{
		"domain_id":   d.ID,
		"detector_id": detectorID,
		"reason":      strings.TrimSpace(reason),
		"actor_id":    actorID,
	})
	return nil
}

// RestoreDetectorVersion restores an immutable historical version of a detector
// module as the active version.
func (f *Factory) RestoreDetectorVersion(actorID, domainID, detectorID string, version int) (model.PatternDetector, error) {
	if _, err := f.requirePolicyActor(actorID, "RestoreDetectorVersion"); err != nil {
		return model.PatternDetector{}, err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.PatternDetector{}, err
	}
	restored, err := discovery.RestoreDetectorVersion(&d.PatternVocab, detectorID, version, f.Clock.NowISO())
	if err != nil {
		return model.PatternDetector{}, f.refuse("RestoreDetectorVersion", err.Error())
	}
	if err := f.save("domain", d.ID, d); err != nil {
		return model.PatternDetector{}, err
	}
	f.event("steward_detector_restored", map[string]any{
		"domain_id":     d.ID,
		"detector_id":   restored.ID,
		"version":       restored.Version,
		"restored_from": version,
		"actor_id":      actorID,
	})
	return restored, nil
}

// RunDetectorTool executes a kept steward-written detector module on the given
// records inside the read-only sandbox.
func (f *Factory) RunDetectorTool(ctx context.Context, d model.Domain, toolName string, records []map[string]any) ([]discovery.Pattern, error) {
	id := strings.TrimPrefix(strings.TrimSpace(toolName), stewardDetectorToolPrefix)
	for _, det := range d.PatternVocab.Detectors {
		if det.ID == id && (det.Kind == "sql" || det.Kind == "starlark") {
			return discovery.ExecuteDetectorModule(ctx, det, d, records)
		}
	}
	return nil, fmt.Errorf("unknown active detector tool %q", toolName)
}

// stewardDetectorTools exposes active steward-written detector modules as
// grantable read-only tools for investigation agents.
func (f *Factory) stewardDetectorTools(d model.Domain) []registeredTool {
	var out []registeredTool
	for _, det := range d.PatternVocab.Detectors {
		if det.ID == "" || (det.Kind != "sql" && det.Kind != "starlark") {
			continue
		}
		item := builtinTool(
			DetectorToolName(det.ID),
			fmt.Sprintf("Run steward-written %s detector %s (v%d) for %s inside the read-only sandbox.", det.Kind, det.ID, det.Version, det.Mechanism),
			map[string]any{"type": "object", "properties": map[string]any{}},
		)
		item.ReadOnly = true
		out = append(out, item)
	}
	return out
}

// investigationDetectorTools adapts a domain's active steward-written detectors
// into investigate.LocalTools bound to the visible (hidden-column-stripped) dataset.
type investigationDetectorTools struct {
	factory *Factory
	domain  model.Domain
	records []map[string]any
	tools   []investigate.Tool
}

func (t *investigationDetectorTools) Tools() []investigate.Tool {
	if t == nil {
		return nil
	}
	return t.tools
}

func (t *investigationDetectorTools) Call(ctx context.Context, name string, _ map[string]any) (any, error) {
	found, err := t.factory.RunDetectorTool(ctx, t.domain, name, t.records)
	if err != nil {
		return nil, err
	}
	rows := make([]any, 0, len(found))
	for _, f := range found {
		sliceMap := map[string]any{}
		for k, v := range f.Slice {
			sliceMap[k] = v
		}
		rows = append(rows, map[string]any{
			"mechanism": f.Mechanism,
			"slice":     sliceMap,
			"measure":   f.Measure,
			"support":   f.Support,
			"effect":    f.Effect,
			"path":      f.Path,
		})
	}
	return map[string]any{"findings": rows, "count": len(rows)}, nil
}

func (f *Factory) investigationDetectorTools(d model.Domain, datasets map[string][]map[string]any, hidden []string) investigate.LocalTools {
	var tools []investigate.Tool
	for _, det := range d.PatternVocab.Detectors {
		if det.ID == "" || (det.Kind != "sql" && det.Kind != "starlark") {
			continue
		}
		tools = append(tools, investigate.Tool{
			Name:        DetectorToolName(det.ID),
			Description: fmt.Sprintf("Run steward-written %s detector %s (v%d) for %s inside the read-only sandbox.", det.Kind, det.ID, det.Version, det.Mechanism),
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		})
	}
	if len(tools) == 0 {
		return nil
	}
	visible := discovery.StripHiddenColumns(flattenTablesSorted(datasets), hidden)
	return &investigationDetectorTools{factory: f, domain: d, records: visible, tools: tools}
}

// reevaluateDetectorsOnDataset re-evaluates active steward detectors when a new
// dataset arrives for an investigation, retiring any that lost holdout lift
// (while preserving healthy detectors during quiet periods).
func (f *Factory) reevaluateDetectorsOnDataset(ctx context.Context, d *model.Domain, datasets map[string][]map[string]any, hidden []string) {
	if d == nil || len(d.PatternVocab.Detectors) == 0 {
		return
	}
	hasModule := false
	for _, det := range d.PatternVocab.Detectors {
		if det.Kind == "sql" || det.Kind == "starlark" {
			hasModule = true
			break
		}
	}
	if !hasModule {
		return
	}
	visible := discovery.StripHiddenColumns(flattenTablesSorted(datasets), hidden)
	if len(visible) < 6 {
		return
	}
	retired, err := discovery.ReevaluateActiveDetectors(ctx, &d.PatternVocab, *d, visible, 0, f.Clock.NowISO())
	if err != nil || len(retired) == 0 {
		return
	}
	if saveErr := f.save("domain", d.ID, *d); saveErr != nil {
		return
	}
	for _, id := range retired {
		f.event("steward_detector_retired", map[string]any{
			"domain_id":   d.ID,
			"detector_id": id,
			"reason":      "lost holdout lift on new dataset",
		})
	}
}

func flattenTablesSorted(datasets map[string][]map[string]any) []map[string]any {
	names := make([]string, 0, len(datasets))
	for table := range datasets {
		names = append(names, table)
	}
	sort.Strings(names)
	var out []map[string]any
	for _, table := range names {
		for _, row := range datasets[table] {
			cp := make(map[string]any, len(row)+1)
			for k, v := range row {
				cp[k] = v
			}
			if _, ok := cp["table"]; !ok {
				cp["table"] = table
			}
			out = append(out, cp)
		}
	}
	return out
}

func stewardDetectorRecords(in BuildSwarmInput) []map[string]any {
	if len(in.Records) > 0 {
		return in.Records
	}
	return flattenTablesSorted(in.Datasets)
}
