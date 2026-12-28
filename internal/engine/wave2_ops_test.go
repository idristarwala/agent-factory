package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	internaltarget "github.com/idristarwala/agent-factory/internal/target"
	publictarget "github.com/idristarwala/agent-factory/pkg/target"
)

func confirmedFakeAction(t *testing.T, f *engine.Factory, fake *internaltarget.Fake) model.Action {
	t.Helper()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedParcelAction(t, f, "fake")
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeAction(raw)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func decodeAction(raw map[string]any) (model.Action, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return model.Action{}, err
	}
	var action model.Action
	err = json.Unmarshal(b, &action)
	return action, err
}

func TestReadbackVerificationRecordsMatchedNotMatchedAndWaiting(t *testing.T) {
	f := openFactory(t)
	fake := internaltarget.NewFake()
	action := confirmedFakeAction(t, f, fake)
	verified, err := f.VerifyDelivery(action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Verification == nil || verified.Verification.State != model.VerifyMatched {
		t.Fatalf("expected matched, got %#v", verified.Verification)
	}

	fake.State["mark"] = "other"
	verified, err = f.VerifyDelivery(action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Verification == nil || verified.Verification.State != model.VerifyNotMatched {
		t.Fatalf("expected not_matched, got %#v", verified.Verification)
	}

	waiting := internaltarget.NewFake()
	waiting.DelayApply = true
	waiting.State = map[string]any{"weight": 2}
	f.RegisterTarget("wait", waiting)
	pending, _ := authorizedParcelAction(t, f, "wait")
	if _, err := f.Execute(pending.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err := f.VerifyDelivery(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verification == nil || got.Verification.State != model.VerifyStillWaiting {
		t.Fatalf("expected still_waiting, got %#v state=%s", got.Verification, got.State)
	}
}

func TestUndoReversesSupportedTargetAndRefusesUnsupported(t *testing.T) {
	f := openFactory(t)
	fake := internaltarget.NewFake()
	action := confirmedFakeAction(t, f, fake)
	undone, err := f.UndoDelivery(action.ID, owner().ID, "operator requested undo")
	if err != nil {
		t.Fatal(err)
	}
	if undone.State != model.ActionUndone || undone.UndoneBy != owner().ID {
		t.Fatalf("undo state %#v", undone)
	}
	if _, err := f.UndoDelivery(action.ID, owner().ID, "again"); err == nil || !errs.IsConflict(err) {
		t.Fatalf("double undo should conflict, got %v", err)
	}

	blocked := internaltarget.NewFake()
	blocked.UndoDisabled = true
	blocked.State = map[string]any{"weight": 2}
	f.RegisterTarget("locked", blocked)
	locked, _ := authorizedParcelAction(t, f, "locked")
	if _, err := f.Execute(locked.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UndoDelivery(locked.ID, owner().ID, "please"); err == nil || !errs.IsRefused(err) {
		t.Fatalf("unsupported undo should refuse, got %v", err)
	} else if err.Error() != "this target does not support reversal; the delivered change cannot be undone automatically" {
		t.Fatalf("refusal=%q", err.Error())
	}
}

func TestFileTargetReadbackAndUndo(t *testing.T) {
	f := openFactory(t)
	path := filepath.Join(t.TempDir(), "state.json")
	local, err := publictarget.NewLocalFile(publictarget.FileConfig{Name: "local", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	f.RegisterTarget("local", local)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(c.ID, "local", map[string]any{"mark": "complete"}, nil, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	verified, err := f.VerifyDelivery(action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Verification == nil || verified.Verification.State != model.VerifyMatched {
		t.Fatalf("file readback %#v", verified.Verification)
	}
	if _, err := f.UndoDelivery(action.ID, owner().ID, "rollback"); err != nil {
		t.Fatal(err)
	}
}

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
