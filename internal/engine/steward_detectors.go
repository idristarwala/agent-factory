package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/model"
)

const stewardDetectorToolPrefix = "detector_"

// DetectorToolName returns the read-only investigation tool name for a kept
// steward-written detector module.
func DetectorToolName(detectorID string) string {
	return stewardDetectorToolPrefix + strings.TrimSpace(detectorID)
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
	now := f.Clock.NowISO()
	results := make([]discovery.DetectorBacktestResult, 0, len(candidates))
	changed := false

	for _, cand := range candidates {
		res, err := discovery.BacktestDetectorModule(ctx, cand, d, records, baselineScore, now)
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
	var toReeval []model.PatternDetector
	for _, active := range d.PatternVocab.Detectors {
		if (active.Kind == "sql" || active.Kind == "starlark") && !justPromoted[active.ID] {
			toReeval = append(toReeval, active)
		}
	}
	var retired []string
	for _, det := range toReeval {
		res, err := discovery.BacktestDetectorModule(ctx, det, d, records, baselineScore, now)
		if err != nil {
			continue
		}
		if !res.Kept {
			if err := discovery.RetireDetector(&d.PatternVocab, det.ID, res.Reason); err == nil {
				retired = append(retired, det.ID)
				changed = true
				f.event("steward_detector_retired", map[string]any{
					"domain_id":   d.ID,
					"detector_id": det.ID,
					"reason":      res.Reason,
				})
			}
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
		"domain_id":        d.ID,
		"detector_id":      restored.ID,
		"version":          restored.Version,
		"restored_from":    version,
		"actor_id":         actorID,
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

func stewardDetectorRecords(in BuildSwarmInput) []map[string]any {
	if len(in.Records) > 0 {
		return in.Records
	}
	var out []map[string]any
	for table, rows := range in.Datasets {
		for _, row := range rows {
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

func (f *Factory) caseInvestigationRecords(d model.Domain, c model.Case) ([]map[string]any, error) {
	if raw, err := f.Store.Get("investigation_dataset", d.ID); err == nil && raw != nil {
		if tables, ok := raw["tables"].(map[string]any); ok {
			var out []map[string]any
			for table, list := range tables {
				rows, _ := list.([]any)
				for _, item := range rows {
					if m, ok := item.(map[string]any); ok {
						cp := make(map[string]any, len(m)+1)
						for k, v := range m {
							cp[k] = v
						}
						if _, has := cp["table"]; !has {
							cp["table"] = table
						}
						out = append(out, cp)
					}
				}
			}
			if len(out) > 0 {
				return out, nil
			}
		}
	}
	if len(c.Metadata) > 0 {
		return []map[string]any{c.Metadata}, nil
	}
	return nil, fmt.Errorf("no dataset records available for detector tool")
}
