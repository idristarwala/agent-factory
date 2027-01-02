package redact_test

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/redact"
)

func TestPersonalTextMasksPersonalData(t *testing.T) {
	cases := []string{
		"write to jane.doe@example.com please",
		"call 415-555-0134 today",
		"ssn 123-45-6789 on file",
		"card 4111 1111 1111 1111 charged",
		"ship to 123 Market Street",
	}
	for _, sample := range cases {
		got := redact.PersonalText(sample)
		if got == sample || !strings.Contains(got, "[redacted]") {
			t.Fatalf("expected PII mask for %q, got %q", sample, got)
		}
		if redact.PersonalText(got) != got {
			t.Fatalf("redaction must be deterministic for %q", sample)
		}
		if redact.Text(sample) != sample {
			t.Fatalf("secret redaction must leave personal data alone: %q", sample)
		}
	}
}

func TestPersonalTextLeavesOrdinaryRetailText(t *testing.T) {
	keep := []string{
		"pump 4 was off for 3 days on the same road",
		"2 units returned in the same way",
		"sold 20 of the new items in court",
		"barcode 5901234123457",
		"ean 4006381333931",
	}
	for _, sample := range keep {
		if got := redact.PersonalText(sample); got != sample {
			t.Fatalf("ordinary text changed: %q -> %q", sample, got)
		}
	}
}

func TestPersonalValueMasksNamesAndKeepsChannelCounts(t *testing.T) {
	got := redact.PersonalValue(map[string]any{
		"customerName":          "Ada Lovelace",
		"Customer Fname":        "Ada",
		"Customer Lname":        "Lovelace",
		"Customer Street":       "12 Market Street",
		"guest_name":            "Grace Hopper",
		"customer_phone_number": "415-555-0199",
		"emails":                "ada@example.com",
		"loyalty_id":            "LOY-998877",
		"store_id":              "S2",
		"sales_qty":             4,
		"sku":                   "SKU-G1",
		"ip_address":            "10.0.0.8",
		"store_address":         "warehouse dock",
		"by_channel":            map[string]any{"mobile": 42, "email": 12},
		"evidence":              map[string]any{"name": "customer_name", "value": "Ada Lovelace"},
		"cust_name":             "Ada Lovelace",
		"passenger_name":        "Grace Hopper",
		"loyaltyid":             "LOY-1",
		"cardnumber":            "4111111111111111",
		"email_open_rate":       0.42,
		"mobile_sessions":       18,
		"phone_orders":          7,
		"email_sent":            11,
		"email_campaign":        "spring",
		"phone_model":           "pixel",
		"loyalty_tier":          "gold",
		"street_count":          4,
		"order_id":              int64(9007199254740993),
		"phone_1":               "4155550100",
		"phone2":                "4155550101",
		"email_2":               "ada@example.com",
		"phone_no":              "4155550102",
		"mobile_no":             "4155550103",
		"email_addr":            "grace@example.com",
		"phone_home":            "4155550104",
		"email_primary":         "primary@example.com",
		"street_1":              "12 Market",
		"street_line_1":         "12 Market",
		"ssn_last4":             "6789",
		"clicks_by_email":       9,
		"orders_email":          5,
		"sessions_mobile":       11,
		"email_last_opened":     3,
		"mobile_last_week":      6,
	}).(map[string]any)
	for _, key := range []string{"customerName", "Customer Fname", "Customer Lname", "Customer Street", "guest_name", "customer_phone_number", "emails", "loyalty_id", "cust_name", "passenger_name", "loyaltyid", "cardnumber", "phone_1", "phone2", "email_2", "phone_no", "mobile_no", "email_addr", "phone_home", "email_primary", "street_1", "street_line_1", "ssn_last4"} {
		if got[key] != "[redacted]" {
			t.Fatalf("%s=%#v", key, got[key])
		}
	}
	for _, key := range []string{"email_open_rate", "mobile_sessions", "phone_orders", "email_sent", "email_campaign", "phone_model", "loyalty_tier", "street_count", "clicks_by_email", "orders_email", "sessions_mobile", "email_last_opened", "mobile_last_week"} {
		if got[key] == "[redacted]" {
			t.Fatalf("business column %s was hidden: %#v", key, got[key])
		}
	}
	if got["order_id"] != int64(9007199254740993) {
		t.Fatalf("large integer changed: %#v", got["order_id"])
	}
	if got["store_id"] != "S2" || got["sku"] != "SKU-G1" || got["ip_address"] != "10.0.0.8" || got["store_address"] != "warehouse dock" {
		t.Fatalf("analytical fields changed: %#v", got)
	}
	channel := got["by_channel"].(map[string]any)
	if channel["mobile"] != 42 || channel["email"] != 12 {
		t.Fatalf("channel counts changed: %#v", channel)
	}
	evidence := got["evidence"].(map[string]any)
	if evidence["value"] != "[redacted]" {
		t.Fatalf("name/value evidence was not masked: %#v", evidence)
	}
	plain := redact.Value(map[string]any{"customer_name": "Ada Lovelace", "address": "12 Market Street"}).(map[string]any)
	if plain["customer_name"] != "Ada Lovelace" {
		t.Fatalf("Value must stay secret-only: %#v", plain)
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
