package supply

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const timeTestDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func leafTemplate(from, to time.Time, extensions ...pkix.Extension) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "sigstore-leaf"},
		NotBefore: from, NotAfter: to,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		EmailAddresses: []string{"signer@example.com"}, ExtraExtensions: extensions,
	}
}

func derIssuer(t *testing.T, issuer string) pkix.Extension {
	t.Helper()
	value, err := asn1.MarshalWithParams(issuer, "utf8")
	if err != nil {
		t.Fatal(err)
	}
	return pkix.Extension{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 8}, Value: value}
}

func TestIntegratedTimeNeedsAVerifiedSET(t *testing.T) {
	now := time.Now()
	inside := now.Add(-90 * time.Minute)
	fx := mintFulcio(t, leafTemplate(now.Add(-2*time.Hour), now.Add(-time.Hour), issuerExtension("https://accounts.example.com")), nil, nil)
	path := filepath.Join(fx.dir, "cosign.bundle")
	verify := func(edit func(rekor map[string]any)) error {
		t.Helper()
		writeSignedBundle(t, fx, timeTestDigest, nil, nil, 0, 0, nil, inside)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		edit(doc["rekorBundle"].(map[string]any))
		raw, err = json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return VerifyDir(fx.dir, timeTestDigest)
	}
	if err := verify(func(map[string]any) {}); err != nil {
		t.Fatalf("a signed time inside the validity window must verify: %v", err)
	}
	if err := verify(func(rekor map[string]any) { delete(rekor, "inclusionProof") }); err != nil {
		t.Fatalf("a signed time must verify without an inclusion proof: %v", err)
	}
	for name, edit := range map[string]func(map[string]any){
		"no SET": func(rekor map[string]any) { delete(rekor, "signedEntryTimestamp") },
		"no SET and no proof": func(rekor map[string]any) {
			delete(rekor, "signedEntryTimestamp")
			delete(rekor, "inclusionProof")
		},
		"time changed after signing": func(rekor map[string]any) {
			rekor["Payload"].(map[string]any)["integratedTime"] = inside.Unix() + 1
			delete(rekor, "inclusionProof")
		},
	} {
		if err := verify(edit); err == nil {
			t.Errorf("%s: an expired certificate was accepted", name)
		}
	}
}

func TestSETForAnotherDigestDoesNotSetTheTime(t *testing.T) {
	now := time.Now()
	inside := now.Add(-90 * time.Minute)
	fx := mintFulcio(t, leafTemplate(now.Add(-2*time.Hour), now.Add(-time.Hour), issuerExtension("https://accounts.example.com")), nil, nil)
	body := []byte(`{"kind":"hashedrekord","digest":"bbbb"}`)
	set := signRekor(t, fx.rekorKey, RekorSETPayload(body, inside.Unix(), 0))
	bundle := EncodeSignedBundleForTest(fx.leafPEM, signDigest(t, fx.leafKey, timeTestDigest), body, nil, 0, 0, nil, inside.Unix(), set, nil)
	var doc map[string]any
	if err := json.Unmarshal(bundle, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc["rekorBundle"].(map[string]any), "inclusionProof")
	bundle, _ = json.Marshal(doc)
	if err := VerifyKeylessBundle(bundle, timeTestDigest); err == nil {
		t.Fatal("a signed time for another entry was used for this one")
	}
}

func TestIssuerMustMatchExactly(t *testing.T) {
	const trusted = "https://accounts.example.com"
	for _, tc := range []struct {
		name       string
		extensions []pkix.Extension
		ok         bool
	}{
		{"raw", []pkix.Extension{issuerExtension(trusted)}, true},
		{"der", []pkix.Extension{derIssuer(t, trusted)}, true},
		{"both", []pkix.Extension{issuerExtension(trusted), derIssuer(t, trusted)}, true},
		{"raw with a suffix", []pkix.Extension{issuerExtension(trusted + ".evil.test")}, false},
		{"raw with a prefix", []pkix.Extension{issuerExtension("https://evil.test/?" + trusted)}, false},
		{"der with a suffix", []pkix.Extension{derIssuer(t, trusted+".evil.test")}, false},
		{"the two disagree", []pkix.Extension{issuerExtension(trusted), derIssuer(t, "https://evil.test")}, false},
		{"der that is not encoded", []pkix.Extension{{Id: derIssuer(t, trusted).Id, Value: []byte(trusted)}}, false},
		{"none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := mintFulcio(t, leafTemplate(time.Now().Add(-time.Hour), time.Now().Add(time.Hour), tc.extensions...), nil, nil)
			writeSignedBundle(t, fx, timeTestDigest, nil, nil, 0, 0, nil, time.Time{})
			if err := VerifyDir(fx.dir, timeTestDigest); (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok %v", err, tc.ok)
			}
		})
	}
}
