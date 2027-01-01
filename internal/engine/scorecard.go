package engine

import (
	"github.com/idristarwala/agent-factory/internal/scorecard"
)

const (
	ProveItKindScorecard    = scorecard.Kind
	ProveItScorecardVersion = scorecard.Version
)

// FormatScorecardNumber prints deterministic scorecard numbers.
func FormatScorecardNumber(v any) string {
	return scorecard.FormatNumber(v)
}

// BuildProveItScorecard aggregates recorded results into the published scorecard object.
func BuildProveItScorecard(recorded map[string]any, version string) (map[string]any, map[string][]map[string]any) {
	return scorecard.Build(recorded, version)
}

// VerifyProveItScorecard fails closed on missing, inconsistent, or leaking artifacts.
func VerifyProveItScorecard(dir, expectedCommit string, requireGates bool) []string {
	return scorecard.Verify(dir, expectedCommit, requireGates)
}

// LoadProveItScorecard reads a published scorecard directory.
func LoadProveItScorecard(version string) (map[string]any, error) {
	return scorecard.Load(version)
}

// ListProveItScorecards lists published scorecard versions.
func ListProveItScorecards() []map[string]any {
	return scorecard.List()
}

// WriteScorecardGolden is used by tests to compare deterministic CSV and Markdown.
func WriteScorecardGolden(recorded map[string]any, version string) (map[string]string, string) {
	return scorecard.WriteGolden(recorded, version)
}

// GenerateProveItScorecard writes artifacts from recorded results and persists the run.
func (f *Factory) GenerateProveItScorecard(recorded map[string]any, version, commit, outDir string) (map[string]any, error) {
	if recorded == nil {
		return nil, f.refuse("ProveItScorecard", "recorded results are required")
	}
	if version == "" {
		version = ProveItScorecardVersion
	}
	copied := map[string]any{}
	for key, value := range recorded {
		copied[key] = value
	}
	recorded = copied
	lock, lockErr := f.LockEvaluator("scorecard", version, "", nil)
	if lockErr != nil {
		return nil, lockErr
	}
	if _, verifyErr := f.VerifyEvaluatorLock("scorecard", version, "", nil); verifyErr != nil {
		return nil, verifyErr
	}
	if recorded["evaluator_hash"] == nil {
		recorded["evaluator_hash"] = lock.Hash
	}
	if recorded["replication"] == nil {
		tablesPreview := scorecard.CSVTables(recorded)
		recorded["replication"] = scorecard.ReplicationSummary(tablesPreview["datasets.csv"])
	}
	card, tables := scorecard.Build(recorded, version)
	markdown := scorecard.RenderMarkdown(card, tables)
	if outDir != "" {
		if err := scorecard.WriteArtifacts(outDir, version, commit, recorded, card, tables, markdown); err != nil {
			return nil, err
		}
	}
	run, err := f.putProveIt(ProveItKindScorecard, version, "generated", map[string]any{"scorecard": card, "markdown": markdown, "commit": commit})
	if err != nil {
		return nil, err
	}
	return map[string]any{"scorecard": card, "markdown": markdown, "run": run, "tables": tables}, nil
}
