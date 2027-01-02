package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestInconclusiveFindingIsNotRememberedAsFailed(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	discovery, holdout := gateRecords(30, 6), gateRecords(30, 6)
	hit := gateHit("S2")
	hit.QueryKind, hit.Effect, hit.Support, hit.PValue = "tool", 6, 30, 0.01
	run := model.InvestigationRun{ID: "inv-inconclusive", DomainID: d.ID}
	verdicts := f.confirmSwarmPatternVerdicts(context.Background(), d, run, "snap", []detectedPattern{hit}, discovery, holdout, model.DatasetSnapshot{}, InvestigationRequest{})
	if len(verdicts) != 1 || verdicts[0]["confirmed"] == true || fmt.Sprint(verdicts[0]["validation_status"]) != "inconclusive" {
		t.Fatalf("weak significance should stay inconclusive: %#v", verdicts)
	}
	if err := f.Store.PutDiscoveryTrace(model.DiscoveryHypothesisTrace{
		ID: "dtr-1", DomainID: d.ID, InvestigationID: run.ID, Hypothesis: "S2 differs",
		Mechanism: hit.Mechanism, Measure: hit.Measure, Slice: hit.Slice, Verdict: "supported",
	}); err != nil {
		t.Fatal(err)
	}
	f.rememberConfirmedDiscovery(d, InvestigationRequest{InvestigationID: run.ID, Question: "which store differs"}, verdicts)
	failed, err := f.Store.ListDiscoveryMemory(d.ID, "failed", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 0 {
		t.Fatalf("inconclusive finding stored as failed: %#v", failed)
	}
	traces, err := f.Store.ListDiscoveryTraces(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(traces) != 1 || traces[0].Verdict != "inconclusive" {
		t.Fatalf("trace verdict = %#v", traces)
	}
}

func TestConfirmedMemoryKeepsMeasureAndClearsEarlierFailure(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	discovery, holdout := gateRecords(30, 6), gateRecords(30, 6)
	hit := gateHit("S2")
	hit.QueryKind, hit.Effect, hit.Support, hit.PValue = "tool", 6, 30, 1e-9
	run := model.InvestigationRun{ID: "inv-confirmed", DomainID: d.ID}
	req := InvestigationRequest{InvestigationID: run.ID, Question: "which store differs"}

	failedHit := hit
	f.rememberConfirmedDiscovery(d, req, []map[string]any{{
		"slice": failedHit.Slice, "mechanism": failedHit.Mechanism, "measure": failedHit.Measure,
		"validation_status": "failed", "confirmed": false,
	}})
	verdicts := f.confirmSwarmPatternVerdicts(context.Background(), d, run, "snap", []detectedPattern{hit}, discovery, holdout, model.DatasetSnapshot{}, InvestigationRequest{})
	if len(confirmedSwarmPatterns(verdicts)) != 1 {
		t.Fatalf("clear shift must confirm: %#v", verdicts)
	}
	if fmt.Sprint(verdicts[0]["measure"]) != "value" {
		t.Fatalf("confirmed item lost the measure: %#v", verdicts[0])
	}
	f.rememberConfirmedDiscovery(d, req, verdicts)

	rows, err := f.Store.ListDiscoveryMemory(d.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var validated, failed int
	for _, row := range rows {
		if row.Measure != "value" {
			t.Fatalf("memory stored measure %q: %#v", row.Measure, row)
		}
		switch row.Kind {
		case "validated", "quirk":
			validated++
		case "failed":
			failed++
		}
	}
	if validated != 1 || failed != 0 {
		t.Fatalf("confirmation left the earlier failure: %#v", rows)
	}
}

func TestHoldoutRejectionMemoryKeepsTheMeasure(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	discovery, holdout := gateRecords(30, 6), gateRecords(30, 0)
	hit := gateHit("S2")
	hit.QueryKind, hit.Effect, hit.Support, hit.PValue = "tool", 6, 30, 1e-9
	run := model.InvestigationRun{ID: "inv-reject", DomainID: d.ID}
	verdicts := f.confirmSwarmPatternVerdicts(context.Background(), d, run, "snap", []detectedPattern{hit}, discovery, holdout, model.DatasetSnapshot{}, InvestigationRequest{})
	if len(verdicts) != 1 || fmt.Sprint(verdicts[0]["validation_status"]) != "failed" {
		t.Fatalf("holdout with no shift should reject: %#v", verdicts)
	}
	f.rememberConfirmedDiscovery(d, InvestigationRequest{InvestigationID: run.ID}, verdicts)
	failed, err := f.Store.ListDiscoveryMemory(d.ID, "failed", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 || failed[0].Measure != "value" {
		t.Fatalf("rejected memory = %#v", failed)
	}
}
