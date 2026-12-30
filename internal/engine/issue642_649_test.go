package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/eval"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func TestIssue642NotifiesBothPeopleBeforeLessonsAreLive(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	alice := model.Person{ID: "alice", Name: "Alice", Authorities: []string{"expert", "decide"}}
	bob := model.Person{ID: "bob", Name: "Bob", Authorities: []string{"expert", "decide"}}
	if err := f.RegisterPerson(alice); err != nil {
		t.Fatal(err)
	}
	if err := f.RegisterPerson(bob); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordFeedback(alice.ID, "always keep the promised date", map[string]any{"domain_id": d.ID}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordFeedback(bob.ID, "never keep the promised date", map[string]any{"domain_id": d.ID}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	notes, err := f.ListOwnerNotifications(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, note := range notes {
		if note.Kind == "lesson_conflict" {
			seen[note.RecipientID] = true
		}
	}
	if !seen[alice.ID] || !seen[bob.ID] {
		t.Fatalf("both people were not notified: %#v", notes)
	}
	lessons, _ := f.Store.All("lesson")
	for _, raw := range lessons {
		if fmt.Sprint(raw["state"]) == string(model.LessonActive) {
			t.Fatal("conflict notification waited until a lesson was live")
		}
	}
}

func TestIssue647ReplayReportsPerFieldHarm(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "unordered.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.Define(engine.DefineInput{
		DomainID: "unordered-tags", Goal: "label a record", CaseDefinition: "item",
		AnswerFields: []model.AnswerField{
			{Name: "tags", Type: "list", Unordered: true, Required: true},
			{Name: "size", Type: "string", Required: true},
		},
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{owner()}, Skill: "x", SpendingLimit: 50, HMax: 0.2, ExpertTimeLimit: 10,
		OfflineRules: []map[string]any{{"when": "default", "fields": map[string]any{"tags": []any{"blue", "red"}, "size": "M"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	for i := 0; i < 4; i++ {
		c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: fmt.Sprintf("item-%d", i), AutoAdvance: boolPtr(false)})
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
		raw, _ := f.Store.Get("case", c.ID)
		if decID := fmt.Sprint(raw["decision_id"]); decID != "" && decID != "<nil>" {
			dec, _ := f.Store.Get("decision", decID)
			dec["confirmed_answer"] = map[string]any{"tags": []any{"red", "blue"}, "size": "M"}
			_ = f.Store.Put("decision", decID, dec)
		}
	}
	lesson, _ := f.CaptureLesson(d.ID, "Size M is the default", "owner", "", map[string]any{"kind": "field", "field": "size"}, model.LessonJudgment)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	harm, _ := result["field_harm"].(map[string]any)
	if harm == nil || harm["size"] == nil || harm["tags"] == nil {
		t.Fatalf("missing per-field harm: %#v", result)
	}
}

func TestIssue648UnknownFieldAsksAQuestion(t *testing.T) {
	steward := &scriptedProvider{name: "openai-compatible", readings: []any{
		map[string]any{
			"statement": "Barcodes must be 12 digits",
			"scope":     map[string]any{"kind": "field", "field": "barcode"},
			"effect":    map[string]any{},
		},
	}}
	f, err := engine.Open(filepath.Join(t.TempDir(), "unknown-field.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles.Steward = steward
	d := define(t, f)
	attach(f, d.ID)
	fb, err := f.RecordFeedback(owner().ID, "barcodes must be 12 digits", map[string]any{"domain_id": d.ID}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil || *fb.Outcome != model.FeedbackAsked {
		t.Fatalf("unknown field should ask, got %#v", fb)
	}
	if !strings.Contains(strings.ToLower(fb.OutcomeReason), "barcode") {
		t.Fatalf("question did not name the unknown field: %s", fb.OutcomeReason)
	}
	if len(steward.calls) == 0 {
		t.Fatal("steward was not called")
	}
	fields, _ := steward.calls[0].Snapshot["fields"].([]string)
	if len(fields) == 0 {
		if raw, ok := steward.calls[0].Snapshot["fields"].([]any); !ok || len(raw) == 0 {
			t.Fatalf("steward was not given domain field names: %#v", steward.calls[0].Snapshot)
		}
	}
	rows, _ := f.Store.All("lesson")
	if len(rows) != 0 {
		t.Fatalf("unknown field created a lesson: %#v", rows)
	}
}

type catchingVerifier struct{}

func (catchingVerifier) Name() string { return "scripted-verifier" }

func (catchingVerifier) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	answer := ""
	if snap, ok := req.Snapshot["proposal"].(model.Proposal); ok {
		answer = fmt.Sprint(snap.Answer)
	} else if snap, ok := req.Snapshot["proposal"].(map[string]any); ok {
		answer = fmt.Sprint(snap["answer"])
	}
	verdict := "approve"
	if strings.Contains(answer, "WRONG") || strings.Contains(answer, "cannot_answer") || strings.Contains(answer, "999") {
		verdict = "reject"
	}
	parsed := map[string]any{"verdict": verdict, "defects": []any{}, "notes": "scripted"}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
}

func TestIssue649ReviewerCatchRatesAreReported(t *testing.T) {
	report, err := eval.RunReviewerCatch(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if report["catch_rate"] == nil || report["false_rejection_rate"] == nil {
		t.Fatalf("missing rates: %#v", report)
	}
	if asInt(report["wrong"]) == 0 || asInt(report["right"]) == 0 {
		t.Fatalf("planted answers missing: %#v", report)
	}
	domains, _ := report["domains"].(map[string]any)
	if len(domains) < 2 {
		t.Fatalf("reviewer measurement used one domain: %#v", report)
	}
}

func TestIssue649CatchingReviewerIsMeasured(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "reviewer.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.VerifierProvider = catchingVerifier{}
	d := define(t, f)
	d.AdversarialVerifier.Enabled = true
	_ = f.Store.Put("domain", d.ID, d)
	attach(f, d.ID)
	src := source.NewMemory()
	src.Put("parcel-ok", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	src.Put("parcel-ok", source.Lookup{Name: "destination", Status: model.EvidencePresent, Value: "north", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, _ := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "parcel-ok", AutoAdvance: boolPtr(false), Intake: boolPtr(false)})
	_, _ = f.Observe(c.ID, []string{"weight", "destination"})
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := f.ReviewProposal(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ok["verdict"]) != model.VerifierApprove {
		t.Fatalf("right answer rejected: %#v", ok)
	}
	prop.Answer = "WRONG"
	_ = f.Store.Put("proposal", prop.ID, prop)
	bad, err := f.ReviewProposal(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(bad["verdict"]) != model.VerifierReject {
		t.Fatalf("wrong answer approved: %#v", bad)
	}
}
