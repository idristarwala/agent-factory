package domains

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePack(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"domain.yaml": body, "SKILL.md": "# Guide\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestInvestigationModeNeedsNoCaseFields(t *testing.T) {
	for _, mode := range []string{"investigation", "discovery"} {
		d, err := Load(writePack(t, "id: grocery\ngoal: Find losses\nmode: "+mode+"\nspending_limit: 5\n"))
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if d.Mode != ModeInvestigation || !investigationTask(d.PatternVocab.Tasks) || len(d.AllowedAnswers) != 0 || d.Skill == "" {
			t.Errorf("%s loaded as %#v", mode, d)
		}
	}
}

func TestInvestigationModeIsInherited(t *testing.T) {
	root := t.TempDir()
	for path, text := range map[string]string{
		"base/domain.yaml": "id: retail\ngoal: Find losses\nmode: investigation\nspending_limit: 5\n", "base/SKILL.md": "# Retail\n",
		"child/domain.yaml": "extends: ../base\nid: grocery\n", "child/SKILL.md": "# Grocery\n",
	} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Load(filepath.Join(root, "child"))
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "grocery" || !investigationTask(d.PatternVocab.Tasks) {
		t.Fatalf("child %#v", d)
	}
}

func TestCasePacksStillNeedCaseFields(t *testing.T) {
	for body, want := range map[string]string{
		"id: a\ngoal: g\nspending_limit: 5\n": "case_definition",
		"id: a\ngoal: g\ncase_definition: order\nh_max: 0.1\nexpert_time_limit: 5\nspending_limit: 5\n": "allowed_answers or answer_fields",
		"id: a\ngoal: g\nmode: investigate\nspending_limit: 5\n":                                        "mode \"investigate\" is unknown",
	} {
		if _, err := Load(writePack(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}
