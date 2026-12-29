package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/model"
)

var (
	wikiCiteRE    = regexp.MustCompile(`\[\[cite:([A-Za-z0-9_.:-]+)(?:\s+loc:([^\|\]]+))?\|([^\]]+)\]\]`)
	wikiISODateRE = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?Z?)?\b`)
	wikiUSDateRE  = regexp.MustCompile(`\b\d{1,2}/\d{1,2}/\d{4}\b`)
	wikiEUDateRE  = regexp.MustCompile(`\b\d{1,2}\.\d{1,2}\.\d{4}\b`)
	wikiLongMDYRE = regexp.MustCompile(`\b(?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Sept|Oct|Nov|Dec)\.?\s+\d{1,2},?\s+\d{4}\b`)
	wikiLongDMYRE = regexp.MustCompile(`\b\d{1,2}\s+(?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Sept|Oct|Nov|Dec)\.?\s+\d{4}\b`)
	wikiYearRE    = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
	wikiNumberRE  = regexp.MustCompile(`\b\d{1,3}(?:,\d{3})+(?:\.\d+)?\b|\b\d+\.\d+\b|\b\d+\b`)
	wikiNameRE    = regexp.MustCompile(`\b[A-Z][a-z]+(?:\s+[A-Z][a-z]+)+\b`)
	wikiQuotedRE  = regexp.MustCompile(`"([A-Z][^"]{1,80})"`)
)

var wikiMonthIndex = map[string]time.Month{
	"january": 1, "jan": 1, "february": 2, "feb": 2, "march": 3, "mar": 3,
	"april": 4, "apr": 4, "may": 5, "june": 6, "jun": 6, "july": 7, "jul": 7,
	"august": 8, "aug": 8, "september": 9, "sep": 9, "sept": 9, "october": 10, "oct": 10,
	"november": 11, "nov": 11, "december": 12, "dec": 12,
}

var wikiNameSkip = map[string]bool{
	"Wiki": true, "Source": true, "Page": true, "Customer": true, "Invoice": true, "Order": true,
	"January": true, "February": true,
	"March": true, "April": true, "June": true, "July": true, "August": true,
	"September": true, "October": true, "November": true, "December": true,
}

type wikiSpan struct {
	start, end int
	cite       model.WikiCitation
	line       int
}

// LintWikiText scans a wiki body and flags uncited or mismatched claims.
func LintWikiText(body string, sources map[string]model.WikiSource) (claims []model.WikiClaim, findings []model.WikiLintFinding) {
	cites := extractWikiCitations(body)
	masked := maskWikiCitations(body, cites)
	claims = extractWikiClaims(masked)
	for _, claim := range claims {
		cite, ok := citationForClaim(body, cites, claim)
		if !ok {
			findings = append(findings, model.WikiLintFinding{
				Kind: claim.Kind, Claim: claim.Text, Reason: model.WikiLintUncited, Line: claim.Line,
				Detail: "number, date, or name is missing a raw-source citation",
			})
			continue
		}
		src, exists := sources[cite.SourceID]
		if !exists {
			findings = append(findings, model.WikiLintFinding{
				Kind: claim.Kind, Claim: claim.Text, Reason: model.WikiLintMissing, Line: claim.Line,
				SourceID: cite.SourceID, Quote: cite.Quote, Detail: "cited source is not stored",
			})
			continue
		}
		quote := strings.TrimSpace(cite.Quote)
		if cite.Location != "" && quote == "" {
			quote = wikiLocationText(src.Content, cite.Location)
		}
		if quote == "" || !wikiContainsNormalized(src.Content, quote) {
			findings = append(findings, model.WikiLintFinding{
				Kind: claim.Kind, Claim: claim.Text, Reason: model.WikiLintQuoteMiss, Line: claim.Line,
				SourceID: cite.SourceID, Quote: cite.Quote, Detail: "citation quote does not appear in the raw source",
			})
			continue
		}
		if !wikiClaimMatchesQuote(claim, quote) {
			findings = append(findings, model.WikiLintFinding{
				Kind: claim.Kind, Claim: claim.Text, Reason: model.WikiLintMismatch, Line: claim.Line,
				SourceID: cite.SourceID, Quote: quote, Detail: "citation does not match the quoted source text",
			})
		}
	}
	return claims, findings
}

func extractWikiCitations(body string) []wikiSpan {
	var out []wikiSpan
	for _, idx := range wikiCiteRE.FindAllStringSubmatchIndex(body, -1) {
		cite := model.WikiCitation{SourceID: body[idx[2]:idx[3]], Quote: strings.TrimSpace(body[idx[6]:idx[7]])}
		if idx[4] >= 0 {
			cite.Location = strings.TrimSpace(body[idx[4]:idx[5]])
		}
		out = append(out, wikiSpan{start: idx[0], end: idx[1], cite: cite, line: wikiLineOf(body, idx[0])})
	}
	return out
}

func maskWikiCitations(body string, cites []wikiSpan) string {
	if len(cites) == 0 {
		return body
	}
	runes := []rune(body)
	// Work in bytes; citations are ASCII markers.
	buf := []byte(body)
	for _, cite := range cites {
		for i := cite.start; i < cite.end && i < len(buf); i++ {
			if buf[i] != '\n' {
				buf[i] = ' '
			}
		}
	}
	_ = runes
	return string(buf)
}

func extractWikiClaims(body string) []model.WikiClaim {
	var claims []model.WikiClaim
	covered := make([]bool, len(body))
	mark := func(start, end int) {
		for i := start; i < end && i < len(covered); i++ {
			covered[i] = true
		}
	}
	overlaps := func(start, end int) bool {
		for i := start; i < end && i < len(covered); i++ {
			if covered[i] {
				return true
			}
		}
		return false
	}
	add := func(kind, text string, start, end int) {
		if overlaps(start, end) {
			return
		}
		claims = append(claims, model.WikiClaim{Kind: kind, Text: text, Line: wikiLineOf(body, start), Start: start, End: end})
		mark(start, end)
	}
	for _, re := range []*regexp.Regexp{wikiISODateRE, wikiLongMDYRE, wikiLongDMYRE, wikiUSDateRE, wikiEUDateRE} {
		for _, idx := range re.FindAllStringIndex(body, -1) {
			add(model.WikiClaimDate, body[idx[0]:idx[1]], idx[0], idx[1])
		}
	}
	for _, idx := range wikiYearRE.FindAllStringIndex(body, -1) {
		add(model.WikiClaimDate, body[idx[0]:idx[1]], idx[0], idx[1])
	}
	for _, idx := range wikiNumberRE.FindAllStringIndex(body, -1) {
		add(model.WikiClaimNumber, body[idx[0]:idx[1]], idx[0], idx[1])
	}
	for _, idx := range wikiNameRE.FindAllStringIndex(body, -1) {
		text := body[idx[0]:idx[1]]
		fields := strings.Fields(text)
		if len(fields) > 0 && wikiNameSkip[fields[0]] {
			trimmed := strings.Join(fields[1:], " ")
			if trimmed == "" || !wikiNameRE.MatchString(trimmed) {
				continue
			}
			start := idx[0] + strings.Index(text, trimmed)
			add(model.WikiClaimName, trimmed, start, start+len(trimmed))
			continue
		}
		add(model.WikiClaimName, text, idx[0], idx[1])
	}
	for _, idx := range wikiQuotedRE.FindAllStringSubmatchIndex(body, -1) {
		text := body[idx[2]:idx[3]]
		if looksLikeWikiName(text) {
			add(model.WikiClaimName, text, idx[2], idx[3])
		}
	}
	return claims
}

func citationForClaim(body string, cites []wikiSpan, claim model.WikiClaim) (model.WikiCitation, bool) {
	lineStart, lineEnd := wikiLineBounds(body, claim.Start)
	var best *wikiSpan
	var matched *wikiSpan
	for i := range cites {
		cite := &cites[i]
		if cite.start < lineStart || cite.start >= lineEnd {
			continue
		}
		if cite.end <= claim.Start {
			continue
		}
		if best == nil || cite.start < best.start {
			best = cite
		}
		if wikiClaimMatchesQuote(claim, cite.cite.Quote) && (matched == nil || cite.start < matched.start) {
			matched = cite
		}
	}
	if matched != nil {
		return matched.cite, true
	}
	if best == nil {
		return model.WikiCitation{}, false
	}
	return best.cite, true
}

func wikiClaimMatchesQuote(claim model.WikiClaim, quote string) bool {
	if wikiContainsNormalized(quote, claim.Text) {
		return true
	}
	switch claim.Kind {
	case model.WikiClaimDate:
		left, lok := parseWikiDate(claim.Text)
		right, rok := parseWikiDate(quote)
		if lok && rok && left.year == right.year && left.month == right.month && left.day == right.day {
			return true
		}
		if lok && rok && left.day == 0 && right.day == 0 && left.year == right.year {
			return true
		}
		// Quote may be a longer sentence that contains an equivalent date.
		for _, other := range extractWikiClaims(quote) {
			if other.Kind != model.WikiClaimDate {
				continue
			}
			parsed, ok := parseWikiDate(other.Text)
			if ok && lok && parsed.year == left.year && parsed.month == left.month && parsed.day == left.day {
				return true
			}
		}
	case model.WikiClaimNumber:
		want := normalizeWikiNumber(claim.Text)
		if want != "" && strings.Contains(normalizeWikiNumber(quote), want) {
			return true
		}
		for _, other := range wikiNumberRE.FindAllString(quote, -1) {
			if normalizeWikiNumber(other) == want {
				return true
			}
		}
	case model.WikiClaimName:
		return strings.Contains(strings.ToLower(quote), strings.ToLower(claim.Text))
	}
	return false
}

type wikiDate struct {
	year, day int
	month     time.Month
}

func parseWikiDate(raw string) (wikiDate, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return wikiDate{}, false
	}
	layouts := []string{
		"2006-01-02", "2006-01-02T15:04:05Z", "2006-01-02T15:04:05", "2006-01-02 15:04:05",
		"2006-01-02T15:04:05.000000000Z", "01/02/2006", "1/2/2006", "02/01/2006", "2/1/2006",
		"02.01.2006", "2.1.2006", "January 2, 2006", "January 2 2006", "Jan 2, 2006", "Jan 2 2006",
		"2 January 2006", "2 Jan 2006",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, text); err == nil {
			return wikiDate{year: ts.Year(), month: ts.Month(), day: ts.Day()}, true
		}
	}
	if year, err := strconv.Atoi(text); err == nil && year >= 1900 && year <= 2100 && len(text) == 4 {
		return wikiDate{year: year}, true
	}
	fields := strings.Fields(strings.ReplaceAll(strings.ReplaceAll(text, ",", " "), ".", " "))
	if len(fields) == 3 {
		if month, ok := wikiMonthIndex[strings.ToLower(fields[0])]; ok {
			day, dErr := strconv.Atoi(fields[1])
			year, yErr := strconv.Atoi(fields[2])
			if dErr == nil && yErr == nil {
				return wikiDate{year: year, month: month, day: day}, true
			}
		}
		if month, ok := wikiMonthIndex[strings.ToLower(fields[1])]; ok {
			day, dErr := strconv.Atoi(fields[0])
			year, yErr := strconv.Atoi(fields[2])
			if dErr == nil && yErr == nil {
				return wikiDate{year: year, month: month, day: day}, true
			}
		}
	}
	return wikiDate{}, false
}

func wikiLocationText(content, location string) string {
	location = strings.TrimSpace(location)
	if location == "" {
		return ""
	}
	if line, err := strconv.Atoi(location); err == nil && line > 0 {
		lines := strings.Split(content, "\n")
		if line <= len(lines) {
			return strings.TrimSpace(lines[line-1])
		}
	}
	if strings.Contains(content, location) {
		return location
	}
	return ""
}

func wikiContainsNormalized(haystack, needle string) bool {
	return strings.Contains(normalizeWikiText(haystack), normalizeWikiText(needle))
}

func normalizeWikiText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func normalizeWikiNumber(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func wikiLineOf(body string, offset int) int {
	if offset > len(body) {
		offset = len(body)
	}
	return strings.Count(body[:offset], "\n") + 1
}

func wikiLineBounds(body string, offset int) (int, int) {
	start := strings.LastIndex(body[:offset], "\n") + 1
	end := strings.Index(body[offset:], "\n")
	if end < 0 {
		return start, len(body)
	}
	return start, offset + end
}

func looksLikeWikiName(text string) bool {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false
	}
	for _, field := range fields {
		if field == "" || !unicode.IsUpper(rune(field[0])) {
			return false
		}
	}
	return true
}

func wikiLintStatus(findings []model.WikiLintFinding) string {
	if len(findings) == 0 {
		return "clean"
	}
	return "flagged"
}

func formatWikiLintError(findings []model.WikiLintFinding) string {
	if len(findings) == 0 {
		return ""
	}
	return fmt.Sprintf("%d uncited or mismatched wiki claims", len(findings))
}
