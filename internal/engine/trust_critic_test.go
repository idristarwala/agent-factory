package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/source"
)

func openTrustFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "trust.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestLessonsStateIsSharedFromTheStart(t *testing.T) {
	f := openTrustFactory(t)
	shared := f.sharedLessonsState()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				_ = f.WithTenant(context.Background())
			} else {
				_ = f.lessons()
			}
		}()
	}
	wg.Wait()
	clone := f.WithTenant(context.Background())
	if clone.sharedLessonsState() != shared || f.sharedLessonsState() != shared {
		t.Fatal("lessons state was not shared from the start")
	}
}

func defineTrustDomain(t *testing.T, f *Factory, mode string, ladder model.TrustLadderConfig, critic model.CriticConfig) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal: "Exercise trust ladder and critic", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "act", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark", "send", "pay", "delete"},
		CaseDefinition: "item", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		RandomReviewRate: Float64Ptr(-1), GovernanceMode: mode, MaxAttempts: 2,
		TrustLadder: ladder, Critic: critic,
		Sources: []map[string]any{{"name": "status"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("item-1", source.Lookup{Name: "status", Status: model.EvidencePresent, Value: "open", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	return d
}

func trustTools() []registeredTool {
	return []registeredTool{
		{Name: "lookup", OriginalName: "lookup", ReadOnly: true, Client: nil},
		{Name: "wipe", OriginalName: "wipe", ReadOnly: true},
		{Name: "draft", OriginalName: "draft", ReadOnly: true},
		{Name: "send", OriginalName: "send", ReadOnly: true},
	}
}

func TestTrustTierEnforcement(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{
		Enabled: true, DefaultTier: model.ToolTierNotYet, NotYetDispatch: model.NotYetDispatchAllow,
		Tools: map[string]string{"lookup": model.ToolTierAllowed, "draft": model.ToolTierNotYet, "wipe": model.ToolTierNever},
		Never: []string{"wipe"},
	}, model.CriticConfig{})
	tools := trustTools()
	allowed := f.executeToolCall(context.Background(), model.Case{ID: "c-allow", DomainID: d.ID}, d, tools, providers.ToolCall{
		ID: "t1", Function: providers.ToolCallFunction{Name: "lookup", Arguments: `{}`},
	}, 1, nil, nil)
	if allowed.IsError && strings.Contains(fmt.Sprint(allowed.Result), "never") {
		t.Fatalf("allowed tool refused: %#v", allowed)
	}
	notYet := f.executeToolCall(context.Background(), model.Case{ID: "c-not", DomainID: d.ID}, d, tools, providers.ToolCall{
		ID: "t2", Function: providers.ToolCallFunction{Name: "draft", Arguments: `{}`},
	}, 1, nil, nil)
	if notYet.IsError && strings.Contains(fmt.Sprint(notYet.Result), "not-yet") {
		t.Fatalf("not-yet tool refused under allow dispatch: %#v", notYet)
	}
	never := f.executeToolCall(context.Background(), model.Case{ID: "c-never", DomainID: d.ID}, d, tools, providers.ToolCall{
		ID: "t3", Function: providers.ToolCallFunction{Name: "wipe", Arguments: `{}`},
	}, 1, nil, nil)
	if !never.IsError || !strings.Contains(fmt.Sprint(never.Result), "never") {
		t.Fatalf("never tool was dispatched: %#v", never)
	}
	dDeny := defineTrustDomain(t, f, model.GovernanceAutonomous, model.TrustLadderConfig{
		Enabled: true, Tools: map[string]string{"draft": model.ToolTierNotYet}, NotYetDispatch: model.NotYetDispatchDeny,
	}, model.CriticConfig{})
	denied := f.executeToolCall(context.Background(), model.Case{ID: "c-deny", DomainID: dDeny.ID}, dDeny, tools, providers.ToolCall{
		ID: "t4", Function: providers.ToolCallFunction{Name: "draft", Arguments: `{}`},
	}, 1, nil, nil)
	if !denied.IsError || !strings.Contains(fmt.Sprint(denied.Result), "not-yet") {
		t.Fatalf("not-yet deny policy failed: %#v", denied)
	}
}

func TestTrustPromotionAndDemotion(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, "", model.TrustLadderConfig{
		Enabled: true, PromoteAfterSuccesses: 3, Tools: map[string]string{"draft": model.ToolTierNotYet, "lookup": model.ToolTierAllowed},
	}, model.CriticConfig{})
	for i := 0; i < 2; i++ {
		rec, err := f.RecordToolOutcome(d.ID, "worker", "draft", "success")
		if err != nil {
			t.Fatal(err)
		}
		if rec.Tier != model.ToolTierNotYet {
			t.Fatalf("promoted too early: %#v", rec)
		}
	}
	rec, err := f.RecordToolOutcome(d.ID, "worker", "draft", "success")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Tier != model.ToolTierAllowed {
		t.Fatalf("expected promotion: %#v", rec)
	}
	changes, err := f.ListTierChanges(d.ID)
	if err != nil || len(changes) == 0 {
		t.Fatalf("tier changes=%#v %v", changes, err)
	}
	demoted, err := f.RecordToolOutcome(d.ID, "worker", "lookup", "violation")
	if err != nil {
		t.Fatal(err)
	}
	if demoted.Tier != model.ToolTierNotYet {
		t.Fatalf("expected demotion: %#v", demoted)
	}
}

func TestSecretScanRepresentativeAndFalsePositives(t *testing.T) {
	positives := []any{
		"sk-abcdefghijklmnopqrstuvwxyz",
		"Authorization: Bearer tok_live_123456",
		"ghp_abcdefghijklmnop",
		"AKIAIOSFODNN7EXAMPLE",
		"postgres://agent:s3cret@127.0.0.1:5432/db",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
		map[string]any{"api_key": "abcd1234secret"},
		"xoxb-1234567890-abcdef",
	}
	for _, sample := range positives {
		if !redact.ScanFound(sample) {
			t.Fatalf("expected secret in %#v", sample)
		}
	}
	negatives := []any{
		"token count is 12",
		"password policy requires length",
		"secret santa list",
		"please authorize the shipment",
		map[string]any{"prompt_tokens": 12, "note": "ordinary words"},
		"connection timed out",
	}
	for _, sample := range negatives {
		if redact.ScanFound(sample) {
			t.Fatalf("false positive %#v findings=%#v", sample, redact.Scan(sample))
		}
	}

	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, "", model.TrustLadderConfig{Enabled: true, SecretPolicy: model.SecretPolicyBlock, Tools: map[string]string{"lookup": model.ToolTierAllowed}}, model.CriticConfig{})
	trace := f.executeToolCall(context.Background(), model.Case{ID: "c-sec", DomainID: d.ID}, d, trustTools(), providers.ToolCall{
		ID: "t-sec", Function: providers.ToolCallFunction{Name: "lookup", Arguments: `{"api_key":"abcd1234secret"}`},
	}, 1, nil, nil)
	if !trace.IsError || !strings.Contains(fmt.Sprint(trace.Result), "secret") {
		t.Fatalf("secret input was not blocked: %#v", trace)
	}
	if strings.Contains(fmt.Sprint(trace.Arguments), "abcd1234secret") {
		t.Fatalf("secret leaked in arguments: %#v", trace.Arguments)
	}
}

func TestDestructiveApprovalByGovernanceMode(t *testing.T) {
	for _, mode := range []string{model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		f := openTrustFactory(t)
		d := defineTrustDomain(t, f, mode, model.TrustLadderConfig{Enabled: true, Tools: map[string]string{"send": model.ToolTierAllowed}}, model.CriticConfig{})
		trace := f.executeToolCall(context.Background(), model.Case{ID: "c-" + mode, DomainID: d.ID}, d, trustTools(), providers.ToolCall{
			ID: "t-send", Function: providers.ToolCallFunction{Name: "send", Arguments: `{}`},
		}, 1, nil, nil)
		payload, ok := parseDeferredResult(trace.Result)
		if !ok {
			t.Fatalf("%s destructive tool did not pause: %#v", mode, trace)
		}
		if payload["kind"] != model.DeferredKindHumanApproval {
			t.Fatalf("%s payload=%#v", mode, payload)
		}
	}

	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceAutonomous, model.TrustLadderConfig{
		Enabled: true, DestructivePolicy: model.DestructivePolicyAllow, Tools: map[string]string{"send": model.ToolTierAllowed},
	}, model.CriticConfig{})
	trace := f.executeToolCall(context.Background(), model.Case{ID: "c-auto", DomainID: d.ID}, d, trustTools(), providers.ToolCall{
		ID: "t-auto", Function: providers.ToolCallFunction{Name: "send", Arguments: `{}`},
	}, 1, nil, nil)
	if _, paused := parseDeferredResult(trace.Result); paused {
		t.Fatalf("autonomous destructive action deadlocked: %#v", trace)
	}
	if strings.Contains(fmt.Sprint(trace.Result), "arbiter rejected") || strings.Contains(fmt.Sprint(trace.Result), "denied by autonomous") {
		t.Fatalf("explicit allow should still permit autonomous send: %#v", trace)
	}

	// Unset policy used to default to allow and auto-approve. It now denies.
	fDefault := openTrustFactory(t)
	dDefault := defineTrustDomain(t, fDefault, model.GovernanceAutonomous, model.TrustLadderConfig{
		Enabled: true, Tools: map[string]string{"send": model.ToolTierAllowed},
	}, model.CriticConfig{})
	deniedDefault := fDefault.executeToolCall(context.Background(), model.Case{ID: "c-default", DomainID: dDefault.ID}, dDefault, trustTools(), providers.ToolCall{
		ID: "t-default", Function: providers.ToolCallFunction{Name: "send", Arguments: `{}`},
	}, 1, nil, nil)
	if _, paused := parseDeferredResult(deniedDefault.Result); paused {
		t.Fatalf("unset autonomous policy waited for a human: %#v", deniedDefault)
	}
	if !deniedDefault.IsError {
		t.Fatalf("unset destructive policy must deny: %#v", deniedDefault)
	}

	fDeny := openTrustFactory(t)
	dDeny := defineTrustDomain(t, fDeny, model.GovernanceAutonomous, model.TrustLadderConfig{
		Enabled: true, DestructivePolicy: model.DestructivePolicyDeny, Tools: map[string]string{"send": model.ToolTierAllowed},
	}, model.CriticConfig{})
	denied := fDeny.executeToolCall(context.Background(), model.Case{ID: "c-deny-auto", DomainID: dDeny.ID}, dDeny, trustTools(), providers.ToolCall{
		ID: "t-deny", Function: providers.ToolCallFunction{Name: "send", Arguments: `{}`},
	}, 1, nil, nil)
	if _, paused := parseDeferredResult(denied.Result); paused {
		t.Fatalf("autonomous deny waited for a human: %#v", denied)
	}
	if !denied.IsError {
		t.Fatalf("autonomous deny should refuse immediately: %#v", denied)
	}
}

func TestCriticTriggerClassification(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, "", model.TrustLadderConfig{}, model.CriticConfig{Enabled: true, CostThresholdUSD: 10})
	costly, irreversible, trigger := f.classifyActionRisk(d, model.Action{Reversibility: model.RestoredExactly}, map[string]any{"amount": 25.0}, "")
	if !costly || irreversible || trigger != "costly" {
		t.Fatalf("costly=%v irreversible=%v trigger=%s", costly, irreversible, trigger)
	}
	costly, irreversible, trigger = f.classifyActionRisk(d, model.Action{Reversibility: model.Irreversible, Target: "warehouse"}, map[string]any{"mark": "x"}, "")
	if !irreversible || trigger == "" {
		t.Fatalf("irreversible classification failed: %v %s", irreversible, trigger)
	}
	costly, irreversible, trigger = f.classifyActionRisk(d, model.Action{Reversibility: model.RestoredExactly, Target: "local"}, map[string]any{"mark": "complete", "amount": 2.0}, "")
	if costly || irreversible || trigger != "" {
		t.Fatalf("cheap reversible action triggered critic: %v %v %s", costly, irreversible, trigger)
	}
	_, irreversible, trigger = f.classifyActionRisk(d, model.Action{Target: "mail"}, map[string]any{"send": true}, "send")
	if !irreversible || trigger == "" {
		t.Fatal("send was not classified irreversible")
	}
}

func TestCriticContextIsolationAndLabels(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{Enabled: true})
	c, err := f.Admit(d.ID, "item-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Messages = []model.ChatMessage{{Role: "assistant", Content: "planner secret reasoning"}}
	if err := f.save("case", c.ID, c); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	c, _ = f.getCase(c.ID)
	facts, _ := f.caseFacts(c)
	if len(facts) == 0 {
		t.Fatal("expected evidence")
	}
	f.SetCriticFixture(&model.CriticFixture{Objections: []model.CriticObjection{
		{Claim: "open", Label: model.CriticLabelFact, Source: &model.CriticSource{Kind: "record", Ref: facts[0].ID}, Damage: 9},
		{Claim: "unsourced danger", Label: model.CriticLabelFact, Damage: 8},
		{Claim: "maybe expensive", Label: model.CriticLabelGuess, Damage: 3},
		{Claim: "missing source", Label: model.CriticLabelFact, Source: &model.CriticSource{Kind: "record", Ref: "no-such-record"}, Damage: 7},
	}})
	review, err := f.ReviewProposedAction(c, d, model.Action{ID: "act-1", CaseID: c.ID, DomainID: d.ID, Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": true}, "send", "send the notice")
	if err != nil {
		t.Fatal(err)
	}
	ctx := f.LastCriticInput()
	blob := fmt.Sprintf("%#v", ctx)
	if strings.Contains(blob, "planner secret reasoning") || strings.Contains(strings.ToLower(blob), "messages") {
		t.Fatalf("critic context leaked planner history: %#v", ctx)
	}
	if ctx.Plan == "" || len(ctx.EvidenceRefs) == 0 || ctx.ProposedAction == nil {
		t.Fatalf("fresh context incomplete: %#v", ctx)
	}
	labels := map[string]int{}
	for _, obj := range review.Objections {
		labels[obj.Label]++
		if obj.Claim == "unsourced danger" || obj.Claim == "missing source" {
			if obj.Label != model.CriticLabelGuess {
				t.Fatalf("unsourced fact was not downgraded: %#v", obj)
			}
		}
		if obj.Claim == "open" && (obj.Label != model.CriticLabelFact || obj.Source == nil) {
			t.Fatalf("sourced fact lost its label: %#v", obj)
		}
	}
	if labels[model.CriticLabelFact] == 0 || labels[model.CriticLabelGuess] == 0 {
		t.Fatalf("labels=%v objections=%#v", labels, review.Objections)
	}
}

func TestCriticVerificationTrueAndFalse(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceAutonomous, model.TrustLadderConfig{}, model.CriticConfig{Enabled: true})
	c, err := f.Admit(d.ID, "item-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	c, _ = f.getCase(c.ID)
	facts, _ := f.caseFacts(c)
	f.SetCriticFixture(&model.CriticFixture{Objections: []model.CriticObjection{
		{Claim: "open", Label: model.CriticLabelFact, Source: &model.CriticSource{Kind: "record", Ref: facts[0].ID}, Damage: 10},
	}})
	trueReview, err := f.ReviewProposedAction(c, d, model.Action{ID: "act-true", CaseID: c.ID, DomainID: d.ID, Reversibility: model.Irreversible}, map[string]any{"delete": true}, "delete", "delete item")
	if err != nil {
		t.Fatal(err)
	}
	if !trueReview.StandingObjection || trueReview.Decision != model.CriticDecisionBlock {
		t.Fatalf("true fact should stand: %#v", trueReview)
	}

	f.SetCriticFixture(&model.CriticFixture{Objections: []model.CriticObjection{
		{Claim: "closed", Label: model.CriticLabelFact, Source: &model.CriticSource{Kind: "record", Ref: facts[0].ID}, Damage: 10},
	}})
	falseReview, err := f.ReviewProposedAction(c, d, model.Action{ID: "act-false", CaseID: c.ID, DomainID: d.ID, Reversibility: model.Irreversible}, map[string]any{"delete": true}, "delete", "delete item")
	if err != nil {
		t.Fatal(err)
	}
	if falseReview.StandingObjection || falseReview.Decision != model.CriticDecisionAllow {
		t.Fatalf("false fact should not stand: %#v", falseReview)
	}
}

func TestDestructiveExecuteStandingPermissionAndCriticApproval(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{Enabled: true}, model.CriticConfig{Enabled: true})
	c, err := f.Admit(d.ID, "item-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	c, _ = f.getCase(c.ID)
	if err := f.destructiveExecuteGate(c, d, model.Action{ID: "act-stand", Target: "mail", StandingPermissionID: "perm-1", Reversibility: model.Irreversible}, map[string]any{"send": "notice"}); err == nil {
		t.Fatal("standing permission should not approve a destructive hybrid action")
	}
	f.SetCriticFixture(&model.CriticFixture{Objections: []model.CriticObjection{
		{Claim: "open", Label: model.CriticLabelFact, Source: &model.CriticSource{Kind: "record", Ref: "status"}, Damage: 5},
	}})
	if err := f.gateCriticForExecute(c, d, model.Action{ID: "act-crit", CaseID: c.ID, DomainID: d.ID, Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": "notice"}); err == nil {
		t.Fatal("hybrid critic standing objection should route for approval")
	}
	reviews, err := f.ListCriticReviews(c.ID)
	if err != nil || len(reviews) == 0 {
		t.Fatalf("reviews=%#v %v", reviews, err)
	}
	if _, err := f.ApproveCriticReview(reviews[len(reviews)-1].ID, "owner-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.gateCriticForExecute(c, d, model.Action{ID: "act-crit", CaseID: c.ID, DomainID: d.ID, Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": "notice"}); err != nil {
		t.Fatalf("approved critic review should allow execute gate: %v", err)
	}
}

func TestTrustPersistenceSQLite(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, "", model.TrustLadderConfig{Enabled: true, Tools: map[string]string{"draft": model.ToolTierNotYet}}, model.CriticConfig{})
	if _, err := f.RecordToolOutcome(d.ID, "worker", "draft", "success"); err != nil {
		t.Fatal(err)
	}
	rows, err := f.ListToolTrust(d.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%#v %v", rows, err)
	}
}
