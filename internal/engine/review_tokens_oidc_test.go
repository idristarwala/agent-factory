package engine_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/target"
)

func TestReviewClaimQueueSLAAndCalibration(t *testing.T) {
	clk := clock.NewFrozen()
	f, err := engine.Open(filepath.Join(t.TempDir(), "wave13.db"), offline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := f.RegisterPerson(owner()); err != nil {
		t.Fatal(err)
	}
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.RegisterPerson(model.Person{ID: "expert-1", Name: "Expert", Authorities: []string{"expert"}}); err != nil {
		t.Fatal(err)
	}
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Decide whether a synthetic parcel record is complete",
		Authorities: map[string][]string{
			"clerk": {"decide"}, "expert": {"decide", "act"}, "owner": {"decide", "act", "policy"},
		},
		People:         []model.Person{owner(), {ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}, {ID: "expert-1", Name: "Expert", Authorities: []string{"expert"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "high", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 1,
		RandomReviewRate: engine.Float64Ptr(-1),
		ReviewOps:        model.ReviewOpsConfig{ClaimLeaseSeconds: 60, CalibrationRate: 1, SLAHours: map[string]float64{"high": 0.01}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c := waitingParcel(t, f, d.ID, "parcel-1")

	queue, err := f.ReviewQueue("clerk-1", d.ID, "")
	if err != nil || len(queue) != 1 {
		t.Fatalf("queue=%#v err=%v", queue, err)
	}
	claim, err := f.ClaimCase(c.ID, "clerk-1", "ses-a")
	if err != nil {
		t.Fatal(err)
	}
	if claim.ClaimedBy != "clerk-1" {
		t.Fatalf("claim=%#v", claim)
	}
	if _, err := f.ClaimCase(c.ID, "expert-1", "ses-b"); err == nil {
		t.Fatal("second reviewer should not steal a live claim")
	}
	if _, err := f.RenewClaim(c.ID, "clerk-1", "ses-a"); err != nil {
		t.Fatal(err)
	}

	first, err := f.Decide(c.ProposalID, "clerk-1", "accept", "looks complete", "")
	if err != nil {
		t.Fatal(err)
	}
	if !first.Calibration {
		t.Fatalf("first calibration vote settled: %#v", first)
	}
	if err := f.ReleaseClaim(c.ID, "clerk-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ClaimCase(c.ID, "expert-1", "ses-b"); err != nil {
		t.Fatal(err)
	}
	second, err := f.Decide(c.ProposalID, "expert-1", "accept", "agree", "")
	if err != nil {
		t.Fatal(err)
	}
	if second.Calibration || second.Verdict != "accept" {
		t.Fatalf("agreed calibration should settle: %#v", second)
	}
	report, err := f.CalibrationReport(d.ID)
	if err != nil || report.Pairs != 1 || report.RawAgreement != 1 {
		t.Fatalf("report=%#v err=%v", report, err)
	}

	c2 := waitingParcel(t, f, d.ID, "parcel-2")
	clk.Advance(2 * time.Minute)
	if err := f.TickReviewOps(); err != nil {
		t.Fatal(err)
	}
	updated, err := f.Store.Get("case", c2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated["required_authority"] != "expert" && updated["required_authority"] != "owner" {
		t.Fatalf("expected SLA escalation, got %#v", updated["required_authority"])
	}
}

func TestNamedTokensStandingAndSessionQuorum(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	tok, err := f.IssueNamedToken("owner-1", "clerk-1", "review", []string{"decide"}, "")
	if err != nil || tok.Token == "" {
		t.Fatalf("token=%#v err=%v", tok, err)
	}
	person, named, err := f.AuthenticateBearer(tok.Token)
	if err != nil || person.ID != "clerk-1" || named.Name != "review" {
		t.Fatalf("auth person=%#v named=%#v err=%v", person, named, err)
	}
	if f.TokenAllows(named, "act") {
		t.Fatal("decide-only token allowed act")
	}
	if _, err := f.RevokeToken("owner-1", tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.AuthenticateBearer(tok.Token); err == nil {
		t.Fatal("revoked token still authenticated")
	}

	perm, err := f.GrantStanding(owner().ID, d.ID, "parcel", "act", 1, 10, 10, "2027-01-01T00:00:00Z", 0.2)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := f.ListStandingPermissions(d.ID)
	if err != nil || len(listed) == 0 {
		t.Fatalf("standing list=%#v err=%v", listed, err)
	}
	budget, err := f.StandingBudget(perm.ID)
	if err != nil || budget["error_limit"] != 0.2 {
		t.Fatalf("budget=%#v err=%v", budget, err)
	}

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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	d2, _, err := f.Define(engine.DefineInput{
		Goal: "high risk", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}, "expert": {"decide", "act"}},
		People:         []model.Person{owner(), {ID: "expert-1", Name: "Expert", Authorities: []string{"expert"}}},
		AllowedAnswers: []string{"complete"}, AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "high", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1), HighRiskRequiresTwoPeople: true, DomainID: "high-risk-quorum",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.RegisterPerson(model.Person{ID: "expert-1", Name: "Expert", Authorities: []string{"expert"}}); err != nil {
		t.Fatal(err)
	}
	attach(f, d2.ID)
	c2, err := f.Admit(d2.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c2.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop2, err := f.Propose(c2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop2.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop2.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	_, preview2, err := f.Preview(c2.ID, "fake", map[string]any{"mark": "complete"}, nil, model.OffsetOnly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	authz, err := f.AuthorizeSession(preview2.ID, owner().ID, 1, "", "", "ses-1")
	if err != nil {
		t.Fatal(err)
	}
	if authz.Status != "pending_second_approval" || authz.Signature == "" {
		t.Fatalf("authz=%#v", authz)
	}
	if _, err := f.CosignSession(authz.ID, owner().ID, "ses-2"); err == nil {
		t.Fatal("same actor must not cosign")
	}
	if _, err := f.CosignSession(authz.ID, "expert-1", "ses-1"); err == nil {
		t.Fatal("same session must not cosign")
	}
	signed, err := f.CosignSession(authz.ID, "expert-1", "ses-2")
	if err != nil {
		t.Fatal(err)
	}
	if signed.Status != "authorized" || signed.SecondSignature == "" {
		t.Fatalf("signed=%#v", signed)
	}
}

func waitingParcel(t *testing.T, f *engine.Factory, domainID, item string) model.Case {
	t.Helper()
	attachItem(f, domainID, item)
	c, err := f.Admit(domainID, item, nil, "")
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
	got, err := f.Store.Get("case", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got["condition"] != string(model.CaseWaitingForPerson) {
		t.Fatalf("condition=%v", got["condition"])
	}
	c.ProposalID = prop.ID
	c.Condition = model.CaseWaitingForPerson
	return c
}

func TestOIDCDisabledWithoutConfig(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "oidc.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if _, err := f.StartOIDCLogin(); err == nil {
		t.Fatal("OIDC should stay disabled without config")
	}
}
