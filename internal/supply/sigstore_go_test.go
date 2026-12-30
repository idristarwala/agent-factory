package supply

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	protorekor "github.com/sigstore/protobuf-specs/gen/pb-go/rekor/v1"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/tlog"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestSigstoreGoKeylessBundleVerification(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	SetTrustedMaterialForTest(vs)
	t.Cleanup(func() { SetTrustedMaterialForTest(nil) })

	identity := "signer@example.com"
	issuer := "https://accounts.example.com"
	artifact := []byte("pack-bytes")
	entity, err := vs.Sign(identity, issuer, artifact)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := bundleFromEntity(vs, entity)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(artifact)
	digest := hex.EncodeToString(sum[:])

	t.Setenv("AGENT_FACTORY_FULCIO_ROOTS", "")
	t.Setenv("AGENT_FACTORY_REKOR_PUBKEYS", "")
	t.Setenv("AGENT_FACTORY_SIGSTORE_ROOTS", "")
	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", issuer)
	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", identity)
	if err := VerifyKeylessBundle(raw, digest); err != nil {
		t.Fatalf("valid bundle: %v", err)
	}

	wrong := sha256.Sum256([]byte("other-bytes"))
	if err := VerifyKeylessBundle(raw, hex.EncodeToString(wrong[:])); err == nil {
		t.Fatal("tampered digest must fail")
	}

	parsed := &bundle.Bundle{}
	if err := parsed.UnmarshalJSON(raw); err != nil {
		t.Fatal(err)
	}
	if len(parsed.VerificationMaterial.TlogEntries) == 0 || parsed.VerificationMaterial.TlogEntries[0].InclusionProof == nil {
		t.Fatal("expected inclusion proof")
	}
	parsed.VerificationMaterial.TlogEntries[0].InclusionProof.RootHash = []byte("forged-root-hash-value-32-bytes!")
	forgedJSON, err := protojson.Marshal(parsed.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyKeylessBundle(forgedJSON, digest); err == nil {
		t.Fatal("forged proof must fail")
	}

	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", "other@example.com")
	if err := VerifyKeylessBundle(raw, digest); err == nil {
		t.Fatal("wrong SAN must fail")
	}
	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", identity)
	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", "https://evil.example")
	if err := VerifyKeylessBundle(raw, digest); err == nil {
		t.Fatal("wrong issuer must fail")
	}
	t.Setenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER", "")
	t.Setenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN", "")
	if err := VerifyKeylessBundle(raw, digest); err == nil {
		t.Fatal("missing issuer/SAN policy must fail closed")
	}
}

func bundleFromEntity(vs *ca.VirtualSigstore, entity *ca.TestEntity) ([]byte, error) {
	content, err := entity.VerificationContent()
	if err != nil {
		return nil, err
	}
	cert := content.(*bundle.Certificate).Certificate()
	sigContent, err := entity.SignatureContent()
	if err != nil {
		return nil, err
	}
	msg := sigContent.(*bundle.MessageSignature)
	entries, err := entity.TlogEntries()
	if err != nil {
		return nil, err
	}
	timestamps, err := entity.Timestamps()
	if err != nil {
		return nil, err
	}
	pb := &protobundle.Bundle{
		MediaType: "application/vnd.dev.sigstore.bundle.v0.3+json",
		Content: &protobundle.Bundle_MessageSignature{
			MessageSignature: &protocommon.MessageSignature{
				MessageDigest: &protocommon.HashOutput{
					Algorithm: protocommon.HashAlgorithm_SHA2_256,
					Digest:    msg.Digest(),
				},
				Signature: msg.Signature(),
			},
		},
		VerificationMaterial: &protobundle.VerificationMaterial{
			Content: &protobundle.VerificationMaterial_Certificate{
				Certificate: &protocommon.X509Certificate{RawBytes: cert.Raw},
			},
		},
	}
	for _, entry := range entries {
		tle := entry.TransparencyLogEntry()
		proof, err := vs.GetInclusionProof(tle.CanonicalizedBody)
		if err != nil {
			return nil, err
		}
		var set []byte
		if tle.InclusionPromise != nil {
			set = tle.InclusionPromise.SignedEntryTimestamp
		}
		logID, err := hex.DecodeString(entry.LogKeyID())
		if err != nil {
			logID = tle.GetLogId().GetKeyId()
		}
		rebuilt, err := tlog.NewEntry(tle.CanonicalizedBody, tle.IntegratedTime, *proof.LogIndex, logID, set, proof)
		if err != nil {
			return nil, err
		}
		rebuiltTLE := rebuilt.TransparencyLogEntry()
		rebuiltTLE.KindVersion = &protorekor.KindVersion{Kind: "hashedrekord", Version: "0.0.1"}
		if rebuiltTLE.InclusionProof != nil {
			rebuiltTLE.InclusionProof.LogIndex = *proof.LogIndex
		}
		pb.VerificationMaterial.TlogEntries = append(pb.VerificationMaterial.TlogEntries, rebuiltTLE)
	}
	for _, ts := range timestamps {
		pb.VerificationMaterial.TimestampVerificationData = &protobundle.TimestampVerificationData{
			Rfc3161Timestamps: []*protocommon.RFC3161SignedTimestamp{{SignedTimestamp: ts}},
		}
	}
	return protojson.Marshal(pb)
}
