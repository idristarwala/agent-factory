package reports

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:embed templates/*.html
var templateFS embed.FS

var (
	tmplOnce sync.Once
	tmpl     *template.Template
	tmplErr  error
)

func templates() (*template.Template, error) {
	tmplOnce.Do(func() {
		tmpl, tmplErr = template.New("reports").Funcs(template.FuncMap{
			"num": formatAnyNumber,
		}).ParseFS(templateFS, "templates/*.html")
	})
	return tmpl, tmplErr
}

// RenderFinding renders a finding report as deterministic, self-contained HTML.
func RenderFinding(report FindingReport) (string, error) {
	page := Page{
		Title:   findingTitle(report),
		Kind:    KindFinding,
		Status:  firstNonEmpty(report.ValidationStatus, report.Status),
		Badges:  findingBadges(report),
		Finding: &report,
		Epic:    report.Epic,
	}
	return execute("finding", page)
}

// RenderScorecard renders a scorecard report as deterministic, self-contained HTML.
func RenderScorecard(report ScorecardReport) (string, error) {
	title := report.Title
	if title == "" {
		if report.Version != "" {
			title = "Scorecard v" + strings.TrimPrefix(report.Version, "v")
		} else {
			title = "Scorecard"
		}
	}
	page := Page{
		Title:     title,
		Kind:      KindScorecard,
		Status:    report.Status,
		Badges:    scorecardBadges(report),
		Scorecard: &report,
		Epic:      report.Epic,
	}
	return execute("scorecard", page)
}

// RenderRun renders a run report as deterministic, self-contained HTML.
func RenderRun(report RunReport) (string, error) {
	title := report.Title
	if title == "" {
		if report.Kind != "" {
			title = report.Kind + " " + report.ID
		} else {
			title = "Run " + report.ID
		}
	}
	page := Page{
		Title:  title,
		Kind:   KindRun,
		Status: report.Status,
		Badges: runBadges(report),
		Run:    &report,
		Epic:   report.Epic,
	}
	return execute("run", page)
}

// RenderJSON parses structured report data and renders the named template.
func RenderJSON(kind string, raw []byte) (string, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case KindFinding, "findings", "pattern", "patterns":
		report, err := ParseFinding(raw)
		if err != nil {
			return "", err
		}
		return RenderFinding(report)
	case KindScorecard, "scorecards":
		report, err := ParseScorecard(raw)
		if err != nil {
			return "", err
		}
		return RenderScorecard(report)
	case KindRun, "runs", "eval", "evaluation", "investigation":
		report, err := ParseRun(raw)
		if err != nil {
			return "", err
		}
		return RenderRun(report)
	default:
		return "", fmt.Errorf("unknown report kind %q", kind)
	}
}

func execute(name string, page Page) (string, error) {
	t, err := templates()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, page); err != nil {
		return "", err
	}
	return NormalizeHTML(buf.String()), nil
}

// NormalizeHTML converts line endings to LF so golden files match on Windows.
func NormalizeHTML(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s
}

// TemplateNames lists the embedded HTML templates.
func TemplateNames() ([]string, error) {
	entries, err := fs.ReadDir(templateFS, "templates")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

func findingTitle(report FindingReport) string {
	if strings.TrimSpace(report.Statement) != "" {
		return report.Statement
	}
	if report.ID != "" {
		return "Finding " + report.ID
	}
	return "Finding"
}

func findingBadges(report FindingReport) []Badge {
	var badges []Badge
	if report.Status != "" {
		badges = append(badges, Badge{Label: report.Status, Tone: toneFor(report.Status)})
	}
	if report.ValidationStatus != "" && report.ValidationStatus != report.Status {
		badges = append(badges, Badge{Label: report.ValidationStatus, Tone: toneFor(report.ValidationStatus)})
	}
	if report.External || report.Untrusted {
		badges = append(badges, Badge{Label: "untrusted", Tone: "warn"})
	}
	return badges
}

func scorecardBadges(report ScorecardReport) []Badge {
	var badges []Badge
	if report.Mode != "" {
		badges = append(badges, Badge{Label: report.Mode, Tone: "info"})
	}
	if report.Status != "" {
		badges = append(badges, Badge{Label: report.Status, Tone: toneFor(report.Status)})
	}
	return badges
}

func runBadges(report RunReport) []Badge {
	var badges []Badge
	if report.Kind != "" {
		badges = append(badges, Badge{Label: report.Kind, Tone: "info"})
	}
	if report.Status != "" {
		badges = append(badges, Badge{Label: report.Status, Tone: toneFor(report.Status)})
	}
	return badges
}

func toneFor(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "passed", "supports", "complete", "completed", "confirmed", "healthy", "ok", "true":
		return "pass"
	case "failed", "fail", "incomplete", "reject", "rejected", "expired", "error":
		return "fail"
	case "unchecked", "untrusted", "pending", "inconclusive", "weakening":
		return "warn"
	default:
		return "info"
	}
}

func formatAnyNumber(v any) string {
	switch n := v.(type) {
	case nil:
		return ""
	case *float64:
		if n == nil {
			return ""
		}
		return formatNumber(*n)
	case float64:
		return formatNumber(n)
	case float32:
		return formatNumber(float64(n))
	case int:
		return strconv.Itoa(n)
	case int64:
		return strconv.FormatInt(n, 10)
	case json.Number:
		return n.String()
	default:
		return fmt.Sprint(v)
	}
}

func formatNumber(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
