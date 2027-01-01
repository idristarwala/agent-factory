package engine_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestLabeledEvalProducesScorecard(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	path := filepath.Join(t.TempDir(), "cases.jsonl")
	body := `{"id":"p1","item_id":"p1","evidence":[{"name":"weight","status":"present","value":2,"source":"scale","sensitivity":"internal"},{"name":"destination","status":"present","value":"north","source":"label","sensitivity":"internal"}],"expected":"complete"}
{"id":"p2","item_id":"p2","evidence":[{"name":"weight","status":"present","value":2,"source":"scale","sensitivity":"internal"}],"expected":"cannot_answer","clean_control":true}
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := f.EvaluateLabeledCases(d.ID, "", path, "offline", nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Scorecard["total_cases"] != float64(2) && run.Scorecard["total_cases"] != 2 {
		t.Fatalf("scorecard %#v", run.Scorecard)
	}
	listed, err := f.ListEvalRuns(d.ID)
	if err != nil || len(listed) != 1 {
		t.Fatalf("eval history %#v %v", listed, err)
	}
}

func TestDecisionMemoryToggleAndCitations(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c1, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c1.ID, nil); err != nil {
		t.Fatal(err)
	}
	p1, err := f.Propose(c1.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(p1.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(p1.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}

	auto := false
	cOff, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: d.ID, ItemID: "parcel-off", AutoAdvance: &auto,
		Evidence: []engine.InlineEvidence{
			{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal},
			{Name: "destination", Status: model.EvidencePresent, Value: "north", Source: "label", Sensitivity: model.SensitivityInternal},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	off, err := f.Propose(cOff.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(off.CitedCaseIDs) != 0 || len(off.MemoryCitations) != 0 {
		t.Fatalf("memory off should record empty citations: %#v", off)
	}

	if _, err := f.SetDecisionMemory(d.ID, owner().ID, true, 3); err != nil {
		t.Fatal(err)
	}
	cOn, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: d.ID, ItemID: "parcel-on", AutoAdvance: &auto,
		Evidence: []engine.InlineEvidence{
			{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal},
			{Name: "destination", Status: model.EvidencePresent, Value: "north", Source: "label", Sensitivity: model.SensitivityInternal},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	on, err := f.Propose(cOn.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(on.CitedCaseIDs) == 0 || len(on.MemoryCitations) == 0 {
		t.Fatalf("memory on should cite similar settled cases: %#v", on)
	}
}

func TestWebhookAndScheduleIdempotency(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	secret := "webhook-secret"
	tr, err := f.UpsertTrigger(owner().ID, model.InboundTrigger{
		ID: "hook-1", DomainID: d.ID, Kind: "webhook", Enabled: true, Secret: secret, ItemID: "hook-item",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Secret != "" {
		t.Fatal("listed trigger leaked secret")
	}
	body := []byte(`{"item":"hook-item"}`)
	ts := "1767225600"
	sig := authSignAt(secret, ts, body)
	run1, err := f.IngestWebhook(d.ID, "hook-1", sig, ts, "idem-1", body)
	if err != nil {
		t.Fatal(err)
	}
	run2, err := f.IngestWebhook(d.ID, "hook-1", sig, ts, "idem-1", body)
	if err != nil {
		t.Fatal(err)
	}
	if run1.CaseID == "" || run1.CaseID != run2.CaseID {
		t.Fatalf("idempotent webhook created duplicate cases: %#v %#v", run1, run2)
	}
	if _, err := f.IngestWebhook(d.ID, "hook-1", "sha256=deadbeef", ts, "idem-2", body); err == nil {
		t.Fatal("bad signature must refuse")
	}

	sched, err := f.UpsertTrigger(owner().ID, model.InboundTrigger{
		ID: "sched-1", DomainID: d.ID, Kind: "schedule", Enabled: true, IntervalSeconds: 60, ItemID: "sched-item",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = sched
	if frozen, ok := f.Clock.(*clock.Frozen); ok {
		frozen.Advance(time.Minute)
	}
	first, err := f.FireDueSchedules()
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.FireDueSchedules()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) == 0 {
		t.Fatal("expected a schedule fire")
	}
	if len(second) != 0 && second[0].CaseID != first[0].CaseID && second[0].IdempotencyKey == first[0].IdempotencyKey {
		t.Fatalf("duplicate schedule fire: %#v %#v", first, second)
	}
}

func signWebhook(secret string, body []byte) string {
	return authSign(secret, body)
}
