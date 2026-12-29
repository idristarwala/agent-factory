package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExistingMarkdownScorecardOutputUnchanged(t *testing.T) {
	root := scorecardTestdata(t)
	raw, err := os.ReadFile(filepath.Join(root, "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	_, markdown := WriteScorecardGolden(recorded, "1.3.0")
	want, err := os.ReadFile(filepath.Join(root, "golden", "SCORECARD.md"))
	if err != nil {
		t.Fatal(err)
	}
	if markdown != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Fatal("Markdown scorecard output changed")
	}
	if !strings.HasPrefix(markdown, "# Prove It scorecard") {
		t.Fatal("expected Markdown scorecard heading")
	}
}
