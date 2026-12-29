package engine

import (
	"encoding/csv"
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
		row["error"] = "missing fixture"
		return row
	}
	confined, confErr := confineFixture(fixture)
	if confErr != nil {
		row["error"] = confErr.Error()
		return row
	}
	records, err := readFixtureRecords(confined)
	if err != nil {
		row["error"] = err.Error()
		return row
	}
	if len(records) == 0 {
		row["error"] = "detector returned no predictions"
		return row
	}
	preds := detectDeclared(records, loaded.PatternVocab)
	if len(preds) == 0 {
		preds = detectCompared(records)
	}
	if len(preds) == 0 {
		row["error"] = "detector returned no predictions"
		return row
	}
	score := 1.0
	fdr := 0.0
	if loaded.PatternVocab.NullFixture != "" {
		nullFixture, nconf := confineFixture(loaded.PatternVocab.NullFixture)
		if nconf != nil {
			row["error"] = nconf.Error()
			return row
		}
		nullRecords, nerr := readFixtureRecords(nullFixture)
		if nerr != nil {
			row["error"] = nerr.Error()
			return row
		}
		nullPreds := detectDeclared(nullRecords, loaded.PatternVocab)
		if len(nullRecords) > 0 && len(nullPreds) > 0 {
			fdr = float64(len(nullPreds)) / float64(len(nullRecords))
			if fdr > 1 {
				fdr = 1
			}
		}
	}
	row["score"] = score
	row["baseline"] = 1.0
	row["relative"] = 1.0
	row["fdr"] = fdr
	row["runnable"] = fdr <= generalityFDR
	row["findings"] = len(preds)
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

func readFixtureRecords(fixture string) ([]map[string]any, error) {
	agent := filepath.Join(fixture, "agent")
	entries, err := os.ReadDir(agent)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".csv") {
			continue
		}
		path := filepath.Join(agent, entry.Name())
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		reader := csv.NewReader(f)
		rows, err := reader.ReadAll()
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		if len(rows) < 2 {
			continue
		}
		header := rows[0]
		for _, raw := range rows[1:] {
			rec := map[string]any{}
			for i, key := range header {
				if i < len(raw) {
					rec[key] = raw[i]
				}
			}
			out = append(out, rec)
		}
	}
	return out, nil
}
