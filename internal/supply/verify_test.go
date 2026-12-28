package supply

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"crypto/x509"
)

func TestVerifyEd25519Signature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := os.WriteFile(filepath.Join(dir, "signature.ed25519"), []byte(SignEd25519(priv, digest)), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "pub.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_TRUSTED_KEYS", keyPath)
	if err := VerifyDir(dir, digest); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(dir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err == nil {
		t.Fatal("wrong digest should fail")
	}
}

func TestManifestSignatureDoesNotBypassDigest(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	manifest := []byte("id: demo\n")
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "signature.ed25519"), []byte(SignEd25519(priv, string(manifest))), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "pub.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_TRUSTED_KEYS", keyPath)
	if err := VerifyDir(dir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err == nil {
		t.Fatal("signing domain.yaml must not verify a different digest")
	}
}

func TestVerifyRSASignature(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sum := sha256.Sum256([]byte(digest))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "signature.ed25519"), []byte(base64.StdEncoding.EncodeToString(sig)), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "pub.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_TRUSTED_KEYS", keyPath)
	if err := VerifyDir(dir, digest); err != nil {
		t.Fatal(err)
	}
}

func TestUnsignedAllowedUnlessRequired(t *testing.T) {
	dir := t.TempDir()
	if err := VerifyDir(dir, "abc"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_REQUIRE_SIGNATURES", "1")
	if err := VerifyDir(dir, "abc"); err == nil {
		t.Fatal("required signatures should refuse unsigned packs")
	}
}
