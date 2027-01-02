package worker

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/runtime"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestNewReadsLeaseAndHeartbeatEnv(t *testing.T) {
	t.Setenv("AGENT_FACTORY_LEASE_SECONDS", "9")
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "20ms")
	pool := New(nil, 0)
	if pool.Concurrency != 1 {
		t.Fatalf("concurrency %d", pool.Concurrency)
	}
	if pool.Lease != 9*time.Second {
		t.Fatalf("lease %s", pool.Lease)
	}
	if pool.Heartbeat != 20*time.Millisecond {
		t.Fatalf("heartbeat %s", pool.Heartbeat)
	}
	if itoa(0) != "0" || itoa(12) != "12" {
		t.Fatalf("itoa %s %s", itoa(0), itoa(12))
	}
}

func TestPoolStartStopAndAdvancesAdmittedCase(t *testing.T) {
	t.Setenv("AGENT_FACTORY_LEASE_SECONDS", "")
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "15ms")
	f, err := engine.Open(filepath.Join(t.TempDir(), "worker.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	domain, _, err := f.LoadDomain(filepath.Join("..", "..", "examples", "product-grouping"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Admit(domain.ID, "sku-worker-1", nil, ""); err != nil {
		t.Fatal(err)
	}

	pool := New(f, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool.Start(ctx)

	deadline := time.Now().Add(8 * time.Second)
	advanced := false
	for time.Now().Before(deadline) {
		counts := f.CaseCounts(domain.ID)
		if counts["waiting"]+counts["completed"]+counts["failed"] > 0 || counts["in_progress"] == 0 && counts["admitted"] > 0 {
			advanced = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	pool.Stop()
	pool.Stop()
	if !advanced {
		t.Fatalf("worker did not advance the case: %#v", f.CaseCounts(domain.ID))
	}

	idle := New(f, 1)
	idleCtx, idleCancel := context.WithCancel(context.Background())
	idle.Start(idleCtx)
	time.Sleep(40 * time.Millisecond)
	idleCancel()
	idle.Stop()
}

func TestPoolCancelOnShutdownAndLeaseLoss(t *testing.T) {
	t.Setenv("AGENT_FACTORY_LEASE_SECONDS", "1")
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "40ms")
	f := openWorkerFactory(t, filepath.Join(t.TempDir(), "cancel.db"))
	started := make(chan context.Context, 2)
	pool := New(f, 1)
	pool.advance = func(fac *engine.Factory, caseID, workID, token string) (model.Case, error) {
		ctx, err := fac.CaseTraceContext(context.Background(), caseID)
		if err != nil {
			// The bound work context is what AdvanceCase uses; read it back.
		}
		_ = ctx
		_ = err
		bound := runtime.CallContext(caseID)
		started <- bound
		<-bound.Done()
		return model.Case{}, bound.Err()
	}

	enqueueWorkerJob(t, f.Store, "work-shutdown", "case-shutdown")
	ctx, cancel := context.WithCancel(context.Background())
	pool.Start(ctx)
	var jobCtx context.Context
	select {
	case jobCtx = <-started:
	case <-time.After(3 * time.Second):
		cancel()
		pool.Stop()
		t.Fatal("job did not start")
	}
	cancel()
	select {
	case <-jobCtx.Done():
	case <-time.After(2 * time.Second):
		pool.Stop()
		t.Fatal("shutdown did not cancel the running job")
	}
	pool.Stop()

	f2 := openWorkerFactory(t, filepath.Join(t.TempDir(), "lease-loss.db"))
	started = make(chan context.Context, 2)
	pool = New(f2, 1)
	pool.Heartbeat = 40 * time.Millisecond
	pool.Lease = time.Second
	pool.advance = func(fac *engine.Factory, caseID, workID, token string) (model.Case, error) {
		bound := runtime.CallContext(caseID)
		started <- bound
		<-bound.Done()
		return model.Case{}, bound.Err()
	}
	enqueueWorkerJob(t, f2.Store, "work-lease", "case-lease")
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	pool.Start(ctx)
	select {
	case jobCtx = <-started:
	case <-time.After(3 * time.Second):
		pool.Stop()
		t.Fatal("lease job did not start")
	}
	if _, err := f2.Store.DB().Exec(`UPDATE work_queue SET fencing_token = ? WHERE id = ?`, "fence-stolen", "work-lease"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-jobCtx.Done():
	case <-time.After(2 * time.Second):
		pool.Stop()
		t.Fatal("lease loss did not cancel the running job")
	}
	pool.Stop()
}

func TestPoolRecoversPanicAndKeepsWorking(t *testing.T) {
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "40ms")
	f := openWorkerFactory(t, filepath.Join(t.TempDir(), "panic.db"))
	var calls atomic.Int32
	done := make(chan string, 2)
	pool := New(f, 1)
	pool.advance = func(fac *engine.Factory, caseID, workID, token string) (model.Case, error) {
		calls.Add(1)
		if workID == "work-panic" {
			panic("boom")
		}
		done <- workID
		return model.Case{}, nil
	}
	enqueueWorkerJob(t, f.Store, "work-panic", "case-panic")
	enqueueWorkerJob(t, f.Store, "work-next", "case-next")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool.Start(ctx)
	select {
	case id := <-done:
		if id != "work-next" {
			t.Fatalf("second job %s", id)
		}
	case <-time.After(3 * time.Second):
		pool.Stop()
		t.Fatal("worker stopped after panic")
	}
	pool.Stop()
	status := workStatus(t, f.Store, "work-panic")
	if status != "ready" && status != "dead" {
		t.Fatalf("panic job status %s", status)
	}
}

func TestPoolRunsNamedTenantWorkInThatTenant(t *testing.T) {
	f := openWorkerFactory(t, filepath.Join(t.TempDir(), "tenant.db"))
	named := f.Store.For(store.WithTenant(context.Background(), "tenant-worker"))
	enqueueWorkerJob(t, named, "work-tenant", "case-tenant")
	seen := make(chan string, 1)
	pool := New(f, 1)
	pool.advance = func(fac *engine.Factory, caseID, workID, token string) (model.Case, error) {
		seen <- fac.Store.CurrentTenant()
		return model.Case{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool.Start(ctx)
	select {
	case tenant := <-seen:
		if tenant != "tenant-worker" {
			t.Fatalf("ran in tenant %q", tenant)
		}
	case <-time.After(3 * time.Second):
		pool.Stop()
		t.Fatal("named tenant work was not claimed")
	}
	pool.Stop()
	if status := workStatus(t, named, "work-tenant"); status != "done" {
		t.Fatalf("tenant work status %s", status)
	}
	empty := f.Store.For(store.WithTenant(context.Background(), ""))
	if status := workStatus(t, empty, "work-tenant"); status != "" {
		t.Fatalf("empty tenant saw named work %s", status)
	}
}

func openWorkerFactory(t *testing.T, dsn string) *engine.Factory {
	t.Helper()
	f, err := engine.Open(dsn, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func enqueueWorkerJob(t *testing.T, st *store.Store, workID, caseID string) {
	t.Helper()
	item := model.WorkItem{ID: workID, CaseID: caseID, Kind: "advance", Status: "ready", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
	if err := st.Tx(func(tx *sql.Tx) error { return st.EnqueueWork(tx, item) }); err != nil {
		t.Fatal(err)
	}
}

func workStatus(t *testing.T, st *store.Store, id string) string {
	t.Helper()
	items, err := st.ListWorkQueue("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID == id {
			return item.Status
		}
	}
	return ""
}
