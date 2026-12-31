package reports

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testdata(t *testing.T, name string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	return filepath.Join(filepath.Dir(file), "testdata", name)
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(testdata(t, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := testdata(t, filepath.Join("golden", name))
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(NormalizeHTML(got)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got = NormalizeHTML(got)
	wantText := NormalizeHTML(string(want))
	if got != wantText {
		t.Fatalf("%s mismatch\nGOT:\n%s\nWANT:\n%s", name, got, wantText)
	}
	if strings.Contains(got, "\r") {
		t.Fatalf("%s still contains CR", name)
	}
}

func TestGoldenFindingScorecardAndRun(t *testing.T) {
	finding, err := RenderJSON(KindFinding, readTestdata(t, "finding.json"))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "finding.html", finding)
	scorecard, err := RenderJSON(KindScorecard, readTestdata(t, "scorecard.json"))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "scorecard.html", scorecard)
	run, err := RenderJSON(KindRun, readTestdata(t, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "run.html", run)
	for _, html := range []string{finding, scorecard, run} {
		if !strings.Contains(html, "Done-criteria check results") {
			t.Fatal("expected done-criteria check results")
		}
		if !strings.Contains(html, "Worst-of-N") {
			t.Fatal("expected worst-of-N")
		}
		if !strings.Contains(html, "Evaluator hash") {
			t.Fatal("expected evaluator hash")
		}
		if strings.Contains(html, "<script") {
			t.Fatal("reports must not include scripts")
		}
		if !strings.Contains(html, "<style>") {
			t.Fatal("reports must be self-contained with inline styles")
		}
	}
}

func TestRenderIsDeterministicAndNormalizesNewlines(t *testing.T) {
	raw := readTestdata(t, "finding.json")
	first, err := RenderJSON(KindFinding, raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := RenderJSON(KindFinding, raw)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("same data produced different HTML")
	}
	crlf := strings.ReplaceAll(first, "\n", "\r\n")
	if NormalizeHTML(crlf) != first {
		t.Fatal("CRLF normalization failed")
	}
}

func TestEscapesHostileReportData(t *testing.T) {
	hostile := []byte(`{
		"id": "fnd-xss",
		"statement": "<script>alert(1)</script>",
		"status": "submitted",
		"supporting": [{"note": "<img src=x onerror=alert(1)>", "ref": "\"onclick=\"alert(2)"}],
		"notes": ["<iframe src='javascript:alert(3)'></iframe>"],
		"epic": {
			"evaluator_hash": "<script>steal()</script>",
			"done_checks": [{"id": "<b>x</b>", "expected": "<svg/onload=alert(4)>", "observed": "ok", "passed": false}]
		}
	}`)
	html, err := RenderJSON(KindFinding, hostile)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"<script>alert(1)</script>", "<img src=x onerror=alert(1)>", "<iframe src='javascript:alert(3)'></iframe>", "<script>steal()</script>", "<svg/onload=alert(4)>"} {
		if strings.Contains(html, raw) {
			t.Fatalf("unescaped hostile string %q", raw)
		}
	}
	if !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("expected escaped script tag")
	}
	if strings.Contains(strings.ToLower(html), "<script") {
		t.Fatal("escaped report still contains a script tag")
	}
}

func TestOptionalEpicFieldsStayHiddenWhenAbsent(t *testing.T) {
	html, err := RenderFinding(FindingReport{ID: "fnd-plain", Statement: "plain finding", Status: "submitted"})
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"Done-criteria check results", "Worst-of-N and mean", "Evaluator hash", "Triage stage costs", "Critic outcomes"} {
		if strings.Contains(html, needle) {
			t.Fatalf("unexpected optional section %q", needle)
		}
	}
}

func TestEmbeddedTemplatesPresent(t *testing.T) {
	names, err := TemplateNames()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"finding.html", "layout.html", "run.html", "scorecard.html"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("templates %v", names)
	}
}

func TestReportSaysWhenAPatternIsAPastEvent(t *testing.T) {
	html, err := RenderJSON(KindFinding, []byte(`{"id": "pat-1", "statement": "burst", "event_over": true, "reason": "later data cannot repeat it"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "Past event: later data cannot repeat it") {
		t.Fatal("the report must say that the event is over")
	}
}
