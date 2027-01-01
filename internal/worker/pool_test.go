package worker

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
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
