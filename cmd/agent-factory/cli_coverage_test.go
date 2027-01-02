package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLICommandsCoverStatusQueueAndAdminPaths(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("DATABASE_URL", "")
	t.Setenv("AGENT_FACTORY_DB", filepath.Join(t.TempDir(), "cli.db"))
	t.Setenv("AGENT_FACTORY_PROVIDER", "offline")
	t.Setenv("AGENT_FACTORY_EXAMPLES", filepath.Join(root, "examples"))

	runCode := func(want int, stderrPart string, args ...string) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if code != want {
			t.Fatalf("%v exit %d, want %d stderr=%s stdout=%s", args, code, want, stderr.String(), stdout.String())
		}
		if stderrPart != "" && !strings.Contains(stderr.String(), stderrPart) && !strings.Contains(stdout.String(), stderrPart) {
			t.Fatalf("%v output missing %q stderr=%s stdout=%s", args, stderrPart, stderr.String(), stdout.String())
		}
		return stdout.String(), stderr.String()
	}
	runOK := func(args ...string) string {
		t.Helper()
		out, _ := runCode(0, "", args...)
		return out
	}

	domain := filepath.Join(root, "examples", "product-grouping")
	runOK("load-domain", domain)
	if out := runOK("status"); !strings.Contains(out, "counts") {
		t.Fatalf("status %s", out)
	}
	runOK("lessons")
	runOK("queue", "list")
	runOK("queue", "dlq")
	runOK("db", "status")
	runOK("addon", "list")
	runOK("pattern", "eval")
	runOK("stats", "binomial", "--k", "10", "--n", "10")
	runOK("stats", "proportion", "--slice-hits", "1", "--slice-n", "2", "--rest-hits", "1", "--rest-n", "4")
	runOK("proveit", "catalog")
	runOK("issue-token", "--actor", "owner-1")
	runOK("spending", "--domain", "product-grouping")
	runOK("rules", "--domain", "product-grouping")
	runOK("past-answers", "--domain", "product-grouping")
	runOK("shadow-summary", "--domain", "product-grouping")

	for _, args := range [][]string{
		{"explain"}, {"queue"}, {"db"}, {"addon"}, {"stats"}, {"proveit"}, {"domain"},
		{"feedback"}, {"decide"}, {"set-mode"}, {"eval"}, {"investigate"}, {"investigation"},
		{"answer-question"}, {"worker", "--concurrency", "nope"}, {"mcp"}, {"pattern"},
		{"forecast"}, {"report"}, {"business-value"}, {"benchmark-submit"}, {"challenge-intake"},
		{"triage"}, {"intake-confirm"}, {"backtest-check"}, {"improve"}, {"run"},
		{"disable-specialists"},
	} {
		runCode(2, "", args...)
	}
	runCode(1, "", "serve", "--addr", "not-an-address")
	runCode(1, "", "generality")
	runOK("outcome-loop", "--domain", "product-grouping")
	runOK("load-domain", filepath.Join(root, "examples", "exception-sensing"))
	runCode(1, "outcome autonomy is not enabled", "outcome-loop", "--domain", "exception-sensing")
	if out := runOK("domain", "waits", "product-grouping"); !strings.Contains(out, `"governance_mode": "autonomous"`) || strings.Contains(out, "human approval") {
		t.Fatalf("domain waits %s", out)
	}
	if out := runOK("domain", "waits", "exception-sensing"); !strings.Contains(out, "person_required") {
		t.Fatalf("domain waits %s", out)
	}
	runCode(2, "usage", "domain", "waits")
	runCode(1, "", "domain", "waits", "no-such-domain")
	runCode(1, "baseline gate", "promote-specialists", "--domain", "product-grouping")
	runOK("disable-specialists", "--domain", "product-grouping")
	runOK("diagnose", "--domain", "product-grouping")
	runOK("drift", "--domain", "product-grouping")
	runOK("learning-curve")
	runOK("replication")
	runOK("evaluator-lock")
	runOK("reassess-lessons", "--domain", "product-grouping")
	runOK("baseline-gate", "--domain", "product-grouping")
	runOK("stats", "adjust", "--pvalues", "0.01,0.2")

	finding := filepath.Join(t.TempDir(), "finding.json")
	if err := os.WriteFile(finding, []byte(`{"id":"fnd-cli","statement":"CLI finding","status":"submitted"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runOK("report", "finding", "--input", finding)
}
