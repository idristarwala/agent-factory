package engine

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openIssue539(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "issue539.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestClassifyLessonHonorsSettledConflict(t *testing.T) {
	f := openIssue539(t)
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "policy"}}
	d, _, err := f.Define(DefineInput{
		DomainID: "conflict-settle", Goal: "group", CaseDefinition: "item",
		AllowedAnswers: []string{"split", "keep"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{owner}, Skill: "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	active, _ := f.CaptureLesson(d.ID, "Always split mixed widths", "owner", "", map[string]any{"kind": "all"}, "")
	active.State = model.LessonActive
	_ = f.Store.Put("lesson", active.ID, active)
	candidate, _ := f.CaptureLesson(d.ID, "Never split mixed widths", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.ConfirmUnderstanding(candidate.ID, owner.ID, candidate.Statement, candidate.Scope)
	if _, err := f.ClassifyLesson(candidate.ID, owner.ID, model.LessonJudgment); err == nil {
		t.Fatal("unsettled conflict should refuse classification")
	}
	if _, err := f.SettleConflict(candidate.ID, owner.ID, candidate.ID, "keep the candidate"); err != nil {
		t.Fatal(err)
	}
	classified, err := f.ClassifyLesson(candidate.ID, owner.ID, model.LessonJudgment)
	if err != nil {
		t.Fatalf("settled conflict should allow classification: %v", err)
	}
	if classified.State != model.LessonUnderAssessment {
		t.Fatalf("state=%s", classified.State)
	}
}

func TestPolicyActivationAllowsConsentedInScopeHarm(t *testing.T) {
	f := openIssue539(t)
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "policy", "decide"}}
	d, _, err := f.Define(DefineInput{
		DomainID: "policy-harm", Goal: "Decide whether a synthetic parcel record is complete", CaseDefinition: "parcel",
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"}, SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{owner}, Skill: "x",
		Sources: []map[string]any{{"name": "weight"}, {"name": "destination"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	lesson, err := f.CaptureLesson(d.ID, "Always answer incomplete for south parcels", "owner", "", map[string]any{"kind": "all"}, model.LessonPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner.ID, model.LessonPolicy); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	preview["harm"] = 0.4
	_ = f.save("activation_preview", lesson.ID, preview)
	lesson, _ = f.getLesson(lesson.ID)
	if lesson.Evidence == nil {
		lesson.Evidence = map[string]any{}
	}
	lesson.Evidence["out_of_scope_harm"] = 0.0
	if verdict := lesson.Evidence["verdict"]; verdict != "supports" && verdict != "passed" && verdict != "passed_no_regressions" {
		lesson.Evidence["verdict"] = "supports"
		lesson.Evidence["p_value"] = 0.01
	}
	_ = f.save("lesson", lesson.ID, lesson)
	f.ReplicationScorer = func(req ReplicationRequest) model.ReplicationRun {
		current, _ := f.getLesson(req.SubjectID)
		score, passed := replicationScoreFromVerdict(fmt.Sprint(current.Evidence["verdict"]))
		return model.ReplicationRun{Score: score, Passed: passed, DoneOK: true}
	}
	if _, err := f.ActivateLesson(lesson.ID, owner.ID, consentFromPreviewAny(preview)); err != nil {
		t.Fatalf("consented policy activation should ignore blanket harm: %v", err)
	}
}

func consentFromPreviewAny(preview map[string]any) []string {
	raw, _ := preview["changed_settled_decisions"].([]any)
	var out []string
	for _, item := range raw {
		out = append(out, fmt.Sprint(item))
	}
	if ids, ok := preview["changed_settled_decisions"].([]string); ok {
		return ids
	}
	return out
}

func TestApprovedPatternScopeMatchesSliceField(t *testing.T) {
	f := openIssue539(t)
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}
	d, _, err := f.Define(DefineInput{
		DomainID: "pattern-scope", Goal: "late parcels", CaseDefinition: "parcel",
		AllowedAnswers: []string{"late", "on_time"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{owner}, Skill: "x",
		Discovery: model.DiscoveryPolicy{SliceKey: "store"},
	})
	if err != nil {
		t.Fatal(err)
	}
	finding, err := f.SubmitFinding(owner.ID, FindingInput{
		DomainID: d.ID, Statement: "Slice west is late", Slice: "west", DatasetRef: "ext",
		Supporting: []model.FindingEvidence{{Ref: "row-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	finding.Status = model.FindingValidated
	finding.ValidationStatus = "supports"
	_ = f.save("finding", finding.ID, finding)
	approved, err := f.ReviewPattern(finding.ID, owner.ID, "approve", "holdout passed", "")
	if err != nil {
		t.Fatal(err)
	}
	lesson, err := f.getLesson(approved.LessonID)
	if err != nil {
		t.Fatal(err)
	}
	if scopeApplies(lesson.Scope, []model.Evidence{{Name: "store", Status: model.EvidencePresent, Value: "west"}}, "case-a") != "applies" {
		t.Fatalf("approved pattern scope did not match slice: %#v", lesson.Scope)
	}
	if scopeApplies(lesson.Scope, []model.Evidence{{Name: "store", Status: model.EvidencePresent, Value: "east"}}, "case-b") == "applies" {
		t.Fatalf("approved pattern scope matched the wrong slice: %#v", lesson.Scope)
	}
}

func TestStandingDriftSamplesAreDeduplicated(t *testing.T) {
	samples := []model.DriftSample{
		{DomainID: "d", StandingPermissionID: "stand-1", CaseID: "c1", ProposalID: "p1", Kind: "reject", CreatedAt: "2026-01-01T00:00:00.000000000Z"},
		{DomainID: "d", StandingPermissionID: "stand-1", CaseID: "c1", ProposalID: "p1", Kind: "reject", CreatedAt: "2026-01-01T00:00:01.000000000Z"},
	}
	got := filterRecentDriftSamples(samples, "d", "", "stand-1", "", "")
	if len(got) != 1 {
		t.Fatalf("standing drift samples were not deduplicated: %#v", got)
	}
}

func TestConfirmCheckDraftIsIdempotent(t *testing.T) {
	f := openIssue539(t)
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "policy"}}
	d, cfg, err := f.Define(DefineInput{
		DomainID: "draft-idem", Goal: "complete", CaseDefinition: "parcel",
		AllowedAnswers: []string{"complete", "incomplete"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{owner}, Skill: "x",
		Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := model.CheckDraft{
		ID: "chkdraft-1", DomainID: d.ID, State: "draft",
		Check: map[string]any{"id": "weight-present", "assert": map[string]any{"field": "weight", "op": "present"}, "action": "block", "message": "weight required"},
	}
	if err := f.save("check_draft", draft.ID, draft); err != nil {
		t.Fatal(err)
	}
	first, err := f.ConfirmCheckDraft(draft.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.ConfirmCheckDraft(draft.ID, owner.ID)
	if err != nil {
		t.Fatalf("second confirm should be idempotent: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("second confirm minted a new configuration %s vs %s (original %s)", second.ID, first.ID, cfg.ID)
	}
}
