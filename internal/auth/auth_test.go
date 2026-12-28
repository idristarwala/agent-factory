package auth

import "testing"

func TestHashTokenIsStableAndNotPlaintext(t *testing.T) {
	token := "secret-token"
	hashed := HashToken(token)
	if hashed == token || hashed == "" {
		t.Fatalf("hash=%s", hashed)
	}
	if HashToken(token) != hashed {
		t.Fatal("hash must be stable")
	}
}

func TestSessionSignatureRoundTrip(t *testing.T) {
	cookie := SignSession("server-secret", "ses_1")
	id, ok := ParseSession("server-secret", cookie)
	if !ok || id != "ses_1" {
		t.Fatalf("parse %s %v", id, ok)
	}
	if _, ok := ParseSession("other-secret", cookie); ok {
		t.Fatal("wrong secret must fail")
	}
}

func TestOriginAllowedRejectsWildcardConfig(t *testing.T) {
	allowed := AllowedOrigins("https://app.example, *")
	if OriginAllowed("https://evil.example", "127.0.0.1:8765", "http", allowed) {
		t.Fatal("evil origin allowed")
	}
	if !OriginAllowed("https://app.example", "127.0.0.1:8765", "http", allowed) {
		t.Fatal("configured origin should be allowed")
	}
	if !OriginAllowed("http://127.0.0.1:8765", "127.0.0.1:8765", "http", allowed) {
		t.Fatal("same origin should be allowed")
	}
}
