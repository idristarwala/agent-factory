package supply

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFulcioRekorBundleVerification(t *testing.T) {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-fulcio-root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	rootCert, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "sigstore-leaf"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "fulcio-root.pem")
	if err := os.WriteFile(rootPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_FULCIO_ROOTS", rootPath)

	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sum := sha256.Sum256([]byte(digest))
	sig, err := ecdsa.SignASN1(rand.Reader, leafKey, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"kind":"hashedrekord","digest":"` + digest + `"}`)
	leaves := [][]byte{body, []byte("other-entry")}
	root := RFC6962RootForTest(leaves)
	proof := RFC6962ProofForTest(leaves, 0)
	bundle := EncodeBundleForTest(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})), sig, body, root, 0, int64(len(leaves)), proof)
	if err := os.WriteFile(filepath.Join(dir, "cosign.bundle"), bundle, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(dir, digest); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(dir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err == nil {
		t.Fatal("wrong digest should fail Fulcio signature verification")
	}

	badProof := EncodeBundleForTest(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})), sig, body, root, 0, int64(len(leaves)), [][]byte{[]byte("tampered-hash-value-32-bytes!!")})
	if err := os.WriteFile(filepath.Join(dir, "cosign.bundle"), badProof, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(dir, digest); err == nil {
		t.Fatal("tampered Rekor inclusion proof should fail")
	}
}

func TestRFC6962InclusionProof(t *testing.T) {
	leaves := [][]byte{[]byte("a"), []byte("b"), []byte("c")}
	root := RFC6962RootForTest(leaves)
	for i := range leaves {
		proof := RFC6962ProofForTest(leaves, i)
		if !VerifyRFC6962Inclusion(leaves[i], root, int64(i), int64(len(leaves)), proof) {
			t.Fatalf("proof failed for leaf %d", i)
		}
	}
}
