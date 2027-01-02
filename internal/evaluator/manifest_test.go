package evaluator

import (
	"os"
	"path/filepath"
	"strings"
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

func TestProtectedPathInEveryForm(t *testing.T) {
	for _, path := range []string{
		"holdout/answers.json", "./holdout/answers.json", "sealed/labels.csv", "grader/eval.go",
		"checks/rubric.yaml", "a/../holdout/x", `holdout\answers.json`, `.\checks\rubric.yaml`,
		"a//checks//x.yaml", ".//checks/x", "../checks/x", "/srv/app/checks/x", "Holdout/x", "checks", "checks/",
		"holdout/../notes.txt", "file:///srv/sealed/x",
	} {
		if !ProtectedPath(path) {
			t.Errorf("%q is not protected", path)
		}
	}
	for _, path := range []string{
		"", ".", "./", "notes/todo.txt", "./src/main.go", "healthchecks/run.sh", "src/checksum.go", "a/../b.txt", "/tmp/out.json",
	} {
		if ProtectedPath(path) {
			t.Errorf("%q is protected", path)
		}
	}
}

func TestPathsAreCleanedAndTamperingIsNamed(t *testing.T) {
	for in, want := range map[string]string{"": "", "./a/b": "a/b", `a\b`: "a/b", "a/../b": "b"} {
		if got := NormalizePath(in); got != want {
			t.Errorf("NormalizePath(%q) = %q, want %q", in, got, want)
		}
	}
	if ProtectedPath("") || !ProtectedPath("score.py") {
		t.Error("only evaluator files are protected")
	}
	if _, err := HashFile(t.TempDir() + "/missing"); err == nil {
		t.Error("a missing file was hashed")
	}
	if got := TamperError([]string{"grader.py", "checks.yaml"}).Error(); got != Tampered+": grader.py, checks.yaml" {
		t.Errorf("error=%q", got)
	}
}

func TestManifestSeesDeletedAndAddedFiles(t *testing.T) {
	dir := t.TempDir()
	kept, other := filepath.Join(dir, "kept.yaml"), filepath.Join(dir, "other.yaml")
	for _, path := range []string{kept, other} {
		if err := os.WriteFile(path, []byte("a: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	build := func(paths ...string) Manifest {
		t.Helper()
		got, err := BuildManifest(paths)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	one, both := build(kept, " "), build(kept, other)
	if got := Diff(one, both); len(got) != 1 || got[0] != NormalizePath(other) {
		t.Fatalf("added file: %v", got)
	}
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	changed := Diff(both, build(kept, other))
	if len(changed) != 1 || changed[0] != NormalizePath(other) {
		t.Fatalf("deleted file: %v", changed)
	}
	if err := TamperError(changed); !strings.Contains(err.Error(), Tampered) || !strings.Contains(err.Error(), "other.yaml") {
		t.Fatalf("error %v", err)
	}
	if _, err := BuildManifest([]string{dir}); err == nil {
		t.Fatal("a path that cannot be read as a file must fail")
	}
}
