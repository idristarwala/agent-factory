package learning

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	atMostRE  = regexp.MustCompile(`(?i)\b(?:at most|no more than|maximum(?: of)?|max(?:imum)?(?: of)?|<=|≤)\s*(-?\d+(?:\.\d+)?)`)
	atLeastRE = regexp.MustCompile(`(?i)\b(?:at least|no fewer than|minimum(?: of)?|min(?:imum)?(?: of)?|>=|≥)\s*(-?\d+(?:\.\d+)?)`)
	exactRE   = regexp.MustCompile(`(?i)\b(?:exactly|must be|equal to|equals)\s*(-?\d+(?:\.\d+)?)`)
	digitsRE  = regexp.MustCompile(`(?i)\b(\d+)\s*-?\s*digits?\b`)
	charsRE   = regexp.MustCompile(`(?i)\b(\d+)\s*-?\s*(?:characters?|chars?)\b`)
	numberRE  = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
)

var conflictStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "for": true, "of": true,
	"to": true, "in": true, "on": true, "with": true, "be": true, "is": true, "are": true,
	"must": true, "should": true, "shall": true, "always": true, "never": true, "not": true,
	"do": true, "does": true, "don't": true, "dont": true, "use": true, "using": true,
	"at": true, "most": true, "least": true, "more": true, "than": true, "fewer": true,
	"no": true, "maximum": true, "minimum": true, "max": true, "min": true, "exactly": true,
	"equal": true, "equals": true, "please": true, "keep": true,
}

type numericConstraint struct {
	lower   *float64
	upper   *float64
	exact   *float64
	unit    string
	subject string
}

// StatementsConflict reports whether two plain-language lesson statements
// cannot both be true. Detection uses domain-agnostic constraints: numeric
// bounds, exact lengths, and always/never polarity on the same sentence.
func StatementsConflict(left, right string) bool {
	if numericConstraintsConflict(left, right) {
		return true
	}
	return polarityConflict(left, right)
}

func numericConstraintsConflict(left, right string) bool {
	a := parseNumericConstraint(left)
	b := parseNumericConstraint(right)
	if a == nil || b == nil {
		return false
	}
	if a.unit != "" && b.unit != "" && a.unit != b.unit {
		return false
	}
	if a.subject != "" && b.subject != "" && a.subject != b.subject && a.unit == "" {
		return false
	}
	return !rangesOverlap(a, b)
}

func parseNumericConstraint(statement string) *numericConstraint {
	lowered := strings.ToLower(strings.TrimSpace(statement))
	if lowered == "" {
		return nil
	}
	out := &numericConstraint{subject: constraintSubject(lowered)}
	if m := digitsRE.FindStringSubmatch(lowered); len(m) == 2 {
		n, err := strconv.ParseFloat(m[1], 64)
		if err == nil {
			out.exact = &n
			out.unit = "digits"
			return out
		}
	}
	if m := charsRE.FindStringSubmatch(lowered); len(m) == 2 {
		n, err := strconv.ParseFloat(m[1], 64)
		if err == nil {
			out.exact = &n
			out.unit = "characters"
			return out
		}
	}
	if m := atMostRE.FindStringSubmatch(lowered); len(m) == 2 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			out.upper = &n
		}
	}
	if m := atLeastRE.FindStringSubmatch(lowered); len(m) == 2 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			out.lower = &n
		}
	}
	if m := exactRE.FindStringSubmatch(lowered); len(m) == 2 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			out.exact = &n
		}
	}
	if out.lower == nil && out.upper == nil && out.exact == nil {
		return nil
	}
	return out
}

func constraintSubject(statement string) string {
	cleaned := digitsRE.ReplaceAllString(statement, " ")
	cleaned = charsRE.ReplaceAllString(cleaned, " ")
	cleaned = atMostRE.ReplaceAllString(cleaned, " ")
	cleaned = atLeastRE.ReplaceAllString(cleaned, " ")
	cleaned = exactRE.ReplaceAllString(cleaned, " ")
	cleaned = numberRE.ReplaceAllString(cleaned, " ")
	var words []string
	for _, word := range strings.FieldsFunc(cleaned, func(r rune) bool {
		return !unicode.IsLetter(r) && r != '_'
	}) {
		word = strings.ToLower(word)
		if conflictStopwords[word] || len(word) < 3 {
			continue
		}
		words = append(words, word)
	}
	return strings.Join(words, " ")
}

func rangesOverlap(a, b *numericConstraint) bool {
	aLow, aHigh := constraintRange(a)
	bLow, bHigh := constraintRange(b)
	return aLow <= bHigh && bLow <= aHigh
}

func constraintRange(c *numericConstraint) (float64, float64) {
	low, high := -1e18, 1e18
	if c.exact != nil {
		return *c.exact, *c.exact
	}
	if c.lower != nil {
		low = *c.lower
	}
	if c.upper != nil {
		high = *c.upper
	}
	return low, high
}

func polarityConflict(left, right string) bool {
	aCore, aPol := statementCore(left)
	bCore, bPol := statementCore(right)
	if aCore == "" || bCore == "" || aPol == 0 || bPol == 0 || aPol == bPol {
		return false
	}
	return aCore == bCore
}

func statementCore(statement string) (string, int) {
	lowered := strings.ToLower(strings.TrimSpace(statement))
	lowered = strings.Trim(lowered, ".!?")
	polarity := 0
	switch {
	case strings.HasPrefix(lowered, "always "):
		polarity = 1
		lowered = strings.TrimSpace(strings.TrimPrefix(lowered, "always "))
	case strings.HasPrefix(lowered, "never "):
		polarity = -1
		lowered = strings.TrimSpace(strings.TrimPrefix(lowered, "never "))
	case strings.Contains(lowered, " always "):
		polarity = 1
		lowered = strings.Replace(lowered, " always ", " ", 1)
	case strings.Contains(lowered, " never "):
		polarity = -1
		lowered = strings.Replace(lowered, " never ", " ", 1)
	}
	core := strings.Join(strings.Fields(lowered), " ")
	return core, polarity
}
