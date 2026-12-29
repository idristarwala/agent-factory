package quickstart_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/quickstart"
)

func TestQuickstartCompletesWhenClarifyFirstIntakeIsOn(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	result, err := quickstart.Run(filepath.Join(t.TempDir(), "quickstart-intake.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	if result["later_answer"] != "split" {
		t.Fatalf("later_answer=%v", result["later_answer"])
	}
}

func TestQuickstartDoesNotInventAssessmentScores(t *testing.T) {
	result, err := quickstart.Run(filepath.Join(t.TempDir(), "quickstart.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	if result["later_answer"] != "split" {
		t.Fatalf("later_answer=%v", result["later_answer"])
	}
	mode := strings.ToLower(fmtString(result["mode"]) + " " + fmtString(result["demo"]) + " " + fmtString(result["scripted"]))
	if !strings.Contains(mode, "scripted") && result["scripted"] != true && result["demo"] != true {
		t.Fatalf("offline quickstart was not labelled scripted/demo: %#v", result)
	}
	if result["assessment_invented"] == true {
		t.Fatal("quickstart invented assessment scores")
	}
	if src := fmtString(result["assessment_source"]); src != "" && src != "replay" {
		t.Fatalf("assessment_source=%s", src)
	}
}

func fmtString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if b, ok := v.(bool); ok && b {
		return "true"
	}
	return ""
}
