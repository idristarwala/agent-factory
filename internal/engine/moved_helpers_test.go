package engine_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func boolPtr(v bool) *bool { return &v }

func attachItem(f *engine.Factory, domainID, itemID string) {
	mem, _ := f.Sources[domainID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(domainID, mem)
	}
	mem.Put(itemID, source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	mem.Put(itemID, source.Lookup{Name: "destination", Status: model.EvidencePresent, Value: "north", Sensitivity: model.SensitivityInternal})
}

func proposeChecked(t *testing.T, f *engine.Factory, d model.Domain, item string) (model.Case, model.Proposal) {
	t.Helper()
	attachItem(f, d.ID, item)
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: item, AutoAdvance: boolPtr(false)})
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
	return c, prop
}

func defineForecastDomain(t *testing.T, f *engine.Factory, sale float64) model.Domain {
	t.Helper()
	min := 0.0
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Forecast demand for one SKU", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{owner()},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &min, Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "smape"}},
			{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
		},
		AllowedActions: []string{"update_forecast"},
		Risk:           "low", SpendingLimit: 50, HMax: 0.2, ExpertTimeLimit: 20,
		Sources:          []map[string]any{{"name": "sku"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		Scoring:          &model.ScoringConfig{Mode: "numeric", Metric: "smape"},
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"forecast": sale, "category": "shoes"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func settleForecast(t *testing.T, f *engine.Factory, domainID, item string, truth float64) (model.Case, model.Proposal) {
	t.Helper()
	mem, _ := f.Sources[domainID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(domainID, mem)
	}
	mem.Put(item, source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: item, Sensitivity: model.SensitivityInternal})
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: item, AutoAdvance: &auto})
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
	if truth != 0 {
		if _, err := f.RecordFeedback(owner().ID, "confirmed forecast", map[string]any{"domain_id": domainID}, c.ID, prop.ID, map[string]any{"forecast": truth, "category": "shoes"}); err != nil {
			t.Fatal(err)
		}
	}
	if raw, err := f.Store.Get("case", c.ID); err == nil && raw != nil {
		if id, _ := raw["snapshot_id"].(string); id != "" {
			c.SnapshotID = id
		}
		if id, _ := raw["proposal_id"].(string); id != "" {
			c.ProposalID = id
		}
		if id, _ := raw["decision_id"].(string); id != "" {
			c.DecisionID = id
		}
	}
	return c, prop
}

func openGrouping(t *testing.T) (*engine.Factory, model.Domain) {
	t.Helper()
	f := openFactory(t)
	dir := groupingDir(t)
	d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert"}}})
	if err != nil {
		t.Fatal(err)
	}
	return f, d
}

func groupingDir(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join("..", "..", "examples", "product-grouping"),
		filepath.Join("examples", "product-grouping"),
	}
	for _, dir := range candidates {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	t.Fatal("product-grouping domain not found")
	return ""
}

func settleGrouping(t *testing.T, f *engine.Factory, domainID, itemID string, listings []any, truth string) string {
	t.Helper()
	mem, _ := f.Sources[domainID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(domainID, mem)
	}
	mem.Put(itemID, source.Lookup{Name: "listings", Status: model.EvidencePresent, Value: listings, Sensitivity: model.SensitivityInternal})
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: itemID, AutoAdvance: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, []string{"listings"}); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	comment := "human confirmed " + truth
	if fmt.Sprint(prop.Answer) != truth {
		if _, err := f.Decide(prop.ID, owner().ID, "reject", comment, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Reopen(c.ID, "record the human-confirmed answer"); err != nil {
			// completed reject may leave waiting_for_person; continue with correction path
			_ = err
		}
		got, _ := f.Store.Get("case", c.ID)
		if fmt.Sprint(got["snapshot_id"]) == "" {
			_, _ = f.Observe(c.ID, []string{"listings"})
		}
		prop, err = f.Propose(c.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Check(prop.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", comment, ""); err != nil {
		t.Fatal(err)
	}
	if truth != "" {
		got, _ := f.Store.Get("case", c.ID)
		decID := fmt.Sprint(got["decision_id"])
		if decID != "" && decID != "<nil>" {
			dec, _ := f.Store.Get("decision", decID)
			dec["confirmed_answer"] = truth
			_ = f.Store.Put("decision", decID, dec)
		}
	}
	return c.ID
}

func mixedWidth() []any {
	return []any{
		map[string]any{"id": "a", "model": "M1", "width": "regular"},
		map[string]any{"id": "b", "model": "M1", "width": "wide"},
	}
}

func mixedModels() []any {
	return []any{
		map[string]any{"id": "c", "model": "M1", "width": "regular"},
		map[string]any{"id": "d", "model": "M2", "width": "regular"},
	}
}

type scriptedProvider struct {
	name     string
	answer   string
	readings []any
	calls    []providers.Request
}

func (s *scriptedProvider) Name() string { return s.name }

func (s *scriptedProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	s.calls = append(s.calls, req)
	if req.Purpose == "interpret" {
		parsed := map[string]any{"readings": s.readings}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}
	parsed := map[string]any{
		"answer": s.answer, "reasons": []any{"scripted"}, "doubt": 0.1, "cited_evidence": []any{},
	}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
}

func asInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
}

func settleParcel(t *testing.T, f *engine.Factory, domainID, itemID string) string {
	t.Helper()
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: itemID, AutoAdvance: boolPtr(false)})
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
	return c.ID
}

func settleMany(t *testing.T, f *engine.Factory, d model.Domain, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		item := fmt.Sprintf("held-%d", i)
		attachItem(f, d.ID, item)
		ids = append(ids, settleParcel(t, f, d.ID, item))
	}
	return ids
}
