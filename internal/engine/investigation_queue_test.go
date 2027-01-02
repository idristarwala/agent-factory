package engine

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

// gatedModel holds every call until the test opens the gate or the call's context
// ends, so a test can look at investigations while they run.
type gatedModel struct {
	mu      sync.Mutex
	gate    chan struct{}
	calls   int
	entered chan struct{}
}

func newGatedModel() *gatedModel {
	return &gatedModel{gate: make(chan struct{}), entered: make(chan struct{}, 1000)}
}

func (*gatedModel) Name() string { return "gated" }

func (g *gatedModel) Complete(ctx context.Context, _ providers.Request) (providers.Response, error) {
	g.mu.Lock()
	g.calls++
	g.mu.Unlock()
	g.entered <- struct{}{}
	select {
	case <-g.gate:
		// One look at the data. An investigation in which nothing ran counts as failed.
		look := map[string]any{"sql": "SELECT site, AVG(cost) AS cost FROM records GROUP BY site"}
		return providers.Response{Parsed: map[string]any{"explore": []any{look}}}, nil
	case <-ctx.Done():
		return providers.Response{}, ctx.Err()
	}
}

func (g *gatedModel) waitForCall(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no investigation reached the model")
	}
}

func openQueue(t *testing.T, path string, worker providers.Provider) *Factory {
	t.Helper()
	f, err := Open(path, worker, clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func swarmRequest(domainID string) InvestigationRequest {
	intake := false
	var rows []map[string]any
	for i := range 24 {
		rows = append(rows, map[string]any{"id": string(rune('a' + i)), "site": []string{"x", "y"}[i%2], "cost": float64(i%2*5 + i%3)})
	}
	return InvestigationRequest{DomainID: domainID, Question: "why is one site dearer", Records: rows, Intake: &intake,
		Measures: []string{"cost"}, GroupBy: []string{"site"}, PartitionBy: []string{"site"}, Swarm: true, MaxRounds: 1, MaxWallMS: 60000}
}

func startRun(t *testing.T, f *Factory, req InvestigationRequest) model.InvestigationRun {
	t.Helper()
	run, err := f.StartInvestigation(req)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

func countRunning(t *testing.T, f *Factory, runs []model.InvestigationRun) int {
	t.Helper()
	n := 0
	for _, run := range runs {
		got, err := f.getInvestigation(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == model.InvestigationRunning {
			n++
		}
	}
	return n
}

func TestInvestigationsStayWithinTheirLimits(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MAX_INVESTIGATIONS", "3")
	t.Setenv("AGENT_FACTORY_MAX_INVESTIGATIONS_PER_TENANT", "2")
	t.Setenv("AGENT_FACTORY_MAX_QUEUED_INVESTIGATIONS", "3")
	gated := newGatedModel()
	f := openQueue(t, t.TempDir()+"/limits.db", gated)
	tenants := map[string]*Factory{}
	runs := map[string][]model.InvestigationRun{}
	for _, name := range []string{"a", "b"} {
		tenants[name] = f.WithTenant(store.WithTenant(context.Background(), name))
		d := defineWave1(t, tenants[name])
		for len(runs[name]) < 2 {
			runs[name] = append(runs[name], startRun(t, tenants[name], swarmRequest(d.ID)))
			if name == "a" {
				gated.waitForCall(t)
			}
		}
		if name == "b" {
			continue
		}
		for range 3 {
			runs[name] = append(runs[name], startRun(t, tenants[name], swarmRequest(d.ID)))
		}
		if _, err := tenants[name].StartInvestigation(swarmRequest(d.ID)); !errs.IsRateLimited(err) {
			t.Fatalf("a full queue answered %v", err)
		}
		if rows, _ := tenants[name].ListInvestigations(""); len(rows) != 5 {
			t.Fatalf("a refused investigation was saved: %d", len(rows))
		}
	}
	eventually(t, "tenant b never started", func() bool { return countRunning(t, tenants["b"], runs["b"]) == 1 })
	time.Sleep(100 * time.Millisecond)
	if a, b := countRunning(t, tenants["a"], runs["a"]), countRunning(t, tenants["b"], runs["b"]); a != 2 || b != 1 {
		t.Fatalf("%d of tenant a and %d of tenant b run at once", a, b)
	}
	close(gated.gate)
	eventually(t, "waiting investigations never ran", func() bool {
		for name, list := range runs {
			for _, run := range list {
				if got, err := tenants[name].getInvestigation(run.ID); err != nil || !investigationEnded(got) {
					return false
				}
			}
		}
		return true
	})
}

func TestAnIdempotencyKeyStartsOneInvestigation(t *testing.T) {
	gated := newGatedModel()
	f := openQueue(t, t.TempDir()+"/idem.db", gated)
	d := defineWave1(t, f)
	req := swarmRequest(d.ID)
	req.IdempotencyKey = "retry-1"
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run, err := f.StartInvestigation(req)
			if err != nil {
				t.Error(err)
			}
			ids[i] = run.ID
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("one key started several investigations: %v", ids)
		}
	}
	close(gated.gate)
	req.Wait = true
	done := startRun(t, f, req)
	if done.ID != ids[0] || !investigationEnded(done) {
		t.Fatalf("waiting on a repeated start returned %s %s", done.ID, done.Status)
	}
	calls := gated.calls
	again := startRun(t, f, req)
	if rows, _ := f.ListInvestigations(d.ID); len(rows) != 1 || again.ID != ids[0] || gated.calls != calls {
		t.Fatalf("%d runs, %d model calls after a repeat (%d before)", len(rows), gated.calls, calls)
	}
	req.Question = "something else"
	if _, err := f.StartInvestigation(req); !errs.IsConflict(err) {
		t.Fatalf("a reused key answered %v", err)
	}
}

func TestShutdownParksARunningInvestigationAndItContinues(t *testing.T) {
	path := t.TempDir() + "/shutdown.db"
	gated := newGatedModel()
	f := openQueue(t, path, gated)
	d := defineWave1(t, f)
	run := startRun(t, f, swarmRequest(d.ID))
	gated.waitForCall(t)
	started := time.Now()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("shutdown took %s", took)
	}

	open := newGatedModel()
	close(open.gate)
	f = openQueue(t, path, open)
	parked, err := f.getInvestigation(run.ID)
	if err != nil || parked.Status != model.InvestigationQueued || parked.Error != "" || parked.FinishedAt != "" {
		t.Fatalf("after shutdown: %+v, %v", parked, err)
	}
	if rounds, _ := f.Store.ListRounds(run.ID); len(rounds) != 0 {
		t.Fatalf("an unfinished round was recorded: %+v", rounds)
	}
	f.ResumeInvestigations()
	eventually(t, "the investigation did not continue", func() bool {
		got, _ := f.getInvestigation(run.ID)
		return investigationEnded(got)
	})
	if got, _ := f.getInvestigation(run.ID); got.Status != model.InvestigationCompleted {
		t.Fatalf("resumed run ended as %s: %s", got.Status, got.Error)
	}
	eventually(t, "the queued copy of the records was kept", func() bool {
		raw, _ := f.Store.Get(investigationRequestKind, run.ID)
		return raw == nil
	})
}

func TestACancelledInvestigationStopsAndIsNotQueuedAgain(t *testing.T) {
	gated := newGatedModel()
	f := openQueue(t, t.TempDir()+"/cancel.db", gated)
	d := defineWave1(t, f)
	run := startRun(t, f, swarmRequest(d.ID))
	gated.waitForCall(t)
	if _, err := f.CancelInvestigation(run.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the cancelled run kept its worker", func() bool {
		raw, _ := f.Store.Get("work", investigationWorkID(run.ID))
		return raw["status"] == "done"
	})
	if got, _ := f.getInvestigation(run.ID); got.Status != model.InvestigationCancelled {
		t.Fatalf("cancelled run is %s", got.Status)
	}
}

type panickingModel struct{}

func (panickingModel) Name() string { return "panicking" }
func (panickingModel) Complete(context.Context, providers.Request) (providers.Response, error) {
	panic("boom")
}

func TestAPanicFailsOnlyItsInvestigation(t *testing.T) {
	f := openQueue(t, t.TempDir()+"/panic.db", panickingModel{})
	d := defineWave1(t, f)
	req := swarmRequest(d.ID)
	req.Wait = true
	run, err := f.StartInvestigation(req)
	if err == nil || run.Status != model.InvestigationFailed || strings.Contains(run.Error, "boom") {
		t.Fatalf("%+v, %v", run, err)
	}
}

// Two nodes share the last slot. PostgreSQL is the case that matters, because
// SQLite runs one write at a time.
func TestInvestigationLimitHoldsAcrossNodes(t *testing.T) {
	path := t.TempDir() + "/nodes.db"
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		path = dsn
	}
	t.Setenv("AGENT_FACTORY_MAX_INVESTIGATIONS_PER_TENANT", "1")
	// A shared test database can hold leases of earlier runs.
	t.Setenv("AGENT_FACTORY_MAX_INVESTIGATIONS", "100000")
	f := openQueue(t, path, providers.NewOffline())
	f.UseWorkerPool()
	other := openQueue(t, path, providers.NewOffline())
	tenant := "nodes-" + time.Now().Format("150405.000000")
	first, second := f.WithTenant(store.WithTenant(context.Background(), tenant)), other.WithTenant(store.WithTenant(context.Background(), tenant))
	d := defineWave1(t, first)
	for range 8 {
		startRun(t, first, swarmRequest(d.ID))
	}
	var mu sync.Mutex
	claimed := 0
	var wg sync.WaitGroup
	for i := range 8 {
		node := []*Factory{first, second}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			item, err := node.ClaimAnyWork("node", 30)
			if err != nil {
				t.Error(err)
			}
			if item != nil {
				mu.Lock()
				claimed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if claimed != 1 {
		t.Fatalf("%d investigations were claimed for one slot", claimed)
	}
}

// A caller that leaves while it waits does not take the investigation with it.
func TestAnInvestigationOutlivesTheCallerThatWaitsForIt(t *testing.T) {
	gated := newGatedModel()
	f := openQueue(t, t.TempDir()+"/caller.db", gated)
	d := defineWave1(t, f)
	req := swarmRequest(d.ID)
	req.Wait = true
	ctx, leave := context.WithCancel(context.Background())
	go func() {
		<-gated.entered
		leave()
	}()
	run, err := f.StartInvestigationContext(ctx, req)
	if err != nil && ctx.Err() == nil {
		t.Fatal(err)
	}
	gated.waitForCall(t)
	close(gated.gate)
	eventually(t, "the investigation stopped with its caller", func() bool {
		got, err := f.getInvestigation(run.ID)
		return err == nil && got.Status == model.InvestigationCompleted
	})
}

// A case that is stopped takes along the open investigation it waits for.
func TestAStoppedCaseCancelsItsOpenInvestigation(t *testing.T) {
	gated := newGatedModel()
	f := openQueue(t, t.TempDir()+"/case.db", gated)
	d := defineWave1(t, f)
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		<-gated.entered
		stop()
	}()
	run, err := f.StartDatasetInvestigation(ctx, d.ID, "why", map[string][]map[string]any{"sales": {{"id": "a", "cost": 1}}})
	if err == nil {
		t.Fatal("a stopped investigation reported success")
	}
	got, err := f.getInvestigation(run.ID)
	if err != nil || got.Status != model.InvestigationCancelled {
		t.Fatalf("the investigation is %s, %v", got.Status, err)
	}
}

// A cancel can arrive after a worker has checked for one and before it saves.
func TestALateSaveDoesNotUndoACancel(t *testing.T) {
	path := t.TempDir() + "/late.db"
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		path = dsn
	}
	f := openQueue(t, path, providers.NewOffline())
	f.UseWorkerPool()
	d := defineWave1(t, f)
	for _, status := range []string{model.InvestigationRunning, model.InvestigationCompleted, model.InvestigationFailed} {
		stale := startRun(t, f, swarmRequest(d.ID))
		f.SaveHook = func(kind, id string) error {
			if kind == "investigation_run" && id == stale.ID {
				f.SaveHook = nil
				_, err := f.CancelInvestigation(id)
				return err
			}
			return nil
		}
		stale.Status, stale.State = status, status
		if got, err := f.saveRun(stale); err != nil || got.Status != model.InvestigationCancelled {
			t.Errorf("saving %s over a cancel returned %s, %v", status, got.Status, err)
		}
		if got, err := f.getInvestigation(stale.ID); err != nil || got.Status != model.InvestigationCancelled || !got.CancelRequested {
			t.Errorf("after a late save of %s the run is %s, %v", status, got.Status, err)
		}
	}
}

// openModel asks for a tool once, at a price, and then waits for its context or
// answers, as told.
type openModel struct {
	mu      sync.Mutex
	calls   int
	wait    bool
	waiting chan struct{}
}

func (*openModel) Name() string { return "open" }

func (m *openModel) Complete(ctx context.Context, _ providers.Request) (providers.Response, error) {
	m.mu.Lock()
	m.calls++
	calls, wait := m.calls, m.wait
	m.mu.Unlock()
	usage := providers.Usage{TotalTokens: 700, CostUSD: 0.01}
	if calls == 1 {
		return providers.Response{Usage: usage, ToolCalls: []providers.ToolCall{{ID: "1", Function: providers.ToolCallFunction{Name: "list_tables", Arguments: "{}"}}}}, nil
	}
	if wait {
		close(m.waiting)
		<-ctx.Done()
		return providers.Response{}, ctx.Err()
	}
	return providers.Response{Usage: usage, Text: `{"findings":[]}`, Parsed: map[string]any{"findings": []any{}}}, nil
}

func openRequest(domainID string) InvestigationRequest {
	req := swarmRequest(domainID)
	req.Swarm, req.PartitionBy, req.MaxRounds, req.OpenEnded = false, nil, 0, true
	return req
}

func TestAnInterruptedOpenInvestigationKeepsWhatItSpent(t *testing.T) {
	path := t.TempDir() + "/open.db"
	worker := &openModel{wait: true, waiting: make(chan struct{})}
	f := openQueue(t, path, worker)
	d := defineWave1(t, f)
	run := startRun(t, f, openRequest(d.ID))
	<-worker.waiting
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	second := openQueue(t, path, &openModel{calls: 1})
	if got, err := second.getInvestigation(run.ID); err != nil || got.Status != model.InvestigationQueued || got.TokensUsed != 700 {
		t.Fatalf("after the shutdown the run is %s with %d tokens, %v", got.Status, got.TokensUsed, err)
	}
	second.ResumeInvestigations()
	eventually(t, "the run never finished", func() bool {
		got, err := second.getInvestigation(run.ID)
		return err == nil && got.Status == model.InvestigationCompleted && got.TokensUsed == 1400
	})
}

func TestCancellingARunningOpenInvestigationSticks(t *testing.T) {
	worker := &openModel{wait: true, waiting: make(chan struct{})}
	f := openQueue(t, t.TempDir()+"/open-cancel.db", worker)
	d := defineWave1(t, f)
	run := startRun(t, f, openRequest(d.ID))
	<-worker.waiting
	if _, err := f.CancelInvestigation(run.ID); err != nil {
		t.Fatal(err)
	}
	f.StopInvestigations()
	if got, err := f.getInvestigation(run.ID); err != nil || got.Status != model.InvestigationCancelled {
		t.Fatalf("the cancelled run is %s, %v", got.Status, err)
	}
}

func TestAResumedInvestigationKeepsItsWholeRequest(t *testing.T) {
	path := t.TempDir() + "/whole.db"
	worker := &openModel{wait: true, waiting: make(chan struct{})}
	f := openQueue(t, path, worker)
	d := defineWave1(t, f)
	// Intake only waits for a person outside autonomous mode.
	d.GovernanceMode = model.GovernanceHybrid
	if err := f.save("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	check := func(f *Factory, run model.InvestigationRun, question string) {
		t.Helper()
		got := f.investigationRequest(run)
		if !got.OpenEnded || got.ModelSeed != 7 || strings.Join(got.HiddenColumns, ",") != "site" || len(got.Records) != 24 || got.Question != question {
			t.Fatalf("resumed with %+v", got)
		}
	}
	req := openRequest(d.ID)
	req.ModelSeed, req.HiddenColumns = 7, []string{"site"}
	interrupted := startRun(t, f, req)
	<-worker.waiting
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	second := openQueue(t, path, &openModel{calls: 1})
	check(second, interrupted, req.Question)

	intake := true
	req.Intake = &intake
	paused := startRun(t, second, req)
	if paused.Status != "waiting_for_intake" {
		t.Fatalf("the run is %s", paused.Status)
	}
	paused.Question = "the confirmed goal"
	check(second, paused, "the confirmed goal")
}
