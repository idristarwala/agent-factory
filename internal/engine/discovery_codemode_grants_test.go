package engine_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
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

	// 2. Empty grant list: prompt omits retail/text and script cannot access retail or text.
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

	dOff := defineDiscoveryDomain(t, fOff, model.PatternVocab{
		SliceKeys:  []string{"store_id"},
		Mechanisms: []string{"retail_signal"},
		Tools:      []string{},
	})
	_, _, err = fOff.RunDiscoverySpecialist(context.Background(), dOff, engine.InvestigationRequest{
		DomainID: dOff.ID,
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
		t.Fatalf("expected discovery prompt to omit withheld modules when Tools is empty")
	}
}
