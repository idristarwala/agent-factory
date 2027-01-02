package engine_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

type captureGrantProvider struct {
	mu           sync.Mutex
	instructions []string
	script       string
	used         bool
}

func (p *captureGrantProvider) Name() string { return "capture-grant" }

func (p *captureGrantProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if req.Purpose != "discovery_specialist" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	p.instructions = append(p.instructions, req.Instructions)
	if !p.used {
		p.used = true
		plan := map[string]any{
			"kind":       "starlark",
			"starlark":   p.script,
			"measure":    "sales",
			"mechanism":  "retail_signal",
			"slice_keys": []string{"store_id"},
		}
		body, _ := json.Marshal(plan)
		return providers.Response{Text: string(body), Parsed: plan}, nil
	}
	return providers.Response{Text: `{"findings":[]}`, Parsed: map[string]any{"findings": []any{}}}, nil
}

type countingEmbedder struct {
	mu    sync.Mutex
	calls int
}

func (e *countingEmbedder) Embed(text string) ([]float64, error) {
	e.mu.Lock()
	e.calls++
	e.mu.Unlock()
	if strings.Contains(text, "zipper") {
		return []float64{1, 0, 0}, nil
	}
	return []float64{0, 1, 0}, nil
}

func TestDiscoveryWiresStewardModuleGrantsAndEmbedder(t *testing.T) {
	starlarkScript := `
ss = retail.safety_stock(10.0, 2.0, 3.0)
tc = text.theme_clusters(["broken zipper jacket", "zipper jammed coat", "late delivery box", "late carrier drop"], k=2)
result = [{"mechanism": "retail_signal", "slice": {"store_id": "S1"}, "measure": "sales", "support": 6, "effect": ss["reorder_point"]}] if tc["source"] == "embedder" else []
`
	// 1. Granted retail + text + Factory.Embedder: prompt names them and script uses embedder.
	prov := &captureGrantProvider{script: starlarkScript}
	f, err := engine.Open(filepath.Join(t.TempDir(), "grants-on.db"), prov, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	f.Provider = prov
	f.Roles.Worker = prov
	emb := &countingEmbedder{}
	f.SetEmbedder(emb)

	d := defineDiscoveryDomain(t, f, model.PatternVocab{
		SliceKeys:  []string{"store_id"},
		Mechanisms: []string{"retail_signal"},
		Tools:      []string{"stats", "retail", "text"},
	})
	records := make([]map[string]any, 0, 24)
	for i := 0; i < 12; i++ {
		records = append(records,
			map[string]any{"store_id": "S1", "sales": 100.0 + float64(i%3)},
			map[string]any{"store_id": "S2", "sales": 10.0 + float64(i%3)},
		)
	}
	_, _, err = f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{
		DomainID: d.ID,
		Question: "Find retail signals",
		Measures: []string{"sales"},
		GroupBy:  []string{"store_id"},
	}, records, "all")
	if err != nil {
		t.Fatalf("RunDiscoverySpecialist (granted): %v", err)
	}
	if emb.calls == 0 {
		t.Fatalf("expected Factory.Embedder to be invoked by discovery Starlark text.theme_clusters")
	}
	prov.mu.Lock()
	gotPrompt := strings.Join(prov.instructions, "\n")
	prov.mu.Unlock()
	if !strings.Contains(gotPrompt, "retail") || !strings.Contains(gotPrompt, "text") {
		t.Fatalf("expected discovery prompt to list granted retail and text modules")
	}

	// 2. Empty CodeMode.GrantedModules survives save+reload and withholds all modules.
	provOff := &captureGrantProvider{script: starlarkScript}
	fOff, err := engine.Open(filepath.Join(t.TempDir(), "grants-off.db"), provOff, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fOff.Close() }()
	fOff.Provider = provOff
	fOff.Roles.Worker = provOff
	embOff := &countingEmbedder{}
	fOff.SetEmbedder(embOff)

	dOff, _, err := fOff.Define(engine.DefineInput{
		Goal: "discover", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		CodeMode:         model.CodeModeConfig{Enabled: true, GrantedModules: []string{}},
		PatternVocab:     model.PatternVocab{SliceKeys: []string{"store_id"}, Mechanisms: []string{"retail_signal"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Reload from the store so JSON round-trip of empty [] vs null is tested.
	reloaded, err := store.GetTyped[model.Domain](fOff.Store, "domain", dOff.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.CodeMode.GrantedModules == nil || len(reloaded.CodeMode.GrantedModules) != 0 {
		t.Fatalf("expected non-nil empty GrantedModules after store reload, got %#v", reloaded.CodeMode.GrantedModules)
	}
	_, _, err = fOff.RunDiscoverySpecialist(context.Background(), reloaded, engine.InvestigationRequest{
		DomainID: reloaded.ID,
		Question: "Find retail signals without grants",
		Measures: []string{"sales"},
		GroupBy:  []string{"store_id"},
	}, records, "all")
	if err != nil {
		t.Fatalf("RunDiscoverySpecialist (withheld): %v", err)
	}
	if embOff.calls != 0 {
		t.Fatalf("expected Factory.Embedder NOT to run when text module is withheld, got %d calls", embOff.calls)
	}
	provOff.mu.Lock()
	offPrompt := strings.Join(provOff.instructions, "\n")
	provOff.mu.Unlock()
	if strings.Contains(offPrompt, "retail, text") || strings.Contains(offPrompt, "the stats,") {
		t.Fatalf("expected discovery prompt to omit withheld modules when GrantedModules is empty")
	}

	// 3. Domain with only investigation tools in PatternVocab.Tools (as steward builds)
	// must NOT lose stats/pattern/retail/text modules.
	provInv := &captureGrantProvider{script: starlarkScript}
	fInv, err := engine.Open(filepath.Join(t.TempDir(), "grants-inv.db"), provInv, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fInv.Close() }()
	fInv.Provider = provInv
	fInv.Roles.Worker = provInv
	embInv := &countingEmbedder{}
	fInv.SetEmbedder(embInv)

	dInv := defineDiscoveryDomain(t, fInv, model.PatternVocab{
		SliceKeys:  []string{"store_id"},
		Mechanisms: []string{"retail_signal"},
		Tools:      []string{"query_sql", "run_script", "compare_records"},
	})
	_, _, err = fInv.RunDiscoverySpecialist(context.Background(), dInv, engine.InvestigationRequest{
		DomainID: dInv.ID,
		Question: "Steward-built investigation domain keeps default modules",
		Measures: []string{"sales"},
		GroupBy:  []string{"store_id"},
	}, records, "all")
	if err != nil {
		t.Fatalf("RunDiscoverySpecialist (steward-built): %v", err)
	}
	if embInv.calls == 0 {
		t.Fatalf("expected steward-built domain with only investigation tools to keep built-in modules")
	}
	provInv.mu.Lock()
	invPrompt := strings.Join(provInv.instructions, "\n")
	provInv.mu.Unlock()
	if !strings.Contains(invPrompt, "stats") || !strings.Contains(invPrompt, "pattern") {
		t.Fatalf("expected steward-built domain prompt to keep stats and pattern, got %q", invPrompt)
	}

	// 4. run_script in investigate.Session enforces GrantedModules.
	data, err := investigate.OpenRecords(map[string][]map[string]any{"records": records})
	if err != nil {
		t.Fatal(err)
	}
	sess := &investigate.Session{
		Data:    data,
		Budget:  &investigate.Budget{MaxCalls: 8},
		Limits:  investigate.Limits{GrantedModules: []string{"stats"}},
		Granted: []string{investigate.ToolRunScript},
	}
	if _, err := sess.Call(context.Background(), investigate.ToolRunScript, map[string]any{
		"script": `result = retail.safety_stock(10.0, 2.0, 3.0)`,
	}); err == nil {
		t.Fatalf("expected investigate run_script to refuse ungranted retail module")
	}
	if _, err := sess.Call(context.Background(), investigate.ToolRunScript, map[string]any{
		"script": `result = stats.mean([1, 2, 3])`,
	}); err != nil {
		t.Fatalf("expected investigate run_script to allow granted stats module, got %v", err)
	}

	// 5. Domain loader refuses unknown module names in CodeMode.GrantedModules.
	badDef := &domains.Domain{
		ID: "bad-grants", Version: "0.1.0", Goal: "test", CaseDefinition: "row",
		AllowedAnswers: []string{"yes", "no"}, Risk: "low", HMax: 0.05, SpendingLimit: 10, ExpertTimeLimit: 10,
		Authorities: map[string][]string{"owner": {"decide"}},
		Sources:     []map[string]any{{"name": "x"}},
		Checks:      []map[string]any{{"name": "format"}},
		CodeMode:    model.CodeModeConfig{Enabled: true, GrantedModules: []string{"stats", "nope"}},
	}
	if err := domains.ValidateDefinition(badDef); err == nil || !strings.Contains(err.Error(), "code_mode.granted_modules") {
		t.Fatalf("expected ValidateDefinition to refuse unknown granted module, got %v", err)
	}

	// 6. CodeModeConfig.GrantedModules uses omitzero: nil is omitted, [] is written.
	nilRaw, err := json.Marshal(model.CodeModeConfig{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(nilRaw), "granted_modules") {
		t.Fatalf("expected nil GrantedModules to be omitted from JSON, got %s", string(nilRaw))
	}
	emptyRaw, err := json.Marshal(model.CodeModeConfig{Enabled: true, GrantedModules: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(emptyRaw), `"granted_modules":[]`) {
		t.Fatalf("expected empty GrantedModules to serialize as [], got %s", string(emptyRaw))
	}
}

func TestModuleOnlyPatternVocabToolsKeepsInvestigationAndForecastTools(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "mod-only.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	emb := &countingEmbedder{}
	f.SetEmbedder(emb)

	d := defineDiscoveryDomain(t, f, model.PatternVocab{
		Tasks:      []string{"investigation", "forecasting"},
		Tools:      []string{"retail", "text"},
		SliceKeys:  []string{"store_id"},
		Mechanisms: []string{"retail_signal"},
	})
	records := []map[string]any{
		{"store_id": "S1", "sales": 100.0},
		{"store_id": "S2", "sales": 10.0},
	}
	// Run an open investigation: naming only [retail, text] must NOT switch off
	// investigation tools like run_script, and run_script must enforce [retail, text]
	// (allowing retail/text + embedder, refusing ungranted stats).
	runScriptProv := &openInvestigateScriptProvider{}
	f.Provider = runScriptProv
	f.Roles.Worker = runScriptProv
	run, err := f.StartDatasetInvestigation(context.Background(), d.ID, "Check retail module in run_script", map[string][]map[string]any{"records": records})
	if err != nil {
		t.Fatalf("StartDatasetInvestigation: %v", err)
	}
	if run.Status == model.InvestigationFailed {
		t.Fatalf("expected open investigation to succeed when PatternVocab.Tools names only modules, got error: %s", run.Error)
	}
	if emb.calls == 0 {
		t.Fatalf("expected Factory.Embedder to be invoked via run_script")
	}
	if !runScriptProv.sawStatsRefused {
		t.Fatalf("expected ungranted stats module to be refused inside run_script")
	}
}

type openInvestigateScriptProvider struct {
	step            int
	sawStatsRefused bool
}

func (p *openInvestigateScriptProvider) Name() string { return "open-inv-script" }

func (p *openInvestigateScriptProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	// Check prior tool result for stats refusal.
	for _, msg := range req.Messages {
		if strings.Contains(msg.Content, "undefined: stats") {
			p.sawStatsRefused = true
		}
	}
	p.step++
	switch p.step {
	case 1:
		return providers.Response{
			ToolCalls: []providers.ToolCall{{
				ID:   "call-1",
				Type: "function",
				Function: providers.ToolCallFunction{
					Name:      investigate.ToolRunScript,
					Arguments: `{"script":"result = stats.mean([1, 2, 3])"}`,
				},
			}},
		}, nil
	case 2:
		return providers.Response{
			ToolCalls: []providers.ToolCall{{
				ID:   "call-2",
				Type: "function",
				Function: providers.ToolCallFunction{
					Name:      investigate.ToolRunScript,
					Arguments: `{"script":"result = text.theme_clusters([\"broken zipper\", \"zipper jammed\", \"late box\", \"late drop\"], k=2)"}`,
				},
			}},
		}, nil
	default:
		return providers.Response{Text: `{"answer":"done","findings":[]}`}, nil
	}
}
