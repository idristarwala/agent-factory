package supply

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testFulcio struct {
	dir      string
	rootPath string
	rekorKey *ecdsa.PrivateKey
	leafKey  *ecdsa.PrivateKey
	leafDER  []byte
	leafPEM  string
}

func mintFulcio(t *testing.T, leafTmpl *x509.Certificate, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) testFulcio {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rekorKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-fulcio-root"},
		NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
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
	if parent == nil {
		parent = rootCert
		parentKey = rootKey
	}
	if leafTmpl == nil {
		leafTmpl = &x509.Certificate{
			SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "sigstore-leaf"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
			EmailAddresses:  []string{"signer@example.com"},
			ExtraExtensions: []pkix.Extension{issuerExtension("https://accounts.example.com")},
		}
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, parent, &leafKey.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rootPath := filepath.Join(dir, "fulcio-root.pem")
	if err := os.WriteFile(rootPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), 0o644); err != nil {
		t.Fatal(err)
	}
	rekorPub, err := x509.MarshalPKIXPublicKey(&rekorKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	rekorPath := filepath.Join(dir, "rekor.pem")
	if err := os.WriteFile(rekorPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: rekorPub}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_FULCIO_ROOTS", rootPath)
	t.Setenv("AGENT_FACTORY_REKOR_PUBKEYS", rekorPath)
	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", "https://accounts.example.com")
	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", "signer@example.com")
	return testFulcio{
		dir: dir, rootPath: rootPath, rekorKey: rekorKey, leafKey: leafKey,
		leafDER: leafDER, leafPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})),
	}
}

func signDigest(t *testing.T, key *ecdsa.PrivateKey, digest string) []byte {
	t.Helper()
	sum := sha256.Sum256([]byte(digest))
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func signRekor(t *testing.T, key *ecdsa.PrivateKey, payload []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(payload)
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func writeSignedBundle(t *testing.T, fx testFulcio, digest string, body []byte, root []byte, index, size int64, proof [][]byte, integrated time.Time) {
	t.Helper()
	sig := signDigest(t, fx.leafKey, digest)
	if len(body) == 0 {
		body = []byte(`{"kind":"hashedrekord","digest":"` + digest + `"}`)
	}
	leaves := [][]byte{body}
	if root == nil {
		root = RFC6962RootForTest(leaves)
		proof = RFC6962ProofForTest(leaves, 0)
		index, size = 0, 1
	}
	var integratedUnix int64
	if !integrated.IsZero() {
		integratedUnix = integrated.Unix()
	}
	setSig := signRekor(t, fx.rekorKey, RekorSETPayload(body, integratedUnix, index))
	cpSig := signRekor(t, fx.rekorKey, RekorCheckpointPayload(size, root))
	bundle := EncodeSignedBundleForTest(fx.leafPEM, sig, body, root, index, size, proof, integratedUnix, setSig, cpSig)
	if err := os.WriteFile(filepath.Join(fx.dir, "cosign.bundle"), bundle, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFulcioRekorBundleVerification(t *testing.T) {
	fx := mintFulcio(t, nil, nil, nil)
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	writeSignedBundle(t, fx, digest, nil, nil, 0, 0, nil, time.Time{})
	if err := VerifyDir(fx.dir, digest); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDir(fx.dir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err == nil {
		t.Fatal("wrong digest should fail Fulcio signature verification")
	}

	body := []byte(`{"kind":"hashedrekord","digest":"` + digest + `"}`)
	leaves := [][]byte{body, []byte("other-entry")}
	root := RFC6962RootForTest(leaves)
	badProof := [][]byte{[]byte("tampered-hash-value-32-bytes!!")}
	writeSignedBundle(t, fx, digest, body, root, 0, int64(len(leaves)), badProof, time.Time{})
	if err := VerifyDir(fx.dir, digest); err == nil {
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

func issuerExtension(issuer string) pkix.Extension {
	return pkix.Extension{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}, Value: []byte(issuer)}
}
