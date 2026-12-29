package api

import (
	"net/http"
	"testing"
)

func TestClientIPUsesRightmostUntrustedForwardedHop(t *testing.T) {
	s := &Server{trusted: parseTrustedProxies("127.0.0.1,10.0.0.1")}
	req, err := http.NewRequest(http.MethodPost, "/api/auth/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.9, 203.0.113.10, 10.0.0.1")
	if got := s.clientIP(req); got != "203.0.113.10" {
		t.Fatalf("clientIP=%s, want rightmost untrusted hop", got)
	}
}

func TestLoopbackIsUntrustedWithoutExplicitProxyConfig(t *testing.T) {
	s := &Server{}
	req, err := http.NewRequest(http.MethodPost, "/api/auth/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	if got := s.clientIP(req); got != "127.0.0.1" {
		t.Fatalf("clientIP=%s, want remote loopback when proxies are unset", got)
	}
}
