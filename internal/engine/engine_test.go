package engine_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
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
	rate := 0.0
	_ = rate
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

func TestDefineRefusesMissingAuthority(t *testing.T) {
	f := openFactory(t)
	_, _, err := f.Define(engine.DefineInput{
		Goal: "x", Authorities: map[string][]string{"owner": {"decide"}}, People: nil,
		AllowedAnswers: []string{"a"}, CaseDefinition: "c", SpendingLimit: 1, HMax: 0.1, ExpertTimeLimit: 1,
	})
	if err == nil || !errs.IsRefused(err) {
		t.Fatalf("expected refusal, got %v", err)
	}
}

func TestEvidenceStatesStayDistinct(t *testing.T) {
	for _, status := range []model.EvidenceStatus{model.EvidencePresent, model.EvidenceAbsent, model.EvidenceUnknown, model.EvidenceFailed} {
		if !status.Valid() {
			t.Fatalf("invalid %s", status)
		}
	}
	if model.EvidenceUnknown.Known() || model.EvidenceFailed.Known() || model.EvidenceAbsent.Known() {
		t.Fatal("missing knowledge treated as known")
	}
	if err := model.CollapseMissing(model.EvidenceUnknown); err == nil {
		t.Fatal("collapse must fail")
	}
	ev := model.Evidence{Status: model.EvidenceFailed, Value: "no"}
	if err := ev.Validate(); err == nil {
		t.Fatal("failed evidence must not carry a value")
	}
}

func TestAdmitDuplicateAndObserveFailed(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	if _, err := f.Admit(d.ID, "parcel-1", []string{"parcel-2"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Admit(d.ID, "parcel-1", nil, ""); err == nil {
		t.Fatal("duplicate admit should refuse")
	}
	src := source.NewMemory()
	src.FailNames["weight"] = true
	src.Put("parcel-1", source.Lookup{Name: "destination", Status: model.EvidenceAbsent, Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	cases, _ := f.Store.All("case")
	cID := cases[0]["id"].(string)
	snap, err := f.Observe(cID, []string{"weight", "destination", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	facts, _ := f.SnapshotFacts(snap.ID)
	got := map[string]model.EvidenceStatus{}
	for _, fact := range facts {
		got[fact.Name] = fact.Status
		if fact.Status != model.EvidencePresent && fact.Value != nil {
			t.Fatalf("%s invented a value", fact.Name)
		}
	}
	if got["weight"] != model.EvidenceFailed || got["destination"] != model.EvidenceAbsent || got["missing"] != model.EvidenceUnknown {
		t.Fatalf("states collapsed: %#v", got)
	}
}

func TestProposeCheckDecideExplain(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	if _, err := f.Propose(c.ID, ""); err == nil {
		t.Fatal("propose without snapshot should refuse")
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.ConfigurationID == "" || !prop.Complete {
		t.Fatal("proposal incomplete")
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err == nil {
		t.Fatal("decide before check should refuse")
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, "nobody", "accept", "", ""); err == nil {
		t.Fatal("unknown actor")
	}
	dec, err := f.Decide(prop.ID, owner().ID, "accept", "ok", "")
	if err != nil {
		t.Fatal(err)
	}
	explained := f.Explain(dec.ID)
	if explained["configuration"] == nil || explained["generated_by_model"] != false {
		t.Fatalf("explain incomplete: %#v", explained)
	}
}

func TestSnapshotImmutableAfterUse(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	snap, _ := f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.MutateSnapshot(snap.ID, nil); err == nil {
		t.Fatal("snapshot mutated after use")
	}
}

func TestCaseCountsHold(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	for i := 0; i < 20; i++ {
		if _, err := f.Admit(d.ID, "item-"+string(rune('a'+i)), nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	counts := f.CaseCounts(d.ID)
	if counts["admitted"] != 20 || counts["holds"] != 1 {
		t.Fatalf("counts %#v", counts)
	}
}
