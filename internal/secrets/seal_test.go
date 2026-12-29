package secrets_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/secrets"
)

func TestSealRoundTripAndPlaintextCompat(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	sealed, err := secrets.Seal("webhook-secret")
	if err != nil {
		t.Fatal(err)
	}
	if sealed == "webhook-secret" || !secrets.IsSealed(sealed) {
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

func TestEnvelopeRotateRewrapsSecret(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	sealed, err := secrets.Seal("rotate-me")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(secrets.PreviousMasterKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv(secrets.MasterKeyEnv, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	rotated, err := secrets.Rotate(sealed)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := secrets.Open(rotated)
	if err != nil || opened != "rotate-me" {
		t.Fatalf("open rotated=%s %v", opened, err)
	}
}

func TestSealReusesProcessDEK(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	secrets.ResetDEKCacheForTest()
	if err := secrets.EnsureProcessDEK(); err != nil {
		t.Fatal(err)
	}
	first, err := secrets.SealAAD("one", "aad")
	if err != nil {
		t.Fatal(err)
	}
	second, err := secrets.SealAAD("two", "aad")
	if err != nil {
		t.Fatal(err)
	}
	dek := secrets.ProcessDEKForTest()
	if len(dek) != 32 || !bytes.Equal(secrets.EnvelopeDEKForTest(first), dek) || !bytes.Equal(secrets.EnvelopeDEKForTest(second), dek) {
		t.Fatal("SealAAD did not reuse the process DEK")
	}
	opened, err := secrets.OpenAAD(first, "aad")
	if err != nil || opened != "one" {
		t.Fatalf("open=%s %v", opened, err)
	}
}

func TestAADMismatchRejected(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	secrets.ResetDEKCacheForTest()
	sealed, err := secrets.SealAAD("column-secret", "meta:auth_session_secret:value")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.OpenAAD(sealed, "inbound_triggers:t1:secret"); err == nil {
		t.Fatal("expected AAD mismatch to fail")
	}
	opened, err := secrets.OpenAAD(sealed, "meta:auth_session_secret:value")
	if err != nil || opened != "column-secret" {
		t.Fatalf("open=%s %v", opened, err)
	}
}

func TestSignAWSIncludesSessionToken(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("AWS_SESSION_TOKEN", "sts-session-token")
	req, err := http.NewRequest(http.MethodPost, "https://kms.us-east-1.amazonaws.com/", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "TrentService.Decrypt")
	if err := secrets.SignAWSForTest(req, []byte("{}"), "us-east-1", "kms"); err != nil {
		t.Fatal(err)
	}
	auth := req.Header.Get("Authorization")
	if !strings.Contains(auth, "x-amz-security-token") {
		t.Fatalf("signed headers missing session token: %s", auth)
	}
	if req.Header.Get("X-Amz-Security-Token") != "sts-session-token" {
		t.Fatalf("token header=%s", req.Header.Get("X-Amz-Security-Token"))
	}
}

func TestProcessDEKCachedAcrossOpens(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	secrets.ResetDEKCacheForTest()
	sealed, err := secrets.SealAAD("session-secret", "meta:auth_session_secret:value")
	if err != nil {
		t.Fatal(err)
	}
	first, err := secrets.OpenAAD(sealed, "meta:auth_session_secret:value")
	if err != nil || first != "session-secret" {
		t.Fatalf("first open %s %v", first, err)
	}
	second, err := secrets.OpenAAD(sealed, "meta:auth_session_secret:value")
	if err != nil || second != "session-secret" {
		t.Fatalf("cached open %s %v", second, err)
	}
}
