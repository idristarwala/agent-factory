package engine

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/actions"
	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/optimize"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/rollout"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/pkg/target"
)

type rolloutShop struct {
	f       *Factory
	d       model.Domain
	file    *target.LocalFile
	arbiter *arbiterFake
	start   time.Time
	// lift is what the change does to profit in each changed store and day.
	lift      func(day int) float64
	truncated bool
	// discounts puts past discounts in the history, which each raised profit by 20.
	discounts bool
}

// shakyTarget loses a reply or fails an undo on demand, and counts what it took.
type shakyTarget struct {
	*target.LocalFile
	lose, failUndo bool
	keys           map[string]bool
}

func (s *shakyTarget) Send(key string, content, reliedOn map[string]any) target.SendResult {
	// A repeat with the same key is recognized and changes nothing.
	if s.keys == nil {
		s.keys = map[string]bool{}
	}
	s.keys[key] = true
	got := s.LocalFile.Send(key, content, reliedOn)
	if s.lose {
		return target.SendResult{LostReply: true, Proof: "connection reset"}
	}
	return got
}

func (s *shakyTarget) Lookup(key string) *target.SendResult {
	if s.lose {
		return nil
	}
	return s.LocalFile.Lookup(key)
}

func (s *shakyTarget) Undo(key string, content, prior map[string]any) target.SendResult {
	if s.failUndo {
		return target.SendResult{Applied: target.Bool(false), Proof: "the system is down"}
	}
	return s.LocalFile.Undo(key, content, prior)
}

// rolloutHistory is how many days there are before the change.
const rolloutHistory = 20

func (s *rolloutShop) Lookup(string, []string, string) source.Lookup {
	rows, _ := s.rows()
	return source.Lookup{Name: "daily_sales", Status: model.EvidencePresent, Value: rows, Truncated: s.truncated}
}

// rows reads which stores have the change from the target itself, so a change that
// was never sent, or was undone, has no effect.
func (s *rolloutShop) rows() ([]map[string]any, int) {
	changed := map[string]bool{}
	if all, err := s.f.ListRollouts(s.d.ID); err == nil {
		for _, r := range all {
			for _, stage := range r.Stages {
				for _, u := range stage.Units {
					if stage.StartedAt != "" {
						at, _ := time.Parse(time.RFC3339Nano, stage.StartedAt)
						changed[fmt.Sprintf("%s/%d", u, int(at.Sub(s.start).Hours()/24))] = true
					}
				}
			}
		}
	}
	today := int(s.f.Clock.Now().Sub(s.start).Hours() / 24)
	var out []map[string]any
	for store := 0; store < 20; store++ {
		on := false
		name := fmt.Sprintf("S%02d", store)
		for day := 0; day <= today; day++ {
			v := 100 + 3*float64(store) + 2*math.Sin(float64(7*store*store*day+store+13*day))
			if on {
				v += s.lift(day)
			}
			on = on || changed[fmt.Sprintf("%s/%d", name, day)]
			row := map[string]any{"store": name, "day": s.start.AddDate(0, 0, day).Format("2006-01-02"), "profit": v}
			if s.discounts {
				row["discount"] = 0.0
				if day < rolloutHistory && math.Sin(float64(31*store*day+17*day*day+5*store)) > 0.3 {
					row["discount"], row["profit"] = 1.0, v+20
				}
			}
			out = append(out, row)
		}
	}
	return out, today
}

func (s *rolloutShop) days(n int) {
	s.f.Clock.(interface{ Advance(time.Duration) }).Advance(time.Duration(n) * 24 * time.Hour)
}

func newRolloutShop(t *testing.T, mode string, limits model.RolloutPolicy) *rolloutShop {
	t.Helper()
	f := swarmSealFactory(t)
	s := &rolloutShop{f: f, arbiter: &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "test", "confidence": 0.9}}, lift: func(int) float64 { return 20 }}
	s.start = f.Clock.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -rolloutHistory)
	f.ArbiterProvider = s.arbiter
	var err error
	s.d, _, err = f.Define(DefineInput{
		DomainID: "shop", Goal: "raise profit", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}, {ID: "guest-1", Name: "Guest"}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"prices"}, CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		Sources: []map[string]any{{"name": "daily_sales"}}, GovernanceMode: mode, Rollout: limits,
		TrustLadder: model.TrustLadderConfig{DestructivePolicy: model.DestructivePolicyArbitrate}, UnitCosts: map[string]float64{"arbiter": 0.01},
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.file, err = target.NewLocalFile(target.FileConfig{Name: "prices", Path: filepath.Join(t.TempDir(), "prices.json")}); err != nil {
		t.Fatal(err)
	}
	f.RegisterTarget("prices", s.file)
	f.RegisterSource(s.d.ID, s)
	if err := f.save("finding", "fnd-1", model.FindingSubmission{
		ID: "fnd-1", DomainID: s.d.ID, Statement: "the price is above what customers pay", Mechanism: "overpriced", Status: model.FindingValidated,
		Supporting: []model.FindingEvidence{{Kind: "metric", Ref: "ev-1", Note: "units fell after the price rose"}},
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *rolloutShop) proposal() RolloutInput {
	yes := true
	history, _ := s.rows()
	// Today is not over yet.
	var full []map[string]any
	for _, row := range history {
		if row["day"] != s.f.Clock.Now().UTC().Format("2006-01-02") {
			full = append(full, row)
		}
	}
	units := []string{}
	for i := 0; i < 20; i++ {
		units = append(units, fmt.Sprintf("S%02d", i))
	}
	return RolloutInput{
		DomainID: s.d.ID, FindingID: "fnd-1", Name: "lower the price", Target: "prices", Content: map[string]any{"price": 9.0}, UnitsField: "stores", Units: units, History: full, Source: "daily_sales",
		Measure:    rollout.Measure{Metric: rollout.Metric{Column: "profit", HigherIsBetter: &yes}, Unit: "store", Time: "day", Periods: 4, MinEffect: 5},
		Simulation: &rollout.Simulation{Price: &rollout.PriceChange{NewPrice: 9, PricePlan: optimize.PricePlan{CurrentPrice: 10, CurrentUnits: 20, Elasticity: -3.5, ElasticitySE: 0.2, UnitCost: 5, Periods: 4}}},
	}
}

func (s *rolloutShop) stores(t *testing.T) string {
	t.Helper()
	state, err := s.file.ReadState()
	if err != nil {
		t.Fatal(err)
	}
	if state["stores"] == nil {
		return ""
	}
	return strings.Trim(fmt.Sprint(state["stores"]), "[]")
}

// tick runs the background step and returns the rollout.
func (s *rolloutShop) tick(t *testing.T) Rollout {
	t.Helper()
	if err := s.f.AdvanceRollouts(context.Background()); err != nil {
		t.Fatal(err)
	}
	all, err := s.f.ListRollouts(s.d.ID)
	if err != nil || len(all) != 1 {
		t.Fatalf("rollouts %+v %v", all, err)
	}
	return all[0]
}

func TestARolloutGoesFromFindingToVerifiedOutcomeWithoutAPerson(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	r, err := s.f.ProposeRollout(context.Background(), "", s.proposal())
	if err != nil || r.Status != rollout.Proposed || r.FindingID != "fnd-1" {
		t.Fatalf("%+v %v", r, err)
	}
	if again, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil || again.ID != r.ID {
		t.Fatalf("the same proposal made two rollouts: %v", err)
	}
	if s.stores(t) != "" {
		t.Fatal("a proposal changed something")
	}
	r = s.tick(t)
	if r.Status != rollout.Canary || len(r.Groups.Canary) != 4 || s.stores(t) != strings.Join(r.Groups.Canary, " ") {
		t.Fatalf("canary: %s %s, stores %q", r.Status, r.Reason, s.stores(t))
	}
	if r = s.tick(t); r.Status != rollout.Canary || len(r.Stages) != 1 {
		t.Fatalf("a second tick moved on without data: %+v", r)
	}
	s.days(5)
	if r = s.tick(t); r.Status != rollout.Full || r.Stages[0].OutcomeID == "" {
		t.Fatalf("full: %s %s %+v", r.Status, r.Reason, r.Readings)
	}
	for _, control := range r.Groups.Control {
		if strings.Contains(s.stores(t), control) {
			t.Fatalf("the control %s was changed", control)
		}
	}
	if got := len(strings.Fields(s.stores(t))); got != 16 {
		t.Fatalf("%d stores have the change", got)
	}
	s.days(5)
	if r = s.tick(t); r.Status != rollout.Complete {
		t.Fatalf("complete: %s %s", r.Status, r.Reason)
	}
	outcomes, err := s.f.ListOutcomes(s.d.ID)
	if err != nil || len(outcomes) != 2 || outcomes[0].FindingID != "fnd-1" || outcomes[0].ActionID+outcomes[1].ActionID != r.Stages[0].ActionID+r.Stages[1].ActionID && outcomes[1].ActionID+outcomes[0].ActionID != r.Stages[0].ActionID+r.Stages[1].ActionID {
		t.Fatalf("outcomes %+v %v", outcomes, err)
	}
	scores, err := s.f.listKind("outcome_score")
	if err != nil || len(scores) != 2 || asString(scores[0]["method"]) != "counterfactual" || asString(scores[1]["method"]) != "counterfactual" {
		t.Fatalf("scores %+v %v", scores, err)
	}
	// The stores are free for the next change.
	if found, err := s.f.InterventionCoordinator().AcquireExperimentLock(actions.ExperimentLock{ID: "next", DomainID: s.d.ID, EntityDimension: "store", TreatmentIDs: r.Groups.Canary, ControlIDs: r.Groups.Control}); err != nil {
		t.Fatalf("still reserved: %+v %v", found, err)
	}
}

func TestARolloutThatHurtsIsUndone(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	s.lift = func(int) float64 { return -30 }
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	s.tick(t)
	s.days(3)
	r := s.tick(t)
	if r.Status != rollout.RolledBack || s.stores(t) != "" {
		t.Fatalf("%s %s, stores %q, %+v", r.Status, r.Reason, s.stores(t), r.Readings)
	}
	action, err := s.f.getAction(r.Stages[0].ActionID)
	if err != nil || action.State != model.ActionUndone {
		t.Fatalf("action %s %v", action.State, err)
	}
	outcomes, _ := s.f.ListOutcomes(s.d.ID)
	if len(outcomes) != 1 || *outcomes[0].PostMetric >= *outcomes[0].PreMetric {
		t.Fatalf("the loss was not learned from: %+v", outcomes)
	}
}

func TestAGainThatFadesAfterTheFullRolloutIsUndoneEverywhere(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	s.lift = func(day int) float64 {
		if day > rolloutHistory+5 {
			return -30
		}
		return 20
	}
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	s.tick(t)
	s.days(5)
	if r := s.tick(t); r.Status != rollout.Full {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
	s.days(5)
	r := s.tick(t)
	if r.Status != rollout.RolledBack || s.stores(t) != "" {
		t.Fatalf("%s %s, stores %q, %+v", r.Status, r.Reason, s.stores(t), r.Readings)
	}
}

func TestAnUnclearCanaryIsUndone(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	s.lift = func(int) float64 { return 0 }
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	s.tick(t)
	s.days(5)
	if r := s.tick(t); r.Status != rollout.RolledBack || s.stores(t) != "" {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
	if outcomes, _ := s.f.ListOutcomes(s.d.ID); len(outcomes) != 0 {
		t.Fatalf("an unclear result was learned from: %+v", outcomes)
	}
}

func TestACanaryNeedsAnArbiterThatApproves(t *testing.T) {
	for name, arbiter := range map[string]*arbiterFake{
		"rejects":     {verdict: map[string]any{"verdict": "reject", "reason": "test", "confidence": 0.9}},
		"unavailable": {err: fmt.Errorf("gateway down")},
		"times out":   {err: &providers.ProviderError{Kind: providers.ErrTimeout, Message: "deadline"}},
		"nonsense":    {verdict: map[string]any{"verdict": "maybe", "reason": "test", "confidence": 0.9}},
	} {
		// A policy that allows everything is no way around the arbiter.
		for _, policy := range []string{model.DestructivePolicyArbitrate, model.DestructivePolicyAllow} {
			t.Run(name+"/"+policy, func(t *testing.T) {
				s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
				s.f.ArbiterProvider = arbiter
				s.d.TrustLadder.DestructivePolicy = policy
				if err := s.f.save("domain", s.d.ID, s.d); err != nil {
					t.Fatal(err)
				}
				if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
					t.Fatal(err)
				}
				if r := s.tick(t); r.Status != rollout.Refused || s.stores(t) != "" {
					t.Fatalf("%s %s, stores %q, %+v", r.Status, r.Reason, s.stores(t), r.Readings)
				}
				if r := s.tick(t); r.Status != rollout.Refused {
					t.Fatalf("a refusal was tried again: %s", r.Status)
				}
			})
		}
	}
}

func TestRolloutLimits(t *testing.T) {
	ctx := context.Background()
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{CanaryUnits: 2, CanaryCostUSD: 10, CostUSD: 100})
	in := s.proposal()
	r, err := s.f.ProposeRollout(ctx, "", in)
	if err != nil || len(r.Groups.Canary) != 2 {
		t.Fatalf("canary %v %v", r.Groups.Canary, err)
	}
	in.UnitCostUSD = 6
	in.Simulation.Price.CurrentUnits = 400
	if r, err = s.f.ProposeRollout(ctx, "", in); err != nil || r.Status != rollout.Rejected || !strings.Contains(r.Reason, "canary costs") {
		t.Fatalf("%s %s %v", r.Status, r.Reason, err)
	}
	in.UnitCostUSD = 5
	if r, err = s.f.ProposeRollout(ctx, "", in); err != nil || r.Status != rollout.Proposed {
		t.Fatalf("%s %s %v", r.Status, r.Reason, err)
	}
	if _, err = s.f.StartRollout(ctx, "rol_none", ""); err == nil {
		t.Fatal("an unknown rollout started")
	}
}

func TestAChangeThatSellsMoreAndLosesProfitIsRejected(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	in := s.proposal()
	in.Simulation.Price.NewPrice = 5.5
	r, err := s.f.ProposeRollout(context.Background(), "", in)
	if err != nil || r.Status != rollout.Rejected || *r.Value.Units <= 0 || *r.Value.ProfitUSD >= 0 || !strings.Contains(r.Reason, "more units") {
		t.Fatalf("%s %s %+v %v", r.Status, r.Reason, r.Value, err)
	}
	if r = s.tick(t); r.Status != rollout.Rejected || s.stores(t) != "" {
		t.Fatalf("a rejected change was sent: %s", r.Status)
	}
	// Not even a person starts it.
	if _, err := s.f.StartRollout(context.Background(), r.ID, "owner-1"); err == nil {
		t.Fatal("a rejected change was started")
	}
}

func TestProposalsThatCannotStandAreRefused(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	for name, c := range map[string]struct {
		change func(*RolloutInput)
		says   string
	}{
		"unverified finding": {func(in *RolloutInput) { in.FindingID = "fnd-2" }, "not verified"},
		"unknown finding":    {func(in *RolloutInput) { in.FindingID = "nope" }, "unknown finding"},
		"other target":       {func(in *RolloutInput) { in.Target = "payroll" }, "not an allowed action"},
		"no reason":          {func(in *RolloutInput) { in.Simulation = nil }, "as the reason"},
		"unknown cost":       {func(in *RolloutInput) { in.Simulation.Price.UnitCost = 0 }, "unit cost is unknown"},
		"certain elasticity": {func(in *RolloutInput) { in.Simulation.Price.ElasticitySE = 0 }, "never certain"},
		"too few stores":     {func(in *RolloutInput) { in.Units = in.Units[:6] }, "at least 2 units"},
		"sealed periods":     {func(in *RolloutInput) { in.ReservedFrom = asString(in.History[3]["day"]) }, "reserved"},
		"unknown source":     {func(in *RolloutInput) { in.Source = "elsewhere" }, "unknown source"},
		"unknown experiment": {func(in *RolloutInput) { in.Simulation, in.ExperimentID = nil, "exr_x" }, "did not verify"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := s.f.save("finding", "fnd-2", model.FindingSubmission{ID: "fnd-2", DomainID: s.d.ID, Statement: "x", Status: model.FindingSubmitted}); err != nil {
				t.Fatal(err)
			}
			in := s.proposal()
			c.change(&in)
			if _, err := s.f.ProposeRollout(context.Background(), "", in); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func TestGovernanceModesDecideWhoSignsOffARollout(t *testing.T) {
	ctx := context.Background()
	t.Run("human_governed waits for a person each time", func(t *testing.T) {
		s := newRolloutShop(t, model.GovernanceHumanGoverned, model.RolloutPolicy{})
		if _, err := s.f.ProposeRollout(ctx, "", s.proposal()); err != nil {
			t.Fatal(err)
		}
		r := s.tick(t)
		if r.Status != rollout.Waiting || s.stores(t) != "" {
			t.Fatalf("%s %s", r.Status, r.Reason)
		}
		if _, err := s.f.StartRollout(ctx, r.ID, "guest-1"); err == nil {
			t.Fatal("a person without authority started it")
		}
		if r, err := s.f.StartRollout(ctx, r.ID, "owner-1"); err != nil || r.Status != rollout.Canary {
			t.Fatalf("%s %s %v", r.Status, r.Reason, err)
		}
		s.days(5)
		if r = s.tick(t); r.Status != rollout.Waiting || len(strings.Fields(s.stores(t))) != 4 {
			t.Fatalf("the full rollout did not wait: %s", r.Status)
		}
		if r, err := s.f.StartRollout(ctx, r.ID, "owner-1"); err != nil || r.Status != rollout.Full {
			t.Fatalf("%s %s %v", r.Status, r.Reason, err)
		}
		if r, err := s.f.StopRollout(ctx, r.ID, "owner-1", "changed my mind"); err != nil || r.Status != rollout.Stopped || s.stores(t) != "" {
			t.Fatalf("%s %s %v", r.Status, r.Reason, err)
		}
		if s.arbiter.calls != 0 {
			t.Fatal("the arbiter was asked about a person's decision")
		}
	})
	t.Run("hybrid asks a person from the threshold", func(t *testing.T) {
		s := newRolloutShop(t, model.GovernanceHybrid, model.RolloutPolicy{MaterialityUSD: 1})
		if _, err := s.f.ProposeRollout(ctx, "", s.proposal()); err != nil {
			t.Fatal(err)
		}
		if r := s.tick(t); r.Status != rollout.Waiting || !strings.Contains(r.Reason, "at stake") {
			t.Fatalf("%s %s", r.Status, r.Reason)
		}
	})
	t.Run("hybrid leaves a small change to the arbiter", func(t *testing.T) {
		s := newRolloutShop(t, model.GovernanceHybrid, model.RolloutPolicy{MaterialityUSD: 1e6})
		if _, err := s.f.ProposeRollout(ctx, "", s.proposal()); err != nil {
			t.Fatal(err)
		}
		if r := s.tick(t); r.Status != rollout.Canary || s.arbiter.calls == 0 {
			t.Fatalf("%s %s", r.Status, r.Reason)
		}
	})
}

func TestALostReplyIsSettledBeforeTheRolloutGoesOn(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	shaky := &shakyTarget{LocalFile: s.file, lose: true}
	s.f.RegisterTarget("prices", shaky)
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	r := s.tick(t)
	if r.Status != rollout.Unknown {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
	if _, err := s.f.StopRollout(context.Background(), r.ID, "owner-1", ""); err == nil {
		t.Fatal("a change that may have arrived was called stopped")
	}
	shaky.lose = false
	if r = s.tick(t); r.Status != rollout.Canary || len(shaky.keys) != 1 {
		t.Fatalf("%s %s after %d changes", r.Status, r.Reason, len(shaky.keys))
	}
}

func TestAFailedUndoIsTriedAgain(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	shaky := &shakyTarget{LocalFile: s.file, failUndo: true}
	s.f.RegisterTarget("prices", shaky)
	s.lift = func(int) float64 { return -30 }
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	s.tick(t)
	s.days(5)
	if r := s.tick(t); r.Status != rollout.UndoFailed || s.stores(t) == "" {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
	shaky.failUndo = false
	if r := s.tick(t); r.Status != rollout.RolledBack || s.stores(t) != "" || strings.Contains(r.Reason, "failed") {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
}

func TestARolloutThatStoppedHalfwaySendsOnce(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	shaky := &shakyTarget{LocalFile: s.file}
	s.f.RegisterTarget("prices", shaky)
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	s.f.SaveHook = func(kind, _ string) error {
		if kind == kindRollout && len(shaky.keys) > 0 {
			return fmt.Errorf("the node stopped")
		}
		return nil
	}
	if err := s.f.AdvanceRollouts(context.Background()); err == nil {
		t.Fatal("the save did not fail")
	}
	s.f.SaveHook = nil
	if r := s.tick(t); r.Status != rollout.Canary || len(shaky.keys) != 1 {
		t.Fatalf("%s %s after %d changes", r.Status, r.Reason, len(shaky.keys))
	}
}

func TestAnIncompleteSourceDecidesNothing(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	s.tick(t)
	s.days(5)
	s.truncated = true
	if err := s.f.AdvanceRollouts(context.Background()); err == nil || !strings.Contains(err.Error(), "all its rows") {
		t.Fatalf("error %v", err)
	}
	if all, _ := s.f.ListRollouts(s.d.ID); all[0].Status != rollout.Canary {
		t.Fatal(all[0].Status)
	}
}

func TestAWithdrawnFindingStopsTheFullRollout(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	s.tick(t)
	if err := s.f.save("finding", "fnd-1", model.FindingSubmission{ID: "fnd-1", DomainID: s.d.ID, Statement: "x", Status: model.FindingWithdrawn}); err != nil {
		t.Fatal(err)
	}
	s.days(5)
	if r := s.tick(t); r.Status != rollout.Refused || len(strings.Fields(s.stores(t))) != 4 {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
}

// A discovery swarm stores what it confirmed as a pattern and not as a finding.
// Somebody can undo the change of a stage directly. What is measured after that is
// not the change, so it teaches nothing and goes no further.
func TestAChangeUndoneOutsideTheRolloutIsNotMeasured(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	r := s.tick(t)
	if _, err := s.f.UndoDelivery(r.Stages[0].ActionID, "owner-1", "changed our mind"); err != nil {
		t.Fatal(err)
	}
	s.days(5)
	if r = s.tick(t); r.Status != rollout.Stopped || len(r.Stages) != 1 || s.stores(t) != "" {
		t.Fatalf("%s %s, stores %q", r.Status, r.Reason, s.stores(t))
	}
	if outcomes, _ := s.f.ListOutcomes(s.d.ID); len(outcomes) != 0 {
		t.Fatalf("a change that was not there taught something: %+v", outcomes)
	}
}

// Rows that somebody sends do not count as rows of the source.
func TestRowsSentByHandAreNotCalledSourceRows(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	r := s.tick(t)
	s.days(5)
	rows, _ := s.rows()
	if _, err := s.f.ObserveRollout(context.Background(), r.ID, rows); err != nil {
		t.Fatal(err)
	}
	outcomes, err := s.f.ListOutcomes(s.d.ID)
	if err != nil || len(outcomes) != 1 || outcomes[0].Source == "daily_sales" || outcomes[0].Source == "" {
		t.Fatalf("outcomes %+v %v", outcomes, err)
	}
}

func TestAPatternTheSwarmConfirmedCanBeActedOn(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	for id, verdict := range map[string]string{"pat-1": "supports", "pat-2": "insufficient", "pat-3": "supports"} {
		if err := s.f.save("pattern", id, PatternValidation{ID: id, DomainID: s.d.ID, Statement: "overpriced " + id, Mechanism: "overpriced", Verdict: verdict, AdjustedP: 0.01}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.f.ReviewPattern("pat-3", "owner-1", "withdraw", "a data error", ""); err != nil {
		t.Fatal(err)
	}
	c := domainCatalog{f: s.f, domain: s.d, investigationID: "inv-1"}
	listed, err := c.ProposeChange(context.Background(), map[string]any{}, nil)
	if text := fmt.Sprint(listed); err != nil || !strings.Contains(text, "pat-1") || strings.Contains(text, "pat-2") || strings.Contains(text, "pat-3") {
		t.Fatalf("%v %v", listed, err)
	}
	in := s.proposal()
	for _, id := range []string{"pat-2", "pat-3", "pat-9"} {
		in.FindingID = id
		if r, err := s.f.ProposeRollout(context.Background(), "", in); err == nil {
			t.Fatalf("%s is not verified: %+v", id, r)
		}
	}
	in.FindingID = "pat-1"
	r, err := s.f.ProposeRollout(context.Background(), "", in)
	if err != nil || r.Status != rollout.Proposed {
		t.Fatalf("%+v %v", r, err)
	}
	if again, err := s.f.ProposeRollout(context.Background(), "", in); err != nil || again.ID != r.ID {
		t.Fatalf("the same proposal made two rollouts: %v", err)
	}
	if r = s.tick(t); r.Status != rollout.Canary {
		t.Fatalf("canary: %s %s", r.Status, r.Reason)
	}
	// Withdrawing the pattern stops the change, also now that a finding stands for it.
	if _, err := s.f.ReviewPattern("pat-1", "owner-1", "withdraw", "a data error", ""); err != nil {
		t.Fatal(err)
	}
	s.days(5)
	if r = s.tick(t); r.Status != rollout.Refused || len(strings.Fields(s.stores(t))) != 4 {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
}

func TestAnAgentProposesAChange(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	c := domainCatalog{f: s.f, domain: s.d, investigationID: "inv-1"}
	got, err := c.ProposeChange(context.Background(), map[string]any{}, nil)
	if err != nil || !strings.Contains(fmt.Sprint(got), "fnd-1") || !strings.Contains(fmt.Sprint(got), "prices") {
		t.Fatalf("%v %v", got, err)
	}
	in := s.proposal()
	proposal := map[string]any{
		"finding_id": "fnd-1", "target": "prices", "content": map[string]any{"price": 9}, "units_field": "stores", "units": in.Units, "domain_id": "elsewhere",
		"measure":    map[string]any{"column": "profit", "higher_is_better": true, "unit": "store", "time": "day", "periods": 4, "min_effect_percent": 5},
		"simulation": map[string]any{"price": map[string]any{"new_price": 9, "current_price": 10, "current_units": 20, "elasticity": -3.5, "elasticity_se": 0.2, "unit_cost": 5, "periods": 4}},
	}
	if got, err = c.ProposeChange(context.Background(), proposal, in.History); err != nil || asMap(got)["status"] != rollout.Proposed {
		t.Fatalf("%v %v", got, err)
	}
	all, _ := s.f.ListRollouts("")
	if len(all) != 1 || all[0].DomainID != s.d.ID || all[0].ActorID != "agent:inv-1" || s.stores(t) != "" {
		t.Fatalf("%+v", all)
	}
}

func TestEvidenceForARolloutIsWorkedOutAgain(t *testing.T) {
	ctx := context.Background()
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	yes, worth := true, 1.0
	rows := experimentRows(10)
	test, err := s.f.RecordExperimentReadout(ctx, "", ExperimentReadoutInput{DomainID: s.d.ID, Rows: rows, HigherIsBetter: &yes,
		Spec: causal.ReadoutSpec{Kind: causal.MatchedPairs, Outcome: "sales", Unit: "store", Time: "day", Group: "group", Start: "2020-01-05", End: "2020-01-08"}})
	if err != nil {
		t.Fatal(err)
	}
	in := s.proposal()
	in.Simulation, in.ExperimentID, in.MetricWorthUSD = nil, test.ID, &worth
	if _, err := s.f.ProposeRollout(ctx, "", in); err == nil {
		t.Fatal("a gain in another metric counted")
	}
	in.Measure.Column = "sales"
	for _, row := range in.History {
		row["sales"] = row["profit"]
	}
	r, err := s.f.ProposeRollout(ctx, "", in)
	if err != nil || r.Status != rollout.Proposed || r.Value.ProfitUSD == nil || math.Abs(*r.Value.ProfitUSD-10*20*4) > 120 {
		t.Fatalf("%s %s %+v %v", r.Status, r.Reason, r.Value, err)
	}
	// The history holds no effect of the discount, whatever the proposal says.
	in.ExperimentID, in.Dose = "", 1
	for i, row := range in.History {
		row["discount"] = float64(i * i % 7)
	}
	in.Treatment = &causal.TreatmentSpec{Outcome: "sales", Treatment: "discount", Hold: []string{"store"}, Unit: "store", Time: "day"}
	if _, err := s.f.ProposeRollout(ctx, "", in); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Fatalf("error %v", err)
	}
}

func TestPracticeModeSendsNothing(t *testing.T) {
	s := newRolloutShop(t, model.GovernanceAutonomous, model.RolloutPolicy{})
	if _, err := s.f.SetExecutionMode(s.d.ID, "owner-1", "practice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.f.ProposeRollout(context.Background(), "", s.proposal()); err != nil {
		t.Fatal(err)
	}
	if r := s.tick(t); r.Status != rollout.Practice || s.stores(t) != "" {
		t.Fatalf("%s %s", r.Status, r.Reason)
	}
}

// ActOnAPattern takes a pattern the discovery swarm confirmed in a domain that
// exists through causal evidence, a canary and the full change, without a person.
func ActOnAPattern(t *testing.T, f *Factory, domainID string) Rollout {
	t.Helper()
	d, err := f.getDomain(domainID)
	if err != nil {
		t.Fatal(err)
	}
	f.Clock = clock.NewFrozen()
	s := &rolloutShop{f: f, arbiter: &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "test", "confidence": 0.9}}, lift: func(int) float64 { return 20 }, discounts: true}
	s.start = f.Clock.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -rolloutHistory)
	f.ArbiterProvider = s.arbiter
	d.AllowedActions, d.Sources = append(d.AllowedActions, "prices"), append(d.Sources, map[string]any{"name": "daily_sales"})
	d.TrustLadder.DestructivePolicy = model.DestructivePolicyArbitrate
	s.d = d
	if err := f.save("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if s.d, err = f.SetExecutionMode(d.ID, "owner-1", "live"); err != nil {
		t.Fatal(err)
	}
	if s.file, err = target.NewLocalFile(target.FileConfig{Name: "prices", Path: filepath.Join(t.TempDir(), "prices.json")}); err != nil {
		t.Fatal(err)
	}
	f.RegisterTarget("prices", s.file)
	f.RegisterSource(d.ID, s)
	if err := f.save("pattern", "pat-1", PatternValidation{ID: "pat-1", DomainID: d.ID, Statement: "profit is low where nothing is discounted", Mechanism: "overpriced", Verdict: "supports", AdjustedP: 0.01}); err != nil {
		t.Fatal(err)
	}
	in, worth := s.proposal(), 1.0
	in.FindingID, in.Simulation, in.Dose, in.MetricWorthUSD = "pat-1", nil, 1, &worth
	in.Treatment = &causal.TreatmentSpec{Outcome: "profit", Treatment: "discount", Hold: []string{"store"}, Unit: "store", Time: "day"}
	r, err := f.ProposeRollout(context.Background(), "", in)
	if err != nil || r.Status != rollout.Proposed || r.Evidence["treatment_effect"] == nil {
		t.Fatalf("propose: %s %s %v", r.Status, r.Reason, err)
	}
	for _, want := range []string{rollout.Canary, rollout.Full, rollout.Complete} {
		if r = s.tick(t); r.Status != want {
			t.Fatalf("%s instead of %s: %s %+v", r.Status, want, r.Reason, r.Readings)
		}
		s.days(5)
	}
	return r
}
