package actions_test

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/actions"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
	internaltarget "github.com/idristarwala/agent-factory/internal/target"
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

func defineInterventionDomain(t *testing.T, f *engine.Factory, goal string, mode string, policy string, outcomeAutonomy model.OutcomeAutonomyConfig) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal:            goal,
		Examples:        []map[string]any{{"id": "ex-1"}},
		Authorities:     map[string][]string{"owner": {"decide", "act", "policy"}},
		People:          []model.Person{owner()},
		AllowedAnswers:  []string{"ok", "escalate"},
		AllowedActions:  []string{"policy_file", "ops_file", "no_undo_target"},
		CaseDefinition:  "item",
		Risk:            "low",
		SpendingLimit:   50,
		HMax:            0.05,
		GovernanceMode:  mode,
		TrustLadder:     model.TrustLadderConfig{DestructivePolicy: policy},
		OutcomeAutonomy: outcomeAutonomy,
		UnitCosts:       map[string]float64{"arbiter": 0.01},
	})
	if err != nil {
		t.Fatalf("define domain (%s): %v", mode, err)
	}
	return d
}

func seedFinding(t *testing.T, f *engine.Factory, domainID, findingID, patternType string) {
	t.Helper()
	if err := f.Store.Put("finding", findingID, model.FindingSubmission{
		ID:        findingID,
		DomainID:  domainID,
		Mechanism: patternType,
		Statement: "Finding " + findingID,
		Status:    "confirmed",
	}); err != nil {
		t.Fatalf("seed finding %s: %v", findingID, err)
	}
}

func TestFindingDrivenInterventionFullLifecycleAndReauthRefusal(t *testing.T) {
	f := openFactory(t)
	d := defineInterventionDomain(t, f, "Maintain healthy inventory and pricing", model.GovernanceAutonomous, model.DestructivePolicyArbitrate, model.OutcomeAutonomyConfig{})
	f.ArbiterProvider = &stubInterventionArbiter{verdict: "approve"}
	seedFinding(t, f, d.ID, "fnd-42", "stockout_pattern")

	fileTarget, err := publictarget.NewLocalFile(publictarget.FileConfig{
		Name: "policy_file",
		Path: filepath.Join(t.TempDir(), "policy_target.json"),
	})
	if err != nil {
		t.Fatalf("new local file target: %v", err)
	}
	f.RegisterTarget("policy_file", fileTarget)

	// 1. Preview without CaseID or Decision (with saved context and proposal scope).
	action, preview, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID:      d.ID,
		FindingID:     "fnd-42",
		FindingType:   "stockout_pattern",
		Target:        "policy_file",
		Content:       map[string]any{"sku_42_store_7_safety_stock": 140},
		Reversibility: model.RestoredExactly,
		Proposal: &actions.InterventionProposal{
			Entities:      map[string][]string{"store": {"Store-7"}, "sku": {"SKU-42"}},
			PolicyEffects: []actions.PolicyEffect{{ConflictGroup: "inventory", Direction: "increase"}},
		},
		Context: map[string]any{
			"summary":     "Raise safety stock for item 42 at store 7",
			"materiality": map[string]any{"monthly_impact_usd": 8500.0},
			"causal":      map[string]any{"ate": 0.14},
			"simulation":  map[string]any{"net_benefit_usd": 6200.0},
		},
	})
	if err != nil {
		t.Fatalf("PreviewIntervention: %v", err)
	}
	if action.CaseID != "" {
		t.Fatalf("expected empty CaseID on finding-driven action, got %q", action.CaseID)
	}

	// 2. Authorize autonomously (no Case, no Decision).
	auth, err := f.AuthorizeIntervention(preview.ID, "", 1, true)
	if err != nil {
		t.Fatalf("AuthorizeIntervention: %v", err)
	}
	if auth.ActorID != "arbiter" {
		t.Fatalf("expected arbiter actor, got %q", auth.ActorID)
	}

	// 3. Mismatched finding context at execute must be refused.
	if _, err := f.ExecuteIntervention(context.Background(), action.ID, nil, &governance.InterventionContext{FindingID: "SOMETHING-ELSE"}); err == nil {
		t.Fatalf("expected mismatched InterventionContext FindingID to be refused")
	}

	// 4. Execute using saved preview context.
	receipt, err := f.ExecuteIntervention(context.Background(), action.ID, nil, nil)
	if err != nil {
		t.Fatalf("ExecuteIntervention: %v", err)
	}
	if receipt.Outcome != model.ReceiptConfirmed {
		t.Fatalf("expected confirmed receipt, got %s (%s)", receipt.Outcome, receipt.Proof)
	}

	// 5. Re-authorizing a confirmed action must be refused.
	if _, err := f.AuthorizeIntervention(preview.ID, owner().ID, 1, false); err == nil {
		t.Fatalf("expected AuthorizeIntervention on confirmed action to be refused")
	}

	// 6. Readback verification.
	verified, err := f.VerifyDelivery(action.ID)
	if err != nil {
		t.Fatalf("VerifyDelivery: %v", err)
	}
	if verified.Verification == nil || verified.Verification.State != model.VerifyMatched {
		t.Fatalf("expected matched readback verification, got %+v", verified.Verification)
	}

	// 7. Undo delivery releases the coordinator claim, and re-authorizing an undone action is refused.
	undone, err := f.UndoIntervention(action.ID, owner().ID, "rollback test")
	if err != nil {
		t.Fatalf("UndoIntervention: %v", err)
	}
	if undone.State != model.ActionUndone {
		t.Fatalf("expected undone state, got %s", undone.State)
	}
	if _, err := f.AuthorizeIntervention(preview.ID, owner().ID, 1, false); err == nil {
		t.Fatalf("expected AuthorizeIntervention on undone action to be refused")
	}

	// 8. Re-authorizing a void action (relied-on facts changed) must also be refused.
	actVoid, prvVoid, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d.ID, FindingID: "fnd-42", Target: "policy_file",
		Content:  map[string]any{"sku_42_store_7_safety_stock": 160},
		ReliedOn: map[string]any{"sku_42_store_7_safety_stock": 999},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"Store-7"}}},
	})
	if err != nil {
		t.Fatalf("preview void test: %v", err)
	}
	if _, err := f.AuthorizeIntervention(prvVoid.ID, owner().ID, 1, false); err != nil {
		t.Fatalf("authorize void test: %v", err)
	}
	if _, err := f.ExecuteIntervention(context.Background(), actVoid.ID, nil, nil); err == nil {
		t.Fatalf("expected relied-on fact mismatch to void action")
	}
	if _, err := f.AuthorizeIntervention(prvVoid.ID, owner().ID, 1, false); err == nil {
		t.Fatalf("expected AuthorizeIntervention on void action to be refused")
	}
}

func TestTwoContradictoryInterventionsEndToEndRefusesSecondExecute(t *testing.T) {
	f := openFactory(t)
	d1 := defineInterventionDomain(t, f, "Pricing domain", model.GovernanceAutonomous, model.DestructivePolicyArbitrate, model.OutcomeAutonomyConfig{})
	d2 := defineInterventionDomain(t, f, "Replenishment domain", model.GovernanceAutonomous, model.DestructivePolicyArbitrate, model.OutcomeAutonomyConfig{})
	f.ArbiterProvider = &stubInterventionArbiter{verdict: "approve"}
	seedFinding(t, f, d1.ID, "fnd-price-8", "markdown")
	seedFinding(t, f, d2.ID, "fnd-repl-8", "safety_stock")

	fake := internaltarget.NewFake()
	f.RegisterTarget("ops_file", fake)

	// Preview and authorize BOTH contradictory interventions before either executes.
	a1, p1, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d1.ID, FindingID: "fnd-price-8", Target: "ops_file",
		Content: map[string]any{"price": 9.0},
		Proposal: &actions.InterventionProposal{
			Entities:      map[string][]string{"store": {"Store-8"}, "sku": {"SKU-42"}},
			PolicyEffects: []actions.PolicyEffect{{ConflictGroup: "stock_price", Direction: "decrease"}},
		},
	})
	if err != nil {
		t.Fatalf("preview a1: %v", err)
	}
	a2, p2, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d2.ID, FindingID: "fnd-repl-8", Target: "ops_file",
		Content: map[string]any{"safety_stock": 200},
		Proposal: &actions.InterventionProposal{
			Entities:      map[string][]string{"store": {"Store-8"}, "sku": {"SKU-42"}},
			PolicyEffects: []actions.PolicyEffect{{ConflictGroup: "stock_price", Direction: "increase"}},
		},
	})
	if err != nil {
		t.Fatalf("preview a2: %v", err)
	}
	if _, err := f.AuthorizeIntervention(p1.ID, "", 1, true); err != nil {
		t.Fatalf("authorize p1: %v", err)
	}
	if _, err := f.AuthorizeIntervention(p2.ID, "", 1, true); err != nil {
		t.Fatalf("authorize p2: %v", err)
	}

	// First executes and commits its coordinator claim.
	if _, err := f.ExecuteIntervention(context.Background(), a1.ID, nil, nil); err != nil {
		t.Fatalf("execute a1: %v", err)
	}
	// Second must be refused inside ExecuteIntervention's atomic transaction!
	if _, err := f.ExecuteIntervention(context.Background(), a2.ID, nil, nil); err == nil {
		t.Fatalf("expected second contradictory intervention to be refused at execute")
	}
	if len(fake.Applied) != 1 {
		t.Fatalf("expected target to receive exactly 1 send, got %d", len(fake.Applied))
	}
}

func TestFindingDrivenInterventionOutcomeAutonomyAndFindingValidation(t *testing.T) {
	f := openFactory(t)
	hib := true
	d := defineInterventionDomain(t, f, "Outcome autonomy domain", model.GovernanceAutonomous, model.DestructivePolicyArbitrate, model.OutcomeAutonomyConfig{
		Enabled:           true,
		CanaryBlastRadius: 1,
		CanaryCostUSD:     100,
		HigherIsBetter:    &hib,
	})
	f.ArbiterProvider = &stubInterventionArbiter{verdict: "approve"}
	seedFinding(t, f, d.ID, "fnd-oa-1", "stockout")
	seedFinding(t, f, d.ID, "fnd-oa-2", "stockout")
	otherDom := defineInterventionDomain(t, f, "Other domain", model.GovernanceAutonomous, model.DestructivePolicyArbitrate, model.OutcomeAutonomyConfig{})
	seedFinding(t, f, otherDom.ID, "fnd-other", "stockout")

	noUndo := internaltarget.NewFake()
	noUndo.Caps.SupportsUndo = false
	f.RegisterTarget("no_undo_target", noUndo)
	withUndo := internaltarget.NewFake()
	withUndo.State = map[string]any{"metric": 100.0}
	f.RegisterTarget("ops_file", withUndo)

	// Unknown finding and cross-domain finding are refused at preview.
	if _, _, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d.ID, FindingID: "does-not-exist", Target: "ops_file",
		Content:  map[string]any{"v": 1},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S1"}}},
	}); err == nil {
		t.Fatalf("expected unknown finding to be refused")
	}
	if _, _, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d.ID, FindingID: "fnd-other", Target: "ops_file",
		Content:  map[string]any{"v": 1},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S1"}}},
	}); err == nil {
		t.Fatalf("expected cross-domain finding to be refused")
	}

	// No-rollback target is refused under OutcomeAutonomy.Enabled.
	actNoUndo, prvNoUndo, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d.ID, FindingID: "fnd-oa-1", Target: "no_undo_target",
		Content:  map[string]any{"v": 1},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S1"}}},
	})
	if err != nil {
		t.Fatalf("preview no-undo: %v", err)
	}
	if _, err := f.AuthorizeIntervention(prvNoUndo.ID, "", 1, true); err != nil {
		t.Fatalf("auth no-undo: %v", err)
	}
	if _, err := f.ExecuteIntervention(context.Background(), actNoUndo.ID, nil, nil); err == nil {
		t.Fatalf("expected no-rollback target to be refused by GateOutcomeAutonomyExecute")
	}

	// Blast-radius limit (CanaryMaxActions = 1): first action succeeds, second is refused.
	a1, p1, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d.ID, FindingID: "fnd-oa-1", FindingType: "stockout", Target: "ops_file",
		Content:  map[string]any{"v": 1},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S1"}}},
	})
	if err != nil {
		t.Fatalf("preview a1: %v", err)
	}
	if _, err := f.AuthorizeIntervention(p1.ID, "", 1, true); err != nil {
		t.Fatalf("auth a1: %v", err)
	}
	if _, err := f.ExecuteIntervention(context.Background(), a1.ID, nil, nil); err != nil {
		t.Fatalf("execute a1: %v", err)
	}
	a2, p2, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: d.ID, FindingID: "fnd-oa-2", FindingType: "stockout", Target: "ops_file",
		Content:  map[string]any{"v": 2},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S2"}}},
	})
	if err != nil {
		t.Fatalf("preview a2: %v", err)
	}
	if _, err := f.AuthorizeIntervention(p2.ID, "", 1, true); err != nil {
		t.Fatalf("auth a2: %v", err)
	}
	if _, err := f.ExecuteIntervention(context.Background(), a2.ID, nil, nil); err == nil {
		t.Fatalf("expected second action to be refused by CanaryMaxActions=1 blast-radius limit")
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

	humanDom := defineInterventionDomain(t, f, "Human domain", model.GovernanceHumanGoverned, "", model.OutcomeAutonomyConfig{})
	seedFinding(t, f, humanDom.ID, "fnd-h1", "ops")
	_, prvHuman, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: humanDom.ID, FindingID: "fnd-h1", Target: "ops_file",
		Content:  map[string]any{"k": "v1"},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S1"}}},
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

	hybridDom := defineInterventionDomain(t, f, "Hybrid domain", model.GovernanceHybrid, "", model.OutcomeAutonomyConfig{})
	seedFinding(t, f, hybridDom.ID, "fnd-hy1", "ops")
	actHyb, prvHyb, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: hybridDom.ID, FindingID: "fnd-hy1", Target: "ops_file",
		Content:  map[string]any{"action": "delete", "id": "x"},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S2"}}},
	})
	if err != nil {
		t.Fatalf("preview hybrid: %v", err)
	}
	if _, err := f.AuthorizeIntervention(prvHyb.ID, "", 1, true); err != nil {
		t.Fatalf("authorize hybrid arbiter: %v", err)
	}
	if _, err := f.ExecuteIntervention(context.Background(), actHyb.ID, nil, nil); err == nil {
		t.Fatalf("hybrid mode must refuse destructive autonomous execution without human approval")
	}

	// Round 5: mutating MCP finding-driven actions fail closed until #884 lands.
	mcpTarget := &publictarget.MCP{N: "mcp:erp_write", Tool: "update_price"}
	f.RegisterTarget("mcp:erp_write", mcpTarget)
	if _, _, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: hybridDom.ID, FindingID: "fnd-hy1", Target: "mcp:erp_write",
		Content:  map[string]any{"sku": "42", "price": 9.99},
		Proposal: &actions.InterventionProposal{Entities: map[string][]string{"store": {"S3"}}},
	}); err == nil || !strings.Contains(err.Error(), "#884") {
		t.Fatalf("expected mutating MCP finding-driven action to fail closed referencing #884, got %v", err)
	}
}

func TestCoordinatorCrossDomainConflictsExperimentIsolationAndValidation(t *testing.T) {
	f := openFactory(t)
	coord := f.InterventionCoordinator()

	// Invalid pool capacities refused.
	if err := coord.RegisterPool(actions.ResourcePool{ID: "bad-nan", Capacity: math.NaN()}); err == nil {
		t.Fatalf("expected NaN pool capacity refused")
	}
	if err := coord.RegisterPool(actions.ResourcePool{ID: "bad-inf", Capacity: math.Inf(1)}); err == nil {
		t.Fatalf("expected Inf pool capacity refused")
	}
	if err := coord.RegisterPool(actions.ResourcePool{ID: "dc:DC-1:SKU-42", DomainID: "shared", Capacity: 150}); err != nil {
		t.Fatalf("register pool: %v", err)
	}

	// Unknown pool, NaN claim, and negative claim are refused.
	if _, _, err := coord.Evaluate(actions.InterventionProposal{
		ID: "bad-unknown", ResourceClaims: map[string]float64{"no-such-pool": 10},
	}); err == nil {
		t.Fatalf("expected unknown pool claim refused")
	}
	if _, _, err := coord.Evaluate(actions.InterventionProposal{
		ID: "bad-nan-claim", ResourceClaims: map[string]float64{"dc:DC-1:SKU-42": math.NaN()},
	}); err == nil {
		t.Fatalf("expected NaN resource claim refused")
	}
	if _, _, err := coord.Evaluate(actions.InterventionProposal{
		ID: "bad-neg-claim", ResourceClaims: map[string]float64{"dc:DC-1:SKU-42": -5},
	}); err == nil {
		t.Fatalf("expected negative resource claim refused")
	}

	// Cross-domain conflict: domain "pricing" vs domain "replenish" on Store-8 + shared pool.
	p1 := actions.InterventionProposal{
		ID:             "intv-pricing",
		DomainID:       "pricing",
		Priority:       5,
		Entities:       map[string][]string{"store": {"Store-8"}, "sku": {"SKU-42"}},
		ResourceClaims: map[string]float64{"dc:DC-1:SKU-42": 100},
		PolicyEffects:  []actions.PolicyEffect{{ConflictGroup: "inventory_price_pressure", Direction: "decrease"}},
	}
	if _, err := coord.Commit(p1); err != nil {
		t.Fatalf("commit pricing p1: %v", err)
	}

	p2 := actions.InterventionProposal{
		ID:             "intv-replenish",
		DomainID:       "replenish",
		Priority:       4,
		Entities:       map[string][]string{"store": {"Store-8"}, "sku": {"SKU-42"}},
		ResourceClaims: map[string]float64{"dc:DC-1:SKU-42": 100},
		PolicyEffects:  []actions.PolicyEffect{{ConflictGroup: "inventory_price_pressure", Direction: "increase"}},
	}
	ok, conflicts, err := coord.Evaluate(p2)
	if err != nil {
		t.Fatalf("evaluate cross-domain p2: %v", err)
	}
	if ok || len(conflicts) < 2 {
		t.Fatalf("expected both contradictory_policy and resource_contention across domains, got ok=%v conflicts=%+v", ok, conflicts)
	}

	// Experiment lock on Store-8 must be blocked because p1 is actively modifying Store-8.
	if lockConflicts, err := coord.AcquireExperimentLock(actions.ExperimentLock{
		ID: "exp-store8", DomainID: "pricing", EntityDimension: "store",
		TreatmentIDs: []string{"Store-8"}, ControlIDs: []string{"Store-9"},
	}); err == nil || len(lockConflicts) == 0 || lockConflicts[0].Kind != "experiment_contamination" {
		t.Fatalf("expected experiment lock on active Store-8 to be blocked, got err=%v conflicts=%+v", err, lockConflicts)
	}

	// Acquire clean experiment lock on Stores 10..13.
	if _, err := coord.AcquireExperimentLock(actions.ExperimentLock{
		ID: "exp-q1", DomainID: "pricing", EntityDimension: "store",
		TreatmentIDs: []string{"Store-10", "Store-11"}, ControlIDs: []string{"Store-12", "Store-13"},
	}); err != nil {
		t.Fatalf("acquire exp-q1: %v", err)
	}

	// Intervention omitting the locked "store" dimension (only specifying sku) applies to all stores and must be blocked.
	ok, conflicts, err = coord.Evaluate(actions.InterventionProposal{
		ID: "intv-all-stores", DomainID: "replenish",
		Entities: map[string][]string{"sku": {"SKU-42"}},
	})
	if err != nil {
		t.Fatalf("evaluate missing-dimension proposal: %v", err)
	}
	if ok || len(conflicts) == 0 || conflicts[0].Kind != "experiment_contamination" {
		t.Fatalf("expected missing locked dimension to be blocked as experiment_contamination, got ok=%v conflicts=%+v", ok, conflicts)
	}
}

func TestCoordinatorConcurrentCommitSerialization(t *testing.T) {
	runConcurrent := func(t *testing.T, st *store.Store) {
		t.Helper()
		coord := &actions.Coordinator{Store: st}
		poolID := "pool-concurrent"
		if err := coord.RegisterPool(actions.ResourcePool{ID: poolID, Capacity: 100}); err != nil {
			t.Fatalf("register pool: %v", err)
		}
		const goroutines = 6
		var succeeded atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < goroutines; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, err := coord.Commit(actions.InterventionProposal{
					ID:             "conc-" + string(rune('a'+idx)),
					DomainID:       "dom",
					Entities:       map[string][]string{"store": {"Store-X"}},
					ResourceClaims: map[string]float64{poolID: 60},
				})
				if err == nil {
					succeeded.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if got := succeeded.Load(); got != 1 {
			t.Fatalf("expected exactly 1 concurrent commit to fit in capacity 100 (claim 60 each), got %d", got)
		}
	}

	t.Run("sqlite", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "conc.db"))
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer st.Close()
		runConcurrent(t, st)
	})

	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		t.Run("postgres", func(t *testing.T) {
			st, err := store.Open(dsn)
			if err != nil {
				t.Fatalf("open postgres: %v", err)
			}
			defer st.Close()
			ts := st.For(store.WithTenant(context.Background(), "pg-coord-"+t.Name()))
			runConcurrent(t, ts)
		})
	}
}
