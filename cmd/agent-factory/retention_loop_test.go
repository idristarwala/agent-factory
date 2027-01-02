package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestRunRetentionLoopContinuesAfterStalledS3(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "test-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret")

	st, err := store.Open(filepath.Join(t.TempDir(), "retention_loop.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	old := time.Now().UTC().Add(-48 * time.Hour)
	if err := st.Put("dataset_snapshot", "snap-stall", map[string]any{
		"created_at": clock.Format(old),
	}); err != nil {
		t.Fatalf("put: %v", err)
	}

	unblock := make(chan struct{})
	stalledSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-unblock:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(unblock)
		stalledSrv.Close()
	}()

	loopback := egress.LoopbackForTest()
	policy := store.RetentionPolicy{
		DiscoveryTTL:   24 * time.Hour,
		S3Bucket:       "stall-bucket",
		S3Endpoint:     stalledSrv.URL,
		S3Region:       "us-east-1",
		S3Timeout:      100 * time.Millisecond,
		S3EgressPolicy: &loopback,
	}

	stop := make(chan struct{})
	ticks := make(chan error, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runRetentionLoopWithConfig(st, stop, 30*time.Millisecond, func() store.RetentionPolicy { return policy }, func(err error) {
			select {
			case ticks <- err:
			default:
			}
		})
	}()

	deadline := time.After(3 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case tickErr := <-ticks:
			if tickErr == nil {
				t.Fatalf("tick %d expected S3 timeout error, got nil", i+1)
			}
		case <-deadline:
			close(stop)
			<-done
			t.Fatalf("runRetentionLoop hung on stalled S3 endpoint (only completed %d ticks)", i)
		}
	}
	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("runRetentionLoop did not stop cleanly")
	}
}

func TestRunRetentionLoopPrunesMultipleTenants(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "retention_tenants.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	old := time.Now().UTC().Add(-48 * time.Hour)
	defaultStore := st.For(store.WithTenant(context.Background(), ""))
	t1Store := st.For(store.WithTenant(context.Background(), "t1"))

	if err := defaultStore.Put("dataset_snapshot", "snap-default", map[string]any{
		"created_at": clock.Format(old),
	}); err != nil {
		t.Fatalf("put default: %v", err)
	}
	if err := t1Store.Put("dataset_snapshot", "snap-t1", map[string]any{
		"created_at": clock.Format(old),
	}); err != nil {
		t.Fatalf("put t1: %v", err)
	}

	policy := store.RetentionPolicy{
		DiscoveryTTL: 24 * time.Hour,
		ArchiveDir:   t.TempDir(),
	}

	stop := make(chan struct{})
	ticks := make(chan error, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runRetentionLoopWithConfig(st, stop, 25*time.Millisecond, func() store.RetentionPolicy { return policy }, func(err error) {
			select {
			case ticks <- err:
			default:
			}
		})
	}()

	select {
	case tickErr := <-ticks:
		if tickErr != nil {
			t.Fatalf("retention tick failed: %v", tickErr)
		}
	case <-time.After(3 * time.Second):
		close(stop)
		<-done
		t.Fatalf("retention tick timed out")
	}
	close(stop)
	<-done

	if got, _ := defaultStore.Get("dataset_snapshot", "snap-default"); got != nil {
		t.Fatalf("expected default tenant snapshot to be pruned")
	}
	if got, _ := t1Store.Get("dataset_snapshot", "snap-t1"); got != nil {
		t.Fatalf("expected tenant t1 snapshot to be pruned")
	}
}
