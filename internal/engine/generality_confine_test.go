package engine

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func confineRepoRoot(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(wd, "go.mod")); err == nil {
			return wd
		}
		wd = filepath.Dir(wd)
	}
	t.Fatal("repo root")
	return ""
}

func TestGeneralityEvalRefusesFixtureOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	domainsDir := filepath.Join(confineRepoRoot(t), "benchmarks", "phase13", "domains")
	entries, err := os.ReadDir(domainsDir)
	if err != nil {
		t.Fatal(err)
	}
	var srcPack string
	for _, entry := range entries {
		if entry.IsDir() {
			srcPack = filepath.Join(domainsDir, entry.Name())
			break
		}
	}
	if srcPack == "" {
		t.Fatal("no domain pack available")
	}
	pack := filepath.Join(root, "confine-pack")
	if err := copyTree(srcPack, pack); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(pack, "domain.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rewritten := string(raw)
	fixtureRE := regexp.MustCompile(`(?m)^(\s*(?:null_)?fixture:\s*)(\S+)\s*$`)
	rewritten = fixtureRE.ReplaceAllStringFunc(rewritten, func(line string) string {
		parts := fixtureRE.FindStringSubmatch(line)
		if len(parts) != 3 {
			return line
		}
		src := parts[2]
		if !filepath.IsAbs(src) {
			src = filepath.Join(confineRepoRoot(t), src)
		}
		dst := filepath.Join(outside, filepath.Base(src))
		if err := copyTree(src, dst); err != nil {
			t.Fatal(err)
		}
		return parts[1] + dst
	})
	if err := os.WriteFile(filepath.Join(pack, "domain.yaml"), []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open(filepath.Join(t.TempDir(), "generality.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	report, err := f.RunGeneralityEval(GeneralityRequest{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Packs) == 0 {
		t.Fatal("expected a pack row")
	}
	if report.Packs[0]["runnable"] == true {
		t.Fatal("fixture outside the confined root must not be scored")
	}
	errText, _ := report.Packs[0]["error"].(string)
	lower := strings.ToLower(errText)
	if !strings.Contains(lower, "escap") && !strings.Contains(lower, "confin") && !strings.Contains(lower, "allowed root") {
		t.Fatalf("escaped fixture should record a confinement error, got %#v", report.Packs[0])
	}
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
}
