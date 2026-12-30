package supply

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestKeylessBundleRejectsDigestSubstitution(t *testing.T) {
	fx := mintFulcio(t, nil, nil, nil)
	digestA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	writeSignedBundle(t, fx, digestA, nil, nil, 0, 0, nil, time.Time{})
	raw, err := os.ReadFile(filepath.Join(fx.dir, "cosign.bundle"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	sig := signDigest(t, fx.leafKey, digestA)
	doc["messageSignature"] = map[string]any{
		"messageDigest": map[string]any{"digest": base64.StdEncoding.EncodeToString([]byte(digestA))},
		"signature":     base64.StdEncoding.EncodeToString(sig),
	}
	encoded, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(fx.dir, "cosign.bundle"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(fx.dir, digestB); err == nil {
		t.Fatal("bundle signed for digest A must not verify tampered digest B")
	}
}

func TestKeylessBundleRejectsForgedRekorRoot(t *testing.T) {
	fx := mintFulcio(t, nil, nil, nil)
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	body := []byte(`{"kind":"hashedrekord","digest":"` + digest + `"}`)
	leaves := [][]byte{body}
	root := RFC6962RootForTest(leaves)
	proof := RFC6962ProofForTest(leaves, 0)
	writeSignedBundle(t, fx, digest, body, root, 0, 1, proof, time.Time{})
	raw, err := os.ReadFile(filepath.Join(fx.dir, "cosign.bundle"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	rekor := doc["rekorBundle"].(map[string]any)
	proofMap := rekor["inclusionProof"].(map[string]any)
	forged := sha256.Sum256([]byte("forged-root"))
	proofMap["rootHash"] = base64.StdEncoding.EncodeToString(forged[:])
	encoded, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(fx.dir, "cosign.bundle"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(fx.dir, digest); err == nil {
		t.Fatal("forged Rekor root hash must fail checkpoint verification")
	}
}

func TestKeylessBundleRejectsMissingCheckpoint(t *testing.T) {
	fx := mintFulcio(t, nil, nil, nil)
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sig := signDigest(t, fx.leafKey, digest)
	body := []byte(`{"kind":"hashedrekord","digest":"` + digest + `"}`)
	leaves := [][]byte{body}
	root := RFC6962RootForTest(leaves)
	proof := RFC6962ProofForTest(leaves, 0)
	bundle := EncodeBundleForTest(fx.leafPEM, sig, body, root, 0, 1, proof)
	if err := os.WriteFile(filepath.Join(fx.dir, "cosign.bundle"), bundle, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(fx.dir, digest); err == nil {
		t.Fatal("missing Rekor checkpoint signature must fail")
	}
}

func TestFulcioIntermediateChainAndIntegratedTime(t *testing.T) {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	interKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-fulcio-root"},
		NotBefore: time.Now().Add(-4 * time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	rootCert, _ := x509.ParseCertificate(rootDER)
	interTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "test-fulcio-intermediate"},
		NotBefore: time.Now().Add(-4 * time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, &interKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	interCert, _ := x509.ParseCertificate(interDER)

	expired := time.Now().Add(-90 * time.Minute)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "sigstore-leaf"},
		NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(-time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		EmailAddresses:  []string{"signer@example.com"},
		ExtraExtensions: []pkix.Extension{issuerExtension("https://accounts.example.com")},
	}
	fx := mintFulcio(t, leafTmpl, interCert, interKey)
	// mintFulcio wrote its own root; replace with the real root that signed the intermediate.
	if err := os.WriteFile(fx.rootPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), 0o644); err != nil {
		t.Fatal(err)
	}

	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	writeSignedBundle(t, fx, digest, nil, nil, 0, 0, nil, expired)
	raw, _ := os.ReadFile(filepath.Join(fx.dir, "cosign.bundle"))
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	doc["verificationMaterial"] = map[string]any{
		"x509CertificateChain": map[string]any{
			"certificates": []any{
				map[string]any{"rawBytes": base64.StdEncoding.EncodeToString(fx.leafDER)},
				map[string]any{"rawBytes": base64.StdEncoding.EncodeToString(interDER)},
			},
		},
		"tlogEntries": []any{legacyTlog(doc)},
	}
	encoded, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(fx.dir, "cosign.bundle"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(fx.dir, digest); err != nil {
		t.Fatalf("expired leaf should verify at integratedTime inside the validity window: %v", err)
	}

	writeSignedBundle(t, fx, digest, nil, nil, 0, 0, nil, time.Now())
	raw, _ = os.ReadFile(filepath.Join(fx.dir, "cosign.bundle"))
	_ = json.Unmarshal(raw, &doc)
	doc["verificationMaterial"] = map[string]any{
		"x509CertificateChain": map[string]any{
			"certificates": []any{
				map[string]any{"rawBytes": base64.StdEncoding.EncodeToString(fx.leafDER)},
				map[string]any{"rawBytes": base64.StdEncoding.EncodeToString(interDER)},
			},
		},
		"tlogEntries": []any{legacyTlog(doc)},
	}
	encoded, _ = json.Marshal(doc)
	_ = os.WriteFile(filepath.Join(fx.dir, "cosign.bundle"), encoded, 0o644)
	if err := VerifyDir(fx.dir, digest); err == nil {
		t.Fatal("expired leaf must fail when integratedTime is outside the validity window")
	}
}

func TestKeylessIssuerAndSANPolicy(t *testing.T) {
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "sigstore-leaf"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		EmailAddresses:  []string{"signer@example.com"},
		ExtraExtensions: []pkix.Extension{issuerExtension("https://accounts.example.com")},
	}
	fx := mintFulcio(t, leafTmpl, nil, nil)
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	writeSignedBundle(t, fx, digest, nil, nil, 0, 0, nil, time.Time{})

	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", "https://accounts.example.com")
	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", "signer@example.com")
	if err := VerifyDir(fx.dir, digest); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", "https://evil.example")
	if err := VerifyDir(fx.dir, digest); err == nil {
		t.Fatal("OIDC issuer mismatch must fail")
	}
	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", "https://accounts.example.com")
	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", "other@example.com")
	if err := VerifyDir(fx.dir, digest); err == nil {
		t.Fatal("SAN mismatch must fail")
	}

	t.Setenv("AGENT_FACTORY_REQUIRE_SIGNATURES", "1")
	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", "")
	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", "")
	if err := VerifyDir(fx.dir, digest); err == nil {
		t.Fatal("required keyless verification must fail closed when issuer or SAN policy is unset")
	}
}

func legacyTlog(doc map[string]any) map[string]any {
	rekor, _ := doc["rekorBundle"].(map[string]any)
	payload, _ := rekor["Payload"].(map[string]any)
	proof, _ := rekor["inclusionProof"].(map[string]any)
	entry := map[string]any{
		"canonicalizedBody": payload["body"],
		"integratedTime":    payload["integratedTime"],
		"inclusionProof":    proof,
	}
	if set, ok := rekor["signedEntryTimestamp"]; ok {
		entry["signedEntryTimestamp"] = set
	}
	return entry
}
