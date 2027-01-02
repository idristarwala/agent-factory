package redact

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

const redactedMark = "[redacted]"

var (
	emailPattern = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`)
	phonePattern = regexp.MustCompile(`(?:\+\d{1,3}[\s.\-]?)?(?:\(?\d{3}\)?[\s.\-]\d{3}[\s.\-]\d{4})\b`)
	ssnPattern   = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	cardPattern  = regexp.MustCompile(`\b(?:\d[ \-]?){13,19}\b`)
	addrPattern  = regexp.MustCompile(`\b\d{1,6}\s+[A-Z][A-Za-z.'\-]+(?:\s+[A-Z][A-Za-z.'\-]+){0,2}\s+(?:Street|St|Avenue|Ave|Road|Rd|Boulevard|Blvd|Lane|Ln|Drive|Dr|Court|Ct|Way)\b`)
)

var contactWords = map[string]bool{
	"email": true, "emails": true, "phone": true, "phones": true, "mobile": true,
	"telephone": true, "ssn": true,
}

var identityWords = map[string]bool{
	"fname": true, "lname": true, "firstname": true, "lastname": true,
	"loyalty": true, "street": true,
}

var piiFollow = map[string]bool{
	"address": true, "number": true, "id": true, "no": true, "num": true,
	"addr": true, "line": true, "home": true, "work": true, "primary": true,
	"secondary": true, "last4": true,
}

var countPrefixes = map[string]bool{
	"clicks": true, "orders": true, "sessions": true, "revenue": true,
}

var piiPhrases = []string{
	"customer_name", "customer_email", "customer_phone", "customer_phone_number",
	"customer_fname", "customer_lname", "customer_street", "guest_name",
	"cust_name", "passenger_name", "first_name", "last_name", "full_name",
	"contact_name", "buyer_name", "recipient_name", "street_address", "home_address",
	"shipping_address", "billing_address", "loyalty_id", "loyalty_number",
	"member_id", "rewards_id", "credit_card", "card_number", "payment_card",
	"social_security",
}

var piiCompact = map[string]bool{"loyaltyid": true, "cardnumber": true}

func keyWords(key string) []string {
	var b strings.Builder
	prevLower := false
	for _, r := range key {
		if unicode.IsUpper(r) && prevLower {
			b.WriteByte(' ')
		}
		if r == '-' || r == '_' || unicode.IsSpace(r) {
			b.WriteByte(' ')
			prevLower = false
			continue
		}
		b.WriteRune(unicode.ToLower(r))
		prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
	}
	return strings.Fields(b.String())
}

func looksPIIKey(key string) bool {
	words := keyWords(key)
	if contactFollows(words, "last4") {
		return true
	}
	words = stripKeyDigits(words)
	if len(words) == 0 {
		return false
	}
	joined := strings.Join(words, "_")
	compact := strings.Join(words, "")
	if piiCompact[compact] {
		return true
	}
	for _, phrase := range piiPhrases {
		if joined == phrase || strings.HasSuffix(joined, "_"+phrase) {
			return true
		}
	}
	for i, word := range words {
		if !contactWords[word] && !identityWords[word] {
			continue
		}
		if i == len(words)-1 || piiFollow[words[i+1]] {
			return true
		}
	}
	if joined == "address" || strings.HasSuffix(joined, "_address") {
		for _, word := range words {
			switch word {
			case "customer", "guest", "home", "shipping", "billing", "street", "person":
				return true
			}
		}
	}
	if joined == "name" || strings.HasSuffix(joined, "_name") {
		for _, word := range words {
			switch word {
			case "customer", "guest", "cust", "passenger", "first", "last", "full", "contact", "buyer", "recipient", "person":
				return true
			}
		}
	}
	return false
}

func contactFollows(words []string, next string) bool {
	for i, word := range words {
		if i+1 < len(words) && words[i+1] == next && (contactWords[word] || identityWords[word]) {
			return true
		}
	}
	return false
}

func stripKeyDigits(words []string) []string {
	out := make([]string, 0, len(words))
	for _, word := range words {
		trimmed := strings.TrimRightFunc(word, unicode.IsDigit)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func countPrefixKey(key string) bool {
	words := keyWords(key)
	if len(words) == 0 {
		return false
	}
	return countPrefixes[words[0]]
}

func keepNumericMeasure(key string, v any) bool {
	return numericValue(v) && (channelCountKey(key) || countPrefixKey(key))
}

func channelCountKey(key string) bool {
	words := keyWords(key)
	if len(words) != 1 {
		return false
	}
	switch words[0] {
	case "email", "emails", "phone", "phones", "mobile", "telephone":
		return true
	}
	return false
}

func numericValue(v any) bool {
	switch v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
		return true
	}
	return false
}

// PersonalText masks personal data in free text. Secret redaction stays in Text.
func PersonalText(text string) string {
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
		if !looksPaymentCard(digits) {
			return match
		}
		return redactedMark
	})
}

func looksPaymentCard(digits string) bool {
	if !luhnValid(digits) {
		return false
	}
	n := len(digits)
	switch {
	case strings.HasPrefix(digits, "4") && (n == 13 || n == 16 || n == 19):
		return true
	case n == 16 && (digits[:2] >= "51" && digits[:2] <= "55"):
		return true
	case n == 16 && digits[:4] >= "2221" && digits[:4] <= "2720":
		return true
	case n == 15 && (strings.HasPrefix(digits, "34") || strings.HasPrefix(digits, "37")):
		return true
	case n == 16 && (strings.HasPrefix(digits, "6011") || strings.HasPrefix(digits, "65")):
		return true
	}
	return false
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
	if digits == "" {
		return false
	}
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

// PersonalValue masks personal data in a structured value without changing
// ordinary secret redaction.
func PersonalValue(v any) any {
	return personalValue("", normalize(v))
}

func personalValue(key string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		name, _ := t["name"].(string)
		for k, item := range t {
			if k == "value" && looksPIIKey(name) && !emptyValue(item) && !keepNumericMeasure(name, item) {
				out[k] = redactedMark
				continue
			}
			if looksPIIKey(k) && !emptyValue(item) && !keepNumericMeasure(k, item) {
				out[k] = redactedMark
				continue
			}
			out[k] = personalValue(k, item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = personalValue(key, item)
		}
		return out
	case []map[string]any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = personalValue(key, item)
		}
		return out
	case string:
		if looksPIIKey(key) && strings.TrimSpace(t) != "" && !channelCountKey(key) {
			return redactedMark
		}
		return PersonalText(t)
	default:
		return v
	}
}

// ContainsPII reports whether a value holds personal data this package masks.
func ContainsPII(v any) bool {
	return containsPII("", normalize(v))
}

func containsPII(key string, v any) bool {
	switch t := v.(type) {
	case map[string]any:
		name, _ := t["name"].(string)
		for k, item := range t {
			if k == "value" && looksPIIKey(name) && !emptyValue(item) && !keepNumericMeasure(name, item) {
				return true
			}
			if looksPIIKey(k) && !emptyValue(item) && !keepNumericMeasure(k, item) {
				return true
			}
			if containsPII(k, item) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range t {
			if containsPII(key, item) {
				return true
			}
		}
		return false
	case string:
		if looksPIIKey(key) && strings.TrimSpace(t) != "" && !channelCountKey(key) {
			return true
		}
		return PersonalText(t) != t
	default:
		if v == nil || numericValue(v) {
			return false
		}
		switch v.(type) {
		case bool:
			return false
		}
		normalized := normalize(v)
		if s, ok := normalized.(string); ok {
			return PersonalText(s) != s
		}
		if _, ok := normalized.(map[string]any); ok {
			return containsPII(key, normalized)
		}
		if _, ok := normalized.([]any); ok {
			return containsPII(key, normalized)
		}
		return false
	}
}
