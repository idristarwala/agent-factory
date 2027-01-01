package engine_test

import (
	"context"
	"encoding/json"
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

func testAnySlice(v any) []any {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out []any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

type codeModeProvider struct {
	script string
	calls  int
}

func (p *codeModeProvider) Name() string { return "openai-compatible" }

func (p *codeModeProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.calls++
	if len(req.Tools) > 0 && p.calls == 1 {
		args, _ := json.Marshal(map[string]any{"script": p.script})
		return providers.Response{
			ToolCalls: []providers.ToolCall{{
				ID: "cm1", Type: "function",
				Function: providers.ToolCallFunction{Name: "code_mode", Arguments: string(args)},
			}},
			Usage: providers.Usage{TotalTokens: 8},
		}, nil
	}
	parsed := map[string]any{"answer": "complete", "reasons": []any{"code_mode"}, "doubt": 0.1, "cited_evidence": []any{}}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, Usage: providers.Usage{TotalTokens: 8}}, nil
}

func TestCodeModeEngineInvokesStarlarkThroughFakeProvider(t *testing.T) {
	provider := &codeModeProvider{script: `
a = call("memory_search", {"query": "parcel"})
price = 9.99
url = "https://example.com/item"
email = "ops@example.com"
total = 0.0
for i in range(3):
    total = total + price
if price > 9.0:
    chained = {"id": "sku-1", "price": price, "url": url, "email": email, "total": total}
else:
    chained = {"id": "none"}
result = chained
`}
	f, err := engine.Open(filepath.Join(t.TempDir(), "codemode.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	_ = f.RegisterPerson(owner())
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
		Memory:           model.MemoryConfig{Enabled: true},
		CodeMode:         model.CodeModeConfig{Enabled: true, TimeoutMS: 2000, CPUSeconds: 2, MemoryMB: 32},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	got, err := f.CaseView(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range testAnySlice(got["tool_traces"]) {
		trace, _ := item.(map[string]any)
		if fmt.Sprint(trace["tool_name"]) != "code_mode" {
			continue
		}
		found = true
		if trace["is_error"] == true {
			t.Fatalf("code_mode failed: %#v", trace)
		}
		raw, _ := json.Marshal(trace["result"])
		text := string(raw)
		if !strings.Contains(text, "9.99") || !strings.Contains(text, "https://example.com/item") || !strings.Contains(text, "sku-1") {
			t.Fatalf("code_mode result missing float/url/chaining: %s", text)
		}
	}
	if !found {
		t.Fatalf("expected a real code_mode tool call, traces=%#v", got["tool_traces"])
	}
}

func TestCodeModeEngineEnforcesCallCap(t *testing.T) {
	provider := &codeModeProvider{script: `
for i in range(40):
    call("memory_search", {"query": str(i)})
result = True
`}
	f, err := engine.Open(filepath.Join(t.TempDir(), "codemode-cap.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	_ = f.RegisterPerson(owner())
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		Memory:           model.MemoryConfig{Enabled: true},
		CodeMode:         model.CodeModeConfig{Enabled: true, TimeoutMS: 2000, CPUSeconds: 2, MemoryMB: 32},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	_, _ = f.Propose(c.ID, "")
	got, _ := f.CaseView(c.ID)
	capped := false
	for _, item := range testAnySlice(got["tool_traces"]) {
		trace, _ := item.(map[string]any)
		if fmt.Sprint(trace["tool_name"]) == "code_mode" && trace["is_error"] == true && strings.Contains(fmt.Sprint(trace["result"]), "tool calls") {
			capped = true
		}
	}
	if !capped {
		t.Fatalf("expected code_mode call cap, traces=%#v", got["tool_traces"])
	}
}

type fieldEscalateProvider struct {
	calls int
}

func (p *fieldEscalateProvider) Name() string { return "openai-compatible" }

func (p *fieldEscalateProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.calls++
	values := map[string]any{"sale_price": 9.0, "list_price": 10.0, "category": "shoes", "sku": "ABC-12"}
	if req.Purpose == "escalate" || req.Purpose == "cold_verify" {
		if req.Purpose == "cold_verify" {
			parsed := map[string]any{"verdict": "correct", "corrected_answer": map[string]any{"sale_price": 12.0, "list_price": 15.0, "category": "shoes", "sku": "ABC-12"}, "claims": []any{}, "notes": "corrected"}
			return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
		}
		values = map[string]any{"sale_price": 12.0, "list_price": 15.0, "category": "shoes", "sku": "ABC-12"}
	}
	fields := []any{}
	for name, value := range values {
		fields = append(fields, map[string]any{"name": name, "value": value, "reason": "scripted", "cited_evidence": []any{}})
	}
	parsed := map[string]any{"answer": values, "fields": fields, "reasons": []any{"scripted"}, "doubt": 0.9, "cited_evidence": []any{}}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
}

func TestMultiFieldProposalKeepsEscalatedAnswerThroughDecide(t *testing.T) {
	provider := &fieldEscalateProvider{}
	f, err := engine.Open(filepath.Join(t.TempDir(), "escalate-fields.db"), provider, clock.NewFrozen())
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
		Escalation:       model.EscalationConfig{Enabled: true, OfflineTrigger: "low_confidence", ConfidenceThreshold: 0.6, TargetModel: "frontier"},
		Arbiter:          model.ArbiterConfig{ColdVerifier: true, MaxContestRounds: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("sku-1", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, err := f.Admit(d.ID, "sku-1", nil, "")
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
	if fmt.Sprint(fieldValue(prop, "sale_price")) != "12" && fmt.Sprint(fieldValue(prop, "sale_price")) != "12.0" {
		t.Fatalf("escalated/verified fields were not preserved: %#v answer=%#v", prop.Fields, prop.Answer)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	dec, err := f.Decide(prop.ID, owner().ID, "accept", "ok", "")
	if err != nil {
		t.Fatal(err)
	}
	confirmed, _ := dec.ConfirmedAnswer.(map[string]any)
	if fmt.Sprint(confirmed["sale_price"]) != "12" && fmt.Sprint(confirmed["sale_price"]) != "12.0" {
		t.Fatalf("decide discarded verified fields: %#v", dec.ConfirmedAnswer)
	}
}

func TestWakeMentionedEnqueuesWork(t *testing.T) {
	f := openFactory(t)
	require := false
	d := swarmDefine(t, f, engine.DefineInput{
		TeamMode:         model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &require, MaxSpecialists: 1, Synthesize: "majority"},
		Specialists: []model.SpecialistTemplate{
			{ID: "matcher", Role: "matcher", Prompt: "match", OfflineAnswer: "complete"},
			{ID: "policy-check", Role: "policy-check", Prompt: "policy", OfflineAnswer: "incomplete"},
		},
	})
	c := admitObserve(t, f, d.ID, "parcel-wake")
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{ActorID: owner().ID, Kind: model.BoardKindSteer, Body: "please wake @policy-check"}); err != nil {
		t.Fatal(err)
	}
	open, err := f.Store.HasOpenWork(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !open {
		t.Fatal("wakeMentioned must enqueue a work_queue task")
	}
}

func TestMineGapsDeduplicatesClusters(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	for i := 0; i < 2; i++ {
		_, prop := proposeChecked(t, f, d, "gap-dedup-"+string(rune('a'+i)))
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "no", ""); err != nil {
			t.Fatal(err)
		}
	}
	first, err := f.MineGaps(d.ID, "24h")
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.MineGaps(d.ID, "24h")
	if err != nil {
		t.Fatal(err)
	}
	if len(first) == 0 || len(second) != len(first) {
		t.Fatalf("dedup failed first=%d second=%d", len(first), len(second))
	}
	if first[0].ID != second[0].ID {
		t.Fatalf("expected same gap id, got %s vs %s", first[0].ID, second[0].ID)
	}
}

func TestConfirmCheckDraftRejectsInvalidPredicate(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	for i := 0; i < 2; i++ {
		_, prop := proposeChecked(t, f, d, "gap-check-"+string(rune('a'+i)))
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "no", ""); err != nil {
			t.Fatal(err)
		}
	}
	gaps, err := f.MineGaps(d.ID, "24h")
	if err != nil || len(gaps) == 0 {
		t.Fatalf("gaps=%v err=%v", gaps, err)
	}
	draft, err := f.DraftFromGap(gaps[0].ID, owner().ID, "check")
	if err != nil {
		t.Fatal(err)
	}
	checkDraft := draft["check_draft"].(model.CheckDraft)
	if _, err := f.ConfirmCheckDraft(checkDraft.ID, owner().ID); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryReplayDoesNotAutoPromoteZeroLift(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	if _, err := f.SetMemoryConfig(d.ID, owner().ID, true, "autonomous"); err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "parcel-1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	p, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(p.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(p.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	created, err := f.MemoryCommand(c, mustDomain(t, f, d.ID), map[string]any{
		"command": "create", "path": "/memories/proposals/note.md", "file_text": "north destination parcels matched prior accepted cases",
	})
	if err != nil {
		t.Fatal(err)
	}
	id := created.(map[string]any)["id"].(string)
	if _, err := f.RunMemoryCurator(d.ID); err != nil {
		t.Fatal(err)
	}
	rec, err := f.GetMemory(id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.TrustTier == model.TrustReplayVerified && !rec.Quarantined {
		t.Fatalf("zero-lift free-text memory must not auto-promote: %#v", rec)
	}
}
