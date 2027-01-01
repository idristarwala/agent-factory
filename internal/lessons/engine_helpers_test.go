package lessons_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func openFactory(t *testing.T) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), "factory.db"), offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func offline() *providers.Offline {
	o := providers.NewOffline()
	o.DefaultAnswer = "complete"
	return o
}

func owner() model.Person {
	return model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "clerk"}}
}

func define(t *testing.T, f *engine.Factory) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Examples:       []map[string]any{{"id": "parcel-1"}},
		Authorities:    map[string][]string{"clerk": {"decide", "act"}, "owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1),
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func consentFromPreview(preview map[string]any) []string {
	switch t := preview["changed_settled_decisions"].(type) {
	case []string:
		return t
	case []any:
		var out []string
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func attach(f *engine.Factory, domainID string) {
	src := source.NewMemory()
	src.Put("parcel-1", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	src.Put("parcel-1", source.Lookup{Name: "destination", Status: model.EvidencePresent, Value: "north", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(domainID, src)
}

func boolPtr(v bool) *bool { return &v }

func assessAndPreview(t *testing.T, f *engine.Factory, lessonID string) []string {
	t.Helper()
	if _, err := f.AssessLesson(lessonID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lessonID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return consentFromPreview(preview)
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

func priceFields() []model.AnswerField {
	min := 0.0
	return []model.AnswerField{
		{Name: "sale_price", Type: "number", Required: true, Min: &min},
		{Name: "list_price", Type: "number", Required: true, Min: &min},
		{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
		{Name: "sku", Type: "string", Required: true, Pattern: "^[A-Z]{3}-[0-9]+$"},
	}
}
