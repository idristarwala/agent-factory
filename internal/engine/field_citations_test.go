package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func fieldByName(t *testing.T, prop model.Proposal, name string) model.FieldProposal {
	t.Helper()
	for _, field := range prop.Fields {
		if field.Name == name {
			return field
		}
	}
	t.Fatalf("missing field %s in %#v", name, prop.Fields)
	return model.FieldProposal{}
}

func TestOfflineProposeKeepsPerFieldReasonsAndCitations(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	_, prop := openPricedCase(t, f, d.ID, "sku-1")
	if len(prop.Fields) != 4 {
		t.Fatalf("fields=%#v", prop.Fields)
	}
	for _, field := range prop.Fields {
		want := "offline rule for " + field.Name
		if field.Reason != want {
			t.Fatalf("field %s reason=%q, want %q (got placeholder %q)", field.Name, field.Reason, want, "proposed "+field.Name)
		}
		if strings.HasPrefix(field.Reason, "proposed ") {
			t.Fatalf("field %s used placeholder reason %q", field.Name, field.Reason)
		}
		if len(field.CitedEvidence) == 0 {
			t.Fatalf("field %s cited_evidence empty; snapshot facts should be cited", field.Name)
		}
	}
}

func TestScriptedProposeKeepsPerFieldReasons(t *testing.T) {
	provider := &scriptedFields{answers: []map[string]any{
		{"sale_price": 12.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"},
	}}
	f, err := engine.Open(filepath.Join(t.TempDir(), "scripted-fields.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	_, prop := openPricedCase(t, f, d.ID, "sku-1")
	if len(prop.Fields) != 4 {
		t.Fatalf("fields=%#v", prop.Fields)
	}
	for _, field := range prop.Fields {
		want := "scripted " + field.Name
		if field.Reason != want {
			t.Fatalf("field %s reason=%q, want %q", field.Name, field.Reason, want)
		}
		if len(field.CitedEvidence) == 0 {
			t.Fatalf("field %s cited_evidence empty", field.Name)
		}
	}
}

func TestLessonOverrideKeepsSiblingFieldReasonsAndCitations(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	rawDomain, err := f.Store.Get("domain", d.ID)
	if err != nil || rawDomain == nil {
		t.Fatalf("domain missing: %v", err)
	}
	rawDomain["h_max"] = 1.0
	if err := f.Store.Put("domain", d.ID, rawDomain); err != nil {
		t.Fatal(err)
	}
	lesson, err := f.CaptureLesson(d.ID, "Sale price should be 9", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	raw, err := f.Store.Get("lesson", lesson.ID)
	if err != nil || raw == nil {
		t.Fatalf("lesson missing: %v", err)
	}
	raw["effect"] = map[string]any{"fields": map[string]any{"sale_price": 9.0}}
	if err := f.Store.Put("lesson", lesson.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, consentFromPreview(preview)); err != nil {
		if _, forceErr := f.ActivateLessonForceReason(lesson.ID, owner().ID, consentFromPreview(preview), true, "offline lesson overrides sale_price only"); forceErr != nil {
			t.Fatal(forceErr)
		}
	}

	_, prop := openPricedCase(t, f, d.ID, "sku-1")
	sale := fieldByName(t, prop, "sale_price")
	if fmt.Sprint(sale.Value) != "9" && fmt.Sprint(sale.Value) != "9.0" {
		t.Fatalf("lesson should change sale_price, got %#v answer=%#v", sale, prop.Answer)
	}
	if !strings.Contains(strings.ToLower(sale.Reason), "lesson") {
		t.Fatalf("changed field reason should be lesson-adjusted, got %q", sale.Reason)
	}
	for _, name := range []string{"list_price", "category", "sku"} {
		field := fieldByName(t, prop, name)
		want := "offline rule for " + name
		if field.Reason != want {
			t.Fatalf("sibling %s reason=%q, want %q", name, field.Reason, want)
		}
		if len(field.CitedEvidence) == 0 {
			t.Fatalf("sibling %s cited_evidence empty", name)
		}
	}
	answer, _ := prop.Answer.(map[string]any)
	if fmt.Sprint(answer["sale_price"]) != fmt.Sprint(sale.Value) {
		t.Fatalf("answer and fields drifted: answer=%#v sale=%#v", prop.Answer, sale)
	}
}

type fieldCorrectProvider struct{}

func (p *fieldCorrectProvider) Name() string { return "scripted" }

func (p *fieldCorrectProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose == "cold_verify" {
		claims := []any{}
		for _, id := range citedIDs(req.Snapshot["cited_evidence"]) {
			claims = append(claims, map[string]any{"id": id, "status": "confirmed"})
		}
		parsed := map[string]any{
			"verdict": "correct",
			"corrected_answer": map[string]any{
				"sale_price": 12.0, "list_price": 15.0, "category": "shoes", "sku": "ABC-12",
			},
			"claims": claims, "notes": "corrected",
		}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}
	values := map[string]any{"sale_price": 9.0, "list_price": 10.0, "category": "shoes", "sku": "ABC-12"}
	fields := []any{}
	cited := []any{}
	if facts, ok := req.Snapshot["facts"].([]any); ok {
		for _, item := range facts {
			if m, ok := item.(map[string]any); ok {
				if id, ok := m["id"].(string); ok {
					cited = append(cited, id)
				}
			}
		}
	}
	for name, value := range values {
		fields = append(fields, map[string]any{"name": name, "value": value, "reason": "scripted " + name, "cited_evidence": cited})
	}
	parsed := map[string]any{"answer": values, "fields": fields, "reasons": []any{"scripted"}, "doubt": 0.1, "cited_evidence": cited}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
}

func TestVerifierCorrectionKeepsSiblingFieldReasonsAndCitations(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "verifier-fields.db"), &fieldCorrectProvider{}, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	_ = f.RegisterPerson(owner())
	min := 0.0
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Correct catalog price fields", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{owner()},
		AnswerFields: []model.AnswerField{
			{Name: "sale_price", Type: "number", Required: true, Min: &min},
			{Name: "list_price", Type: "number", Required: true, Min: &min},
			{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
			{Name: "sku", Type: "string", Required: true, Pattern: "^[A-Z]{3}-[0-9]+$"},
		},
		AllowedActions: []string{"update_price"}, Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "sku"}}, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		Arbiter:          model.ArbiterConfig{ColdVerifier: true, MaxContestRounds: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("sku-1", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	_, prop := openPricedCase(t, f, d.ID, "sku-1")
	sale := fieldByName(t, prop, "sale_price")
	list := fieldByName(t, prop, "list_price")
	if fmt.Sprint(sale.Value) != "12" && fmt.Sprint(sale.Value) != "12.0" {
		t.Fatalf("verifier should update sale_price, got %#v", sale)
	}
	if fmt.Sprint(list.Value) != "15" && fmt.Sprint(list.Value) != "15.0" {
		t.Fatalf("verifier should update list_price, got %#v", list)
	}
	if !strings.Contains(strings.ToLower(sale.Reason), "verifier") {
		t.Fatalf("changed sale_price reason should be verifier-adjusted, got %q", sale.Reason)
	}
	if !strings.Contains(strings.ToLower(list.Reason), "verifier") {
		t.Fatalf("changed list_price reason should be verifier-adjusted, got %q", list.Reason)
	}
	for _, name := range []string{"category", "sku"} {
		field := fieldByName(t, prop, name)
		want := "scripted " + name
		if field.Reason != want {
			t.Fatalf("sibling %s reason=%q, want %q", name, field.Reason, want)
		}
		if len(field.CitedEvidence) == 0 {
			t.Fatalf("sibling %s cited_evidence empty", name)
		}
	}
}

func citedIDs(raw any) []string {
	switch t := raw.(type) {
	case []string:
		return append([]string{}, t...)
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if id, ok := item.(string); ok && id != "" {
				out = append(out, id)
			}
		}
		return out
	default:
		return nil
	}
}
