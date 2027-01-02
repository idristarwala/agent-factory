package engine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/bizvalue"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/publicbench"
)

func TestScoreBusinessValuePersistsModeledReport(t *testing.T) {
	root := repoRootEngine(t)
	t.Chdir(root)
	f, err := engine.Open(filepath.Join(t.TempDir(), "bv.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rec, err := f.ScoreBusinessValue("owner-1", engine.BusinessValueInput{
		DatasetID: "m5", Method: "no_action", ComputeCost: 0.5, SpendCapUSD: 2, AlertCount: 2,
		Periods:  []bizvalue.Period{{ID: "p", Demand: 10, OnHand: 4, Available: 4, Forecast: 10}},
		Findings: []bizvalue.Finding{{ID: "f1", Confirmed: true, Correct: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.ID == "" || !rec.Modeled || rec.CSV == "" {
		t.Fatalf("record %#v", rec)
	}
	got, err := f.GetBusinessValueRun(rec.ID)
	if err != nil || got.DatasetID != "m5" {
		t.Fatalf("reload %#v %v", got, err)
	}
}

func TestPublicSubmissionStaysLocalAndRejectsSyntheticOfficial(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "sub.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := t.TempDir()
	_, err = f.PreparePublicSubmission("owner-1", engine.PublicSubmissionInput{
		Benchmark: "tsb-ad", Dataset: "tsb-ad", Synthetic: true, OutDir: out, OutputRoot: out,
		TSBAD: []publicbench.Point{{SeriesID: "s", Timestamp: "1", Score: 0.2}},
	})
	if err == nil {
		t.Fatal("synthetic official export must fail")
	}
	rec, err := f.PreparePublicSubmission("owner-1", engine.PublicSubmissionInput{
		Benchmark: "tsb-ad", Dataset: "tsb-ad-official", Synthetic: false, OutDir: out, OutputRoot: out, License: "Apache-2.0",
		TSBAD: []publicbench.Point{{SeriesID: "s", Timestamp: "1", Score: 0.2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != "local" || rec.AutoSubmitted {
		t.Fatalf("submission %#v", rec)
	}
	if _, err := f.RecordPublicSubmissionStatus(rec.ID, "submitted", "https://example.invalid/entry", "owner-1"); err != nil {
		t.Fatal(err)
	}
}

func TestChallengeIntakeExamplePack(t *testing.T) {
	root := repoRootEngine(t)
	f, err := engine.Open(filepath.Join(t.TempDir(), "ch.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rec, err := f.IntakeChallengePack("owner-1", filepath.Join(root, "benchmarks/challenges/example-late-delivery"), false)
	if err != nil {
		t.Fatal(err)
	}
	evaled, err := f.EvaluateChallengePack(rec.ID)
	if err != nil || evaled.Status != "evaluated" {
		t.Fatalf("eval %#v %v", evaled, err)
	}
}

func repoRootEngine(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(wd, "go.mod")); err == nil {
			return wd
		}
		wd = filepath.Dir(wd)
	}
	t.Fatal("repo root")
	return ""
}
