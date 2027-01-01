package decide_test

import (
	"encoding/json"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func TestPersonRequiredWinsOverStandingPermission(t *testing.T) {
	for _, mode := range []string{model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		f := openFactory(t)
		d, _, err := f.Define(engine.DefineInput{
			Goal: "Route a synthetic record", CaseDefinition: "record",
			Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
			People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
			AnswerFields: []model.AnswerField{
				{Name: "kind", Type: "enum", Required: true, Enum: []string{"rule", "judgment"}},
			},
			AllowedActions: []string{"record"}, Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
			Sources: []map[string]any{{"name": "kind"}}, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
			RandomReviewRate: engine.Float64Ptr(-1), GovernanceMode: mode,
			PersonRequired: &model.PersonRequired{
				Modes: []string{model.GovernanceHybrid, model.GovernanceHumanGoverned},
				When:  map[string]any{"field": "kind", "op": "eq", "value": "judgment"},
			},
			OfflineRules: []map[string]any{{
				"when": "default", "fields": map[string]any{"kind": "judgment"},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		src := source.NewMemory()
		src.Put("rec-1", source.Lookup{Name: "kind", Status: model.EvidencePresent, Value: "judgment", Sensitivity: model.SensitivityInternal})
		f.RegisterSource(d.ID, src)
		if _, err := f.GrantStanding("owner-1", d.ID, "record", "decide", 1, 99, 0, "", 1); err != nil {
			t.Fatal(err)
		}
		c, err := f.Admit(d.ID, "rec-1", nil, "")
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
		raw, err := f.Store.Get("case", c.ID)
		if err != nil || raw == nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(raw)
		var got model.Case
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatal(err)
		}
		if got.Condition != model.CaseWaitingForPerson {
			t.Fatalf("%s standing permission skipped person_required: %s", mode, got.Condition)
		}
	}
}

func TestPersonRequiredKeepsAutonomousInReview(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Route a synthetic record", CaseDefinition: "record",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AnswerFields: []model.AnswerField{
			{Name: "kind", Type: "enum", Required: true, Enum: []string{"rule", "judgment"}},
		},
		AllowedActions: []string{"record"}, Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "kind"}}, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1), GovernanceMode: model.GovernanceAutonomous,
		PersonRequired: &model.PersonRequired{
			When: map[string]any{"field": "kind", "op": "eq", "value": "judgment"},
		},
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"kind": "judgment"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("rec-auto", source.Lookup{Name: "kind", Status: model.EvidencePresent, Value: "judgment", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, err := f.Admit(d.ID, "rec-auto", nil, "")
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
	raw, err := f.Store.Get("case", c.ID)
	if err != nil || raw == nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(raw)
	var got model.Case
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if got.Condition != model.CaseWaitingForPerson {
		t.Fatalf("autonomous case left the review queue without a decision: %s", got.Condition)
	}
	if got.DecisionID != "" {
		t.Fatalf("autonomous case recorded a decision without a person or permission: %s", got.DecisionID)
	}
}

func TestPersonRequiredRefusesStandingDecision(t *testing.T) {
	for _, mode := range []string{model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		f := openFactory(t)
		d, _, err := f.Define(engine.DefineInput{
			Goal: "Route a synthetic record", CaseDefinition: "record",
			Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
			People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
			AnswerFields: []model.AnswerField{
				{Name: "kind", Type: "enum", Required: true, Enum: []string{"rule", "judgment"}},
			},
			AllowedActions: []string{"record"}, Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
			Sources: []map[string]any{{"name": "kind"}}, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
			RandomReviewRate: engine.Float64Ptr(-1), GovernanceMode: mode,
			PersonRequired: &model.PersonRequired{
				When: map[string]any{"field": "kind", "op": "eq", "value": "judgment"},
			},
			OfflineRules: []map[string]any{{
				"when": "default", "fields": map[string]any{"kind": "judgment"},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		src := source.NewMemory()
		src.Put("rec-decide", source.Lookup{Name: "kind", Status: model.EvidencePresent, Value: "judgment", Sensitivity: model.SensitivityInternal})
		f.RegisterSource(d.ID, src)
		perm, err := f.GrantStanding("owner-1", d.ID, "record", "decide", 1, 99, 0, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		c, err := f.Admit(d.ID, "rec-decide", nil, "")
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
		if _, err := f.Decide(prop.ID, "", "accept", "", perm.ID); err == nil {
			t.Fatalf("%s standing permission decided a person_required case", mode)
		}
	}
}

func TestPersonRequiredUnparsedEarlierAnswerWaits(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Route a synthetic record", CaseDefinition: "record",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AnswerFields: []model.AnswerField{
			{Name: "kind", Type: "enum", Required: true, Enum: []string{"rule", "judgment"}},
		},
		AllowedActions: []string{"record"}, Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "kind"}}, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1), GovernanceMode: model.GovernanceHybrid,
		PersonRequired: &model.PersonRequired{
			When: map[string]any{"field": "kind", "op": "eq", "value": "judgment"},
		},
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"kind": "rule"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("rec-before", source.Lookup{Name: "kind", Status: model.EvidencePresent, Value: "rule", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	if _, err := f.GrantStanding("owner-1", d.ID, "record", "decide", 1, 99, 0, "", 1); err != nil {
		t.Fatal(err)
	}
	c, err := f.Admit(d.ID, "rec-before", nil, "")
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
	raw, err := f.Store.Get("proposal", prop.ID)
	if err != nil || raw == nil {
		t.Fatal(err)
	}
	raw["answer_before_lessons"] = map[string]any{}
	raw["fields_before_lessons"] = []any{}
	if err := f.Store.Put("proposal", prop.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	stored, err := f.Store.Get("case", c.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(stored)
	var got model.Case
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if got.Condition != model.CaseWaitingForPerson {
		t.Fatalf("unparsed earlier answer skipped the person: %s", got.Condition)
	}
}

func TestPersonRequiredUnknownConditionWaits(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Route a synthetic record", CaseDefinition: "record",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AnswerFields: []model.AnswerField{
			{Name: "kind", Type: "enum", Required: true, Enum: []string{"rule", "judgment"}},
			{Name: "other_kind", Type: "string", Required: false},
		},
		AllowedActions: []string{"record"}, Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "kind"}}, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1), GovernanceMode: model.GovernanceHybrid,
		PersonRequired: &model.PersonRequired{
			When: map[string]any{"left": "kind", "op": "eq", "right": "other_kind"},
		},
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"kind": "judgment"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("rec-unknown", source.Lookup{Name: "kind", Status: model.EvidencePresent, Value: "judgment", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	if _, err := f.GrantStanding("owner-1", d.ID, "record", "decide", 1, 99, 0, "", 1); err != nil {
		t.Fatal(err)
	}
	c, err := f.Admit(d.ID, "rec-unknown", nil, "")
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
	stored, err := f.Store.Get("case", c.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(stored)
	var got model.Case
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if got.Condition != model.CaseWaitingForPerson {
		t.Fatalf("unknown person_required condition skipped the person: %s", got.Condition)
	}
}
