package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelpFormsExitZero(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		var stdout, stderr bytes.Buffer
		code := run([]string{arg}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("%s exit %d stderr=%s", arg, code, stderr.String())
		}
		text := stdout.String()
		for _, cmd := range []string{"lessons", "load-domain", "domain resolve", "domain test", "quickstart", "serve", "worker", "queue", "status", "version", "explain", "evaluate", "answer-question", "issue-token", "decide"} {
			if !strings.Contains(text, cmd) {
				t.Fatalf("%s usage missing %s:\n%s", arg, cmd, text)
			}
		}
	}
}

func TestServeRejectsInvalidHTTPTargetFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"serve", "--http-target", "nouri", "--no-workers"}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("invalid --http-target should fail")
	}
	if !strings.Contains(stderr.String(), "name=url") {
		t.Fatalf("stderr=%s", stderr.String())
	}
}

func TestProveItReleaseGateIsDispatched(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"proveit", "release-gate"}, &stdout, &stderr)
	if strings.Contains(stderr.String(), "unknown proveit command") {
		t.Fatalf("release-gate is not wired: %s", stderr.String())
	}
	if code == 0 {
		t.Fatal("release-gate without --input should fail")
	}
}

func TestReportCLIRendersFindingHTML(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "finding.json")
	if err := os.WriteFile(input, []byte(`{"id":"fnd-cli","statement":"CLI finding","status":"submitted"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"report", "finding", "--input", input}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("report exit %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "CLI finding") || !strings.Contains(stdout.String(), "<!DOCTYPE html>") {
		t.Fatalf("stdout=%s", stdout.String())
	}
}

func TestBuildRejectsASpendingLimitThatIsNotPositive(t *testing.T) {
	for _, limit := range []string{"0", "-2"} {
		var stdout, stderr bytes.Buffer
		code := run([]string{"build", "--goal", "Sort parcels", "--spending-limit", limit}, &stdout, &stderr)
		if code == 0 {
			t.Fatalf("--spending-limit %s should fail", limit)
		}
		if !strings.Contains(stderr.String(), "greater than zero") {
			t.Fatalf("stderr=%s", stderr.String())
		}
	}
}

func TestBuildRejectsATokenLimitThatIsNotPositive(t *testing.T) {
	for _, limit := range []string{"0", "-2"} {
		var stdout, stderr bytes.Buffer
		code := run([]string{"build", "--goal", "Sort parcels", "--max-tokens", limit}, &stdout, &stderr)
		if code == 0 {
			t.Fatalf("--max-tokens %s should fail", limit)
		}
		if !strings.Contains(stderr.String(), "greater than zero") {
			t.Fatalf("stderr=%s", stderr.String())
		}
	}
}

func TestBuildRejectsATeamLimitItDoesNotKnow(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"build", "--goal", "Sort parcels", "--team-limits", "speed=3"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), `unknown team limit "speed"`) {
		t.Fatalf("code %d, stderr %s", code, stderr.String())
	}
}

func TestUnknownCommandPointsToHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"nope"}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("unknown command should fail")
	}
	if !strings.Contains(stderr.String(), "--help") {
		t.Fatalf("stderr=%s", stderr.String())
	}
}

func TestVersionDefaults(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	if !strings.Contains(stdout.String(), "dev") || !strings.Contains(stdout.String(), "none") {
		t.Fatalf("version=%s", stdout.String())
	}
}

func TestLoadDomainCLI(t *testing.T) {
	db := filepath.Join(t.TempDir(), "factory.db")
	t.Setenv("AGENT_FACTORY_DB", db)
	dir := filepath.Join("..", "..", "examples", "product-grouping")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"load-domain", dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("load-domain failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "product-grouping") {
		t.Fatalf("output=%s", stdout.String())
	}
	missing := filepath.Join(t.TempDir(), "missing")
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"load-domain", missing}, &stdout, &stderr); code == 0 {
		t.Fatal("missing domain should fail")
	}
	if stderr.Len() == 0 {
		t.Fatal("expected a validation error")
	}
}

func TestDomainTestCLI(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "product-grouping")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"domain", "test", dir, "--json", "--require-eval", "--min-exact-match", "0.8", "--min-check-pass", "0.8"}, &stdout, &stderr); code != 0 {
		t.Fatalf("domain test failed: %s %s", stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "product-grouping") {
		t.Fatalf("output=%s", stdout.String())
	}
}

func TestDomainResolveCLI(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "product-grouping")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"domain", "resolve", dir, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("domain resolve failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "product-grouping") || !strings.Contains(stdout.String(), `"skill"`) {
		t.Fatalf("output=%s", stdout.String())
	}
}

func TestQuickstartFromTempDir(t *testing.T) {
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	t.Setenv("AGENT_FACTORY_EXAMPLES", "")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"quickstart"}, &stdout, &stderr); code != 0 {
		t.Fatalf("quickstart from temp dir failed: %s %s", stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), `"later_answer": "split"`) {
		t.Fatalf("output=%s", stdout.String())
	}
}

func TestLoadDomainWorksInANewFolder(t *testing.T) {
	domain, err := filepath.Abs(filepath.Join("..", "..", "examples", "support-requests"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", "")
	t.Setenv("AGENT_FACTORY_DB", "")
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := run([]string{"load-domain", domain}, &stdout, &stderr); code != 0 {
		t.Fatalf("code %d: %s", code, stderr.String())
	}
}
