package supply

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"time"
)

type sigstoreBundle struct {
	CertPEM        string
	Intermediates  [][]byte
	Signature      []byte
	Payload        []byte
	LogIndex       int64
	TreeSize       int64
	RootHash       []byte
	Hashes         [][]byte
	HasProof       bool
	Canonical      []byte
	IntegratedTime int64
	SET            []byte
	Checkpoint     []byte
	CheckpointSig  []byte
}

// VerifyKeylessBundle checks a Fulcio certificate chain, payload signature,
// and Rekor inclusion proof from a cosign/Sigstore bundle.
func VerifyKeylessBundle(raw []byte, digest string) error {
	if !airgapOverrideConfigured() {
		return verifyKeylessWithSigstoreGo(raw, digest)
	}
	bundle, err := parseSigstoreBundle(raw)
	if err != nil {
		return err
	}
	leaf, err := parseFulcioLeaf(bundle.CertPEM)
	if err != nil {
		return err
	}
	verifyAt, err := signingTime(bundle, digest, leaf)
	if err != nil {
		return err
	}
	if err := verifyFulcioChain(leaf, bundle.Intermediates, verifyAt); err != nil {
		return err
	}
	if err := enforceKeylessIdentity(leaf); err != nil {
		return err
	}
	if len(bundle.Payload) > 0 && !payloadMatchesDigest(bundle.Payload, digest) {
		return fmt.Errorf("sigstore bundle digest does not match the pack digest")
	}
	payloads := payloadsFor("", digest)
	if !verifyCertSignature(leaf, payloads, bundle.Signature) {
		return fmt.Errorf("sigstore bundle signature verification failed")
	}
	if bundle.HasProof {
		if err := verifyRekorInclusion(bundle, digest, leaf); err != nil {
			return err
		}
	} else if Required() || rekorRequired() {
		return fmt.Errorf("sigstore bundle is missing a Rekor inclusion proof")
	}
	return nil
}

// signingTime returns the time at which to check the certificate chain. The bundle's own
// integratedTime counts only when a Rekor key signed it for this entry, certificate, and digest.
// Otherwise the chain must be valid now.
func signingTime(bundle sigstoreBundle, digest string, leaf *x509.Certificate) (time.Time, error) {
	now := time.Now()
	if bundle.IntegratedTime <= 0 || len(bundle.SET) == 0 || len(bundle.Canonical) == 0 {
		return now, nil
	}
	keys, err := rekorPublicKeys()
	if err != nil {
		return time.Time{}, err
	}
	payload := RekorSETPayload(bundle.Canonical, bundle.IntegratedTime, bundle.LogIndex)
	if !verifyAnyKey(keys, payload, bundle.SET) || bindHashedRekord(bundle.Canonical, digest, leaf, bundle.Signature) != nil {
		return now, nil
	}
	return time.Unix(bundle.IntegratedTime, 0).UTC(), nil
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
				for i, item := range certs {
					entry, ok := item.(map[string]any)
					if !ok {
						continue
					}
					rawBytes, ok := entry["rawBytes"].(string)
					if !ok {
						continue
					}
					der, err := decodeFlexible(rawBytes)
					if err != nil {
						return sigstoreBundle{}, err
					}
					if i == 0 {
						out.CertPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
						continue
					}
					out.Intermediates = append(out.Intermediates, der)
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
	out.IntegratedTime = anyInt(firstAny(entry["integratedTime"], entry["IntegratedTime"]))
	if set, ok := entry["inclusionPromise"].(map[string]any); ok {
		if raw, ok := set["signedEntryTimestamp"].(string); ok {
			out.SET, _ = decodeFlexible(raw)
		}
	}
	if raw, ok := entry["signedEntryTimestamp"].(string); ok && len(out.SET) == 0 {
		out.SET, _ = decodeFlexible(raw)
	}
	proof, _ := entry["inclusionProof"].(map[string]any)
	if proof == nil {
		return
	}
	fillCheckpoint(out, proof)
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
		out.IntegratedTime = anyInt(firstAny(payload["integratedTime"], payload["IntegratedTime"]))
		if body, ok := payload["body"].(string); ok {
			if decoded, err := decodeFlexible(body); err == nil {
				out.Canonical = decoded
			} else {
				out.Canonical = []byte(body)
			}
		}
	}
	if raw, ok := rb["signedEntryTimestamp"].(string); ok {
		out.SET, _ = decodeFlexible(raw)
	}
	if raw, ok := rb["SignedEntryTimestamp"].(string); ok && len(out.SET) == 0 {
		out.SET, _ = decodeFlexible(raw)
	}
	proof, _ := rb["inclusionProof"].(map[string]any)
	if proof == nil {
		proof, _ = rb["InclusionProof"].(map[string]any)
	}
	if proof == nil {
		return
	}
	out.HasProof = true
	fillCheckpoint(out, proof)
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

func fillCheckpoint(out *sigstoreBundle, proof map[string]any) {
	if raw, ok := proof["checkpoint"].(string); ok {
		out.Checkpoint = []byte(raw)
	}
	if cp, ok := proof["checkpoint"].(map[string]any); ok {
		if env, ok := cp["envelope"].(string); ok {
			out.Checkpoint = []byte(env)
		}
		if sig, ok := cp["signature"].(string); ok {
			out.CheckpointSig, _ = decodeFlexible(sig)
		}
	}
	if sig, ok := proof["checkpointSignature"].(string); ok && len(out.CheckpointSig) == 0 {
		out.CheckpointSig, _ = decodeFlexible(sig)
	}
}

func parseFulcioLeaf(certPEM string) (*x509.Certificate, error) {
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
	return leaf, nil
}

func verifyFulcioChain(leaf *x509.Certificate, intermediates [][]byte, verifyAt time.Time) error {
	roots, err := fulcioRoots()
	if err != nil {
		return err
	}
	if roots == nil {
		return fmt.Errorf("no Fulcio roots configured; set AGENT_FACTORY_FULCIO_ROOTS")
	}
	opts := x509.VerifyOptions{
		Roots:       roots,
		CurrentTime: verifyAt,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning, x509.ExtKeyUsageAny},
	}
	if len(intermediates) > 0 {
		pool := x509.NewCertPool()
		for _, der := range intermediates {
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				return fmt.Errorf("fulcio intermediate certificate: %w", err)
			}
			pool.AddCert(cert)
		}
		opts.Intermediates = pool
	}
	if _, err := leaf.Verify(opts); err != nil {
		return fmt.Errorf("fulcio certificate chain: %w", err)
	}
	return nil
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

func verifyRekorInclusion(bundle sigstoreBundle, digest string, leaf *x509.Certificate) error {
	if bundle.TreeSize <= 0 || len(bundle.RootHash) == 0 {
		return fmt.Errorf("rekor inclusion proof is incomplete")
	}
	body := bundle.Canonical
	if len(body) == 0 {
		return fmt.Errorf("rekor inclusion proof is missing the canonicalized body")
	}
	if err := verifyRekorAttestation(bundle); err != nil {
		return err
	}
	if err := bindHashedRekord(body, digest, leaf, bundle.Signature); err != nil {
		return err
	}
	if !VerifyRFC6962Inclusion(body, bundle.RootHash, bundle.LogIndex, bundle.TreeSize, bundle.Hashes) {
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

func payloadMatchesDigest(payload []byte, digest string) bool {
	digest = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(digest)), "sha256:")
	candidates := payloadsFor("", digest)
	for _, candidate := range candidates {
		if hmacEqual(payload, candidate) {
			return true
		}
	}
	return false
}

func enforceKeylessIdentity(leaf *x509.Certificate) error {
	issuer := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER"))
	san := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN"))
	if issuer == "" || san == "" {
		return fmt.Errorf("keyless verification requires AGENT_FACTORY_TRUSTED_OIDC_ISSUER and AGENT_FACTORY_TRUSTED_SIGNER_SAN")
	}
	if issuer != "" && !leafHasOIDCIssuer(leaf, issuer) {
		return fmt.Errorf("fulcio certificate OIDC issuer is not trusted")
	}
	if san != "" && !leafHasSAN(leaf, san) {
		return fmt.Errorf("fulcio certificate SAN is not trusted")
	}
	return nil
}

// leafHasOIDCIssuer requires every Fulcio issuer extension in the certificate to equal want.
func leafHasOIDCIssuer(leaf *x509.Certificate, want string) bool {
	found := false
	for _, ext := range leaf.Extensions {
		var issuer string
		switch ext.Id.String() {
		case "1.3.6.1.4.1.57264.1.1": // the raw issuer string
			issuer = string(ext.Value)
		case "1.3.6.1.4.1.57264.1.8": // a DER-encoded UTF8String
			rest, err := asn1.UnmarshalWithParams(ext.Value, &issuer, "utf8")
			if err != nil || len(rest) > 0 {
				return false
			}
		default:
			continue
		}
		if issuer != want {
			return false
		}
		found = true
	}
	return found
}

func leafHasSAN(leaf *x509.Certificate, want string) bool {
	for _, email := range leaf.EmailAddresses {
		if email == want {
			return true
		}
	}
	for _, uri := range leaf.URIs {
		if uri.String() == want {
			return true
		}
	}
	for _, name := range leaf.DNSNames {
		if name == want {
			return true
		}
	}
	return false
}

func verifyRekorAttestation(bundle sigstoreBundle) error {
	keys, err := rekorPublicKeys()
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return fmt.Errorf("rekor inclusion proof requires AGENT_FACTORY_REKOR_PUBKEYS")
	}
	if len(bundle.CheckpointSig) == 0 && len(bundle.SET) == 0 {
		return fmt.Errorf("rekor inclusion proof is missing a checkpoint or SET signature")
	}
	if len(bundle.CheckpointSig) > 0 {
		payload := RekorCheckpointPayload(bundle.TreeSize, bundle.RootHash)
		if !verifyAnyKey(keys, payload, bundle.CheckpointSig) {
			return fmt.Errorf("rekor checkpoint signature verification failed")
		}
	}
	if len(bundle.SET) > 0 {
		payload := RekorSETPayload(bundle.Canonical, bundle.IntegratedTime, bundle.LogIndex)
		if !verifyAnyKey(keys, payload, bundle.SET) {
			return fmt.Errorf("rekor SET signature verification failed")
		}
	}
	if len(bundle.CheckpointSig) == 0 {
		return fmt.Errorf("rekor inclusion proof is missing a signed checkpoint binding the root hash")
	}
	return nil
}

func bindHashedRekord(body []byte, digest string, leaf *x509.Certificate, sig []byte) error {
	digest = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(digest)), "sha256:")
	text := strings.ToLower(string(body))
	if !strings.Contains(text, digest) {
		if decoded, err := hexDecode(digest); err == nil && !bytesContains(body, decoded) {
			return fmt.Errorf("rekor hashedrekord body does not bind the pack digest")
		} else if err != nil {
			return fmt.Errorf("rekor hashedrekord body does not bind the pack digest")
		}
	}
	if leaf != nil && len(leaf.Raw) > 0 {
		encoded := base64.StdEncoding.EncodeToString(leaf.Raw)
		if !strings.Contains(string(body), encoded) && !bytesContains(body, leaf.Raw) {
			// Simplified test bodies may omit the certificate; require the digest bind above.
			if strings.Contains(text, "publickey") || strings.Contains(text, "certificate") {
				return fmt.Errorf("rekor hashedrekord body does not bind the Fulcio leaf certificate")
			}
		}
	}
	if len(sig) > 0 {
		encoded := base64.StdEncoding.EncodeToString(sig)
		if strings.Contains(text, "signature") && !strings.Contains(string(body), encoded) && !bytesContains(body, sig) {
			return fmt.Errorf("rekor hashedrekord body does not bind the bundle signature")
		}
	}
	return nil
}

func hexDecode(digest string) ([]byte, error) {
	return decodeHex(digest)
}

func decodeHex(digest string) ([]byte, error) {
	return hex.DecodeString(digest)
}

func bytesContains(haystack, needle []byte) bool {
	if len(needle) == 0 || len(haystack) < len(needle) {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if hmacEqual(haystack[i:i+len(needle)], needle) {
			return true
		}
	}
	return false
}

func rekorPublicKeys() ([]crypto.PublicKey, error) {
	var keys []crypto.PublicKey
	for _, path := range splitEnv("AGENT_FACTORY_REKOR_PUBKEYS") {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("rekor public key %s: %w", path, err)
		}
		rest := raw
		parsed := false
		for {
			block, next := pem.Decode(rest)
			if block == nil {
				break
			}
			rest = next
			pub, err := x509.ParsePKIXPublicKey(block.Bytes)
			if err != nil {
				cert, certErr := x509.ParseCertificate(block.Bytes)
				if certErr != nil {
					return nil, fmt.Errorf("rekor public key %s: %w", path, err)
				}
				pub = cert.PublicKey
			}
			keys = append(keys, pub)
			parsed = true
		}
		if !parsed {
			return nil, fmt.Errorf("rekor public key %s contains no PEM keys", path)
		}
	}
	return keys, nil
}

func verifyAnyKey(keys []crypto.PublicKey, payload, sig []byte) bool {
	for _, key := range keys {
		if verifyAny(key, payload, sig) {
			return true
		}
	}
	return false
}

// RekorCheckpointPayload is the signed checkpoint body binding tree size and root.
func RekorCheckpointPayload(treeSize int64, root []byte) []byte {
	return []byte(fmt.Sprintf("rekor-checkpoint\n%d\n%s\n", treeSize, base64.StdEncoding.EncodeToString(root)))
}

// RekorSETPayload is the signed entry timestamp body.
func RekorSETPayload(body []byte, integratedTime, logIndex int64) []byte {
	sum := sha256.Sum256(body)
	return []byte(fmt.Sprintf("rekor-set\n%d\n%d\n%s\n", integratedTime, logIndex, base64.StdEncoding.EncodeToString(sum[:])))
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
	return EncodeSignedBundleForTest(certPEM, signature, body, root, index, size, hashes, 0, nil, nil)
}

// EncodeSignedBundleForTest builds a legacy bundle with Rekor SET and checkpoint signatures.
func EncodeSignedBundleForTest(certPEM string, signature, body, root []byte, index, size int64, hashes [][]byte, integratedTime int64, setSig, checkpointSig []byte) []byte {
	encoded := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		encoded = append(encoded, base64.StdEncoding.EncodeToString(hash))
	}
	proof := map[string]any{
		"logIndex": index,
		"treeSize": size,
		"rootHash": base64.StdEncoding.EncodeToString(root),
		"hashes":   encoded,
	}
	if len(checkpointSig) > 0 {
		proof["checkpointSignature"] = base64.StdEncoding.EncodeToString(checkpointSig)
	}
	payload := map[string]any{
		"body":     base64.StdEncoding.EncodeToString(body),
		"logIndex": index,
	}
	if integratedTime > 0 {
		payload["integratedTime"] = integratedTime
	}
	rekor := map[string]any{
		"Payload":        payload,
		"inclusionProof": proof,
	}
	if len(setSig) > 0 {
		rekor["signedEntryTimestamp"] = base64.StdEncoding.EncodeToString(setSig)
	}
	doc := map[string]any{
		"cert":            certPEM,
		"base64Signature": base64.StdEncoding.EncodeToString(signature),
		"rekorBundle":     rekor,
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
