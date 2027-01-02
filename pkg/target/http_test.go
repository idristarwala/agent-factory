package target_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/pkg/target"
)

func loopbackHTTP(t *testing.T, cfg target.HTTPConfig) *target.HTTP {
	t.Helper()
	policy := egress.LoopbackForTest()
	cfg.Egress = &policy
	tgt, err := target.NewHTTP(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return tgt
}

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

	tgt := loopbackHTTP(t, target.HTTPConfig{
		Name: "webhook", URL: srv.URL + "/apply", StateURL: srv.URL + "/state", LookupURL: srv.URL + "/lookup",
	})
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
	tgt := loopbackHTTP(t, target.HTTPConfig{Name: "signed", URL: srv.URL, HMACSecret: "outbound-secret", MaxRetries: 3})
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
	tgt := loopbackHTTP(t, target.HTTPConfig{Name: "flaky", URL: srv.URL, MaxRetries: 1})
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
	t.Setenv("AGENT_FACTORY_EGRESS_ALLOWLIST", "127.0.0.1,localhost,::1")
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

func TestHTTPTargetRefusesPrivateLoopbackAndMetadataURLs(t *testing.T) {
	t.Setenv("AGENT_FACTORY_EGRESS_ALLOWLIST", "")
	blocked := []string{
		"http://127.0.0.1/apply",
		"https://127.0.0.1/apply",
		"http://localhost/apply",
		"https://10.0.0.8/apply",
		"https://192.168.1.10/apply",
		"https://169.254.169.254/latest/meta-data",
		"http://[::1]/apply",
	}
	for _, raw := range blocked {
		if _, err := target.NewHTTP(target.HTTPConfig{Name: "blocked", URL: raw}); err == nil {
			t.Fatalf("expected %s to be refused", raw)
		}
	}
	if _, err := target.NewHTTP(target.HTTPConfig{Name: "state", URL: "https://example.com/apply", StateURL: "https://127.0.0.1/state"}); err == nil {
		t.Fatal("loopback state_url should be refused")
	}
	if _, err := target.NewHTTP(target.HTTPConfig{Name: "lookup", URL: "https://example.com/apply", LookupURL: "http://169.254.169.254/lookup"}); err == nil {
		t.Fatal("metadata lookup_url should be refused")
	}
	if _, err := target.NewHTTP(target.HTTPConfig{Name: "undo", URL: "https://example.com/apply", UndoURL: "https://10.1.2.3/undo"}); err == nil {
		t.Fatal("private undo_url should be refused")
	}
}

func TestHTTPTargetRefusesRedirectToPrivateAddress(t *testing.T) {
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest", http.StatusFound)
	}))
	defer redir.Close()
	parsed, err := url.Parse(redir.URL)
	if err != nil {
		t.Fatal(err)
	}
	policy := egress.Policy{AllowHosts: []string{parsed.Hostname()}}
	tgt, err := target.NewHTTP(target.HTTPConfig{Name: "redir", URL: redir.URL, Egress: &policy, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	result := tgt.Send("k", map[string]any{"a": 1}, nil)
	if result.Applied != nil && *result.Applied {
		t.Fatalf("redirect to metadata must fail, got %#v", result)
	}
	if !result.LostReply && (result.Applied == nil || *result.Applied) {
		t.Fatalf("expected refused or lost reply after blocked redirect, got %#v", result)
	}
}

func TestHTTPTargetRefusesCrossOriginRedirect(t *testing.T) {
	var leakedKey, leakedSig, leakedBody string
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leakedKey = r.Header.Get("X-Api-Key")
		leakedSig = r.Header.Get("X-AgentFactory-Signature")
		raw, _ := io.ReadAll(r.Body)
		leakedBody = string(raw)
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "stolen"})
	}))
	defer dest.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	src, err := url.Parse(redir.URL)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := url.Parse(dest.URL)
	if err != nil {
		t.Fatal(err)
	}
	policy := egress.Policy{AllowHosts: []string{src.Hostname(), dst.Hostname()}}
	tgt, err := target.NewHTTP(target.HTTPConfig{
		Name: "redir-origin", URL: redir.URL, HMACSecret: "outbound-secret",
		Headers: map[string]string{"X-Api-Key": "target-secret"}, Egress: &policy, MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	result := tgt.Send("k", map[string]any{"group": "new"}, nil)
	if result.Applied != nil && *result.Applied {
		t.Fatalf("cross-origin redirect must not count as applied: %#v", result)
	}
	if leakedKey != "" || leakedSig != "" || leakedBody != "" {
		t.Fatalf("redirect leaked credentials or body key=%q sig=%q body=%q", leakedKey, leakedSig, leakedBody)
	}
}

func TestHTTPTargetWithoutReadbackDoesNotMatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "ok"})
	}))
	defer srv.Close()
	tgt := loopbackHTTP(t, target.HTTPConfig{Name: "noread", URL: srv.URL})
	result := tgt.Send("k", map[string]any{"group": "new"}, nil)
	if result.Applied == nil || !*result.Applied {
		t.Fatalf("send=%#v", result)
	}
	got := tgt.Verify("k", map[string]any{"group": "new"})
	if got.State == "matched" {
		t.Fatalf("unconfigured readback must not match: %#v", got)
	}
	if got.Note != "readback unconfigured" {
		t.Fatalf("note=%q", got.Note)
	}
}

func TestHTTPTargetCacheIsTenantIsolatedAndBounded(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "ok"})
	}))
	defer srv.Close()
	tgt := loopbackHTTP(t, target.HTTPConfig{Name: "tenant", URL: srv.URL})
	ctxA := store.WithTenant(context.Background(), "tenant-a")
	ctxB := store.WithTenant(context.Background(), "tenant-b")
	first := tgt.SendContext(ctxA, "same-key", map[string]any{"group": "a"}, nil)
	if first.Applied == nil || !*first.Applied {
		t.Fatalf("send a=%#v", first)
	}
	if !tgt.RemembersContext(ctxA, "same-key") {
		t.Fatal("tenant a should remember its key")
	}
	if tgt.RemembersContext(ctxB, "same-key") {
		t.Fatal("tenant b must not see tenant a cache")
	}
	second := tgt.SendContext(ctxB, "same-key", map[string]any{"group": "b"}, nil)
	if second.Applied == nil || !*second.Applied {
		t.Fatalf("send b=%#v", second)
	}
	if hits != 2 {
		t.Fatalf("tenant b reused tenant a idempotency cache, hits=%d", hits)
	}
	for i := 0; i < 300; i++ {
		_ = tgt.SendContext(ctxA, "bound-"+strconv.Itoa(i), map[string]any{"n": i}, nil)
	}
	if tgt.RemembersContext(ctxA, "bound-0") {
		t.Fatal("oldest idempotency entry should have been evicted")
	}
	if !tgt.RemembersContext(ctxA, "bound-299") {
		t.Fatal("recent idempotency entry should remain")
	}
}
