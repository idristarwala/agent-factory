package engine

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func openWave120W5(t *testing.T) (*Factory, *clock.Frozen) {
	t.Helper()
	clk := clock.NewFrozen()
	f, err := Open(filepath.Join(t.TempDir(), "wave120w5.db"), providers.NewOffline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f, clk
}

func defineWave120W5(t *testing.T, f *Factory, mode string) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Examples:       []map[string]any{{"id": "parcel-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		RandomReviewRate: Float64Ptr(-1),
		GovernanceMode:   mode,
		DeferredPolicy:   model.DeferredPolicy{TimeoutSeconds: 30, Fallback: model.DeferredFallbackDeny},
		PatternMonitor:   model.PatternMonitorConfig{Enabled: true, MinSamples: 2, ExpireWindows: 2, PauseOnExpire: true, LessonTTLSeconds: 10},
		Discovery:        model.DiscoveryPolicy{MatchDimensions: []string{"period", "category"}, SliceKey: "store", MinControls: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSubmitFindingValidatesAndRefusesSelfActivation(t *testing.T) {
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, "")
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "parcel-1", AutoAdvance: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	finding, err := f.SubmitFinding("owner-1", FindingInput{
		DomainID: d.ID, Statement: "West store parcels arrive late", Slice: "west",
		DatasetRef: "external-west-set", Supporting: []model.FindingEvidence{{CaseID: c.ID, Note: "token=SECRET user@example.com"}},
		Statistics: model.FindingStatistics{PValue: 0.001, Statistic: 4.2}, IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if finding.UntrustedSource != true || finding.ClaimedStatistics.Verified {
		t.Fatalf("finding trusted itself: %#v", finding)
	}
	if finding.VerifiedStatistics == nil || finding.PatternID == "" {
		t.Fatalf("expected validation: %#v", finding)
	}
	if finding.Supporting[0].Note == "token=SECRET user@example.com" {
		t.Fatal("secrets and personal data must be redacted")
	}
	again, err := f.SubmitFinding("owner-1", FindingInput{
		DomainID: d.ID, Statement: "West store parcels arrive late", Slice: "west",
		DatasetRef: "external-west-set", Supporting: []model.FindingEvidence{{CaseID: c.ID}},
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != finding.ID {
		t.Fatalf("idempotent submit returned %s want %s", again.ID, finding.ID)
	}
	if _, err := f.SubmitFinding("owner-1", FindingInput{DomainID: d.ID, Statement: "x", DatasetRef: "ds", Activate: true}); err == nil {
		t.Fatal("self-activation must be refused")
	}
	if _, err := f.SubmitFinding("owner-1", FindingInput{DomainID: d.ID, Statement: "x", DatasetRef: "ds", Verified: true}); err == nil {
		t.Fatal("self-verified statistics must be refused")
	}
	if _, err := f.SubmitFinding("owner-1", FindingInput{DomainID: d.ID, Statement: "missing evidence"}); err == nil {
		t.Fatal("missing evidence must be refused")
	}
}

func TestFindingRejectsCrossTenantEvidence(t *testing.T) {
	f, _ := openWave120W5(t)
	ctxA := store.WithTenant(nil, "tenant-a")
	unbind := store.BindRequestTenant(ctxA)
	d := defineWave120W5(t, f, "")
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "parcel-a", AutoAdvance: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	unbind()
	ctxB := store.WithTenant(nil, "tenant-b")
	unbindB := store.BindRequestTenant(ctxB)
	defer unbindB()
	dB := defineWave120W5(t, f, "")
	_, err = f.SubmitFinding("owner-1", FindingInput{
		DomainID: dB.ID, Statement: "stolen slice", DatasetRef: "external",
		Supporting: []model.FindingEvidence{{CaseID: c.ID}},
	})
	if err == nil {
		t.Fatal("cross-tenant evidence must be rejected")
	}
}

func TestPatternReviewApproveRejectAnnotate(t *testing.T) {
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, "")
	finding, err := f.SubmitFinding("owner-1", FindingInput{
		DomainID: d.ID, Statement: "Slice west is late", Slice: "west", DatasetRef: "ext",
		Supporting: []model.FindingEvidence{{Ref: "row-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	finding.Status = model.FindingValidated
	finding.ValidationStatus = "supports"
	_ = f.save("finding", finding.ID, finding)
	view, err := f.ReviewPattern(finding.ID, "owner-1", "annotate", "", "looks plausible")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Audit) == 0 {
		t.Fatal("expected audit trail")
	}
	approved, err := f.ReviewPattern(finding.ID, "owner-1", "approve", "holdout passed", "")
	if err != nil {
		t.Fatal(err)
	}
	if approved.LessonID == "" {
		t.Fatal("approve should capture a lesson without activating it")
	}
	lesson, err := f.getLesson(approved.LessonID)
	if err != nil {
		t.Fatal(err)
	}
	if lesson.State == model.LessonActive {
		t.Fatal("review approval must not auto-activate")
	}
	if _, err := f.ReviewPattern(finding.ID, "owner-1", "reject", "", ""); err == nil {
		t.Fatal("reject requires a reason")
	}
}

func TestPatternMonitorExpiresAndDedupsAlerts(t *testing.T) {
	f, clk := openWave120W5(t)
	d := defineWave120W5(t, f, "")
	finding, err := f.SubmitFinding("owner-1", FindingInput{
		DomainID: d.ID, Statement: "Slice west is late", Slice: "west", DatasetRef: "ext",
		Supporting: []model.FindingEvidence{{Ref: "row-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	finding.Status = model.FindingValidated
	finding.ValidationStatus = "supports"
	finding.Confidence = 0.9
	_ = f.save("finding", finding.ID, finding)
	view, _ := f.GetPatternReview(finding.ID)
	if err := f.ensurePatternMonitor(view, ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: fmt.Sprintf("live-%d", i), AutoAdvance: boolPtr(false), Metadata: map[string]any{"pattern_support": "worse"}}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := f.MonitorConfirmedPatterns()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) == 0 {
		t.Fatal("expected monitor records")
	}
	_, _ = f.MonitorConfirmedPatterns()
	alerts, _ := f.ListPatternAlerts(d.ID)
	n := len(alerts)
	if n == 0 {
		t.Fatal("expected a weakening or expiry alert")
	}
	_, _ = f.MonitorConfirmedPatterns()
	alerts, _ = f.ListPatternAlerts(d.ID)
	if len(alerts) != n {
		t.Fatalf("duplicate alerts: %d then %d", n, len(alerts))
	}
	clk.Advance(time.Minute)
	_ = f.expirePatternLessons()
}

func TestInsufficientMonitorDataIsNotExpired(t *testing.T) {
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, "")
	rec := model.PatternMonitorRecord{ID: "pmon-1", PatternID: "pat-1", DomainID: d.ID, State: model.PatternHealthy, BaselineEffect: 0.9, UpdatedAt: f.Clock.NowISO()}
	_ = f.save("pattern_monitor", rec.ID, rec)
	got, err := f.revalidatePattern(rec)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != model.PatternInsufficientData {
		t.Fatalf("state=%s", got.State)
	}
}

func TestMCPSubmitFindingTool(t *testing.T) {
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, "")
	listed, err := f.HandleOperatorMCP("owner-1", "tools/list", nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := listed.(map[string]any)["tools"].([]map[string]any)
	if len(tools) < 1 || tools[0]["name"] != "submit_finding" {
		t.Fatalf("tools=%#v", listed)
	}
	got, err := f.HandleOperatorMCP("owner-1", "tools/call", map[string]any{
		"name": "submit_finding",
		"arguments": map[string]any{
			"domain_id": d.ID, "statement": "MCP finding", "dataset_ref": "mcp-set",
			"supporting": []any{map[string]any{"ref": "row-9"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("expected MCP finding result")
	}
}
