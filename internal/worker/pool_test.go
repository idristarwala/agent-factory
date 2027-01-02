package worker

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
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

func TestPoolCancelOnShutdownDoesNotCountCaseAttempt(t *testing.T) {
	t.Setenv("AGENT_FACTORY_LEASE_SECONDS", "1")
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "40ms")
	for _, dsn := range workerBackends(t) {
		provider := &blockUntilCancel{entered: make(chan struct{}, 1)}
		f := openWorkerFactoryProvider(t, dsn, provider)
		domain, _, err := f.LoadDomain(filepath.Join("..", "..", "examples", "product-grouping"), nil)
		if err != nil {
			t.Fatal(err)
		}
		admitted, err := f.Admit(domain.ID, "sku-cancel-"+fmt.Sprintf("%d", time.Now().UnixNano()), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		before := caseRecord(t, f, admitted.ID)
		for i := 0; i < 3; i++ {
			provider.entered = make(chan struct{}, 1)
			pool := New(f, 1)
			ctx, cancel := context.WithCancel(context.Background())
			pool.Start(ctx)
			select {
			case <-provider.entered:
			case <-time.After(8 * time.Second):
				cancel()
				pool.Stop()
				t.Fatalf("%s model call did not start", dsn)
			}
			cancel()
			pool.Stop()
		}
		after := caseRecord(t, f, admitted.ID)
		if after.Attempts != before.Attempts {
			t.Fatalf("%s cancelled job counted attempts %d -> %d", dsn, before.Attempts, after.Attempts)
		}
		if after.Condition == model.CaseWaitingForPerson {
			t.Fatalf("%s cancelled job sent the case to a person", dsn)
		}
		if status := workStatusForCase(t, f.Store, admitted.ID); status != "ready" {
			t.Fatalf("%s shutdown left work %s", dsn, status)
		}
	}
}

func TestPoolLeaseLossDoesNotWriteStaleCase(t *testing.T) {
	t.Setenv("AGENT_FACTORY_LEASE_SECONDS", "1")
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "40ms")
	for _, dsn := range workerBackends(t) {
		provider := &blockUntilCancel{entered: make(chan struct{}, 1)}
		f := openWorkerFactoryProvider(t, dsn, provider)
		domain, _, err := f.LoadDomain(filepath.Join("..", "..", "examples", "product-grouping"), nil)
		if err != nil {
			t.Fatal(err)
		}
		admitted, err := f.Admit(domain.ID, "sku-lease-"+fmt.Sprintf("%d", time.Now().UnixNano()), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		before := caseRecord(t, f, admitted.ID)
		pool := New(f, 1)
		pool.Heartbeat = 40 * time.Millisecond
		pool.Lease = time.Second
		ctx, cancel := context.WithCancel(context.Background())
		pool.Start(ctx)
		select {
		case <-provider.entered:
		case <-time.After(8 * time.Second):
			cancel()
			pool.Stop()
			t.Fatalf("%s model call did not start", dsn)
		}
		workID, token := leasedWork(t, f.Store, admitted.ID)
		if _, err := f.Store.DB().Exec(rewritePlaceholders(f.Store, `UPDATE work_queue SET fencing_token = ? WHERE id = ?`), "fence-stolen", workID); err != nil {
			cancel()
			pool.Stop()
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if provider.cancelled.Load() {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
		pool.Stop()
		if !provider.cancelled.Load() {
			t.Fatalf("%s lease loss did not cancel the model call", dsn)
		}
		after := caseRecord(t, f, admitted.ID)
		if after.Attempts != before.Attempts {
			t.Fatalf("%s lost lease counted attempts %d -> %d", dsn, before.Attempts, after.Attempts)
		}
		if after.Condition == model.CaseWaitingForPerson {
			t.Fatalf("%s lost lease sent the case to a person", dsn)
		}
		if got := workFence(t, f.Store, workID); got != "fence-stolen" {
			t.Fatalf("%s lost lease overwrote fence %s (was %s)", dsn, got, token)
		}
	}
}

func TestPoolProviderTimeoutCountsAsFailedAttempt(t *testing.T) {
	t.Setenv("AGENT_FACTORY_LEASE_SECONDS", "5")
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "200ms")
	for _, dsn := range workerBackends(t) {
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		provider := &timeoutClientProvider{url: slow.URL, timeout: 40 * time.Millisecond}
		f := openWorkerFactoryProvider(t, dsn, provider)
		domain, _, err := f.LoadDomain(filepath.Join("..", "..", "examples", "product-grouping"), nil)
		if err != nil {
			slow.Close()
			t.Fatal(err)
		}
		admitted, err := f.Admit(domain.ID, "sku-timeout-"+fmt.Sprintf("%d", time.Now().UnixNano()), nil, "")
		if err != nil {
			slow.Close()
			t.Fatal(err)
		}
		before := caseRecord(t, f, admitted.ID)
		pool := New(f, 1)
		ctx, cancel := context.WithCancel(context.Background())
		pool.Start(ctx)
		deadline := time.Now().Add(8 * time.Second)
		var after model.Case
		for time.Now().Before(deadline) {
			after = caseRecord(t, f, admitted.ID)
			if after.Attempts > before.Attempts && (after.Condition == model.CaseWaitingForOutside || after.Condition == model.CaseWaitingForPerson) {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		cancel()
		pool.Stop()
		slow.Close()
		after = caseRecord(t, f, admitted.ID)
		if after.Attempts <= before.Attempts {
			t.Fatalf("%s provider timeout did not count a case attempt", dsn)
		}
		if after.Condition != model.CaseWaitingForOutside && after.Condition != model.CaseWaitingForPerson {
			t.Fatalf("%s provider timeout left case %s", dsn, after.Condition)
		}
		status := workStatusForCase(t, f.Store, admitted.ID)
		if status == "leased" {
			t.Fatalf("%s provider timeout left work leased", dsn)
		}
	}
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

type blockUntilCancel struct {
	entered   chan struct{}
	cancelled atomic.Bool
}

func (p *blockUntilCancel) Name() string { return "block" }

type timeoutClientProvider struct {
	url     string
	timeout time.Duration
}

func (p *timeoutClientProvider) Name() string { return "timeout-client" }

func (p *timeoutClientProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	client := &http.Client{Timeout: p.timeout}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return providers.Response{}, err
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return providers.Response{}, err
	}
	_ = resp.Body.Close()
	return providers.Response{}, fmt.Errorf("slow server answered before the client timeout")
}

func (p *blockUntilCancel) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	p.cancelled.Store(true)
	return providers.Response{}, ctx.Err()
}

func workerBackends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "worker.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

func openWorkerFactory(t *testing.T, dsn string) *engine.Factory {
	t.Helper()
	return openWorkerFactoryProvider(t, dsn, providers.NewOffline())
}

func openWorkerFactoryProvider(t *testing.T, dsn string, provider providers.Provider) *engine.Factory {
	t.Helper()
	f, err := engine.Open(dsn, provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func caseRecord(t *testing.T, f *engine.Factory, id string) model.Case {
	t.Helper()
	raw, err := f.Store.Get("case", id)
	if err != nil || raw == nil {
		t.Fatalf("case %s: %v", id, err)
	}
	c := model.Case{ID: id}
	if attempts, ok := raw["attempts"].(float64); ok {
		c.Attempts = int(attempts)
	}
	if cond, ok := raw["condition"].(string); ok {
		c.Condition = model.CaseCondition(cond)
	}
	return c
}

func workStatusForCase(t *testing.T, st *store.Store, caseID string) string {
	t.Helper()
	items, err := st.ListWorkQueue("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.CaseID == caseID {
			return item.Status
		}
	}
	return ""
}

func leasedWork(t *testing.T, st *store.Store, caseID string) (string, string) {
	t.Helper()
	items, err := st.ListWorkQueue("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.CaseID == caseID {
			return item.ID, item.FencingToken
		}
	}
	t.Fatalf("no work for case %s", caseID)
	return "", ""
}

func rewritePlaceholders(st *store.Store, query string) string {
	if st.Dialect() != store.Postgres {
		return query
	}
	n := 1
	out := make([]byte, 0, len(query)+8)
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			out = append(out, '$')
			out = append(out, byte('0'+n))
			n++
			continue
		}
		out = append(out, query[i])
	}
	return string(out)
}

func workFence(t *testing.T, st *store.Store, workID string) string {
	t.Helper()
	var token sql.NullString
	if err := st.DB().QueryRow(rewritePlaceholders(st, `SELECT fencing_token FROM work_queue WHERE id = ?`), workID).Scan(&token); err != nil {
		t.Fatal(err)
	}
	if !token.Valid {
		return ""
	}
	return token.String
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
