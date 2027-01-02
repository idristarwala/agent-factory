package worker

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

// stuckModel never answers, so its investigation keeps its worker until shutdown.
type stuckModel struct{ entered chan struct{} }

func (*stuckModel) Name() string { return "stuck" }

func (s *stuckModel) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	s.entered <- struct{}{}
	<-ctx.Done()
	return providers.Response{}, ctx.Err()
}

func investigationFactory(t *testing.T, worker providers.Provider) (*engine.Factory, model.Domain) {
	t.Helper()
	root, err := engine.Open(filepath.Join(t.TempDir(), "investigations.db"), worker, clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	f := root.WithTenant(store.WithTenant(context.Background(), "tenant-a"))
	d, _, err := f.LoadDomain(filepath.Join("..", "..", "examples", "product-grouping"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, d
}

func investigate(t *testing.T, f *engine.Factory, domainID string) model.InvestigationRun {
	t.Helper()
	intake := false
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: domainID, Question: "which site costs more", Intake: &intake, Swarm: true, MaxRounds: 1, MaxWallMS: 60000,
		Measures: []string{"cost"}, GroupBy: []string{"site"},
		Records: []map[string]any{{"id": "a", "site": "x", "cost": 1}, {"id": "b", "site": "y", "cost": 2}, {"id": "c", "site": "x", "cost": 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestPoolRunsAnotherTenantsInvestigation(t *testing.T) {
	root, d := investigationFactory(t, providers.NewOffline())
	pool := New(root, 2)
	ctx, cancel := context.WithCancel(context.Background())
	pool.Start(ctx)
	defer pool.Stop()
	defer cancel()
	scoped := root.WithTenant(store.WithTenant(context.Background(), "tenant-a"))
	run := investigate(t, scoped, d.ID)
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		got, err := scoped.GetInvestigation(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == model.InvestigationCompleted {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("the investigation is %s", got.Status)
		}
	}
}

// The run belongs to the trace of the request that started it, whoever runs it.
func TestAQueuedInvestigationKeepsTheTraceOfItsRequest(t *testing.T) {
	recorder := obstest.Record(t)
	root, d := investigationFactory(t, providers.NewOffline())
	root.UseWorkerPool()
	ctx, request := obs.Start(store.WithTenant(context.Background(), "tenant-a"), "request")
	investigate(t, root.WithTenant(ctx), d.ID)
	request.End()
	pool := New(root, 2)
	pool.Start(context.Background())
	defer pool.Stop()
	for end := time.Now().Add(15 * time.Second); len(recorder.Named("investigation.run")) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the investigation never ran")
		}
	}
	run, asked := recorder.Named("investigation.run")[0], recorder.Named("request")[0]
	if run.SpanContext.TraceID() != asked.SpanContext.TraceID() || run.Parent.SpanID() != asked.SpanContext.SpanID() {
		t.Fatalf("the run is in trace %s under %s, and the request is %s in %s", run.SpanContext.TraceID(), run.Parent.SpanID(), asked.SpanContext.SpanID(), asked.SpanContext.TraceID())
	}
}

func TestInvestigationsLeaveAWorkerForCasesAndStopWithThePool(t *testing.T) {
	stuck := &stuckModel{entered: make(chan struct{}, 1000)}
	root, d := investigationFactory(t, stuck)
	scoped := root.WithTenant(store.WithTenant(context.Background(), "tenant-a"))
	pool := New(root, 2)
	advanced := make(chan string, 10)
	pool.advance = func(_ *engine.Factory, caseID, _, _ string) (model.Case, error) {
		advanced <- caseID
		return model.Case{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool.Start(ctx)
	first := investigate(t, scoped, d.ID)
	investigate(t, scoped, d.ID)
	<-stuck.entered
	if _, err := scoped.Admit(d.ID, "sku-1", nil, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-advanced:
	case <-time.After(10 * time.Second):
		t.Fatal("investigations kept every worker busy")
	}
	cancel()
	pool.Stop()
	got, err := scoped.GetInvestigation(first.ID)
	if err != nil || got.Status != model.InvestigationQueued {
		t.Fatalf("after the pool stopped the investigation is %s, %v", got.Status, err)
	}
}
