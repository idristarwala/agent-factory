package auth

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"
)

// JWK is one RSA JSON Web Key.
type JWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// JWKS is a JSON Web Key Set.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// IDTokenClaims are the OIDC claims Agent Factory maps onto an actor.
type IDTokenClaims struct {
	Issuer   string          `json:"iss"`
	Subject  string          `json:"sub"`
	Audience json.RawMessage `json:"aud"`
	Expiry   int64           `json:"exp"`
	IssuedAt int64           `json:"iat"`
	Nonce    string          `json:"nonce"`
	Email    string          `json:"email"`
	Name     string          `json:"name"`
	Groups   []string        `json:"groups"`
	Raw      map[string]any  `json:"-"`
}

func (c IDTokenClaims) AudienceContains(clientID string) bool {
	if clientID == "" {
		return false
	}
	var single string
	if err := json.Unmarshal(c.Audience, &single); err == nil {
		return single == clientID
	}
	var many []string
	if err := json.Unmarshal(c.Audience, &many); err == nil {
		for _, item := range many {
			if item == clientID {
				return true
			}
		}
	}
	return false
}

// ParseAndVerifyIDToken checks an RS256 JWT against a JWKS.
func ParseAndVerifyIDToken(raw string, keys JWKS, issuer, clientID, nonce string, now time.Time) (IDTokenClaims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return IDTokenClaims{}, fmt.Errorf("id token is not a JWT")
	}
	headerJSON, err := b64(parts[0])
	if err != nil {
		return IDTokenClaims{}, fmt.Errorf("id token header: %w", err)
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return IDTokenClaims{}, err
	}
	if header.Alg != "RS256" {
		return IDTokenClaims{}, fmt.Errorf("id token alg %s is not supported", header.Alg)
	}
	candidates, err := rsaKeys(keys, header.Kid)
	if err != nil {
		return IDTokenClaims{}, err
	}
	signing := parts[0] + "." + parts[1]
	sig, err := b64(parts[2])
	if err != nil {
		return IDTokenClaims{}, err
	}
	sum := sha256.Sum256([]byte(signing))
	verified := false
	for _, key := range candidates {
		if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) == nil {
			verified = true
			break
		}
	}
	if !verified {
		return IDTokenClaims{}, fmt.Errorf("id token signature is invalid")
	}
	payload, err := b64(parts[1])
	if err != nil {
		return IDTokenClaims{}, err
	}
	var claims IDTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return IDTokenClaims{}, err
	}
	_ = json.Unmarshal(payload, &claims.Raw)
	if issuer != "" && claims.Issuer != issuer {
		return IDTokenClaims{}, fmt.Errorf("id token issuer mismatch")
	}
	if !claims.AudienceContains(clientID) {
		return IDTokenClaims{}, fmt.Errorf("id token audience mismatch")
	}
	if claims.Expiry <= 0 {
		return IDTokenClaims{}, fmt.Errorf("id token missing exp")
	}
	if now.Unix() >= claims.Expiry {
		return IDTokenClaims{}, fmt.Errorf("id token expired")
	}
	if nonce != "" && claims.Nonce != nonce {
		return IDTokenClaims{}, fmt.Errorf("id token nonce mismatch")
	}
	if claims.Subject == "" {
		return IDTokenClaims{}, fmt.Errorf("id token missing sub")
	}
	return claims, nil
}

// rsaKeys returns the signing keys that may have signed a token. A key whose id
// matches is the only candidate; otherwise every key without an id, or every
// key when the token names none, is tried.
func rsaKeys(keys JWKS, kid string) ([]*rsa.PublicKey, error) {
	var exact, others []*rsa.PublicKey
	var firstErr error
	for _, key := range keys.Keys {
		if key.Kty != "RSA" || (key.Use != "" && key.Use != "sig") || (key.Alg != "" && key.Alg != "RS256") {
			continue
		}
		if kid != "" && key.Kid != "" && key.Kid != kid {
			continue
		}
		parsed, err := key.rsaPublicKey()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if kid != "" && key.Kid == kid {
			exact = append(exact, parsed)
		} else {
			others = append(others, parsed)
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	if len(others) > 0 {
		return others, nil
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, fmt.Errorf("jwks has no matching RSA key")
}

func (k JWK) rsaPublicKey() (*rsa.PublicKey, error) {
	nBytes, err := b64(k.N)
	if err != nil {
		return nil, err
	}
	eBytes, err := b64(k.E)
	if err != nil {
		return nil, err
	}
	exponent := new(big.Int).SetBytes(eBytes)
	if !exponent.IsInt64() || exponent.Int64() == 0 || exponent.Int64() > math.MaxInt32 {
		return nil, fmt.Errorf("jwks exponent is invalid")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(exponent.Int64())}, nil
}

func b64(v string) ([]byte, error) {
	if m := len(v) % 4; m != 0 {
		v += strings.Repeat("=", 4-m)
	}
	return base64.URLEncoding.DecodeString(v)
}

// PKCEChallenge returns the S256 challenge for a verifier.
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
