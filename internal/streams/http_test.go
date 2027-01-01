package streams

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestHTTPDurableStreamsRoundTrip(t *testing.T) {
	var mu sync.Mutex
	bodies := map[string][]string{}
	closed := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			if _, ok := bodies[id]; !ok {
				bodies[id] = nil
				if len(raw) > 0 {
					bodies[id] = append(bodies[id], string(raw))
				}
				w.WriteHeader(http.StatusCreated)
			}
			if r.Header.Get("Stream-Closed") == "true" {
				closed[id] = true
			}
			w.Header().Set("Stream-Next-Offset", "1")
		case http.MethodHead:
			if _, ok := bodies[id]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", DefaultContentType)
			w.Header().Set("Stream-Next-Offset", "1")
			if closed[id] {
				w.Header().Set("Stream-Closed", "true")
			}
		case http.MethodPost:
			if r.Header.Get("Producer-Id") == "stale" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.Header.Get("Producer-Id") == "gap" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			if r.Header.Get("Producer-Id") == "dup" {
				w.Header().Set("Stream-Next-Offset", "2")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			bodies[id] = append(bodies[id], string(raw))
			if r.Header.Get("Stream-Closed") == "true" {
				closed[id] = true
				w.Header().Set("Stream-Closed", "true")
			}
			w.Header().Set("Stream-Next-Offset", "2")
		case http.MethodGet:
			items := bodies[id]
			raw, _ := json.Marshal(items)
			w.Header().Set("Content-Type", DefaultContentType)
			w.Header().Set("Stream-Next-Offset", "2")
			w.Header().Set("Stream-Up-To-Date", "true")
			w.Header().Set("Stream-Cursor", "c1")
			if closed[id] {
				w.Header().Set("Stream-Closed", "true")
			}
			_, _ = w.Write(raw)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	client := NewHTTP(srv.URL+"/", "secret")
	ctx := context.Background()
	rec, created, err := client.Create(ctx, "alpha", "", true, []byte(`{"a":1}`))
	if err != nil || !created || !rec.Closed {
		t.Fatalf("create %#v created=%v err=%v", rec, created, err)
	}
	if _, err := client.Ensure(ctx, "alpha", DefaultContentType); err != nil {
		t.Fatal(err)
	}
	head, err := client.Head(ctx, "alpha")
	if err != nil || !head.Closed {
		t.Fatalf("head %#v %v", head, err)
	}
	if _, err := client.Head(ctx, "missing"); err == nil {
		t.Fatal("missing head should fail")
	}

	if _, err := client.Append(ctx, "alpha", []byte(`{"a":2}`), model.StreamAppend{HasProducer: true, ProducerID: "p", Epoch: 1, Seq: 1}); err != nil {
		t.Fatal(err)
	}
	dup, err := client.Append(ctx, "alpha", []byte(`{"a":2}`), model.StreamAppend{HasProducer: true, ProducerID: "dup", Epoch: 1, Seq: 1})
	if err != nil || !dup.Duplicate {
		t.Fatalf("dup %#v %v", dup, err)
	}
	stale, err := client.Append(ctx, "alpha", []byte(`x`), model.StreamAppend{HasProducer: true, ProducerID: "stale"})
	if err == nil || !stale.StaleEpoch {
		t.Fatalf("stale %#v %v", stale, err)
	}
	gap, err := client.Append(ctx, "alpha", []byte(`x`), model.StreamAppend{HasProducer: true, ProducerID: "gap"})
	if err == nil || !gap.SeqGap {
		t.Fatalf("gap %#v %v", gap, err)
	}

	page, err := client.Read(ctx, "alpha", "-1", 10)
	if err != nil || len(page.Messages) == 0 || !page.UpToDate {
		t.Fatalf("read %#v %v", page, err)
	}
	waited, err := client.Wait(ctx, "alpha", "now", 50*time.Millisecond)
	if err != nil || waited.Cursor != "c1" {
		t.Fatalf("wait %#v %v", waited, err)
	}
	if err := client.CloseStream(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	ch, stop := client.Subscribe("alpha")
	stop()
	select {
	case <-ch:
	default:
		t.Fatal("http subscribe channel should close")
	}
}

func TestHTTPFromEnvAndErrors(t *testing.T) {
	t.Setenv("AGENT_FACTORY_DURABLE_STREAMS_URL", "")
	if FromEnv() != nil {
		t.Fatal("empty env should disable remote streams")
	}
	t.Setenv("AGENT_FACTORY_DURABLE_STREAMS_URL", "http://127.0.0.1:9")
	t.Setenv("AGENT_FACTORY_DURABLE_STREAMS_KEY", "k")
	remote := FromEnv()
	if remote == nil || remote.APIKey != "k" {
		t.Fatalf("from env %#v", remote)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	client := NewHTTP(srv.URL, "")
	ctx := context.Background()
	if _, _, err := client.Create(ctx, "x", "application/json", false, nil); err == nil {
		t.Fatal("create error")
	}
	if _, err := client.Head(ctx, "x"); err == nil {
		t.Fatal("head error")
	}
	if _, err := client.Append(ctx, "x", []byte(`{}`), model.StreamAppend{}); err == nil {
		t.Fatal("append error")
	}
	if _, err := client.Read(ctx, "x", "", 1); err == nil {
		t.Fatal("read error")
	}
}
