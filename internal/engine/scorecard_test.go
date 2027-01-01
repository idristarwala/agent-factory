package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func scorecardTestdata(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "benchmarks", "proveit", "testdata")
}

func TestScorecardPublicationGates(t *testing.T) {
	root := scorecardTestdata(t)
	raw, err := os.ReadFile(filepath.Join(root, "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	f, err := Open(filepath.Join(t.TempDir(), "scorecard.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	dir := t.TempDir()
	if _, err := f.GenerateProveItScorecard(recorded, "1.3.0", "testdata", dir); err != nil {
		t.Fatal(err)
	}
	if errs := VerifyProveItScorecard(dir, "other-commit", true); len(errs) == 0 {
		t.Fatal("expected commit mismatch")
	}
	if errs := VerifyProveItScorecard(dir, "testdata", true); len(errs) != 0 {
		t.Fatalf("generated scorecard failed verification: %#v", errs)
	}
}
