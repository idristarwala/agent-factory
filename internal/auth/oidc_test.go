package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"testing"
	"time"
)

func TestParseAndVerifyIDToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := JWKS{Keys: []JWK{rsaJWK(key, "k1")}}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	token := signTestJWT(t, key, "k1", map[string]any{
		"iss": "https://idp.example", "sub": "user-9", "aud": "factory",
		"exp": now.Add(time.Hour).Unix(), "nonce": "n-1", "email": "a@example", "name": "Ada",
		"groups": []string{"reviewers"},
	})
	claims, err := ParseAndVerifyIDToken(token, jwks, "https://idp.example", "factory", "n-1", now)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Subject != "user-9" || claims.Email != "a@example" {
		t.Fatalf("claims=%#v", claims)
	}
	if _, err := ParseAndVerifyIDToken(token, jwks, "https://idp.example", "factory", "wrong", now); err == nil {
		t.Fatal("expected nonce mismatch")
	}
	missingExp := signTestJWT(t, key, "k1", map[string]any{
		"iss": "https://idp.example", "sub": "user-9", "aud": "factory",
		"nonce": "n-1", "email": "a@example",
	})
	if _, err := ParseAndVerifyIDToken(missingExp, jwks, "https://idp.example", "factory", "n-1", now); err == nil {
		t.Fatal("expected missing exp refusal")
	}
}

func rsaJWK(key *rsa.PrivateKey, kid string) JWK {
	return JWK{
		Kty: "RSA", Kid: kid, Alg: "RS256", Use: "sig",
		N: base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}
}

func signTestJWT(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": kid, "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding.EncodeToString
	signing := enc(header) + "." + enc(payload)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + enc(sig)
}
