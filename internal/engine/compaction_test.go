package engine

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestPostgresSpillToStoreAndSliceRetrieval(t *testing.T) {
	dsn := getenvEngine("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := Open(dsn, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	body := strings.Repeat("pg-slice-", 30)
	preview := f.maybeSpill("case-pg", "lookup", body, model.HarnessConfig{ToolOutputMaxBytes: 20, ToolOutputPreviewBytes: 8})
	var payload map[string]any
	if err := json.Unmarshal([]byte(preview), &payload); err != nil {
		t.Fatal(err)
	}
	id, _ := payload["artifact_id"].(string)
	slice, err := f.ReadArtifactSlice(id, 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	if slice["slice"] != body[3:8] {
		t.Fatalf("slice=%v", slice)
	}
}

func getenvEngine(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func TestSpillToStoreAndSliceRetrieval(t *testing.T) {
	f := openEngineFactory(t)
	body := strings.Repeat("abcdefghij", 20)
	preview := f.maybeSpill("case-1", "lookup", body, model.HarnessConfig{ToolOutputMaxBytes: 40, ToolOutputPreviewBytes: 12})
	if !strings.Contains(preview, `"spilled":true`) || !strings.Contains(preview, "artifact_id") {
		t.Fatalf("preview=%s", preview)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(preview), &payload); err != nil {
		t.Fatal(err)
	}
	id, _ := payload["artifact_id"].(string)
	slice, err := f.ReadArtifactSlice(id, 10, 8)
	if err != nil {
		t.Fatal(err)
	}
	if slice["slice"] != body[10:18] {
		t.Fatalf("slice=%v", slice)
	}
	kept := f.maybeSpill("case-1", "lookup", "short", model.HarnessConfig{ToolOutputMaxBytes: 40, ToolOutputPreviewBytes: 12})
	if kept != "short" {
		t.Fatalf("small output spilled: %s", kept)
	}
	if _, err := f.ReadArtifactSliceForCase("case-other", id, 0, 4); err == nil {
		t.Fatal("foreign case must not read another case artifact")
	}
}

func TestSortedToolDefsStayAlphabetical(t *testing.T) {
	defs := sortedToolDefs([]registeredTool{{Name: "zeta"}, {Name: "alpha"}})
	if defs[0].Function.Name != "alpha" || defs[1].Function.Name != "zeta" {
		t.Fatalf("tool order=%v", defs)
	}
}
