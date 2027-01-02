package scorecard

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func scorecardTestdata(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "benchmarks", "proveit", "testdata")
}

func TestScorecardGoldenAndDeterministicFormat(t *testing.T) {
	root := scorecardTestdata(t)
	raw, err := os.ReadFile(filepath.Join(root, "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	csvOut, markdown := WriteGolden(recorded, "1.3.0")
	for name, got := range csvOut {
		want, err := os.ReadFile(filepath.Join(root, "golden", name))
		if err != nil {
			t.Fatal(err)
		}
		if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
			t.Fatalf("%s mismatch\nGOT:\n%s\nWANT:\n%s", name, got, want)
		}
		if strings.Contains(got, "\\") {
			t.Fatalf("%s contains backslash", name)
		}
	}
	wantMD, err := os.ReadFile(filepath.Join(root, "golden", "SCORECARD.md"))
	if err != nil {
		t.Fatal(err)
	}
	if markdown != strings.ReplaceAll(string(wantMD), "\r\n", "\n") {
		t.Fatalf("markdown mismatch\nGOT:\n%s\nWANT:\n%s", markdown, wantMD)
	}
	if FormatNumber(0.4) != "0.400000" || FormatNumber(1.2) != "1.200000" || FormatNumber(-0.3) != "-0.300000" {
		t.Fatal("numeric format")
	}
}

func TestScorecardPublicationGates(t *testing.T) {
	root := scorecardTestdata(t)
	raw, err := os.ReadFile(filepath.Join(root, "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	card, tables := Build(recorded, "1.3.0")
	markdown := RenderMarkdown(card, tables)
	if err := WriteArtifacts(dir, "1.3.0", "testdata", recorded, card, tables, markdown); err != nil {
		t.Fatal(err)
	}
	if errs := Verify(dir, "other-commit", true); len(errs) == 0 {
		t.Fatal("expected commit mismatch")
	}

	recorded["missing_datasets"] = []any{"phase-1-retail-catalog"}
	scorecard, _ := Build(recorded, "1.3.0")
	if asBool(scorecard["complete"]) {
		t.Fatal("missing dataset should mark incomplete")
	}
	recorded["missing_datasets"] = []any{}
	gate := recorded["fdr_gate"].(map[string]any)
	gate["passed"] = false
	scorecard, _ = Build(recorded, "1.3.0")
	if asBool(nestedMap(scorecard["gates"])["fdr_passed"]) {
		t.Fatal("failed gate should be recorded")
	}

	leak := t.TempDir()
	_ = os.WriteFile(filepath.Join(leak, "SCORECARD.md"), []byte("OPENROUTER_API_KEY=sk-secretvalue\npath /home/ubuntu/x\nlabels/ground_truth.json\n"), 0o644)
	found := ScanPublication(leak)
	if len(found) < 3 {
		t.Fatalf("redaction scan %#v", found)
	}
}

func TestScorecardReportsWorstOfNAndEvaluatorHash(t *testing.T) {
	recorded := map[string]any{
		"datasets": []any{map[string]any{"dataset_id": "retail", "domain_id": "retail", "split": "holdout", "mode": "offline", "metric": "mae", "agent_factory": 0.4, "best_baseline": 0.5, "higher_is_better": false}},
		"replication_runs": []any{
			map[string]any{"dataset_id": "retail", "metric": "mae", "higher_is_better": false, "scores": []any{0.35, 0.45, 0.4}},
			map[string]any{"dataset_id": "once", "metric": "mae", "higher_is_better": false, "scores": []any{0.1}},
		},
		"evaluator_hash": "abc123",
	}
	card, _ := Build(recorded, "1.4.0")
	if card["evaluator_hash"] != "abc123" {
		t.Fatalf("hash %#v", card["evaluator_hash"])
	}
	rep := nestedMap(card["replication"])
	if rep["n"] != 3 && fmtInt(rep["n"]) != 3 {
		t.Fatalf("replication %#v", rep)
	}
	_, markdown := WriteGolden(recorded, "1.4.0")
	if !strings.Contains(markdown, "Worst") || !strings.Contains(markdown, "Evaluator hash") || !strings.Contains(markdown, "0.450000") {
		t.Fatalf("markdown %s", markdown)
	}
}

func TestReplicationNeedsRealRuns(t *testing.T) {
	recorded := map[string]any{
		"datasets":    []any{map[string]any{"dataset_id": "retail", "metric": "mae", "agent_factory": 0.4}},
		"replication": map[string]any{"n": 3, "mean": 0.4, "worst": 0.4},
	}
	card, tables := Build(recorded, "1.4.0")
	if card["replication"] != nil {
		t.Fatalf("one run was reported as replicated: %#v", card["replication"])
	}
	if strings.Contains(RenderMarkdown(card, tables), "Replication") {
		t.Fatal("markdown claims a replication")
	}
	got := replicationFromRuns([]any{
		map[string]any{"dataset_id": "a", "metric": "recall", "higher_is_better": true, "scores": []any{0.5, 0.75}},
		map[string]any{"dataset_id": "b", "metric": "mae", "higher_is_better": false, "scores": []any{1.0, 3.0, 2.0}},
	})
	metrics := got["metrics"].([]map[string]any)
	if got["n"] != 2 || metrics[0]["worst"] != 0.5 || metrics[0]["mean"] != 0.625 || metrics[1]["n"] != 3 || metrics[1]["worst"] != 3.0 || metrics[1]["mean"] != 2.0 {
		t.Fatalf("replication %#v", got)
	}
}

func TestVerifyDetectsEdits(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(scorecardTestdata(t), "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	edit := func(name, old, replacement string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			path := filepath.Join(dir, name)
			text, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(text), old, replacement, 1)
			if changed == string(text) {
				t.Fatalf("%s does not contain %q", name, old)
			}
			if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// rehash also updates the manifest, as someone hiding an edit would.
	rehash := func(t *testing.T, dir string) {
		path := filepath.Join(dir, "manifest.json")
		manifest := readJSONFile(path)
		text, _ := readNormalized(filepath.Join(dir, "datasets.csv"))
		sum := sha256.Sum256([]byte(text))
		nestedMap(manifest["csv_sha256"])["datasets.csv"] = hex.EncodeToString(sum[:])
		out, _ := json.Marshal(manifest)
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name string
		edit func(*testing.T, string)
		want string
	}{
		{"unchanged", func(*testing.T, string) {}, ""},
		{"gate flipped", edit("scorecard.json", `"fdr_passed": true`, `"fdr_passed": false`), "scorecard.json gates is inconsistent"},
		{"field added", edit("scorecard.json", `{`, `{"award": "best",`), "scorecard.json award is not in recorded results"},
		{"digest missing", edit("manifest.json", `"datasets.csv"`, `"other.csv"`), "datasets.csv has no checksum"},
		{"cell changed", func(t *testing.T, dir string) {
			edit("datasets.csv", "offline", "0ffline")(t, dir)
			rehash(t, dir)
		}, "datasets.csv values do not match"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var recorded map[string]any
			if err := json.Unmarshal(raw, &recorded); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			card, tables := Build(recorded, "1.4.0")
			if err := WriteArtifacts(dir, "1.4.0", "abc", recorded, card, tables, RenderMarkdown(card, tables)); err != nil {
				t.Fatal(err)
			}
			tc.edit(t, dir)
			got := strings.Join(Verify(dir, "abc", true), "; ")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func fmtInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	default:
		return 0
	}
}
