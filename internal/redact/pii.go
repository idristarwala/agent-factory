package redact

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

const redactedMark = "[redacted]"

var piiKeys = []string{
	"email", "e_mail", "phone", "mobile", "telephone", "ssn", "social_security",
	"credit_card", "card_number", "cardnumber", "payment_card", "customer_name",
	"first_name", "last_name", "full_name", "contact_name", "buyer_name",
	"recipient_name", "street_address", "home_address", "shipping_address",
	"billing_address", "address", "loyalty_id", "loyalty_number", "loyaltyid",
	"member_id", "rewards_id",
}

var (
	emailPattern = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`)
	phonePattern = regexp.MustCompile(`(?:\+\d{1,3}[\s.\-]?)?(?:\(?\d{3}\)?[\s.\-]\d{3}[\s.\-]\d{4})\b`)
	ssnPattern   = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	cardPattern  = regexp.MustCompile(`\b(?:\d[ \-]?){13,19}\b`)
	addrPattern  = regexp.MustCompile(`(?i)\b\d{1,6}\s+[A-Za-z0-9.'\-]+(?:\s+[A-Za-z0-9.'\-]+){0,4}\s+(?:street|st|avenue|ave|road|rd|boulevard|blvd|lane|ln|drive|dr|court|ct|way)\b`)
)

func looksPIIKey(key string) bool {
	lowered := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
	lowered = strings.ReplaceAll(lowered, " ", "_")
	for _, part := range piiKeys {
		if lowered == part || strings.HasSuffix(lowered, "_"+part) {
			return true
		}
	}
	return false
}

func redactPII(text string) string {
	if text == "" {
		return text
	}
	out := emailPattern.ReplaceAllString(text, redactedMark)
	out = phonePattern.ReplaceAllString(out, redactedMark)
	out = ssnPattern.ReplaceAllString(out, redactedMark)
	out = replaceCards(out)
	out = addrPattern.ReplaceAllString(out, redactedMark)
	return out
}

func replaceCards(text string) string {
	return cardPattern.ReplaceAllStringFunc(text, func(match string) string {
		digits := digitsOnly(match)
		if len(digits) < 13 || len(digits) > 19 || !luhnValid(digits) {
			return match
		}
		return redactedMark
	})
}

func digitsOnly(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func luhnValid(digits string) bool {
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		n := int(digits[i] - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// ContainsPII reports whether a value holds personal data this package masks.
func ContainsPII(v any) bool {
	return containsPII(normalize(v))
}

func containsPII(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			if looksPIIKey(k) && !emptyValue(item) {
				return true
			}
			if containsPII(item) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range t {
			if containsPII(item) {
				return true
			}
		}
		return false
	case string:
		return redactPII(t) != t
	default:
		if v == nil {
			return false
		}
		switch v.(type) {
		case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
			return false
		}
		normalized := normalize(v)
		if _, same := normalized.(map[string]any); !same {
			if _, same = normalized.([]any); !same {
				if s, ok := normalized.(string); ok {
					return redactPII(s) != s
				}
				return false
			}
		}
		return containsPII(normalized)
	}
}
