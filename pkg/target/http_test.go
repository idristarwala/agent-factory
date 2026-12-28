package target_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/pkg/target"
)

func TestHTTPTargetAppliesApprovedChange(t *testing.T) {
	var mu sync.Mutex
	state := map[string]any{"group": "old"}
	applied := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/state":
			_ = json.NewEncoder(w).Encode(state)
		case r.URL.Path == "/lookup":
			key := r.URL.Query().Get("key")
			if _, ok := applied[key]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "lookup found the change"})
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"applied": false, "proof": "not found"})
		default:
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			key, _ := body["key"].(string)
			content, _ := body["content"].(map[string]any)
			applied[key] = content
			for k, v := range content {
				state[k] = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "webhook applied"})
		}
	}))
	defer srv.Close()

	tgt, err := target.NewHTTP(target.HTTPConfig{
		Name: "webhook", URL: srv.URL + "/apply", StateURL: srv.URL + "/state", LookupURL: srv.URL + "/lookup",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := tgt.ReadState()
	if err != nil {
		t.Fatal(err)
	}
	if got["group"] != "old" {
		t.Fatalf("state=%v", got)
	}
	result := tgt.Send("key-1", map[string]any{"group": "new"}, map[string]any{"group": "old"})
	if result.Applied == nil || !*result.Applied {
		t.Fatalf("send=%#v", result)
	}
	if !tgt.Remembers("key-1") {
		t.Fatal("target should remember the send key")
	}
	found := tgt.Lookup("key-1")
	if found == nil || found.Applied == nil || !*found.Applied {
		t.Fatalf("lookup=%#v", found)
	}
}

func TestHTTPTargetSignsRetriesAndSendsIdempotencyKey(t *testing.T) {
	var mu sync.Mutex
	var attempts int
	var sawKey, sawSig, sawTS string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		attempts++
		sawKey = r.Header.Get("Idempotency-Key")
		sawSig = r.Header.Get("X-AgentFactory-Signature")
		sawTS = r.Header.Get("X-AgentFactory-Timestamp")
		if attempts < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "retried"})
	}))
	defer srv.Close()
	tgt, err := target.NewHTTP(target.HTTPConfig{Name: "signed", URL: srv.URL, HMACSecret: "outbound-secret", MaxRetries: 3})
	if err != nil {
		t.Fatal(err)
	}
	result := tgt.Send("idem-1", map[string]any{"group": "new"}, nil)
	if result.Applied == nil || !*result.Applied || result.LostReply {
		t.Fatalf("send=%#v", result)
	}
	if sawKey != "idem-1" || sawTS == "" || !strings.HasPrefix(sawSig, "sha256=") {
		t.Fatalf("headers key=%q ts=%q sig=%q", sawKey, sawTS, sawSig)
	}
	if attempts != 3 {
		t.Fatalf("attempts=%d", attempts)
	}
}

func TestHTTPTargetMarksLostReplyAfterRetryExhaustion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	tgt, err := target.NewHTTP(target.HTTPConfig{Name: "flaky", URL: srv.URL, MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	result := tgt.Send("k", map[string]any{"a": 1}, nil)
	if !result.LostReply {
		t.Fatalf("expected LostReply after retries, got %#v", result)
	}
}

func TestHTTPTargetRejectsNonHTTPURL(t *testing.T) {
	if _, err := target.NewHTTP(target.HTTPConfig{Name: "bad", URL: "file:///tmp/x"}); err == nil {
		t.Fatal("file URL should be refused")
	}
}

func TestLoadFileAndRegisterHTTPTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "ok"})
	}))
	defer srv.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "targets.yaml")
	body := "targets:\n  - name: warehouse\n    kind: http\n    url: " + srv.URL + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	specs, err := target.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || specs[0].Name != "warehouse" {
		t.Fatalf("specs=%#v", specs)
	}
	registered := map[string]target.Target{}
	if err := target.Register(specs, func(name string, tgt target.Target) { registered[name] = tgt }); err != nil {
		t.Fatal(err)
	}
	if registered["warehouse"] == nil {
		t.Fatal("warehouse target was not registered")
	}
	result := registered["warehouse"].Send("k", map[string]any{"mark": "complete"}, nil)
	if result.Applied == nil || !*result.Applied {
		t.Fatalf("configured HTTP target send=%#v", result)
	}
}

func TestLoadFromEnvHTTPTargetFlag(t *testing.T) {
	t.Setenv(target.ConfigEnv, "")
	t.Setenv(target.HTTPTargetEnv, "")
	t.Setenv(target.HTTPTargetURLEnv, "http://127.0.0.1:9/apply")
	specs, err := target.LoadFromEnv("", []string{"warehouse=http://127.0.0.1:9/other"})
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 2 {
		t.Fatalf("specs=%#v", specs)
	}
}
