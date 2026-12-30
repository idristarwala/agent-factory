package engine

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type dossierProvider struct {
	mu    sync.Mutex
	name  string
	calls int
	text  string
}

func (s *dossierProvider) Name() string { return s.name }
func (s *dossierProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if req.MaxTokens > 600 {
		return providers.Response{}, errString("token cap exceeded")
	}
	return providers.Response{Text: s.text, Usage: providers.Usage{CompletionTokens: 12}}, nil
}

type errString string

func (e errString) Error() string { return string(e) }

func TestFailureDossierAdviceAndHotPromotion(t *testing.T) {
	worker := &dossierProvider{name: "flash", text: "retry"}
	frontier := &dossierProvider{name: "frontier", text: "narrow the query"}
	escalating := NewEscalatingModel(worker, frontier, 2)
	need, promoted := escalating.RecordFailure()
	if need || promoted {
		t.Fatal("first failure should not escalate")
	}
	need, promoted = escalating.RecordFailure()
	if !need || promoted {
		t.Fatal("second failure should request advice")
	}
	dir := t.TempDir()
	f, err := Open(filepath.Join(dir, "factory.db"), worker, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.FrontierAdvisor = frontier
	dossier := BuildFailureDossier("fix late deliveries", "diff --git a/x", []string{"timeout", "timeout"})
	if dossier.Bytes > dossierByteCap {
		t.Fatal("dossier exceeded byte cap")
	}
	advice, err := f.adviseFromDossier(context.Background(), model.Domain{ID: "dom"}, dossier)
	if err != nil || advice == "" {
		t.Fatalf("advice %q %v", advice, err)
	}
	escalating.MarkAdvised()
	_, promoted = escalating.RecordFailure()
	if !promoted || !escalating.Promoted() || escalating.Provider() != frontier {
		t.Fatal("post-advice failure should hot-promote")
	}
}

func TestAsymmetricReviewHonorsTokenCap(t *testing.T) {
	frontier := &dossierProvider{name: "frontier", text: "accept"}
	dir := t.TempDir()
	f, err := Open(filepath.Join(dir, "factory.db"), frontier, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.FrontierAdvisor = frontier
	got, err := f.asymmetricReview(context.Background(), model.Domain{ID: "dom"}, "changed field qty")
	if err != nil || got != "accept" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestNoteTurnFailureAdvisesThenPromotes(t *testing.T) {
	worker := &dossierProvider{name: "flash", text: "retry"}
	frontier := &dossierProvider{name: "frontier", text: "narrow the query"}
	dir := t.TempDir()
	f, err := Open(filepath.Join(dir, "factory.db"), worker, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.FrontierAdvisor = frontier
	f.EscalationProvider = frontier
	d := model.Domain{ID: "dom", Goal: "recover", Escalation: model.EscalationConfig{Enabled: true, EscalateAfterFailures: 2, TargetModel: "frontier"}}
	c := model.Case{ID: "case-esc", DomainID: d.ID}
	fail := model.ToolTrace{ToolName: "lookup", IsError: true, Result: "timeout"}
	if advice := f.noteTurnFailure(c, d, []model.ToolTrace{fail}, fail); advice != "" {
		t.Fatal("first failure should not advise")
	}
	advice := f.noteTurnFailure(c, d, []model.ToolTrace{fail, fail}, fail)
	if advice == "" {
		t.Fatal("expected frontier advice after consecutive failures")
	}
	_ = f.noteTurnFailure(c, d, []model.ToolTrace{fail, fail, fail}, fail)
	if f.promotedWorker(c.ID) == nil {
		t.Fatal("expected hot promotion after post-advice failure")
	}
}

func TestEscalatingModelRace(t *testing.T) {
	worker := &dossierProvider{name: "flash", text: "ok"}
	frontier := &dossierProvider{name: "frontier", text: "ok"}
	escalating := NewEscalatingModel(worker, frontier, 3)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			escalating.RecordFailure()
			_ = escalating.Provider()
			_ = escalating.Promoted()
		}()
	}
	wg.Wait()
}
