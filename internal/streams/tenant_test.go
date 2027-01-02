package streams

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestLocalTenantViewsDoNotShareStreamsOrSubscribers(t *testing.T) {
	for _, dsn := range streamBackends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		root := NewLocal(st)
		suffix := fmt.Sprintf("%s-%d", strings.ReplaceAll(t.Name(), "/", "-"), time.Now().UnixNano())
		streamID := "shared-" + suffix
		a := root.For(store.WithTenant(context.Background(), "tenant-a-"+suffix))
		b := root.For(store.WithTenant(context.Background(), "tenant-b-"+suffix))
		ctx := context.Background()
		// Tenant a writes nothing to streamID before tenant b does. PostgreSQL can
		// deliver a notice late, and then its own write would look like b's.
		onlyA := "only-a-" + suffix
		if _, _, err := a.Create(ctx, onlyA, "", false, []byte(`{"who":"a"}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Head(ctx, onlyA); err == nil {
			t.Fatalf("%s tenant b saw tenant a stream", dsn)
		}
		ch, cancel := a.Subscribe(streamID)
		defer cancel()
		if _, _, err := b.Create(ctx, streamID, "", false, []byte(`{"who":"b"}`)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ch:
			t.Fatalf("%s tenant a subscriber woke for tenant b", dsn)
		case <-time.After(50 * time.Millisecond):
		}
		if _, err := a.Head(ctx, streamID); err == nil {
			t.Fatalf("%s tenant a saw tenant b stream", dsn)
		}
		if _, err := a.Append(ctx, streamID, []byte(`{"n":2}`), model.StreamAppend{}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatalf("%s tenant a subscriber missed its own append", dsn)
		}
		got, err := b.Read(ctx, streamID, "-1", 10)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got.Body), `"who":"b"`) || strings.Contains(string(got.Body), `"who":"a"`) {
			t.Fatalf("%s tenant b body %s", dsn, got.Body)
		}
		_ = st.Close()
	}
}

func TestLocalForScopesStoreAndInitializesMaps(t *testing.T) {
	var missing *Local
	if missing.For(context.Background()) != nil {
		t.Fatal("nil local should stay nil")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "streams-for.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	bare := &Local{Store: st}
	scoped := bare.For(store.WithTenant(context.Background(), "tenant-for"))
	if scoped == nil || scoped.Store == nil || scoped.Store.CurrentTenant() != "tenant-for" {
		t.Fatalf("scoped %#v", scoped)
	}
	if scoped.mu == nil || scoped.subs == nil {
		t.Fatal("For should initialize subscriber state")
	}
	if _, _, err := scoped.Create(context.Background(), "for-stream", "", false, []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	head, err := scoped.Head(context.Background(), "for-stream")
	if err != nil || head.ID != "for-stream" {
		t.Fatalf("head %#v %v", head, err)
	}
}

func streamBackends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "streams-tenant.db")}
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		out = append(out, dsn)
	}
	return out
}
