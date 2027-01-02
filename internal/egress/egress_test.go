package egress_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/egress"
)

func TestBlockedIPCoversPrivateAndMappedRanges(t *testing.T) {
	blocked := []string{"127.0.0.1", "10.0.0.8", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.64.0.1", "::1", "fc00::1", "fe80::1", "::ffff:127.0.0.1", "0.1.2.3", "64:ff9b::808:808", "2002:c000:0201::"}
	for _, raw := range blocked {
		if !egress.BlockedIP(net.ParseIP(raw)) {
			t.Fatalf("expected %s to be blocked", raw)
		}
	}
	if egress.BlockedIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("public IP should be allowed")
	}
}

func TestDefaultClientRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if _, err := egress.DefaultClient().Do(req); err == nil {
		t.Fatal("production client must refuse httptest loopback")
	}
}

func TestAllowlistPermitsLoopbackTestServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	client := egress.LoopbackForTest().Client(0)
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestRedirectHopIsRevalidated(t *testing.T) {
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret"))
	}))
	defer private.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, private.URL, http.StatusFound)
	}))
	defer redir.Close()
	client := egress.LoopbackForTest().Client(0)
	if _, err := client.Get(redir.URL); err != nil {
		t.Fatal(err)
	}
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest", http.StatusFound)
	}))
	defer blocked.Close()
	strict := egress.Policy{AllowHosts: []string{mustHost(t, blocked.URL)}}
	if _, err := strict.Client(0).Get(blocked.URL); err == nil {
		t.Fatal("redirect to a blocked hop must fail")
	}
}

func TestCrossOriginRedirectStripsAuthHeaders(t *testing.T) {
	var sawAuth, sawCookie string
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawCookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte("ok"))
	}))
	defer dest.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusFound)
	}))
	defer src.Close()
	client := egress.Policy{AllowHosts: []string{mustHost(t, src.URL), mustHost(t, dest.URL)}}.Client(0)
	req, _ := http.NewRequest(http.MethodGet, src.URL, nil)
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Cookie", "session=abc")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if sawAuth != "" || sawCookie != "" {
		t.Fatalf("cross-origin redirect leaked auth=%q cookie=%q", sawAuth, sawCookie)
	}
}

func TestFirstRequestIsValidated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a refused request reached the server")
	}))
	defer srv.Close()
	t.Setenv("HTTP_PROXY", srv.URL)
	for raw, want := range map[string]string{
		"http://example.com":            "url must use https",
		"https://user:pass@example.com": "url must not include credentials",
	} {
		req, err := http.NewRequest(http.MethodPost, raw, strings.NewReader("body"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := egress.Do(req); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", raw, err, want)
		}
	}
	withUser := strings.Replace(srv.URL, "http://", "http://user:pass@", 1)
	if _, err := egress.LoopbackForTest().Client(0).Get(withUser); err == nil {
		t.Error("an allowed host must still refuse credentials in the URL")
	}
}

func TestDialContextRefusesBlockedLiteral(t *testing.T) {
	_, err := egress.Policy{}.DialContext(context.Background(), "tcp", "127.0.0.1:9")
	if err == nil {
		t.Fatal("expected loopback dial refusal")
	}
}

func mustHost(t *testing.T, raw string) string {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Hostname()
}
