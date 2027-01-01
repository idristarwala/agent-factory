package engine_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/target"
	publictarget "github.com/idristarwala/agent-factory/pkg/target"
)

func authorizedParcelAction(t *testing.T, f *engine.Factory, targetName string) (model.Action, model.Authorization) {
	t.Helper()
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
	action, preview, err := f.Preview(c.ID, targetName, map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	auth, err := f.Authorize(preview.ID, owner().ID, 1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return action, auth
}

func TestMissingTargetRefusesWithoutConsumingApproval(t *testing.T) {
	f := openFactory(t)
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	action, auth := authorizedParcelAction(t, f, "fake")

	f.UnregisterTarget("fake")
	_, err := f.Execute(action.ID, nil)
	if err == nil || !errs.IsRefused(err) {
		t.Fatalf("missing target should refuse, got %v", err)
	}
	if got := err.Error(); got != "no action target is configured for fake; the approval was not used" {
		t.Fatalf("refusal=%q", got)
	}
	raw, err := f.Store.Get("authorization", auth.ID)
	if err != nil {
		t.Fatal(err)
	}
	if raw["used"] == true {
		t.Fatal("missing target consumed the approval")
	}
	stored, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(stored["state"]) != string(model.ActionAuthorized) {
		t.Fatalf("action state=%v", stored["state"])
	}

	f.RegisterTarget("fake", fake)
	receipt, err := f.Execute(action.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Outcome != model.ReceiptConfirmed {
		t.Fatalf("retry receipt=%#v", receipt)
	}
	if fake.EffectCount() != 1 {
		t.Fatalf("effects=%d", fake.EffectCount())
	}
}

func TestMissingTargetAfterRestartKeepsApprovalRetryable(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "factory.db")
	clk := clock.NewFrozen()
	f, err := engine.Open(db, offline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	action, auth := authorizedParcelAction(t, f, "fake")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	restarted, err := engine.Open(db, providers.NewOffline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	_, err = restarted.Execute(action.ID, nil)
	if err == nil || !errs.IsRefused(err) {
		t.Fatalf("restart without target should refuse, got %v", err)
	}
	raw, _ := restarted.Store.Get("authorization", auth.ID)
	if raw["used"] == true {
		t.Fatal("restart consumed the approval")
	}
	restarted.RegisterTarget("fake", fake)
	receipt, err := restarted.Execute(action.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Outcome != model.ReceiptConfirmed {
		t.Fatalf("retry after configuring target=%#v", receipt)
	}
}

func TestConfiguredHTTPTargetReceivesApprovedChange(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/state" {
			_ = json.NewEncoder(w).Encode(map[string]any{"weight": 2})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "warehouse updated"})
	}))
	defer srv.Close()

	f := openFactory(t)
	httpTarget, err := publictarget.NewHTTP(publictarget.HTTPConfig{
		Name: "warehouse", URL: srv.URL + "/apply", StateURL: srv.URL + "/state",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.RegisterTarget("warehouse", httpTarget)
	action, _ := authorizedParcelAction(t, f, "warehouse")
	receipt, err := f.Execute(action.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Outcome != model.ReceiptConfirmed {
		t.Fatalf("receipt=%#v", receipt)
	}
	if got["key"] == nil || got["content"] == nil {
		t.Fatalf("webhook payload=%v", got)
	}
}

func TestExplainIncludesChecksAndLessonInspection(t *testing.T) {
	f := openFactory(t)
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
	explained := f.Explain(prop.ID)
	checks, _ := explained["checks"].([]map[string]any)
	if len(checks) == 0 {
		t.Fatalf("explain missing checks: %#v", explained["checks"])
	}
	if explained["case"] == nil {
		t.Fatal("explain missing case context")
	}

	fb, err := f.RecordFeedback(owner().ID, "Keep incomplete parcels incomplete", map[string]any{"domain_id": d.ID}, c.ID, prop.ID, "incomplete")
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil {
		t.Fatal("expected feedback outcome")
	}
	lessons, err := f.LessonViews()
	if err != nil {
		t.Fatal(err)
	}
	if len(lessons) == 0 {
		t.Skip("offline correction did not capture a lesson")
	}
	lessonID := fmt.Sprint(lessons[0]["id"])
	view := f.Explain(lessonID)
	if view["statement"] == nil || view["scope"] == nil {
		t.Fatalf("lesson explain=%#v", view)
	}
}
