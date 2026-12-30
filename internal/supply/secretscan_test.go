package supply

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanSecretsFlagsKeysAndIgnoresPlaceholders(t *testing.T) {
	dir := t.TempDir()
	live := "api_key: sk-livevalue0123456789abcdef\npassword: changeme\n# agent-factory:allow-secret\ntoken: ghp_thiswouldnormallymatch0123456789\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(live), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "readme.md"), []byte("use ${API_KEY} in production\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, err := ScanSecrets(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("expected live api_key finding")
	}
	for _, hit := range hits {
		if hit.Excerpt != "[redacted]" {
			t.Fatalf("excerpt leaked: %#v", hit)
		}
	}
	if err := RefuseSecrets(dir); err == nil {
		t.Fatal("install should refuse secrets")
	}
}

func TestScanSecretsAllowsDocumentedPlaceholders(t *testing.T) {
	hits := ScanSecretText("domain.yaml", "api_key: ${AGENT_FACTORY_SOURCE_SECRET_DEMO}\npassword: placeholder\n")
	if len(hits) != 0 {
		t.Fatalf("placeholders should be ignored: %#v", hits)
	}
}

func TestScanSecretsFindsPEM(t *testing.T) {
	hits := ScanSecretText("key.pem", "-----BEGIN PRIVATE KEY-----\nMIIB\n-----END PRIVATE KEY-----\n")
	if len(hits) == 0 || hits[0].Kind != "private_key" {
		t.Fatalf("%#v", hits)
	}
}
