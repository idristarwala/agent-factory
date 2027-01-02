package streams

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestHTTPKeepsTenantsApart(t *testing.T) {
	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			bodies[r.URL.Path] += string(raw)
			return
		}
		if _, ok := bodies[r.URL.Path]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, bodies[r.URL.Path])
	}))
	defer srv.Close()
	root := NewHTTP(srv.URL, "")
	ctx := context.Background()
	// The last two would meet on one path if the tenant name went in as written.
	writes := []struct{ tenant, id string }{
		{"", "cases/events"}, {"b", "cases/events"}, {"a", "cases/events"}, {"a/cases", "events"},
	}
	for _, item := range writes {
		view := root.For(item.tenant)
		if _, err := view.Append(ctx, item.id, []byte(`["`+item.tenant+`"]`), model.StreamAppend{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(bodies) != len(writes) {
		t.Fatalf("tenants share a path: %#v", bodies)
	}
	if _, ok := bodies["/cases/events"]; !ok {
		t.Fatalf("default tenant moved: %#v", bodies)
	}
	for _, item := range writes {
		want := `["` + item.tenant + `"]`
		view := root.For(item.tenant)
		got, err := view.Read(ctx, item.id, "", 0)
		if err != nil || string(got.Body) != want || got.Stream.ID != item.id {
			t.Fatalf("tenant %q read %#v %v", item.tenant, got, err)
		}
		live, err := view.Wait(ctx, item.id, "-1", time.Second)
		if err != nil || string(live.Body) != want {
			t.Fatalf("tenant %q wait %#v %v", item.tenant, live, err)
		}
	}
}

func TestHTTPRefusesIDsThatLeaveTheTenant(t *testing.T) {
	root := NewHTTP("http://streams.invalid", "")
	for _, id := range []string{"tenants/Yg/events", "/tenants/Yg/events", "cases/../tenants/Yg/events", "cases/./x"} {
		if _, err := root.Ensure(context.Background(), id, ""); err == nil || !strings.Contains(err.Error(), "stream id") {
			t.Fatalf("default tenant reached %q: %v", id, err)
		}
	}
	if _, err := root.For("a").Head(context.Background(), "../Yg/events"); err == nil || !strings.Contains(err.Error(), "stream id") {
		t.Fatalf("tenant a climbed out: %v", err)
	}
	got, err := root.streamURL("cases/a?offset=1#x")
	if err != nil || got != "http://streams.invalid/cases/a%3Foffset=1%23x" {
		t.Fatalf("id was not escaped: %q %v", got, err)
	}
	var missing *HTTP
	if missing.For("a") != nil {
		t.Fatal("nil backend should stay nil")
	}
}
