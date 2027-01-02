package engine

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestTenantStreamsStayIsolated(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		suffix := strings.ReplaceAll(t.Name(), "/", "-")
		tenantA := "stream-a-" + suffix
		tenantB := "stream-b-" + suffix
		streamID := "shared-" + suffix
		fa := f.WithTenant(store.WithTenant(nil, tenantA))
		fb := f.WithTenant(store.WithTenant(nil, tenantB))
		ctx := context.Background()
		if _, _, err := fa.StreamsBackend().Create(ctx, streamID, "application/json", false, []byte(`{"tenant":"a"}`)); err != nil {
			t.Fatalf("%s tenant a create: %v", dsn, err)
		}
		if _, _, err := fb.StreamsBackend().Create(ctx, streamID, "application/json", false, []byte(`{"tenant":"b"}`)); err != nil {
			t.Fatalf("%s tenant b create: %v", dsn, err)
		}
		gotA, err := fa.StreamsBackend().Read(ctx, streamID, "-1", 10)
		if err != nil {
			t.Fatal(err)
		}
		gotB, err := fb.StreamsBackend().Read(ctx, streamID, "-1", 10)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(gotA.Body), `"tenant":"a"`) || strings.Contains(string(gotA.Body), `"tenant":"b"`) {
			t.Fatalf("%s tenant a read %#v", dsn, string(gotA.Body))
		}
		if !strings.Contains(string(gotB.Body), `"tenant":"b"`) || strings.Contains(string(gotB.Body), `"tenant":"a"`) {
			t.Fatalf("%s tenant b read %#v", dsn, string(gotB.Body))
		}
		if _, err := f.StreamsBackend().Head(ctx, streamID); err == nil {
			t.Fatalf("%s default tenant saw a tenant stream", dsn)
		}

		fa.event("tenant_probe", map[string]any{"domain_id": "dom-a", "case_id": "case-a"})
		tenantEvents, err := fa.StreamsBackend().Read(ctx, StreamEventsID(), "-1", 50)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(tenantEvents.Body), "tenant_probe") {
			t.Fatalf("%s tenant events missing probe: %s", dsn, tenantEvents.Body)
		}
		defaultEvents, err := f.StreamsBackend().Read(ctx, StreamEventsID(), "-1", 50)
		if err != nil && !strings.Contains(err.Error(), "not found") {
			t.Fatal(err)
		}
		if err == nil && strings.Contains(string(defaultEvents.Body), "tenant_probe") {
			t.Fatalf("%s default tenant received tenant event: %s", dsn, defaultEvents.Body)
		}
	}
}

func TestTenantEventsUseTheirOwnRemoteStreams(t *testing.T) {
	var mu sync.Mutex
	posts := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		posts[r.URL.Path] += string(raw)
	}))
	defer srv.Close()
	t.Setenv("AGENT_FACTORY_DURABLE_STREAMS_URL", srv.URL)
	f := openSecurityFactory(t, "")
	f.WithTenant(store.WithTenant(context.Background(), "a")).event("probe_a", nil)
	f.WithTenant(store.WithTenant(context.Background(), "b")).event("probe_b", nil)
	f.event("probe_default", nil)
	mu.Lock()
	defer mu.Unlock()
	found := map[string]string{}
	for path, body := range posts {
		for _, probe := range []string{"probe_a", "probe_b", "probe_default"} {
			if strings.Contains(body, probe) {
				if found[probe] != "" {
					t.Fatalf("%s reached two streams: %#v", probe, posts)
				}
				found[probe] = path
			}
		}
	}
	if found["probe_default"] != "/events" || found["probe_a"] == "" || found["probe_b"] == "" ||
		found["probe_a"] == found["probe_b"] || found["probe_a"] == "/events" || found["probe_b"] == "/events" {
		t.Fatalf("events went to %#v", found)
	}
}
