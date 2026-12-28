package engine_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

const tinyPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

func TestImageEvidencePersistsAndReachesProposal(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: d.ID, ItemID: "parcel-img", AutoAdvance: boolPtr(false),
		Images: []model.ImageEvidence{{URL: tinyPNG, Alt: "label photo", Caption: "front", Source: "camera"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Images) != 1 || c.Images[0].MIME != "image/png" {
		t.Fatalf("images %#v", c.Images)
	}
	stored, err := f.Store.ListCaseImages(c.ID)
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored images %#v %v", stored, err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(prop.ImageIDs) != 1 {
		t.Fatalf("proposal images %#v", prop.ImageIDs)
	}
	view := f.Explain(prop.ID)
	images, _ := view["images"].([]model.ImageEvidence)
	if len(images) == 0 {
		if raw, ok := view["images"].([]any); !ok || len(raw) == 0 {
			t.Fatalf("explain missing images %#v", view["images"])
		}
	}
}

func TestImageEvidenceRefusesUnsafeURL(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	_, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: d.ID, ItemID: "parcel-bad-img", AutoAdvance: boolPtr(false),
		Images: []model.ImageEvidence{{URL: "file:///etc/passwd"}},
	})
	if err == nil {
		t.Fatal("expected unsafe image refusal")
	}
}

func TestPipelineSpawnsDownstreamOnce(t *testing.T) {
	f := openFactory(t)
	up := defineNamed(t, f, "upstream-dom")
	down := defineNamed(t, f, "downstream-dom")
	attach(f, up.ID)
	attach(f, down.ID)
	if _, err := f.SetPipelineLinks(up.ID, owner().ID, []model.PipelineLink{{
		ID: "to-down", DomainID: down.ID, When: "approved", FieldMap: map[string]string{"sku": "answer"},
	}}); err != nil {
		t.Fatal(err)
	}
	c := admitProposeCheck(t, f, up.ID, "item-pipe")
	if _, err := f.Decide(c.proposalID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	lineage, err := f.CaseLineage(c.caseID)
	if err != nil {
		t.Fatal(err)
	}
	edges, _ := lineage["edges"].([]model.LineageEdge)
	if len(edges) != 1 {
		t.Fatalf("lineage %#v", lineage)
	}
	if _, err := f.Decide(c.proposalID, owner().ID, "accept", "", ""); err == nil {
		t.Fatal("second decide should conflict")
	}
	again, err := f.CaseLineage(c.caseID)
	if err != nil {
		t.Fatal(err)
	}
	edges, _ = again["edges"].([]model.LineageEdge)
	if len(edges) != 1 {
		t.Fatalf("duplicate downstream %#v", again)
	}
}

func TestAddonPinMergesChecksAndUnpinDetaches(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	addon, err := f.InstallAddon(owner().ID, model.AddonPackage{
		Name: "price-checks", Version: "1.0.0", Description: "shared",
		Checks: []map[string]any{{
			"id": "sale-price-positive", "assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0},
			"action": "block", "message": "sale_price must be positive",
		}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PinAddon(owner().ID, d.ID, addon.Name, addon.Version); err == nil {
		t.Fatal("pin before review should refuse")
	}
	if _, err := f.ReviewAddon(owner().ID, addon.Name, addon.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PinAddon(owner().ID, d.ID, addon.Name, addon.Version); err != nil {
		t.Fatal(err)
	}
	got, err := f.Store.Get("domain", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfgID, _ := got["current_configuration_id"].(string)
	cfg, err := f.Store.Get("configuration", cfgID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, name := range stringSliceAny(cfg["checks"]) {
		if name == "sale-price-positive" {
			found = true
		}
	}
	if !found {
		t.Fatalf("pinned check missing from configuration %#v", cfg["checks"])
	}
	if err := f.UnpinAddon(owner().ID, d.ID, addon.Name); err != nil {
		t.Fatal(err)
	}
	got, _ = f.Store.Get("domain", d.ID)
	cfgID, _ = got["current_configuration_id"].(string)
	cfg, _ = f.Store.Get("configuration", cfgID)
	for _, name := range stringSliceAny(cfg["checks"]) {
		if name == "sale-price-positive" {
			t.Fatal("unpinned check still present")
		}
	}
}

type admitted struct {
	caseID     string
	proposalID string
}

func defineNamed(t *testing.T, f *engine.Factory, id string) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		DomainID: id, Goal: "Decide whether a synthetic parcel record is complete",
		Examples:       []map[string]any{{"id": "parcel-1"}},
		Authorities:    map[string][]string{"clerk": {"decide", "act"}, "owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		Sources: []map[string]any{{"name": "weight"}, {"name": "destination"}},
		Checks:  []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func admitProposeCheck(t *testing.T, f *engine.Factory, domainID, item string) admitted {
	t.Helper()
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: item, AutoAdvance: boolPtr(false)})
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
	return admitted{caseID: c.ID, proposalID: prop.ID}
}

func stringSliceAny(v any) []string {
	switch items := v.(type) {
	case []string:
		return items
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, item.(string))
		}
		return out
	default:
		return nil
	}
}
