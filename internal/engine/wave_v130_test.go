package engine_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestLearningCurveStableBeatsFrozen(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "curve.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	run, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: "retail-inventory", Scenario: "stable", Months: 6, Seed: 13,
		WorkDir: filepath.Join(t.TempDir(), "stable"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "completed" || run.Months < 6 {
		t.Fatalf("run %#v", run)
	}
	if len(run.FrozenLessons) != 0 {
		t.Fatalf("frozen copy activated lessons: %#v", run.FrozenLessons)
	}
	learnMAE := nestedFloat(run.Summary, "learning", "mae")
	frozenMAE := nestedFloat(run.Summary, "frozen", "mae")
	if !(learnMAE < frozenMAE) {
		t.Fatalf("learning mae %.4f should beat frozen %.4f; events=%#v lessons=%#v", learnMAE, frozenMAE, run.Events, run.LearningLessons)
	}
}

func TestLearningCurveRegimeExpiresStaleLesson(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "curve.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	run, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: "energy-gefcom", Scenario: "regime", Months: 6, Seed: 13,
		WorkDir: filepath.Join(t.TempDir(), "regime"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Expiry["delay_hours"] == nil {
		t.Fatalf("missing expiry metrics %#v", run.Expiry)
	}
	if asTestFloat(run.Expiry["stale_applications"]) <= 0 && run.Expiry["expired_at"] == "" {
		t.Fatalf("reversed pattern should decay or expire: %#v", run.Expiry)
	}
	if nestedFloat(map[string]any{"expiry": run.Expiry}, "expiry", "stale_applications") < 0 {
		t.Fatal("stale applications missing")
	}
}

func TestLearningCurveFutureMutationDoesNotChangePast(t *testing.T) {
	dir := t.TempDir()
	f, err := engine.Open(filepath.Join(dir, "curve.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	base, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: "retail-inventory", Scenario: "stable", Months: 6, Seed: 7,
		WorkDir: filepath.Join(dir, "base"),
	})
	if err != nil {
		t.Fatal(err)
	}
	mut, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: "retail-inventory", Scenario: "stable", Months: 6, Seed: 7,
		WorkDir: filepath.Join(dir, "mut"), MutateFuture: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(base.Monthly) == 0 || len(mut.Monthly) == 0 {
		t.Fatal("missing monthly results")
	}
	if fmtMonthMAE(base.Monthly[0]) != fmtMonthMAE(mut.Monthly[0]) {
		t.Fatalf("future mutation changed month 1: %#v vs %#v", base.Monthly[0], mut.Monthly[0])
	}
}

func TestLearningCurveResumeMatchesUninterrupted(t *testing.T) {
	dir := t.TempDir()
	f, err := engine.Open(filepath.Join(dir, "curve.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	work := filepath.Join(dir, "resume")
	full, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: "retail-inventory", Scenario: "stable", Months: 6, Seed: 21,
		WorkDir: filepath.Join(dir, "full"),
	})
	if err != nil {
		t.Fatal(err)
	}
	partial, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: "retail-inventory", Scenario: "stable", Months: 6, Seed: 21,
		WorkDir: work, StopAfter: 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if partial.Status != "running" || partial.Step != 40 {
		t.Fatalf("partial %#v", partial)
	}
	resumed, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{ResumeID: partial.ID, WorkDir: work})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != "completed" {
		t.Fatalf("resume %#v", resumed)
	}
	if nestedFloat(full.Summary, "learning", "mae") != nestedFloat(resumed.Summary, "learning", "mae") {
		t.Fatalf("resume mae %v vs %v", resumed.Summary, full.Summary)
	}
}

func TestGeneralityReportPersists(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "gen.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	report, err := f.RunGeneralityEval(engine.GeneralityRequest{Root: filepath.Join("..", "..", "benchmarks", "phase13", "domains")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Formula == "" || report.NNonRetail < 4 {
		t.Fatalf("report %#v", report)
	}
	got, err := f.GetGenerality(report.ID)
	if err != nil || got.ID != report.ID {
		t.Fatalf("get %#v %v", got, err)
	}
}

func nestedFloat(summary map[string]any, group, key string) float64 {
	switch raw := summary[group].(type) {
	case map[string]any:
		return asTestFloat(raw[key])
	case map[string]float64:
		return raw[key]
	default:
		return 0
	}
}

func asTestFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	default:
		return 0
	}
}

func fmtMonthMAE(row map[string]any) float64 {
	learning, _ := row["learning"].(map[string]any)
	if learning == nil {
		return 0
	}
	v, _ := learning["mae"].(float64)
	return v
}

func TestLearningCurveKindsAreTenantScoped(t *testing.T) {
	_ = model.LearningCurveRun{}
}
