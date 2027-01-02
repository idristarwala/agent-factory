package domains

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func TestLockfileCommitCannotLeaveTheCache(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	ref := "git+https://example.test/org/repo@v1"
	outside := filepath.Join(root, "outside")
	child := filepath.Join(root, "child")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := "id: p\ngoal: g\ncase_definition: c\nallowed_answers: [ok]\nh_max: 0.1\nexpert_time_limit: 5\n"
	write(filepath.Join(outside, "domain.yaml"), manifest)
	write(filepath.Join(outside, "SKILL.md"), "# outside\n")
	write(filepath.Join(child, "domain.yaml"), manifest+"extends: "+ref+"\n")
	write(filepath.Join(child, "SKILL.md"), "# child\n")
	parsed, err := ParseGitRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	good, err := cachePath(cache, parsed, testCommit)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(good), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, commit := range []string{"../../outside", "../" + testCommit, "", testCommit[:39], testCommit + "/.."} {
		if err := writeLockfile(child, &Lockfile{Bases: []LockEntry{{Ref: ref, Commit: commit}}}); err != nil {
			t.Fatal(err)
		}
		_, err := LoadWith(child, LoadOptions{CacheDir: cache, Offline: true})
		if err == nil || !strings.Contains(err.Error(), "40-character SHA") {
			t.Errorf("commit %q: err=%v", commit, err)
		}
		if _, ok := readCache(cache, parsed, commit); ok {
			t.Errorf("readCache accepted %q", commit)
		}
	}
}

func TestConcurrentCheckoutsLeaveAValidCache(t *testing.T) {
	src, cache := t.TempDir(), t.TempDir()
	for _, name := range []string{"domain.yaml", "SKILL.md", "prompts/a.md"} {
		path := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Repeat(name, 2000)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := hashDir(src)
	if err != nil {
		t.Fatal(err)
	}
	ref := GitRef{URL: "https://example.test/org/repo"}
	dest, err := cachePath(cache, ref, testCommit)
	if err != nil {
		t.Fatal(err)
	}
	// Start from a damaged copy, which a fetch must replace.
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			installHTTPS()
			got, err := storeCheckout(src, cache, ref, testCommit)
			if err != nil || got.Digest != want || got.Dir != dest {
				t.Errorf("got=%#v err=%v", got, err)
			}
			if cached, ok := readCache(cache, ref, testCommit); !ok || cached.Digest != want {
				t.Errorf("cache is not valid after a fetch: %#v %v", cached, ok)
			}
		}()
	}
	wg.Wait()
	entries, err := os.ReadDir(filepath.Dir(dest))
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging folders were left behind: %v %v", entries, err)
	}
}
