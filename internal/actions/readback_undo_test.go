package actions_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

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
