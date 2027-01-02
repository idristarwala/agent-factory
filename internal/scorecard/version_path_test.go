package scorecard

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func TestLoadStaysInScorecardDirectory(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("AGENT_FACTORY_REPO_ROOT", repo)
	t.Setenv("AGENT_FACTORY_PROVEIT_SCORECARD", "")
	root := filepath.Join(repo, "benchmarks", "proveit", "scorecards")
	outside := filepath.Join(repo, "outside")
	for _, dir := range []string{filepath.Join(root, "v1.0.0"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scorecard.json"), []byte(`{"version":"1.0.0"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "v6.6.6")); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"1.0.0", "v1.0.0", " v1.0.0 "} {
		if card, err := Load(version); err != nil || card["version"] != "1.0.0" {
			t.Fatalf("published version %q: %#v %v", version, card, err)
		}
	}
	for _, version := range []string{"../..", "/../../../../outside", "1.0.0/../../../../outside", `..\outside`, "v", "6.6.6"} {
		if card, err := Load(version); err == nil || errs.IsNotFound(err) {
			t.Fatalf("version %q was not refused: %#v %v", version, card, err)
		}
	}
	if _, err := Load("9.9.9"); !errs.IsNotFound(err) {
		t.Fatalf("an unpublished version should be not found, got %v", err)
	}
	t.Setenv("AGENT_FACTORY_PROVEIT_SCORECARD", outside)
	if _, err := Load("../.."); err == nil {
		t.Fatal("a configured directory must not turn off the version check")
	}
}
