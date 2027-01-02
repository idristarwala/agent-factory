package actions_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/actions"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	publictarget "github.com/idristarwala/agent-factory/pkg/target"
)

type stubInterventionArbiter struct {
	verdict string
}

func (s *stubInterventionArbiter) Name() string { return "stub-arbiter" }
func (s *stubInterventionArbiter) Complete(_ context.Context, _ providers.Request) (providers.Response, error) {
	return providers.Response{
		Text: `{"verdict":"` + s.verdict + `","reason":"checked finding context","confidence":0.9}`,
	}, nil
}

func defineInterventionDomain(t *testing.T, f *engine.Factory, mode string, policy string) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Maintain healthy inventory and pricing",
		Examples:       []map[string]any{{"id": "ex-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"ok", "escalate"},
		AllowedActions: []string{"policy_file", "ops_file"},
		CaseDefinition: "item",
		Risk:           "low",
		SpendingLimit:  50,
		HMax:           0.05,
		GovernanceMode: mode,
		TrustLadder:    model.TrustLadderConfig{DestructivePolicy: policy},
		UnitCosts:      map[string]float64{"arbiter": 0.01},
	})
	if err != nil {
		t.Fatalf("define domain (%s): %v", mode, err)
	}
	return d
}

func TestFindingDrivenInterventionFullLifecycleWithoutCaseOrDecision(t *testing.T) {
	f := openFactory(t)
	d := defineInterventionDomain(t, f, model.GovernanceAutonomous, model.DestructivePolicyArbitrate)
	f.ArbiterProvider = &stubInterventionArbiter{verdict: "approve"}

	fileTarget, err := publictarget.NewLocalFile(publictarget.FileConfig{
		Name: "policy_file",
		Path: filepath.Join(t.TempDir(), "policy_target.json"),
	})
	if err != nil {
		t.Fatalf("new local file target: %v", err)
	}
	f.RegisterTarget("policy_file", fileTarget)

	// 1. Preview without CaseID or Decision.
	action, preview, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID:      d.ID,
		FindingID:     "fnd-42",
		FindingType:   "stockout_pattern",
		Target:        "policy_file",
		Content:       map[string]any{"sku_42_store_7_safety_stock": 140},
		Reversibility: model.RestoredExactly,
	})
	if err != nil {
		t.Fatalf("PreviewIntervention: %v", err)
	}
	if action.CaseID != "" {
		t.Fatalf("expected empty CaseID on finding-driven action, got %q", action.CaseID)
	}
	if action.FindingID != "fnd-42" {
		t.Fatalf("expected FindingID fnd-42, got %q", action.FindingID)
	}

	// 2. Authorize autonomously (no Case, no Decision).
	auth, err := f.AuthorizeIntervention(preview.ID, "", 1, true)
	if err != nil {
		t.Fatalf("AuthorizeIntervention: %v", err)
	}
	if auth.ActorID != "arbiter" {
		t.Fatalf("expected arbiter actor, got %q", auth.ActorID)
	}

	// 3. Execute through pkg/target with finding/materiality/causal/simulation context.
	receipt, err := f.ExecuteIntervention(context.Background(), action.ID, nil, governance.InterventionContext{
		FindingID:   "fnd-42",
		FindingType: "stockout_pattern",
		Summary:     "Raise safety stock for item 42 at store 7",
		Materiality: map[string]any{"monthly_impact_usd": 8500.0},
		Causal:      map[string]any{"ate": 0.14},
		Simulation:  map[string]any{"net_benefit_usd": 6200.0},
	})
	if err != nil {
		t.Fatalf("ExecuteIntervention: %v", err)
	}
	if receipt.Outcome != model.ReceiptConfirmed {
		t.Fatalf("expected confirmed receipt, got %s (%s)", receipt.Outcome, receipt.Proof)
	}

	// 4. Readback verification.
	verified, err := f.VerifyDelivery(action.ID)
	if err != nil {
		t.Fatalf("VerifyDelivery: %v", err)
	}
	if verified.Verification == nil || verified.Verification.State != model.VerifyMatched {
		t.Fatalf("expected matched readback verification, got %+v", verified.Verification)
	}

	// 5. Undo delivery and confirm reversal.
	undone, err := f.UndoDelivery(action.ID, owner().ID, "rollback test")
	if err != nil {
		t.Fatalf("UndoDelivery: %v", err)
	}
	if undone.State != model.ActionUndone {
		t.Fatalf("expected undone state, got %s", undone.State)
	}

	// 6. Single-use authorization prevents replay.
	if _, err := f.ExecuteIntervention(context.Background(), action.ID, nil, governance.InterventionContext{FindingID: "fnd-42"}); err == nil {
		t.Fatalf("expected replay of single-use authorization to fail")
	}
}

func TestFindingDrivenInterventionGovernanceModesAndMCPRefusal(t *testing.T) {
	f := openFactory(t)
	fileTarget, err := publictarget.NewLocalFile(publictarget.FileConfig{
		Name: "ops_file",
		Path: filepath.Join(t.TempDir(), "ops_target.json"),
	})
	if err != nil {
		t.Fatalf("new file target: %v", err)
	}
	f.RegisterTarget("ops_file", fileTarget)

	// human_governed refuses autonomous arbiter authorization.
	humanDom := defineInterventionDomain(t, f, model.GovernanceHumanGoverned, "")
	_, prvHuman, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: humanDom.ID, FindingID: "fnd-h1", Target: "ops_file",
		Content: map[string]any{"k": "v1"},
	})
	if err != nil {
		t.Fatalf("preview human: %v", err)
	}
	if _, err := f.AuthorizeIntervention(prvHuman.ID, "", 1, true); err == nil {
		t.Fatalf("human_governed must refuse autonomous authorization")
	}
	if _, err := f.AuthorizeIntervention(prvHuman.ID, owner().ID, 1, false); err != nil {
		t.Fatalf("human_governed should allow owner authorization: %v", err)
	}

	// hybrid allows human authorization and refuses unapproved destructive autonomous execution.
	hybridDom := defineInterventionDomain(t, f, model.GovernanceHybrid, "")
	actHyb, prvHyb, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: hybridDom.ID, FindingID: "fnd-hy1", Target: "ops_file",
		Content: map[string]any{"action": "delete", "id": "x"},
	})
	if err != nil {
		t.Fatalf("preview hybrid: %v", err)
	}
	if _, err := f.AuthorizeIntervention(prvHyb.ID, "", 1, true); err != nil {
		t.Fatalf("authorize hybrid arbiter: %v", err)
	}
	if _, err := f.ExecuteIntervention(context.Background(), actHyb.ID, nil, governance.InterventionContext{FindingID: "fnd-hy1"}); err == nil {
		t.Fatalf("hybrid mode must refuse destructive autonomous execution without human approval")
	}

	// Round 5: mutating MCP finding-driven actions fail closed until #884 lands.
	mcpTarget := &publictarget.MCP{N: "mcp:erp_write", Tool: "update_price"}
	f.RegisterTarget("mcp:erp_write", mcpTarget)
	if _, _, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: hybridDom.ID, FindingID: "fnd-mcp", Target: "mcp:erp_write",
		Content: map[string]any{"sku": "42", "price": 9.99},
	}); err == nil || !strings.Contains(err.Error(), "#884") {
		t.Fatalf("expected mutating MCP finding-driven action to fail closed referencing #884, got %v", err)
	}
}

func TestCoordinatorDetectsConflictingProposalsAndExperimentOverlap(t *testing.T) {
	f := openFactory(t)
	coord := f.InterventionCoordinator()

	// Register constrained shared DC inventory pool (capacity 150 units).
	if err := coord.RegisterPool(actions.ResourcePool{
		ID: "dc:DC-1:SKU-42", DomainID: "retail", Capacity: 150, Unit: "units",
	}); err != nil {
		t.Fatalf("register pool: %v", err)
	}

	// Proposal 1: pricing marks down SKU-42 at Store-7 (direction: decrease) and claims 100 DC units.
	p1 := actions.InterventionProposal{
		ID:             "intv-markdown",
		DomainID:       "retail",
		FindingID:      "fnd-price",
		Priority:       5,
		Entities:       map[string][]string{"store": {"Store-7"}, "sku": {"SKU-42"}},
		ResourceClaims: map[string]float64{"dc:DC-1:SKU-42": 100},
		PolicyEffects:  []actions.PolicyEffect{{ConflictGroup: "inventory_price_pressure", Direction: "decrease", Parameter: "price"}},
	}
	if _, err := coord.Commit(p1); err != nil {
		t.Fatalf("commit p1: %v", err)
	}

	// Proposal 2: replenishment raises safety stock on same SKU-42 + Store-7 (contradictory direction: increase).
	p2 := actions.InterventionProposal{
		ID:            "intv-replenish",
		DomainID:      "retail",
		FindingID:     "fnd-replenish",
		Priority:      4,
		Entities:      map[string][]string{"store": {"Store-7"}, "sku": {"SKU-42"}},
		PolicyEffects: []actions.PolicyEffect{{ConflictGroup: "inventory_price_pressure", Direction: "increase", Parameter: "safety_stock"}},
	}
	ok, conflicts, err := coord.Evaluate(p2)
	if err != nil {
		t.Fatalf("evaluate p2: %v", err)
	}
	if ok || len(conflicts) == 0 || conflicts[0].Kind != "contradictory_policy" {
		t.Fatalf("expected contradictory_policy block for p2, got ok=%v conflicts=%+v", ok, conflicts)
	}

	// Proposal 3: different store (Store-8) competing for constrained DC-1 inventory (100 + 80 > 150).
	p3 := actions.InterventionProposal{
		ID:             "intv-store8",
		DomainID:       "retail",
		FindingID:      "fnd-store8",
		Entities:       map[string][]string{"store": {"Store-8"}, "sku": {"SKU-42"}},
		ResourceClaims: map[string]float64{"dc:DC-1:SKU-42": 80},
	}
	ok, conflicts, err = coord.Evaluate(p3)
	if err != nil {
		t.Fatalf("evaluate p3: %v", err)
	}
	if ok || len(conflicts) == 0 || conflicts[0].Kind != "resource_contention" {
		t.Fatalf("expected resource_contention block for p3, got ok=%v conflicts=%+v", ok, conflicts)
	}

	// Higher-priority resolution supersedes p1 when ResolveByPriority is enabled.
	coord.ResolveByPriority = true
	p2High := p2
	p2High.Priority = 10
	found, err := coord.Commit(p2High)
	if err != nil {
		t.Fatalf("expected higher-priority p2High to supersede p1, got %v", err)
	}
	if len(found) == 0 || found[0].Resolution != "superseded" {
		t.Fatalf("expected superseded conflict finding, got %+v", found)
	}

	// Experiment-isolation locks prevent overlapping treatment or control stores.
	exp1 := actions.ExperimentLock{
		ID:              "exp-pricing-q1",
		DomainID:        "retail",
		EntityDimension: "store",
		TreatmentIDs:    []string{"Store-10", "Store-11"},
		ControlIDs:      []string{"Store-12", "Store-13"},
	}
	if _, err := coord.AcquireExperimentLock(exp1); err != nil {
		t.Fatalf("acquire exp1: %v", err)
	}

	// Overlapping second experiment sharing control store Store-12 must be blocked.
	exp2 := actions.ExperimentLock{
		ID:              "exp-promo-q1",
		DomainID:        "retail",
		EntityDimension: "store",
		TreatmentIDs:    []string{"Store-12", "Store-14"},
		ControlIDs:      []string{"Store-15"},
	}
	expConflicts, err := coord.AcquireExperimentLock(exp2)
	if err == nil || len(expConflicts) == 0 || expConflicts[0].Kind != "experiment_contamination" {
		t.Fatalf("expected experiment_contamination block for exp2, got err=%v conflicts=%+v", err, expConflicts)
	}

	// Non-experiment intervention targeting Store-10 (locked by exp1) must be blocked.
	pOutside := actions.InterventionProposal{
		ID:       "intv-contaminate",
		DomainID: "retail",
		Entities: map[string][]string{"store": {"Store-10"}},
	}
	ok, conflicts, err = coord.Evaluate(pOutside)
	if err != nil {
		t.Fatalf("evaluate pOutside: %v", err)
	}
	if ok || len(conflicts) == 0 || conflicts[0].Kind != "experiment_contamination" {
		t.Fatalf("expected experiment_contamination block for pOutside, got ok=%v conflicts=%+v", ok, conflicts)
	}

	// Releasing exp1 unblocks exp2.
	if err := coord.ReleaseExperimentLock(exp1.ID); err != nil {
		t.Fatalf("release exp1: %v", err)
	}
	if _, err := coord.AcquireExperimentLock(exp2); err != nil {
		t.Fatalf("expected exp2 to succeed after releasing exp1, got %v", err)
	}
}
