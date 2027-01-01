package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/idristarwala/agent-factory/internal/auth"
)

func TestWave2OpsHTTP(t *testing.T) {
	f, srv, token := startAPI(t, "wave2ops.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})

	eval := post(t, token, srv.URL+"/api/v1/domains/catalog-cleanup/evaluate", map[string]any{
		"cases": []map[string]any{{
			"id": "c1", "item_id": "c1", "expected": "cannot_answer", "clean_control": true,
			"evidence": []map[string]any{
				{"name": "barcode", "status": "failed", "source": "scanner", "sensitivity": "internal"},
			},
		}},
	})
	if eval["scorecard"] == nil {
		t.Fatalf("evaluate %#v", eval)
	}

	_ = post(t, token, srv.URL+"/api/domains/catalog-cleanup/decision-memory", map[string]any{"enabled": true, "top_k": 2})

	created := post(t, token, srv.URL+"/api/domains/catalog-cleanup/triggers", map[string]any{
		"id": "hook-http", "kind": "webhook", "enabled": true, "secret": "http-secret", "item_id": "hook-http-item",
	})
	if created["secret"] != "http-secret" {
		t.Fatalf("create webhook %#v", created)
	}
	listed := get(t, token, srv.URL+"/api/domains/catalog-cleanup/triggers")
	raw, _ := json.Marshal(listed)
	if bytes.Contains(raw, []byte("http-secret")) {
		t.Fatalf("list triggers leaked secret: %s", raw)
	}

	body := []byte(`{"ok":true}`)
	ts := "1767225600"
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/domains/catalog-cleanup/triggers/webhook/hook-http", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.SignatureHeader, auth.SignWebhook("http-secret", ts, body))
	req.Header.Set(auth.TimestampHeader, ts)
	req.Header.Set("Idempotency-Key", "http-idem")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("webhook status %d", resp.StatusCode)
	}
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/domains/catalog-cleanup/triggers/webhook/hook-http", bytes.NewReader(body))
	req2.Header.Set(auth.SignatureHeader, auth.SignWebhook("http-secret", ts, body))
	req2.Header.Set(auth.TimestampHeader, ts)
	req2.Header.Set("Idempotency-Key", "http-idem")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode >= 300 {
		t.Fatalf("repeat webhook status %d", resp2.StatusCode)
	}
	_ = f
}
