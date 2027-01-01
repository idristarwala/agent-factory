package streams

import (
	"context"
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
		suffix := strings.ReplaceAll(t.Name(), "/", "-")
		streamID := "shared-" + suffix
		a := root.For(store.WithTenant(context.Background(), "tenant-a-"+suffix))
		b := root.For(store.WithTenant(context.Background(), "tenant-b-"+suffix))
		ctx := context.Background()
		if _, _, err := a.Create(ctx, streamID, "", false, []byte(`{"who":"a"}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Head(ctx, streamID); err == nil {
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

func streamBackends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "streams-tenant.db")}
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		out = append(out, dsn)
	}
	return out
}
