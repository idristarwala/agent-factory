package decide_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/target"
)

func priceFields() []model.AnswerField {
	min := 0.0
	return []model.AnswerField{
		{Name: "sale_price", Type: "number", Required: true, Min: &min},
		{Name: "list_price", Type: "number", Required: true, Min: &min},
		{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
		{Name: "sku", Type: "string", Required: true, Pattern: "^[A-Z]{3}-[0-9]+$"},
	}
}

func definePriceDomain(t *testing.T, f *engine.Factory, checks []map[string]any, sale, list any) model.Domain {
	t.Helper()
	if checks == nil {
		checks = []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}}
	}
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Correct catalog price fields", CaseDefinition: "sku",
		Authorities:  map[string][]string{"owner": {"decide", "act", "policy"}},
		People:       []model.Person{owner()},
		AnswerFields: priceFields(), AllowedActions: []string{"update_price"},
		Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "sku"}}, Checks: checks,
		RandomReviewRate: engine.Float64Ptr(-1),
		OfflineRules: []map[string]any{{
			"when":   "default",
			"fields": map[string]any{"sale_price": sale, "list_price": list, "category": "shoes", "sku": "ABC-12"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("sku-1", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	src.Put("sku-reject", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	src.Put("sku-block", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	src.Put("sku-retry", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	src.Put("sku-act", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	return d
}

func openPricedCase(t *testing.T, f *engine.Factory, domainID, item string) (model.Case, model.Proposal) {
	t.Helper()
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
	return c, prop
}

func TestSingleChoiceDomainStillWorks(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-compat", nil, "")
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
	if fmt.Sprint(prop.Answer) != "complete" {
		t.Fatalf("single-choice answer=%v", prop.Answer)
	}
	if len(prop.Fields) != 0 {
		t.Fatalf("single-choice proposal should not require fields: %#v", prop.Fields)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	dec, err := f.Decide(prop.ID, owner().ID, "accept", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(dec.ConfirmedAnswer) != "complete" {
		t.Fatalf("confirmed=%v", dec.ConfirmedAnswer)
	}
}

func TestMultiFieldProposalAndPartialCorrection(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	_, prop := openPricedCase(t, f, d.ID, "sku-1")
	if len(prop.Fields) != 4 {
		t.Fatalf("fields=%#v", prop.Fields)
	}
	for _, field := range prop.Fields {
		if field.Reason == "" {
			t.Fatalf("field %s missing reason", field.Name)
		}
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	dec, err := f.DecideFields(prop.ID, owner().ID, "accept", "partial", "", []model.FieldDecision{
		{Field: "sale_price", Verdict: "corrected", CorrectedValue: 9.5, Rationale: "sale should be lower"},
		{Field: "list_price", Verdict: "accepted", Rationale: "list is fine"},
		{Field: "category", Verdict: "accepted"},
		{Field: "sku", Verdict: "accepted"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if dec.Verdict != "accept" {
		t.Fatalf("verdict=%s", dec.Verdict)
	}
	confirmed, _ := dec.ConfirmedAnswer.(map[string]any)
	if fmt.Sprint(confirmed["sale_price"]) != "9.5" {
		t.Fatalf("confirmed=%#v", dec.ConfirmedAnswer)
	}
	if len(dec.FieldDecisions) != 4 {
		t.Fatalf("field decisions=%#v", dec.FieldDecisions)
	}
	foundCorrected := false
	for _, item := range dec.FieldDecisions {
		if item.Field == "sale_price" {
			foundCorrected = item.Verdict == "corrected" && item.ReviewerID == owner().ID && item.Rationale != "" && item.DecidedAt != ""
		}
	}
	if !foundCorrected {
		t.Fatalf("corrected field was not persisted: %#v", dec.FieldDecisions)
	}
}

func TestRejectedRequiredFieldRejectsProposal(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	_, prop := openPricedCase(t, f, d.ID, "sku-reject")
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	dec, err := f.DecideFields(prop.ID, owner().ID, "", "no", "", []model.FieldDecision{
		{Field: "sale_price", Verdict: "rejected", Rationale: "price is wrong"},
		{Field: "list_price", Verdict: "accepted"},
		{Field: "category", Verdict: "accepted"},
		{Field: "sku", Verdict: "accepted"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if dec.Verdict != "reject" {
		t.Fatalf("required field reject should reject the proposal, got %s", dec.Verdict)
	}
}

func TestCustomExactCheckBlocks(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, []map[string]any{
		{"name": "format"}, {"name": "allowed"}, {"name": "citations"},
		{"id": "price_positive", "action": "block", "message": "sale_price must be above zero",
			"assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0}},
	}, 0.0, 20.0)
	_, prop := openPricedCase(t, f, d.ID, "sku-block")
	results, err := f.Check(prop.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	failed := false
	for _, item := range results {
		if item.CheckName == "price_positive" && item.Finding == model.CheckFailed {
			failed = true
			if item.Detail == "" {
				t.Fatal("blocked check needs a failure reason")
			}
		}
	}
	if !failed {
		t.Fatalf("expected price_positive to fail: %#v", results)
	}
	explained := f.Explain(prop.ID)
	stored, _ := explained["proposal"].(model.Proposal)
	if len(stored.CheckResults) == 0 {
		t.Fatalf("proposal should record check results: %#v", explained["proposal"])
	}
}

func TestCustomExactCheckRetriesThenPasses(t *testing.T) {
	provider := &scriptedFields{answers: []map[string]any{
		{"sale_price": 0.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"},
		{"sale_price": 11.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"},
	}}
	f, err := engine.Open(filepath.Join(t.TempDir(), "retry.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := definePriceDomain(t, f, []map[string]any{
		{"name": "format"}, {"name": "allowed"}, {"name": "citations"},
		{"id": "price_positive", "action": "retry", "max_retries": 2, "message": "sale_price must be above zero",
			"assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0}},
		{"id": "sale_lte_list", "action": "block", "message": "sale_price must be <= list_price",
			"assert": map[string]any{"left": "sale_price", "op": "lte", "right": "list_price"}},
	}, 11.0, 20.0)
	c, prop := openPricedCase(t, f, d.ID, "sku-retry")
	results, err := f.Check(prop.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	explained := f.Explain(c.ID)
	latest, _ := explained["proposal"].(model.Proposal)
	got := fmt.Sprint(fieldValue(latest, "sale_price"))
	if got != "11" && got != "11.0" {
		t.Fatalf("retry should propose a passing price, got %#v results=%#v", latest, results)
	}
	if provider.calls < 2 {
		t.Fatalf("worker should have been retried, calls=%d", provider.calls)
	}
	if len(provider.retryReasons) == 0 {
		t.Fatal("retry prompt should include exact check failure reasons")
	}
}

func TestMultiFieldActionUsesConfirmedMap(t *testing.T) {
	f := openFactory(t)
	d := definePriceDomain(t, f, nil, 12.0, 20.0)
	c, prop := openPricedCase(t, f, d.ID, "sku-act")
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DecideFields(prop.ID, owner().ID, "accept", "", "", []model.FieldDecision{
		{Field: "sale_price", Verdict: "corrected", CorrectedValue: 8.0, Rationale: "lower sale"},
		{Field: "list_price", Verdict: "accepted"},
		{Field: "category", Verdict: "accepted"},
		{Field: "sku", Verdict: "accepted"},
	}); err != nil {
		t.Fatal(err)
	}
	fake := target.NewFake()
	fake.State = map[string]any{"sku": "ABC-12"}
	f.RegisterTarget("catalog", fake)
	content := map[string]any{"sale_price": 8.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"}
	if _, _, err := f.Preview(c.ID, "catalog", content, nil, model.RestoredExactly, nil, ""); err != nil {
		t.Fatal(err)
	}
	wrong := map[string]any{"sale_price": 12.0, "list_price": 20.0, "category": "shoes", "sku": "ABC-12"}
	if _, _, err := f.Preview(c.ID, "catalog", wrong, nil, model.RestoredExactly, nil, ""); err == nil {
		t.Fatal("action must match the corrected field map")
	}
}

func TestPostgresMultiFieldAndChecks(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := definePriceDomain(t, f, []map[string]any{
		{"name": "format"}, {"name": "allowed"}, {"name": "citations"},
		{"id": "price_positive", "action": "block", "message": "sale_price must be above zero",
			"assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0}},
	}, 15.0, 20.0)
	src := source.NewMemory()
	item := "sku-pg-" + d.ID
	src.Put(item, source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	_, prop := openPricedCase(t, f, d.ID, item)
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DecideFields(prop.ID, owner().ID, "accept", "", "", []model.FieldDecision{
		{Field: "sale_price", Verdict: "accepted"},
		{Field: "list_price", Verdict: "corrected", CorrectedValue: 19.0, Rationale: "list typo"},
		{Field: "category", Verdict: "accepted"},
		{Field: "sku", Verdict: "accepted"},
	}); err != nil {
		t.Fatal(err)
	}
}

func fieldValue(prop model.Proposal, name string) any {
	for _, field := range prop.Fields {
		if field.Name == name {
			return field.Value
		}
	}
	if m, ok := prop.Answer.(map[string]any); ok {
		return m[name]
	}
	return nil
}

type scriptedFields struct {
	answers      []map[string]any
	calls        int
	retryReasons []string
}

func (s *scriptedFields) Name() string { return "scripted" }

func (s *scriptedFields) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	s.calls++
	if len(req.CheckRetryReasons) > 0 {
		s.retryReasons = append(s.retryReasons, req.CheckRetryReasons...)
	}
	idx := s.calls - 1
	if idx >= len(s.answers) {
		idx = len(s.answers) - 1
	}
	values := s.answers[idx]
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
