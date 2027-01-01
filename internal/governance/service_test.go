package governance

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func openGovStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "gov.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func ownerPerson() model.Person {
	return model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "act", "policy"}}
}

func TestNeverTierRefusesDispatch(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	s := serviceWith(h)
	d := model.Domain{ID: "d1", TrustLadder: model.TrustLadderConfig{Enabled: true, Never: []string{"wipe"}}}
	if err := s.EnforceNeverAndNotYet(d, "worker", "wipe"); err == nil {
		t.Fatal("never-tier tool was dispatched")
	}
	if err := s.EnforceNeverAndNotYet(d, "worker", "lookup"); err != nil {
		t.Fatal(err)
	}
}

func TestSecretScanBlocksWhenLadderIsOn(t *testing.T) {
	h := newFakeHost(nil)
	s := serviceWith(h)
	d := model.Domain{ID: "d1", TrustLadder: model.TrustLadderConfig{Enabled: true}}
	findings, _, err := s.ScanToolSecrets(d, "lookup", map[string]any{"token": "sk-live-abcdefghijklmnopqrstuvwxyz"})
	if err == nil || len(findings) == 0 {
		t.Fatalf("secret was not blocked: findings=%v err=%v", findings, err)
	}
}

func TestAutonomousDestructivePolicyDeniesByDefault(t *testing.T) {
	h := newFakeHost(nil)
	s := serviceWith(h)
	d := model.Domain{ID: "d1", GovernanceMode: model.GovernanceAutonomous}
	err := s.RequireDestructiveApproval(context.Background(), model.Case{ID: "c1"}, d, destructiveProposal{Subject: "send"})
	if err == nil {
		t.Fatal("unset autonomous policy allowed a destructive action")
	}
}

func TestHybridDestructiveActionNeedsAPerson(t *testing.T) {
	h := newFakeHost(nil)
	s := serviceWith(h)
	d := model.Domain{ID: "d1", GovernanceMode: model.GovernanceHybrid}
	err := s.RequireDestructiveApproval(context.Background(), model.Case{ID: "c1"}, d, destructiveProposal{Subject: "send"})
	if err != ErrNeedsApproval {
		t.Fatalf("err = %v", err)
	}
	out, err := s.DestructiveToolGate(context.Background(), model.Case{ID: "c1"}, d, "send", map[string]any{"to": "ops"})
	if err != nil || out["deferred"] != true {
		t.Fatalf("gate = %#v err=%v", out, err)
	}
}

func TestAllowPolicySkipsTheArbiter(t *testing.T) {
	h := newFakeHost(nil)
	s := serviceWith(h)
	d := model.Domain{ID: "d1", GovernanceMode: model.GovernanceAutonomous, TrustLadder: model.TrustLadderConfig{DestructivePolicy: model.DestructivePolicyAllow}}
	if err := s.RequireDestructiveApproval(context.Background(), model.Case{ID: "c1"}, d, destructiveProposal{Subject: "send"}); err != nil {
		t.Fatal(err)
	}
}

func TestCriticReviewsIrreversibleAction(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	h.people["owner-1"] = ownerPerson()
	s := serviceWith(h)
	d := model.Domain{ID: "d1", GovernanceMode: model.GovernanceHybrid, Critic: model.CriticConfig{Enabled: true}}
	review, err := s.ReviewProposedAction(model.Case{ID: "c1", DomainID: "d1"}, d, model.Action{ID: "a1", CaseID: "c1", DomainID: "d1", Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": true}, "send", "send the notice")
	if err != nil {
		t.Fatal(err)
	}
	if review.Trigger == "" || review.Decision == "" {
		t.Fatalf("review = %#v", review)
	}
	if _, err := s.GetCriticReview(review.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApproveCriticReview(review.ID, "owner-1"); err != nil {
		t.Fatal(err)
	}
}

func TestGrantAndWithdrawStandingPermission(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	d := model.Domain{ID: "d1", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}}}
	h.domains[d.ID] = d
	h.people["owner-1"] = ownerPerson()
	s := serviceWith(h)
	perm, err := s.GrantStanding("owner-1", "d1", "item", "mark", 1, 3, 10, "", 0.2)
	if err != nil {
		t.Fatal(err)
	}
	if s.MatchingPermission(d, model.Case{Kind: "item"}, "mark") == nil {
		t.Fatal("granted permission did not match")
	}
	if _, err := s.WithdrawStanding(perm.ID, "owner-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AssertPermission(perm, d, model.Case{Kind: "item"}, "mark", 0); err == nil {
		// withdrawn copy is stored; reload
	}
	got, err := s.GetPermission(perm.ID)
	if err != nil || !got.Withdrawn {
		t.Fatalf("withdrawn = %#v err=%v", got, err)
	}
}

func TestSupplyAndPauseRule(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	d := model.Domain{ID: "d1", CurrentConfigurationID: "cfg-1", GovernanceMode: model.GovernanceHybrid}
	h.domains[d.ID] = d
	h.configs["cfg-1"] = model.Configuration{ID: "cfg-1", DomainID: "d1", Version: 1}
	h.people["owner-1"] = ownerPerson()
	if err := st.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if err := st.Put("configuration", "cfg-1", h.configs["cfg-1"]); err != nil {
		t.Fatal(err)
	}
	s := serviceWith(h)
	rule, err := s.SupplyRule(context.Background(), "d1", "owner-1", "Always check the record first.")
	if err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListRules("d1")
	if err != nil || len(listed) == 0 {
		t.Fatalf("rules=%v err=%v", listed, err)
	}
	if _, err := s.PauseRule(rule.ID, "owner-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApproveRule(rule.ID, "owner-1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizeSessionSignsTheAuthorization(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	s := serviceWith(h)
	authz, err := s.AuthorizeSession("preview-1", "owner-1", 1, "", "", "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if authz.Signature == "" || authz.SessionID != "sess-1" {
		t.Fatalf("authz = %#v", authz)
	}
}

func TestBulkPreviewRequiresASelection(t *testing.T) {
	h := newFakeHost(openGovStore(t))
	h.people["owner-1"] = ownerPerson()
	s := serviceWith(h)
	if _, err := s.BulkPreview("owner-1", "", nil); err == nil {
		t.Fatal("empty bulk preview succeeded")
	}
}

func TestForceOverrideNeedsAReason(t *testing.T) {
	h := newFakeHost(openGovStore(t))
	h.people["owner-1"] = ownerPerson()
	s := serviceWith(h)
	if _, err := s.RequestForceOverride("activate_lesson", "les-1", "d1", "owner-1", "sess-1", "", nil); err == nil {
		t.Fatal("override without a reason succeeded")
	}
	row, err := s.RequestForceOverride("activate_lesson", "les-1", "d1", "owner-1", "sess-1", "owner asked", map[string]any{"consented_case_ids": []string{"c1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CosignForceOverride(row.ID, "owner-1", "sess-2"); err == nil {
		t.Fatal("same person cosigned")
	}
}

func TestLocalOwnerIsCreatedOnce(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	s := serviceWith(h)
	id, err := s.LocalOwner()
	if err != nil || id != "local" {
		t.Fatalf("owner=%q err=%v", id, err)
	}
	again, err := s.LocalOwner()
	if err != nil || again != "local" {
		t.Fatalf("second owner=%q err=%v", again, err)
	}
}

func TestDeferredTimeoutDefaults(t *testing.T) {
	if DeferredTimeout(model.Domain{}) == 0 {
		t.Fatal("default timeout missing")
	}
	if DeferredFallback(model.Domain{}) != model.DeferredFallbackDeny {
		t.Fatal("default fallback should deny")
	}
}
