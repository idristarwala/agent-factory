package secrets_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/secrets"
)

func TestSealRoundTripAndPlaintextCompat(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	sealed, err := secrets.Seal("webhook-secret")
	if err != nil {
		t.Fatal(err)
	}
	if sealed == "webhook-secret" || sealed[:7] != "enc:v1:" {
		t.Fatalf("sealed=%s", sealed)
	}
	opened, err := secrets.Open(sealed)
	if err != nil || opened != "webhook-secret" {
		t.Fatalf("open=%s %v", opened, err)
	}
	legacy, err := secrets.Open("plain-legacy")
	if err != nil || legacy != "plain-legacy" {
		t.Fatalf("legacy=%s %v", legacy, err)
	}
}

func TestSealWithoutKeyKeepsPlaintext(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "")
	got, err := secrets.Seal("still-plain")
	if err != nil || got != "still-plain" {
		t.Fatalf("%s %v", got, err)
	}
}
