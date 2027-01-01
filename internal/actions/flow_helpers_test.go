package actions_test

import (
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

func attach(f *engine.Factory, domainID string) {
	src := source.NewMemory()
	src.Put("parcel-1", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	src.Put("parcel-1", source.Lookup{Name: "destination", Status: model.EvidencePresent, Value: "north", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(domainID, src)
}
