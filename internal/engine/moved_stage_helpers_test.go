package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func openIntakeFactory(t *testing.T, name string) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), name), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineIntakeDomain(t *testing.T, f *engine.Factory, mode string, intake *model.IntakeConfig) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Group synthetic listings", Examples: []map[string]any{{"id": "set-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"grouped", "split"}, AllowedActions: []string{"mark"},
		CaseDefinition: "listing_set", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, RandomReviewRate: engine.Float64Ptr(-1),
		GovernanceMode: mode, Intake: intake,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func enabledIntake() *model.IntakeConfig {
	on := true
	return &model.IntakeConfig{Enabled: &on}
}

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
