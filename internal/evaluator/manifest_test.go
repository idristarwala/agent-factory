package evaluator

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManifestDeterministicAcrossSeparatorsAndCRLF(t *testing.T) {
	dir := t.TempDir()
	unix := filepath.Join(dir, "scoring.json")
	if err := os.WriteFile(unix, []byte("threshold: 0.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := BuildManifest([]string{unix})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unix, []byte("threshold: 0.9\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := BuildManifest([]string{filepath.ToSlash(unix)})
	if err != nil {
		t.Fatal(err)
	}
	if first.Hash != second.Hash {
		t.Fatalf("CRLF changed hash %s vs %s", first.Hash, second.Hash)
	}
	win := NormalizePath(`checks\done.yaml`)
	if win != "checks/done.yaml" {
		t.Fatalf("path %s", win)
	}
}

func TestDiffNamesChangedPaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "score.py")
	if err := os.WriteFile(path, []byte("print(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := BuildManifest([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("print(2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	after, err := BuildManifest([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	changed := Diff(before, after)
	if len(changed) != 1 {
		t.Fatalf("changed %#v", changed)
	}
}

func TestProtectedPath(t *testing.T) {
	if !ProtectedPath("benchmarks/proveit/holdouts.json") {
		t.Fatal("holdout")
	}
	if !ProtectedPath(`graders\score.py`) {
		t.Fatal("windows grader")
	}
	if ProtectedPath("notes/todo.txt") {
		t.Fatal("unrelated path")
	}
}
