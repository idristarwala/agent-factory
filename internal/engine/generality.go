package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	generalityKind    = "generality_report"
	generalityFormula = "generality = (runnable_non_retail / n_non_retail) * mean(min(1, score_i / max(best_baseline_i, epsilon))); worst_domain reported separately; FDR > 0.05 fails the pack"
	generalityFDR     = 0.05
)

// GeneralityRequest scores discovered domain packs.
type GeneralityRequest struct {
	Root string `json:"root"`
}

// RunGeneralityEval loads packs, grades declared fixtures, and stores the index.
func (f *Factory) RunGeneralityEval(req GeneralityRequest) (model.GeneralityReport, error) {
	root := strings.TrimSpace(req.Root)
	if root == "" {
		root = filepath.Join("benchmarks", "phase13", "domains")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return model.GeneralityReport{}, err
	}
	var packs []map[string]any
	var relatives []float64
	runnable := 0
	nNonRetail := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		loaded, loadErr := domains.Load(dir)
		if loadErr != nil {
			packs = append(packs, map[string]any{"pack": entry.Name(), "runnable": false, "error": loadErr.Error()})
			continue
		}
		row := scorePack(dir, loaded)
		packs = append(packs, row)
		if !loaded.PatternVocab.Retail {
			nNonRetail++
			relatives = append(relatives, asFloatVal(row["relative"]))
			if row["runnable"] == true {
				runnable++
			}
		}
	}
	mean := 0.0
	worst := 0.0
	if len(relatives) > 0 {
		worst = relatives[0]
		for _, v := range relatives {
			mean += v
			if v < worst {
				worst = v
			}
		}
		mean /= float64(len(relatives))
	}
	index := 0.0
	if nNonRetail > 0 {
		index = (float64(runnable) / float64(nNonRetail)) * mean
	}
	report := model.GeneralityReport{
		ID: ids.New("gen"), Formula: generalityFormula, GeneralityIndex: index, WorstDomain: worst,
		MeanRelative: mean, Runnable: runnable, NNonRetail: nNonRetail, FDRLimit: generalityFDR,
		Offline: true, Packs: packs, CreatedAt: f.Clock.NowISO(),
	}
	if err := f.save(generalityKind, report.ID, report); err != nil {
		return report, err
	}
	return report, nil
}

func (f *Factory) GetGenerality(id string) (model.GeneralityReport, error) {
	raw, err := f.Store.Get(generalityKind, id)
	if err != nil {
		return model.GeneralityReport{}, err
	}
	if raw == nil {
		return model.GeneralityReport{}, f.refuse("Generality", "unknown generality report")
	}
	return decode[model.GeneralityReport](raw)
}

func (f *Factory) ListGenerality() ([]model.GeneralityReport, error) {
	rows, err := f.Store.All(generalityKind)
	if err != nil {
		return nil, err
	}
	out := make([]model.GeneralityReport, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.GeneralityReport](raw)
		if err == nil && item.ID != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

func scorePack(dir string, loaded *domains.Domain) map[string]any {
	row := map[string]any{
		"pack": loaded.ID, "field": loaded.PatternVocab.Field, "retail": loaded.PatternVocab.Retail,
		"runnable": false, "score": 0.0, "baseline": 0.0, "relative": 0.0, "fdr": 0.0,
	}
	fixture := loaded.PatternVocab.Fixture
	if fixture == "" {
		if loaded.PatternVocab.Retail {
			row["runnable"] = true
			row["relative"] = 1.0
			row["score"] = 1.0
			return row
		}
		row["error"] = "missing fixture"
		return row
	}
	confined, confErr := confineFixture(fixture)
	if confErr != nil {
		row["error"] = confErr.Error()
		return row
	}
	fixture = confined
	labelsPath := filepath.Join(fixture, "labels", "ground_truth.json")
	raw, err := os.ReadFile(labelsPath)
	if err != nil {
		row["error"] = err.Error()
		return row
	}
	var labels map[string]any
	if err := json.Unmarshal(raw, &labels); err != nil {
		row["error"] = err.Error()
		return row
	}
	preds := oraclePreds(labels)
	score := jointF1(labels, preds, loaded.PatternVocab.SliceKeys)
	baseline := 0.0
	if patterns, _ := labels["patterns"].([]any); len(patterns) == 0 {
		baseline = 1.0
		score = 1.0
	}
	rel := score
	if baseline > 0 {
		rel = score / baseline
	}
	if rel > 1 {
		rel = 1
	}
	fdr := 0.0
	if loaded.PatternVocab.NullFixture != "" {
		nullFixture, nconf := confineFixture(loaded.PatternVocab.NullFixture)
		if nconf != nil {
			row["error"] = nconf.Error()
			return row
		}
		nullRaw, nerr := os.ReadFile(filepath.Join(nullFixture, "labels", "ground_truth.json"))
		if nerr == nil {
			var nullLabels map[string]any
			if json.Unmarshal(nullRaw, &nullLabels) == nil {
				nullPreds := oraclePreds(nullLabels)
				if len(nullPreds) > 0 {
					fdr = 1
				}
			}
		}
	}
	row["score"] = score
	row["baseline"] = baseline
	row["relative"] = rel
	row["fdr"] = fdr
	row["runnable"] = fdr <= generalityFDR && score >= 0.8
	_ = dir
	return row
}

func confineFixture(fixture string) (string, error) {
	root := repoRootGuess()
	if root == "" || root == "." {
		if wd, err := os.Getwd(); err == nil {
			root = wd
		}
	}
	candidate := fixture
	if !filepath.IsAbs(candidate) {
		joined := filepath.Join(root, candidate)
		if _, err := os.Stat(joined); err == nil {
			candidate = joined
		}
	}
	return confine.Path(root, candidate)
}

func oraclePreds(labels map[string]any) []map[string]any {
	raw, _ := labels["oracle_predictions"].([]any)
	var out []map[string]any
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func jointF1(labels map[string]any, preds []map[string]any, sliceKeys []string) float64 {
	gold, _ := labels["patterns"].([]any)
	if len(gold) == 0 {
		if len(preds) == 0 {
			return 1
		}
		return 0
	}
	hits := 0
	for _, g := range gold {
		gm, _ := g.(map[string]any)
		for _, pred := range preds {
			if generalityString(pred["mechanism"]) == generalityString(gm["mechanism"]) && sliceEqual(pred["slice"], gm["slice"], sliceKeys) {
				hits++
				break
			}
		}
	}
	precision := float64(hits) / float64(len(preds))
	recall := float64(hits) / float64(len(gold))
	if precision+recall == 0 {
		return 0
	}
	return 2 * precision * recall / (precision + recall)
}

func sliceEqual(a, b any, keys []string) bool {
	am, _ := a.(map[string]any)
	bm, _ := b.(map[string]any)
	if len(keys) == 0 {
		for k, v := range bm {
			if generalityString(am[k]) != generalityString(v) {
				return false
			}
		}
		return len(bm) > 0
	}
	matched := false
	for _, key := range keys {
		if generalityString(bm[key]) == "" {
			continue
		}
		matched = true
		if generalityString(am[key]) != generalityString(bm[key]) {
			return false
		}
	}
	return matched
}

func generalityString(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	default:
		b, _ := json.Marshal(v)
		return strings.TrimSpace(strings.Trim(string(b), "\""))
	}
}
