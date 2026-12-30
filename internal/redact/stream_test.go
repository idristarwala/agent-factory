package redact

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStreamRedactorSplitsSecretsAcrossChunks(t *testing.T) {
	secret := "sk-abcdefghijklmnopqrstuvwxyz012345"
	plain := "prefix " + secret + " suffix"
	for _, size := range []int{1, 3, 7} {
		r := NewStreamRedactorHoldback(16)
		var out strings.Builder
		for i := 0; i < len(plain); i += size {
			end := i + size
			if end > len(plain) {
				end = len(plain)
			}
			out.WriteString(r.Write(plain[i:end]))
		}
		out.WriteString(r.Flush())
		got := out.String()
		if strings.Contains(got, secret) {
			t.Fatalf("chunk %d leaked secret: %q", size, got)
		}
		if !strings.Contains(got, "[redacted]") {
			t.Fatalf("chunk %d missing redaction: %q", size, got)
		}
		if !strings.Contains(got, "prefix ") || !strings.Contains(got, " suffix") {
			t.Fatalf("chunk %d dropped benign text: %q", size, got)
		}
	}
}

func TestStreamRedactorHoldsPEMUntilComplete(t *testing.T) {
	pem := "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----"
	r := NewStreamRedactorHoldback(8)
	var emitted strings.Builder
	for i := 0; i < len(pem); i += 5 {
		end := i + 5
		if end > len(pem) {
			end = len(pem)
		}
		part := r.Write(pem[i:end])
		if strings.Contains(part, "MIIEvQ") || strings.Contains(part, "BEGIN PRIVATE") {
			t.Fatalf("partial PEM leaked: %q", part)
		}
		emitted.WriteString(part)
	}
	emitted.WriteString(r.Flush())
	got := emitted.String()
	if strings.Contains(got, "MIIEvQ") || strings.Contains(got, "BEGIN PRIVATE KEY") {
		t.Fatalf("PEM leaked after flush: %q", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("expected PEM redaction, got %q", got)
	}
}

func TestStreamRedactorFlushPreservesBenignText(t *testing.T) {
	text := "hello café 世界 — no secrets here"
	r := NewStreamRedactor()
	var out strings.Builder
	for _, ch := range text {
		out.WriteString(r.Write(string(ch)))
	}
	out.WriteString(r.Flush())
	if out.String() != text {
		t.Fatalf("benign stream changed: %q", out.String())
	}
	if !utf8.ValidString(out.String()) {
		t.Fatal("flush produced invalid UTF-8")
	}
}

func TestRegisterScrubsLeaseTokens(t *testing.T) {
	token := "lease_live_token_value_9f3a"
	Register(token)
	t.Cleanup(func() { Unregister(token) })
	got := Text("Authorization " + token + " ok")
	if strings.Contains(got, token) {
		t.Fatalf("registered token leaked: %q", got)
	}
	r := NewStreamRedactorHoldback(8)
	var out strings.Builder
	for i := 0; i < len(token); i++ {
		out.WriteString(r.Write(string(token[i])))
	}
	out.WriteString(r.Flush())
	if strings.Contains(out.String(), token) {
		t.Fatalf("stream leaked registered token: %q", out.String())
	}
}
