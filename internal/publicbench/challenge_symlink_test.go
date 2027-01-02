package publicbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLinkPack(t *testing.T, root string) {
	t.Helper()
	for _, name := range []string{"domain.yaml", "schema.json", "policies.yaml", "SKILL.md", "LICENSE"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("text of "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIntakeRefusesSymlinks(t *testing.T) {
	parent := t.TempDir()
	outside := filepath.Join(parent, "host.txt")
	if err := os.WriteFile(outside, []byte("host file"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, link := range map[string][2]string{
		"relative": {"../host.txt", "notes.txt"},
		"absolute": {outside, "notes.txt"},
		"required": {"../host.txt", "SKILL.md"},
		"folder":   {"..", "docs"},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(parent, name)
			if err := os.Mkdir(root, 0o755); err != nil {
				t.Fatal(err)
			}
			writeLinkPack(t, root)
			_ = os.Remove(filepath.Join(root, link[1]))
			if err := os.Symlink(link[0], filepath.Join(root, link[1])); err != nil {
				t.Skip("symlinks are not available")
			}
			if _, err := IntakeChallenge(root); err == nil || !strings.Contains(err.Error(), "symlinks are refused") {
				t.Fatalf("got %v", err)
			}
		})
	}
	root := filepath.Join(parent, "real")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLinkPack(t, root)
	alias := filepath.Join(parent, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skip("symlinks are not available")
	}
	for _, path := range []string{alias, alias + "/"} {
		if _, err := IntakeChallenge(path); err == nil {
			t.Fatalf("a linked pack folder %s must be refused", path)
		}
	}
}

func TestSnapshotCopiesCheckedFilesWithinTheSizeLimit(t *testing.T) {
	root, dst := t.TempDir(), t.TempDir()
	writeLinkPack(t, root)
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotChallenge(root, dst); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(dst, "docs", "note.txt")); err != nil || string(raw) != "hello" {
		t.Fatalf("copy %q %v", raw, err)
	}
	if err := os.WriteFile(filepath.Join(root, "big.txt"), make([]byte, maxChallengeBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := IntakeChallenge(root); err == nil || !strings.Contains(err.Error(), "size limits") {
		t.Fatalf("got %v", err)
	}
}
