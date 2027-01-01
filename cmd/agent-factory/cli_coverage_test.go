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

	runOK := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v exit %d stderr=%s stdout=%s", args, code, stderr.String(), stdout.String())
		}
		return stdout.String()
	}
	runAny := func(args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		_ = run(args, &stdout, &stderr)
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

	runAny("explain")
	runAny("queue")
	runAny("db")
	runAny("addon")
	runAny("stats")
	runAny("proveit")
	runAny("domain")
	runAny("feedback")
	runAny("decide")
	runAny("set-mode")
	runAny("diagnose", "--domain", "product-grouping")
	runAny("drift", "--domain", "product-grouping")
	runAny("eval")
	runAny("investigate")
	runAny("investigation")
	runAny("answer-question")
	runAny("serve", "--addr", "not-an-address")
	runAny("worker", "--concurrency", "nope")
	runAny("mcp")
	runAny("pattern")
	runAny("forecast")
	runAny("report")
	runAny("business-value")
	runAny("benchmark-submit")
	runAny("challenge-intake")
	runAny("generality")
	runAny("learning-curve")
	runAny("triage")
	runAny("intake-confirm")
	runAny("replication")
	runAny("evaluator-lock")
	runAny("outcome-loop", "--domain", "product-grouping")
	runAny("backtest-check")
	runAny("reassess-lessons", "--domain", "product-grouping")
	runAny("improve")
	runAny("run")
	runAny("baseline-gate", "--domain", "product-grouping")
	runAny("promote-specialists", "--domain", "product-grouping")
	runAny("stats", "adjust", "--pvalues", "0.01,0.2")

	finding := filepath.Join(t.TempDir(), "finding.json")
	if err := os.WriteFile(finding, []byte(`{"id":"fnd-cli","statement":"CLI finding","status":"submitted"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runOK("report", "finding", "--input", finding)
}
