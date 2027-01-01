package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestReadyMetricsAndOpenAPI(t *testing.T) {
	_, srv, token := startAPI(t, "wavec.db")
	ready, err := http.Get(srv.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Body.Close()
	if ready.StatusCode != 200 {
		t.Fatalf("readyz %d", ready.StatusCode)
	}
	var report map[string]any
	if err := json.NewDecoder(ready.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	if report["ok"] != true || report["schema_version"] != store.CurrentSchemaVersion || report["database"] != "ok" {
		t.Fatalf("ready %#v", report)
	}
	unauth, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated metrics -> %d", unauth.StatusCode)
	}
	reqMetrics, _ := http.NewRequest(http.MethodGet, srv.URL+"/metrics", nil)
	reqMetrics.Header.Set("Authorization", "Bearer "+token)
	metrics, err := http.DefaultClient.Do(reqMetrics)
	if err != nil {
		t.Fatal(err)
	}
	defer metrics.Body.Close()
	raw, _ := io.ReadAll(metrics.Body)
	if metrics.StatusCode != 200 || !strings.Contains(string(raw), "agent_factory_work_queue_depth") {
		t.Fatalf("metrics %d %s", metrics.StatusCode, raw)
	}
	if ct := metrics.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") || !strings.Contains(ct, "version=0.0.4") {
		t.Fatalf("metrics content-type %s", ct)
	}
	spec, err := http.Get(srv.URL + "/api/v1/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer spec.Body.Close()
	var doc map[string]any
	if err := json.NewDecoder(spec.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi %#v", doc["openapi"])
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("traceparent", "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("X-Request-Id") == "" || resp.Header.Get("traceparent") == "" {
		t.Fatalf("missing correlation headers: %v", resp.Header)
	}
}
