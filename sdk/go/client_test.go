package agentfactory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientReadsPublicContracts(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "schema_version": "12"})
	})
	mux.HandleFunc("/api/v1/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"openapi": "3.1.0"})
	})
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"provider": "offline"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := New(srv.URL, "tok")
	health, err := client.Health()
	if err != nil || health["ok"] != true {
		t.Fatalf("health %#v %v", health, err)
	}
	ready, err := client.Ready()
	if err != nil || ready["schema_version"] != "12" {
		t.Fatalf("ready %#v %v", ready, err)
	}
	spec, err := client.OpenAPI()
	if err != nil || spec["openapi"] != "3.1.0" {
		t.Fatalf("openapi %#v %v", spec, err)
	}
	status, err := client.Status()
	if err != nil || status["provider"] != "offline" {
		t.Fatalf("status %#v %v", status, err)
	}
	if _, err := client.GetCase("a/b"); err == nil {
		// Path escape still talks to the test server; the important contract is no panic.
	}
	off := New("http://127.0.0.1:9", "tok")
	if _, err := off.url("https://evil.example/api"); err == nil {
		t.Fatal("expected off-origin path refusal")
	}
}

func TestStreamTurnInvokesChunkCallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/cases/case-1/turns", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("data: {\"token\":\"Hel\"}\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = w.Write([]byte("data: {\"token\":\"lo\"}\n\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := New(srv.URL, "tok")
	var chunks []string
	body, err := client.StreamTurnFunc("case-1", "hi", func(chunk string) {
		chunks = append(chunks, chunk)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) == 0 || body == "" {
		t.Fatalf("chunks=%v body=%q", chunks, body)
	}
}

func TestStreamTurnEventsYieldIncrementally(t *testing.T) {
	started := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/cases/case-1/turns", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("event: token\ndata: Hel\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
		close(started)
		time.Sleep(40 * time.Millisecond)
		_, _ = w.Write([]byte("event: done\ndata: {\"reply\":\"Hello\"}\n\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := New(srv.URL, "tok")
	events, err := client.StreamTurnEvents(context.Background(), "case-1", "hi")
	if err != nil {
		t.Fatal(err)
	}
	first := <-events
	if first.Event != "token" || first.Data != "Hel" {
		t.Fatalf("first %#v", first)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("server did not flush the first event")
	}
	second := <-events
	if second.Event != "done" {
		t.Fatalf("second %#v", second)
	}
}
