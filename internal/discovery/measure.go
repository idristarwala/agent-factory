package discovery

import (
	"sort"
	"strings"
	"unicode"
)

// Number reads a finite numeric value. Missing and non-numeric values are refused.
func Number(v any) (float64, bool) { return asFloat(v) }

// PickMeasure chooses the numeric column a question is about. It returns an
// empty name when the question does not settle it, with the columns it could be.
func PickMeasure(question string, records []Record, exclude []string) (string, []string) {
	skip := map[string]bool{"id": true}
	for _, name := range exclude {
		skip[name] = true
	}
	numeric, filled := map[string]int{}, map[string]int{}
	for _, rec := range records {
		for key, value := range rec.Fields {
			if skip[key] || value == nil {
				continue
			}
			filled[key]++
			if _, ok := asFloat(value); ok {
				numeric[key]++
			}
		}
	}
	var options []string
	for key, n := range numeric {
		if n*2 > filled[key] {
			options = append(options, key)
		}
	}
	sort.Strings(options)
	if len(options) == 1 {
		return options[0], options
	}
	asked := map[string]bool{}
	for _, word := range words(question) {
		asked[word] = true
	}
	// A column fully named by the question beats one that shares a single word with it.
	best, bestScore, tied := "", 0.0, false
	for _, name := range options {
		parts := words(name)
		hits := 0
		for _, part := range parts {
			if asked[part] {
				hits++
			}
		}
		if hits == 0 {
			continue
		}
		score := float64(hits) + float64(hits)/float64(len(parts))
		switch {
		case score > bestScore:
			best, bestScore, tied = name, score, false
		case score == bestScore:
			tied = true
		}
	}
	if tied {
		best = ""
	}
	return best, options
}

// words splits text and snake_case or camelCase names into lower-case singular words.
func words(text string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, singular(strings.ToLower(string(cur))))
			cur = cur[:0]
		}
	}
	prevLower := false
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			prevLower = false
			continue
		}
		if unicode.IsUpper(r) && prevLower {
			flush()
		}
		cur = append(cur, r)
		prevLower = unicode.IsLower(r)
	}
	flush()
	return out
}

func singular(word string) string {
	switch {
	case len(word) > 4 && strings.HasSuffix(word, "ies"):
		return strings.TrimSuffix(word, "ies") + "y"
	case len(word) > 3 && strings.HasSuffix(word, "s") && !strings.HasSuffix(word, "ss"):
		return strings.TrimSuffix(word, "s")
	}
	return word
}
