package store_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestHeartbeatAndAcquireHonorFencingToken(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		name := "lease-fence-" + filepath.Base(dsn) + "-" + t.Name()
		now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		first, held, err := st.AcquireLease(name, "node-a", "fence-new", 2*time.Second, now)
		if err != nil || !held || first.FencingToken != "fence-new" {
			_ = st.Close()
			t.Fatalf("%s acquire %#v held=%v err=%v", dsn, first, held, err)
		}

		ok, err := st.HeartbeatLease(name, "node-a", "fence-stale", 2*time.Second, now.Add(500*time.Millisecond))
		if err != nil || ok {
			_ = st.Close()
			t.Fatalf("%s stale heartbeat ok=%v err=%v", dsn, ok, err)
		}
		got, err := st.GetLease(name)
		if err != nil || got == nil || got.FencingToken != "fence-new" || got.ExpiresAt != first.ExpiresAt {
			_ = st.Close()
			t.Fatalf("%s stale heartbeat changed lease %#v %v", dsn, got, err)
		}

		renewed, held, err := st.AcquireLease(name, "node-a", "fence-stale", 2*time.Second, now.Add(500*time.Millisecond))
		if err != nil || held || renewed.FencingToken != "fence-new" {
			_ = st.Close()
			t.Fatalf("%s stale acquire %#v held=%v err=%v", dsn, renewed, held, err)
		}

		ok, err = st.HeartbeatLease(name, "node-a", "fence-new", 2*time.Second, now.Add(time.Second))
		if err != nil || !ok {
			_ = st.Close()
			t.Fatalf("%s matching heartbeat ok=%v err=%v", dsn, ok, err)
		}
		got, err = st.GetLease(name)
		if err != nil || got == nil || got.FencingToken != "fence-new" {
			_ = st.Close()
			t.Fatalf("%s matching heartbeat %#v %v", dsn, got, err)
		}

		if err := st.ReleaseLease(name, "node-a", "fence-stale"); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		got, err = st.GetLease(name)
		if err != nil || got == nil || got.FencingToken != "fence-new" {
			_ = st.Close()
			t.Fatalf("%s stale release deleted lease %#v %v", dsn, got, err)
		}

		taken, held, err := st.AcquireLease(name, "node-b", "fence-b", 2*time.Second, now.Add(4*time.Second))
		if err != nil || !held || taken.Holder != "node-b" || taken.FencingToken != "fence-b" {
			_ = st.Close()
			t.Fatalf("%s takeover %#v held=%v err=%v", dsn, taken, held, err)
		}
		if err := st.ReleaseLease(name, "node-b", "fence-b"); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		got, err = st.GetLease(name)
		_ = st.Close()
		if err != nil || got != nil {
			t.Fatalf("%s matching release %#v %v", dsn, got, err)
		}
	}
}
