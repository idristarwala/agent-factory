package main

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openRetentionFactory(t *testing.T) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), "retention.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestOnlyOneReplicaRunsRetentionAtATime(t *testing.T) {
	f := openRetentionFactory(t)
	first, second := retentionHolderID(), retentionHolderID()
	if first == second {
		t.Fatalf("two replicas share the holder id %s", first)
	}
	ran, err := retainOnce(f.Store, first, func() error {
		nested, err := retainOnce(f.Store, second, func() error {
			t.Error("a second replica ran retention while the first held the lease")
			return nil
		})
		if nested || err != nil {
			t.Errorf("second replica: ran %v, err %v", nested, err)
		}
		if lease, err := f.Store.GetLease(retentionLease); err != nil || lease == nil || lease.Holder != first {
			t.Errorf("the second replica changed the lease: %+v, %v", lease, err)
		}
		return nil
	})
	if !ran || err != nil {
		t.Fatalf("first replica: ran %v, err %v", ran, err)
	}
	if ran, err := retainOnce(f.Store, second, func() error { return nil }); !ran || err != nil {
		t.Fatalf("the lease was not released: ran %v, err %v", ran, err)
	}
}

func TestShutdownWaitsForRetention(t *testing.T) {
	f := openRetentionFactory(t)
	stop := make(chan struct{})
	started, finish := make(chan struct{}), make(chan struct{})
	retained := make(chan error, 1)
	runs := 0
	wg := goRetention(f.Store, time.Millisecond, stop, func() error {
		// A tick and the stop signal can arrive together, so there may be a second run.
		if runs++; runs > 1 {
			return nil
		}
		close(started)
		<-finish
		_, err := f.Store.GetLease(retentionLease)
		retained <- err
		return nil
	})
	<-started
	down := make(chan struct{})
	go func() {
		defer close(down)
		shutdownRuntime(&http.Server{}, make(chan struct{}), stop, nil, wg, nil, f)
	}()
	select {
	case <-down:
		t.Fatal("shutdown closed the store during a retention run")
	case <-time.After(100 * time.Millisecond):
	}
	close(finish)
	<-down
	if err := <-retained; err != nil {
		t.Fatalf("the store closed under the retention run: %v", err)
	}
}
