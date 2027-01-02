package governance

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

type stubArbiterProvider struct {
	name    string
	lastReq providers.Request
	resp    providers.Response
	callErr error
	callCnt int
}

func (p *stubArbiterProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "stub-arbiter"
}

func (p *stubArbiterProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.callCnt++
	p.lastReq = req
	return p.resp, p.callErr
}

func newTestGovernanceService(t *testing.T, arb providers.Provider) (*Service, *fakeHost) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "gov.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := newFakeHost(st)
	h.arbiter = arb
	h.provider = arb
	return &Service{Host: h}, h
}

func TestArbitrateInterventionIncludesContextAndFailsClosed(t *testing.T) {
	approveProv := &stubArbiterProvider{
		resp: providers.Response{
			Text: `{"verdict":"approve","reason":"materiality and causal lift verified","confidence":0.91}`,
		},
	}
	svc, _ := newTestGovernanceService(t, approveProv)
	dom := model.Domain{
		ID:             "dom-ops",
		Goal:           "Maintain healthy inventory and pricing",
		GovernanceMode: model.GovernanceAutonomous,
		TrustLadder:    model.TrustLadderConfig{DestructivePolicy: model.DestructivePolicyArbitrate},
		UnitCosts:      map[string]float64{"arbiter": 0.01},
	}
	iv := InterventionContext{
		FindingID:   "fnd-101",
		FindingType: "stockout_risk",
		Summary:     "Chronic stockouts on item 42 at location 7",
		Scope:       map[string]any{"location": "L7", "item": "I42"},
		Materiality: map[string]any{"monthly_impact_usd": 14200.0},
		Causal:      map[string]any{"ate": 0.18, "p_value": 0.004},
		Simulation:  map[string]any{"projected_delta_usd": 9800.0, "downside_p05": -400.0},
		Evidence:    []map[string]any{{"source": "inventory_ledger", "api_key": "sk-secret1234567890"}},
	}

	if err := svc.ArbitrateIntervention(context.Background(), dom, iv, "erp_target", map[string]any{"safety_stock": 120}, nil); err != nil {
		t.Fatalf("expected approve verdict, got %v", err)
	}
	if approveProv.callCnt != 1 {
		t.Fatalf("expected 1 arbiter call, got %d", approveProv.callCnt)
	}
	rawSnap, _ := json.Marshal(approveProv.lastReq.Snapshot)
	snapStr := string(rawSnap)
	for _, want := range []string{"fnd-101", "monthly_impact_usd", "projected_delta_usd", "p_value", "safety_stock"} {
		if !strings.Contains(snapStr, want) {
			t.Fatalf("arbiter snapshot missing %q: %s", want, snapStr)
		}
	}
	if strings.Contains(snapStr, "sk-secret1234567890") {
		t.Fatalf("arbiter snapshot leaked secret: %s", snapStr)
	}

	// Reject verdict fails closed.
	rejectProv := &stubArbiterProvider{
		resp: providers.Response{Text: `{"verdict":"reject","reason":"insufficient evidence","confidence":0.8}`},
	}
	svcReject, _ := newTestGovernanceService(t, rejectProv)
	if err := svcReject.ArbitrateIntervention(context.Background(), dom, iv, "erp_target", map[string]any{"safety_stock": 120}, nil); err == nil {
		t.Fatalf("expected reject verdict to fail closed")
	}

	// Unparseable verdict fails closed.
	badProv := &stubArbiterProvider{
		resp: providers.Response{Text: `not valid json`},
	}
	svcBad, _ := newTestGovernanceService(t, badProv)
	if err := svcBad.ArbitrateIntervention(context.Background(), dom, iv, "erp_target", map[string]any{"safety_stock": 120}, nil); err == nil {
		t.Fatalf("expected unparseable verdict to fail closed")
	}

	// Missing arbiter model fails closed.
	svcNone, hNone := newTestGovernanceService(t, nil)
	hNone.provider = &stubArbiterProvider{name: "live-worker"}
	if err := svcNone.ArbitrateIntervention(context.Background(), dom, iv, "erp_target", map[string]any{"safety_stock": 120}, nil); err == nil {
		t.Fatalf("expected missing arbiter to fail closed")
	}
}

func TestGateInterventionAcrossGovernanceModes(t *testing.T) {
	approveProv := &stubArbiterProvider{
		resp: providers.Response{Text: `{"verdict":"approve","reason":"ok","confidence":0.95}`},
	}
	svc, _ := newTestGovernanceService(t, approveProv)
	iv := InterventionContext{
		FindingID:   "fnd-202",
		Summary:     "Adjust threshold",
		Materiality: map[string]any{"monthly_impact_usd": 2500.0},
	}
	params := map[string]any{"action": "send", "value": 10}

	// 1. human_governed refuses without human approval, passes with human approval.
	humanDom := model.Domain{ID: "d-human", GovernanceMode: model.GovernanceHumanGoverned}
	if err := svc.GateIntervention(context.Background(), humanDom, iv, "send_email", params, nil, false); err == nil {
		t.Fatalf("human_governed must refuse without human approval")
	}
	if err := svc.GateIntervention(context.Background(), humanDom, iv, "send_email", params, nil, true); err != nil {
		t.Fatalf("human_governed should allow with human approval, got %v", err)
	}

	// 2. hybrid refuses destructive without human approval, allows with human approval.
	hybridDom := model.Domain{ID: "d-hybrid", GovernanceMode: model.GovernanceHybrid}
	if err := svc.GateIntervention(context.Background(), hybridDom, iv, "send_email", params, nil, false); err == nil {
		t.Fatalf("hybrid must refuse destructive intervention without human approval")
	}
	if err := svc.GateIntervention(context.Background(), hybridDom, iv, "send_email", params, nil, true); err != nil {
		t.Fatalf("hybrid should allow with human approval, got %v", err)
	}

	// 3. autonomous obeys TrustLadder.DestructivePolicy (arbitrate vs deny).
	autoArbDom := model.Domain{
		ID:             "d-auto",
		GovernanceMode: model.GovernanceAutonomous,
		TrustLadder:    model.TrustLadderConfig{DestructivePolicy: model.DestructivePolicyArbitrate},
	}
	if err := svc.GateIntervention(context.Background(), autoArbDom, iv, "send_email", params, nil, false); err != nil {
		t.Fatalf("autonomous arbitrate with approving arbiter should pass, got %v", err)
	}
	autoDenyDom := model.Domain{
		ID:             "d-auto-deny",
		GovernanceMode: model.GovernanceAutonomous,
		TrustLadder:    model.TrustLadderConfig{DestructivePolicy: model.DestructivePolicyDeny},
	}
	if err := svc.GateIntervention(context.Background(), autoDenyDom, iv, "send_email", params, nil, false); err == nil {
		t.Fatalf("autonomous deny policy must refuse intervention")
	}

	// 4. ArbitrateIntervention refuses when neither Evidence nor Materiality is present.
	emptyIV := InterventionContext{FindingID: "fnd-empty", Summary: "no evidence"}
	if err := svc.ArbitrateIntervention(context.Background(), autoArbDom, emptyIV, "send_email", params, nil); err == nil {
		t.Fatalf("expected ArbitrateIntervention to refuse when both Evidence and Materiality are empty")
	}
}
