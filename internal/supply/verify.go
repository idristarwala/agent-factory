// Package supply verifies Ed25519 and Sigstore cosign signatures for add-ons
// and remote domain packs.
package supply

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var signatureNames = []string{
	"signature.ed25519", "addon.sig", "pack.sig", "domain.sig", "cosign.sig", "SIGNATURE",
}

// Required reports whether unsigned third-party packages are refused.
func Required() bool {
	v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_REQUIRE_SIGNATURES"))
	return v == "1" || strings.EqualFold(v, "true")
}

// VerifyDir checks signature files in dir against digest using trusted keys.
func VerifyDir(dir, digest string) error {
	sigPath, sig, err := findSignature(dir)
	if err != nil {
		return err
	}
	if sigPath == "" {
		if Required() {
			return fmt.Errorf("signature required for %s", dir)
		}
		return nil
	}
	if raw, err := os.ReadFile(sigPath); err == nil && bundleHasCertificate(raw) {
		return VerifyKeylessBundle(raw, digest)
	}
	keys, err := TrustedKeys()
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return fmt.Errorf("signature %s present but no AGENT_FACTORY_TRUSTED_KEYS are configured", filepath.Base(sigPath))
	}
	payloads := payloadsFor(dir, digest)
	for _, key := range keys {
		for _, payload := range payloads {
			if verifyAny(key, payload, sig) {
				return nil
			}
		}
	}
	return fmt.Errorf("signature verification failed for %s", dir)
}

// VerifyInline refuses unsigned inline packages when signatures are required.
func VerifyInline() error {
	if Required() {
		return fmt.Errorf("inline add-on packages cannot carry a signature; install from a signed folder")
	}
	return nil
}

// TrustedKeys loads PEM or raw keys from AGENT_FACTORY_TRUSTED_KEYS paths
// and AGENT_FACTORY_TRUSTED_ED25519 base64 public keys.
func TrustedKeys() ([]crypto.PublicKey, error) {
	var keys []crypto.PublicKey
	for _, path := range splitEnv("AGENT_FACTORY_TRUSTED_KEYS") {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("trusted key %s: %w", path, err)
		}
		parsed, err := ParsePublicKeys(raw)
		if err != nil {
			return nil, fmt.Errorf("trusted key %s: %w", path, err)
		}
		keys = append(keys, parsed...)
	}
	for _, item := range splitEnv("AGENT_FACTORY_TRUSTED_ED25519") {
		raw, err := decodeFlexible(item)
		if err != nil {
			return nil, fmt.Errorf("AGENT_FACTORY_TRUSTED_ED25519: %w", err)
		}
		if len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("AGENT_FACTORY_TRUSTED_ED25519 must be a 32-byte key")
		}
		keys = append(keys, ed25519.PublicKey(raw))
	}
	return keys, nil
}

// ParsePublicKeys reads PEM blocks or a raw 32-byte Ed25519 key.
func ParsePublicKeys(raw []byte) ([]crypto.PublicKey, error) {
	var keys []crypto.PublicKey
	rest := raw
	for {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = next
		pub, err := parsePEMBlock(block)
		if err != nil {
			return nil, err
		}
		keys = append(keys, pub)
	}
	if len(keys) > 0 {
		return keys, nil
	}
	trim := strings.TrimSpace(string(raw))
	decoded, err := decodeFlexible(trim)
	if err == nil && len(decoded) == ed25519.PublicKeySize {
		return []crypto.PublicKey{ed25519.PublicKey(decoded)}, nil
	}
	if len(raw) == ed25519.PublicKeySize {
		return []crypto.PublicKey{ed25519.PublicKey(raw)}, nil
	}
	return nil, fmt.Errorf("no public key found")
}

func parsePEMBlock(block *pem.Block) (crypto.PublicKey, error) {
	if block.Type == "PUBLIC KEY" {
		pub, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		return pub, nil
	}
	if strings.Contains(block.Type, "PUBLIC") {
		if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
			return pub, nil
		}
	}
	return nil, fmt.Errorf("unsupported PEM type %s", block.Type)
}

func findSignature(dir string) (string, []byte, error) {
	for _, name := range signatureNames {
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		sig, err := decodeSignature(raw)
		if err != nil {
			return path, nil, err
		}
		return path, sig, nil
	}
	bundle := filepath.Join(dir, "cosign.bundle")
	if raw, err := os.ReadFile(bundle); err == nil {
		sig, err := signatureFromBundle(raw)
		if err != nil {
			return bundle, nil, err
		}
		return bundle, sig, nil
	}
	return "", nil, nil
}

func decodeSignature(raw []byte) ([]byte, error) {
	trim := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trim, "{") {
		return signatureFromBundle(raw)
	}
	if decoded, err := decodeFlexible(trim); err == nil && len(decoded) > 0 {
		return decoded, nil
	}
	return raw, nil
}

func signatureFromBundle(raw []byte) ([]byte, error) {
	var bundle map[string]any
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, fmt.Errorf("cosign bundle: %w", err)
	}
	for _, key := range []string{"base64Signature", "signature", "Base64Signature"} {
		if v, ok := bundle[key].(string); ok && v != "" {
			return decodeFlexible(v)
		}
	}
	if msg, ok := bundle["messageSignature"].(map[string]any); ok {
		if v, ok := msg["signature"].(string); ok {
			return decodeFlexible(v)
		}
	}
	return nil, fmt.Errorf("cosign bundle is missing a signature")
}

func payloadsFor(dir, digest string) [][]byte {
	_ = dir
	digest = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(digest)), "sha256:")
	out := [][]byte{[]byte(digest), []byte("sha256:" + digest)}
	if decoded, err := hex.DecodeString(digest); err == nil {
		out = append(out, decoded)
	}
	return out
}

func verifyAny(key crypto.PublicKey, payload, sig []byte) bool {
	switch pub := key.(type) {
	case ed25519.PublicKey:
		if ed25519.Verify(pub, payload, sig) {
			return true
		}
		sum := sha256.Sum256(payload)
		return ed25519.Verify(pub, sum[:], sig)
	case *ecdsa.PublicKey:
		sum := sha256.Sum256(payload)
		if ecdsa.VerifyASN1(pub, sum[:], sig) {
			return true
		}
		return ecdsa.VerifyASN1(pub, payload, sig)
	case *rsa.PublicKey:
		sum := sha256.Sum256(payload)
		if rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil {
			return true
		}
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, payload, sig) == nil
	case rsa.PublicKey:
		return verifyAny(&pub, payload, sig)
	default:
		return false
	}
}

func splitEnv(name string) []string {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func decodeFlexible(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	if raw, err := base64.StdEncoding.DecodeString(v); err == nil {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(v); err == nil {
		return raw, nil
	}
	if raw, err := hex.DecodeString(v); err == nil {
		return raw, nil
	}
	return nil, fmt.Errorf("value is not base64 or hex")
}

// SignEd25519 is a test helper that signs digest with an Ed25519 private key.
func SignEd25519(priv ed25519.PrivateKey, digest string) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(digest)))
}
