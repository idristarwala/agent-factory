package supply

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"time"
)

type sigstoreBundle struct {
	CertPEM   string
	Signature []byte
	Payload   []byte
	LogIndex  int64
	TreeSize  int64
	RootHash  []byte
	Hashes    [][]byte
	HasProof  bool
	Canonical []byte
}

// VerifyKeylessBundle checks a Fulcio certificate chain, payload signature,
// and Rekor inclusion proof from a cosign/Sigstore bundle.
func VerifyKeylessBundle(raw []byte, digest string) error {
	bundle, err := parseSigstoreBundle(raw)
	if err != nil {
		return err
	}
	leaf, err := verifyFulcioChain(bundle.CertPEM)
	if err != nil {
		return err
	}
	payloads := payloadsFor("", digest)
	if len(bundle.Payload) > 0 {
		payloads = append([][]byte{bundle.Payload}, payloads...)
	}
	if !verifyCertSignature(leaf, payloads, bundle.Signature) {
		return fmt.Errorf("sigstore bundle signature verification failed")
	}
	if bundle.HasProof {
		if err := verifyRekorInclusion(bundle); err != nil {
			return err
		}
	} else if Required() || rekorRequired() {
		return fmt.Errorf("sigstore bundle is missing a Rekor inclusion proof")
	}
	return nil
}

func rekorRequired() bool {
	v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_REQUIRE_REKOR"))
	return v == "1" || strings.EqualFold(v, "true")
}

func parseSigstoreBundle(raw []byte) (sigstoreBundle, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return sigstoreBundle{}, fmt.Errorf("cosign bundle: %w", err)
	}
	out := sigstoreBundle{}
	if cert, ok := doc["cert"].(string); ok {
		out.CertPEM = cert
	}
	if vm, ok := doc["verificationMaterial"].(map[string]any); ok {
		if cert, ok := vm["certificate"].(map[string]any); ok {
			if rawBytes, ok := cert["rawBytes"].(string); ok {
				der, err := decodeFlexible(rawBytes)
				if err != nil {
					return sigstoreBundle{}, err
				}
				out.CertPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
			}
		}
		if chain, ok := vm["x509CertificateChain"].(map[string]any); ok {
			if certs, ok := chain["certificates"].([]any); ok && len(certs) > 0 {
				if first, ok := certs[0].(map[string]any); ok {
					if rawBytes, ok := first["rawBytes"].(string); ok {
						der, err := decodeFlexible(rawBytes)
						if err != nil {
							return sigstoreBundle{}, err
						}
						out.CertPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
					}
				}
			}
		}
		if entries, ok := vm["tlogEntries"].([]any); ok && len(entries) > 0 {
			if entry, ok := entries[0].(map[string]any); ok {
				fillTlog(&out, entry)
			}
		}
	}
	if sig, err := signatureFromBundle(raw); err == nil {
		out.Signature = sig
	}
	if msg, ok := doc["messageSignature"].(map[string]any); ok {
		if md, ok := msg["messageDigest"].(map[string]any); ok {
			if digest, ok := md["digest"].(string); ok {
				if decoded, err := decodeFlexible(digest); err == nil {
					out.Payload = decoded
				}
			}
		}
	}
	if rb, ok := doc["rekorBundle"].(map[string]any); ok {
		fillLegacyRekor(&out, rb)
	}
	if out.CertPEM == "" {
		return sigstoreBundle{}, fmt.Errorf("sigstore bundle is missing a Fulcio certificate")
	}
	if len(out.Signature) == 0 {
		return sigstoreBundle{}, fmt.Errorf("cosign bundle is missing a signature")
	}
	return out, nil
}

func fillTlog(out *sigstoreBundle, entry map[string]any) {
	if body, ok := entry["canonicalizedBody"].(string); ok {
		if decoded, err := decodeFlexible(body); err == nil {
			out.Canonical = decoded
		}
	}
	proof, _ := entry["inclusionProof"].(map[string]any)
	if proof == nil {
		return
	}
	out.HasProof = true
	out.LogIndex = anyInt(proof["logIndex"])
	out.TreeSize = anyInt(proof["treeSize"])
	if root, ok := proof["rootHash"].(string); ok {
		out.RootHash, _ = decodeFlexible(root)
	}
	if hashes, ok := proof["hashes"].([]any); ok {
		for _, item := range hashes {
			if s, ok := item.(string); ok {
				if decoded, err := decodeFlexible(s); err == nil {
					out.Hashes = append(out.Hashes, decoded)
				}
			}
		}
	}
}

func fillLegacyRekor(out *sigstoreBundle, rb map[string]any) {
	payload, _ := rb["Payload"].(map[string]any)
	if payload == nil {
		payload, _ = rb["payload"].(map[string]any)
	}
	if payload != nil {
		out.LogIndex = anyInt(firstAny(payload["logIndex"], payload["LogIndex"]))
		if body, ok := payload["body"].(string); ok {
			if decoded, err := decodeFlexible(body); err == nil {
				out.Canonical = decoded
			} else {
				out.Canonical = []byte(body)
			}
		}
	}
	proof, _ := rb["inclusionProof"].(map[string]any)
	if proof == nil {
		proof, _ = rb["InclusionProof"].(map[string]any)
	}
	if proof == nil {
		return
	}
	out.HasProof = true
	if out.LogIndex == 0 {
		out.LogIndex = anyInt(proof["logIndex"])
	}
	out.TreeSize = anyInt(proof["treeSize"])
	if root, ok := proof["rootHash"].(string); ok {
		out.RootHash, _ = decodeFlexible(root)
	}
	if hashes, ok := proof["hashes"].([]any); ok {
		for _, item := range hashes {
			if s, ok := item.(string); ok {
				if decoded, err := decodeFlexible(s); err == nil {
					out.Hashes = append(out.Hashes, decoded)
				}
			}
		}
	}
}

func verifyFulcioChain(certPEM string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		der, err := decodeFlexible(strings.TrimSpace(certPEM))
		if err != nil {
			return nil, fmt.Errorf("fulcio certificate is not PEM")
		}
		block = &pem.Block{Type: "CERTIFICATE", Bytes: der}
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("fulcio certificate: %w", err)
	}
	roots, err := fulcioRoots()
	if err != nil {
		return nil, err
	}
	if roots == nil {
		return nil, fmt.Errorf("no Fulcio roots configured; set AGENT_FACTORY_FULCIO_ROOTS")
	}
	opts := x509.VerifyOptions{
		Roots:       roots,
		CurrentTime: time.Now(),
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning, x509.ExtKeyUsageAny},
	}
	if _, err := leaf.Verify(opts); err != nil {
		return nil, fmt.Errorf("fulcio certificate chain: %w", err)
	}
	return leaf, nil
}

func fulcioRoots() (*x509.CertPool, error) {
	paths := splitEnv("AGENT_FACTORY_FULCIO_ROOTS")
	if len(paths) == 0 {
		paths = splitEnv("AGENT_FACTORY_SIGSTORE_ROOTS")
	}
	if len(paths) == 0 {
		return nil, nil
	}
	pool := x509.NewCertPool()
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("fulcio root %s: %w", path, err)
		}
		if !pool.AppendCertsFromPEM(raw) {
			return nil, fmt.Errorf("fulcio root %s contains no certificates", path)
		}
	}
	return pool, nil
}

func verifyCertSignature(leaf *x509.Certificate, payloads [][]byte, sig []byte) bool {
	for _, payload := range payloads {
		switch pub := leaf.PublicKey.(type) {
		case *ecdsa.PublicKey:
			sum := sha256.Sum256(payload)
			if ecdsa.VerifyASN1(pub, sum[:], sig) || ecdsa.VerifyASN1(pub, payload, sig) {
				return true
			}
		case *rsa.PublicKey:
			sum := sha256.Sum256(payload)
			if rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil || rsa.VerifyPKCS1v15(pub, crypto.SHA256, payload, sig) == nil {
				return true
			}
		}
	}
	return false
}

func verifyRekorInclusion(bundle sigstoreBundle) error {
	if bundle.TreeSize <= 0 || len(bundle.RootHash) == 0 {
		return fmt.Errorf("rekor inclusion proof is incomplete")
	}
	leaf := bundle.Canonical
	if len(leaf) == 0 {
		return fmt.Errorf("rekor inclusion proof is missing the canonicalized body")
	}
	if !VerifyRFC6962Inclusion(leaf, bundle.RootHash, bundle.LogIndex, bundle.TreeSize, bundle.Hashes) {
		return fmt.Errorf("rekor inclusion proof verification failed")
	}
	return nil
}

// VerifyRFC6962Inclusion checks a Merkle inclusion proof for one leaf.
func VerifyRFC6962Inclusion(leaf, root []byte, index, size int64, hashes [][]byte) bool {
	if size <= 0 || index < 0 || index >= size {
		return false
	}
	computed := rfc6962LeafHash(leaf)
	fn, sn := index, size-1
	for _, sibling := range hashes {
		if sn == 0 {
			return false
		}
		if fn%2 == 1 || fn == sn {
			computed = rfc6962NodeHash(sibling, computed)
			for fn%2 == 0 && fn != 0 {
				fn >>= 1
				sn >>= 1
			}
		} else {
			computed = rfc6962NodeHash(computed, sibling)
		}
		fn >>= 1
		sn >>= 1
	}
	return sn == 0 && hmacEqual(computed, root)
}

func rfc6962LeafHash(leaf []byte) []byte {
	sum := sha256.Sum256(append([]byte{0x00}, leaf...))
	return sum[:]
}

func rfc6962NodeHash(left, right []byte) []byte {
	buf := make([]byte, 0, 1+len(left)+len(right))
	buf = append(buf, 0x01)
	buf = append(buf, left...)
	buf = append(buf, right...)
	sum := sha256.Sum256(buf)
	return sum[:]
}

func hmacEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

func anyInt(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int:
		return int64(t)
	case int64:
		return t
	case json.Number:
		n, _ := t.Int64()
		return n
	case string:
		var n int64
		fmt.Sscan(t, &n)
		return n
	default:
		return 0
	}
}

func firstAny(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func bundleHasCertificate(raw []byte) bool {
	trim := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trim, "{") {
		return false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	if _, ok := doc["cert"]; ok {
		return true
	}
	_, ok := doc["verificationMaterial"]
	return ok
}

// EncodeBundleForTest builds a legacy cosign bundle. Tests use this helper.
func EncodeBundleForTest(certPEM string, signature, body, root []byte, index, size int64, hashes [][]byte) []byte {
	encoded := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		encoded = append(encoded, base64.StdEncoding.EncodeToString(hash))
	}
	doc := map[string]any{
		"cert":            certPEM,
		"base64Signature": base64.StdEncoding.EncodeToString(signature),
		"rekorBundle": map[string]any{
			"Payload": map[string]any{
				"body":     base64.StdEncoding.EncodeToString(body),
				"logIndex": index,
			},
			"inclusionProof": map[string]any{
				"logIndex": index,
				"treeSize": size,
				"rootHash": base64.StdEncoding.EncodeToString(root),
				"hashes":   encoded,
			},
		},
	}
	raw, _ := json.Marshal(doc)
	return raw
}

// RFC6962RootForTest computes a Merkle root for test fixtures.
func RFC6962RootForTest(leaves [][]byte) []byte {
	if len(leaves) == 0 {
		sum := sha256.Sum256(nil)
		return sum[:]
	}
	level := make([][]byte, len(leaves))
	for i, leaf := range leaves {
		level[i] = rfc6962LeafHash(leaf)
	}
	for len(level) > 1 {
		var next [][]byte
		for i := 0; i < len(level); i += 2 {
			if i+1 == len(level) {
				next = append(next, level[i])
				continue
			}
			next = append(next, rfc6962NodeHash(level[i], level[i+1]))
		}
		level = next
	}
	return level[0]
}

// RFC6962ProofForTest returns the audit path for one leaf.
func RFC6962ProofForTest(leaves [][]byte, index int) [][]byte {
	if index < 0 || index >= len(leaves) {
		return nil
	}
	level := make([][]byte, len(leaves))
	for i, leaf := range leaves {
		level[i] = rfc6962LeafHash(leaf)
	}
	var proof [][]byte
	idx := index
	for len(level) > 1 {
		if idx%2 == 0 {
			if idx+1 < len(level) {
				proof = append(proof, level[idx+1])
			}
		} else {
			proof = append(proof, level[idx-1])
		}
		var next [][]byte
		for i := 0; i < len(level); i += 2 {
			if i+1 == len(level) {
				next = append(next, level[i])
				continue
			}
			next = append(next, rfc6962NodeHash(level[i], level[i+1]))
		}
		idx /= 2
		level = next
	}
	return proof
}
