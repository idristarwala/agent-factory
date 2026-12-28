package redact_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/redact"
)

func TestContainsSecretWalksJSONMapsAndPrefixes(t *testing.T) {
	if !redact.ContainsSecret(map[string]any{"api_key": "abcd"}, "") {
		t.Fatal("map secret key")
	}
	if !redact.ContainsSecret(`{"api_key":"abcd"}`, "") {
		t.Fatal("json quoted key")
	}
	if !redact.ContainsSecret("Authorization: Bearer tok_live_123", "") {
		t.Fatal("bearer")
	}
	if !redact.ContainsSecret("sk-ant-abc12345", "") {
		t.Fatal("anthropic prefix")
	}
	if !redact.ContainsSecret("ghp_abcdefgh", "") {
		t.Fatal("github prefix")
	}
	if !redact.ContainsSecret("AKIAIOSFODNN7EXAMPLE", "") {
		t.Fatal("aws prefix")
	}
	if !redact.ContainsSecret("postgres://agent:s3cret@127.0.0.1:5432/db", "") {
		t.Fatal("dsn password")
	}
	if redact.ContainsSecret(map[string]any{"api_key": ""}, "") {
		t.Fatal("empty secret values should not count")
	}
	if redact.ContainsSecret(map[string]any{"prompt_tokens": 12}, "") {
		t.Fatal("token usage keys are not secrets")
	}
}

func TestValueRedactsNestedStructs(t *testing.T) {
	type payload struct {
		APIKey string `json:"api_key"`
		Note   string `json:"note"`
	}
	got := redact.Value(payload{APIKey: "abcd", Note: "ok"}).(map[string]any)
	if got["api_key"] != "[redacted]" || got["note"] != "ok" {
		t.Fatalf("%#v", got)
	}
}
