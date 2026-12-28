package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	SignatureHeader    = "X-AgentFactory-Signature"
	TimestampHeader    = "X-AgentFactory-Timestamp"
	HubSignatureHeader = "X-Hub-Signature-256"
)

// SignWebhook returns sha256=<hex> HMAC of timestamp.body when timestamp is set, otherwise of body.
func SignWebhook(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	if timestamp != "" {
		_, _ = mac.Write([]byte(timestamp))
		_, _ = mac.Write([]byte("."))
	}
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhook checks an HMAC-SHA256 signature with a constant-time compare.
// When timestamp is present, only the timestamp-bound MAC is accepted.
func VerifyWebhook(secret, signature, timestamp string, body []byte, window time.Duration, now time.Time) error {
	return VerifyWebhookOpts(secret, signature, timestamp, body, window, now, false)
}

// VerifyWebhookOpts verifies a webhook. rawCompat allows a missing timestamp.
func VerifyWebhookOpts(secret, signature, timestamp string, body []byte, window time.Duration, now time.Time, rawCompat bool) error {
	if strings.TrimSpace(secret) == "" {
		return fmt.Errorf("webhook trigger has no secret")
	}
	sig := strings.TrimSpace(signature)
	sig = strings.TrimPrefix(strings.ToLower(sig), "sha256=")
	if sig == "" {
		return fmt.Errorf("missing webhook signature")
	}
	timestamp = strings.TrimSpace(timestamp)
	if timestamp == "" && !rawCompat {
		return fmt.Errorf("X-AgentFactory-Timestamp is required")
	}
	if timestamp != "" && window > 0 {
		unix, err := strconv.ParseInt(timestamp, 10, 64)
		var ts time.Time
		if err == nil {
			ts = time.Unix(unix, 0).UTC()
		} else {
			parsed, perr := time.Parse(time.RFC3339, timestamp)
			if perr != nil {
				return fmt.Errorf("invalid webhook timestamp")
			}
			ts = parsed.UTC()
		}
		delta := now.UTC().Sub(ts)
		if delta < 0 {
			delta = -delta
		}
		if delta > window {
			return fmt.Errorf("webhook timestamp is outside the replay window")
		}
	}
	want := SignWebhook(secret, timestamp, body)
	_, wantHex, _ := strings.Cut(want, "=")
	if subtle.ConstantTimeCompare([]byte(sig), []byte(wantHex)) != 1 {
		return fmt.Errorf("webhook signature mismatch")
	}
	return nil
}

// RawIdempotencyKey is the default replay key for raw-HMAC webhooks.
func RawIdempotencyKey(signature string, body []byte) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(signature) + "." + string(body)))
	return hex.EncodeToString(sum[:])
}
