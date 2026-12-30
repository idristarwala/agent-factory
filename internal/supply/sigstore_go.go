package supply

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

//go:embed trusted_root.json
var embeddedTrustedRoot []byte

var testTrustedMaterial root.TrustedMaterial

// SetTrustedMaterialForTest overrides the pinned trusted root in unit tests.
func SetTrustedMaterialForTest(material root.TrustedMaterial) {
	testTrustedMaterial = material
}

func airgapOverrideConfigured() bool {
	return len(splitEnv("AGENT_FACTORY_FULCIO_ROOTS")) > 0 || len(splitEnv("AGENT_FACTORY_SIGSTORE_ROOTS")) > 0 || len(splitEnv("AGENT_FACTORY_REKOR_PUBKEYS")) > 0
}

func tufRefreshEnabled() bool {
	v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_SIGSTORE_TUF_REFRESH"))
	return v == "1" || strings.EqualFold(v, "true")
}

func loadTrustedMaterial() (root.TrustedMaterial, error) {
	if testTrustedMaterial != nil {
		return testTrustedMaterial, nil
	}
	if tufRefreshEnabled() {
		opts := tuf.DefaultOptions()
		client, err := tuf.New(opts)
		if err != nil {
			return nil, fmt.Errorf("sigstore tuf refresh: %w", err)
		}
		trusted, err := root.GetTrustedRoot(client)
		if err != nil {
			return nil, fmt.Errorf("sigstore tuf trusted root: %w", err)
		}
		return trusted, nil
	}
	trusted, err := root.NewTrustedRootFromJSON(embeddedTrustedRoot)
	if err != nil {
		return nil, fmt.Errorf("embedded sigstore trusted root: %w", err)
	}
	return trusted, nil
}

func verifyKeylessWithSigstoreGo(raw []byte, digest string) error {
	issuer := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TRUSTED_OIDC_ISSUER"))
	san := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TRUSTED_SIGNER_SAN"))
	if issuer == "" || san == "" {
		return fmt.Errorf("keyless verification requires AGENT_FACTORY_TRUSTED_OIDC_ISSUER and AGENT_FACTORY_TRUSTED_SIGNER_SAN")
	}
	entity := &bundle.Bundle{}
	if err := entity.UnmarshalJSON(raw); err != nil {
		return fmt.Errorf("sigstore bundle: %w", err)
	}
	material, err := loadTrustedMaterial()
	if err != nil {
		return err
	}
	sev, err := verify.NewVerifier(material, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return err
	}
	digest = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(digest)), "sha256:")
	sum, err := hex.DecodeString(digest)
	if err != nil || len(sum) != sha256.Size {
		return fmt.Errorf("pack digest is not a sha256 hex digest")
	}
	identity, err := verify.NewShortCertificateIdentity(issuer, "", san, "")
	if err != nil {
		return err
	}
	policy := verify.NewPolicy(verify.WithArtifactDigest("sha256", sum), verify.WithCertificateIdentity(identity))
	if _, err := sev.Verify(entity, policy); err != nil {
		return fmt.Errorf("sigstore-go verification failed: %w", err)
	}
	return nil
}

func verifySignedEntity(entity verify.SignedEntity, digest, issuer, san string) error {
	material, err := loadTrustedMaterial()
	if err != nil {
		return err
	}
	sev, err := verify.NewVerifier(material, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return err
	}
	digest = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(digest)), "sha256:")
	sum, err := hex.DecodeString(digest)
	if err != nil || len(sum) != sha256.Size {
		return fmt.Errorf("pack digest is not a sha256 hex digest")
	}
	identity, err := verify.NewShortCertificateIdentity(issuer, "", san, "")
	if err != nil {
		return err
	}
	policy := verify.NewPolicy(verify.WithArtifactDigest("sha256", sum), verify.WithCertificateIdentity(identity))
	_, err = sev.Verify(entity, policy)
	return err
}
