package redact_test

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/redact"
)

func TestTextMasksPersonalData(t *testing.T) {
	cases := []string{
		"write to jane.doe@example.com please",
		"call 415-555-0134 today",
		"ssn 123-45-6789 on file",
		"card 4111 1111 1111 1111 charged",
		"ship to 123 Market Street",
	}
	for _, sample := range cases {
		got := redact.Text(sample)
		if got == sample || !strings.Contains(got, "[redacted]") {
			t.Fatalf("expected PII mask for %q, got %q", sample, got)
		}
		if redact.Text(got) != got {
			t.Fatalf("redaction must be deterministic for %q", sample)
		}
	}
}

func TestValueMasksPersonalKeysAndLeavesMeasures(t *testing.T) {
	got := redact.Value(map[string]any{
		"customer_name": "Ada Lovelace",
		"loyalty_id":    "LOY-998877",
		"email":         "ada@example.com",
		"store_id":      "S2",
		"sales_qty":     4,
		"sku":           "SKU-G1",
	}).(map[string]any)
	for _, key := range []string{"customer_name", "loyalty_id", "email"} {
		if got[key] != "[redacted]" {
			t.Fatalf("%s=%#v", key, got[key])
		}
	}
	if got["store_id"] != "S2" || got["sku"] != "SKU-G1" {
		t.Fatalf("analytical fields changed: %#v", got)
	}
}

func TestContainsPIIDetectsPlantedValues(t *testing.T) {
	if !redact.ContainsPII("reach me at hidden.person@example.com") {
		t.Fatal("email")
	}
	if redact.ContainsPII(map[string]any{"store_id": "S2", "sales_qty": 3}) {
		t.Fatal("plain retail measures are not PII")
	}
}
