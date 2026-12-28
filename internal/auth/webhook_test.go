package auth_test

import (
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
)

func TestVerifyWebhookRequiresTimestampAndRejectsRawFallback(t *testing.T) {
	secret := "s3cret"
	body := []byte(`{"ok":true}`)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ts := "1767225600"
	if err := auth.VerifyWebhook(secret, auth.SignWebhook(secret, "", body), "", body, 5*time.Minute, now); err == nil {
		t.Fatal("missing timestamp must refuse")
	}
	if err := auth.VerifyWebhook(secret, auth.SignWebhook(secret, ts, body), ts, body, 5*time.Minute, now); err != nil {
		t.Fatal(err)
	}
	if err := auth.VerifyWebhook(secret, auth.SignWebhook(secret, "", body), ts, body, 5*time.Minute, now); err == nil {
		t.Fatal("raw-body HMAC must not satisfy a timestamped request")
	}
	if err := auth.VerifyWebhookOpts(secret, auth.SignWebhook(secret, "", body), "", body, 5*time.Minute, now, true); err != nil {
		t.Fatal(err)
	}
}
