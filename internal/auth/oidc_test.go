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

func TestIDTokenKeySelection(t *testing.T) {
	keys := make([]*rsa.PrivateKey, 3)
	for i := range keys {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		keys[i] = key
	}
	signer, other, stranger := keys[0], keys[1], keys[2]
	jwk := func(key *rsa.PrivateKey, kid, use, alg string) JWK {
		out := rsaJWK(key, kid)
		out.Use, out.Alg = use, alg
		return out
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claims := map[string]any{"iss": "i", "sub": "s", "aud": "a", "exp": now.Add(time.Hour).Unix()}
	for name, tc := range map[string]struct {
		kid  string
		keys []JWK
		want bool
	}{
		"encryption key first":      {"", []JWK{jwk(other, "e", "enc", ""), jwk(signer, "s", "sig", "RS256")}, true},
		"encryption key same kid":   {"k", []JWK{jwk(other, "k", "enc", ""), jwk(signer, "k", "sig", "RS256")}, true},
		"several keys, no kid":      {"", []JWK{jwk(other, "a", "sig", ""), jwk(signer, "b", "", "")}, true},
		"broken key beside a good":  {"", []JWK{{Kty: "RSA", N: "!", E: "AQAB"}, jwk(signer, "b", "sig", "")}, true},
		"signed with encryption":    {"", []JWK{jwk(signer, "e", "enc", ""), jwk(other, "s", "sig", "")}, false},
		"kid names another key":     {"a", []JWK{jwk(other, "a", "sig", ""), jwk(signer, "b", "sig", "")}, false},
		"kid match beats unlabeled": {"a", []JWK{jwk(signer, "", "sig", ""), jwk(other, "a", "sig", "")}, false},
		"unknown signer":            {"", []JWK{jwk(other, "a", "sig", ""), jwk(stranger, "b", "sig", "")}, false},
	} {
		_, err := ParseAndVerifyIDToken(signTestJWT(t, signer, tc.kid, claims), JWKS{Keys: tc.keys}, "i", "a", "", now)
		if (err == nil) != tc.want {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}
