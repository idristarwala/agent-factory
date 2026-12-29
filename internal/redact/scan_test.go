package redact_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/redact"
)

func TestScanFindsKeysAndIgnoresOrdinaryWords(t *testing.T) {
	if !redact.ScanFound("sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("openai-style key")
	}
	if !redact.ScanFound("postgres://agent:s3cret@127.0.0.1/db") {
		t.Fatal("connection string")
	}
	if !redact.ScanFound("-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----") {
		t.Fatal("private key")
	}
	if redact.ScanFound("token count is 4") {
		t.Fatal("token count is not a secret")
	}
	if redact.ScanFound("password policy") {
		t.Fatal("password policy is not a secret")
	}
	if redact.ScanFound(map[string]any{"prompt_tokens": 9}) {
		t.Fatal("usage keys are not secrets")
	}
}
