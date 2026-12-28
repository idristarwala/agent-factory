package domains_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestParseGitRefRejectsUnsafeInputs(t *testing.T) {
	cases := []string{
		"git+http://github.com/org/repo@v1",
		"git+file:///tmp/repo@v1",
		"file:///tmp/repo",
		"git+https://github.com/org/repo@v1;rm",
		"git+https://127.0.0.1/org/repo@v1",
		"git+https://github.com/org/repo//../etc@v1",
		"git+https://user:pass@github.com/org/repo@v1",
		"git+https://github.com/org/repo",
	}
	for _, raw := range cases {
		if _, err := domains.ParseGitRef(raw); err == nil {
			t.Fatalf("expected refusal for %s", raw)
		}
	}
	got, err := domains.ParseGitRef("git+https://github.com/org/repo//domains/base@v1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "github.com" || got.Subpath != "domains/base" || got.Rev != "v1.2.0" {
		t.Fatalf("parsed=%#v", got)
	}
}

func TestGitExtendsLockfileCacheAndTamper(t *testing.T) {
	repoDir := t.TempDir()
	writePack(t, filepath.Join(repoDir, "domains", "base"), packSpec{
		ID: "git-base", Goal: "Git base", Skill: "# Git base skill\n",
	})
	commit := initRepo(t, repoDir, "v1.0.0")
	childRoot := t.TempDir()
	child := filepath.Join(childRoot, "child")
	ref := "git+https://example.test/org/repo//domains/base@v1.0.0"
	writePack(t, child, packSpec{ID: "git-child", Goal: "Child", Extends: ref, Skill: "# Child skill\n"})
	cache := t.TempDir()
	fetcher := &mapFetcher{repos: map[string]string{"https://example.test/org/repo": repoDir}, cache: cache}
	remote := true
	opts := domains.LoadOptions{WriteLock: true, Fetcher: fetcher, CacheDir: cache, Remote: &remote, AllowRoot: childRoot}

	if _, err := domains.LoadWith(child, domains.LoadOptions{Fetcher: fetcher, CacheDir: cache, AllowRoot: childRoot}); err == nil {
		t.Fatal("unpinned remote fetch should be refused")
	}

	loaded, err := domains.LoadWith(child, opts)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Goal != "Child" || !strings.Contains(loaded.Skill, "Git base skill") {
		t.Fatalf("loaded=%#v skill=%q", loaded.ID, loaded.Skill)
	}
	lockRaw, err := os.ReadFile(filepath.Join(child, "extends.lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lockRaw), commit) {
		t.Fatalf("lockfile missing commit %s: %s", commit, lockRaw)
	}

	offline := false
	again, err := domains.LoadWith(child, domains.LoadOptions{
		Fetcher: fetcher, CacheDir: cache, Remote: &offline, Offline: true, AllowRoot: childRoot, WriteLock: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != "git-child" {
		t.Fatalf("offline reload=%s", again.ID)
	}

	// Tamper with the cached pack and confirm digest mismatch is rejected.
	cachedPack := findCachedSkill(t, cache)
	if err := os.WriteFile(cachedPack, []byte("# tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := domains.LoadWith(child, domains.LoadOptions{
		Fetcher: fetcher, CacheDir: cache, Remote: &offline, Offline: true, AllowRoot: childRoot,
	}); err == nil {
		t.Fatal("tampered cache should fail digest verification")
	}
}

func TestHTTPRefusesUnpinnedRemoteExtends(t *testing.T) {
	childRoot := t.TempDir()
	child := filepath.Join(childRoot, "child")
	writePack(t, child, packSpec{
		ID: "http-child", Goal: "Child", Skill: "# Child\n",
		Extends: "git+https://example.test/org/repo@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	if _, err := domains.LoadWith(child, domains.LoadOptions{FromHTTP: true, AllowRoot: childRoot}); err == nil {
		t.Fatal("HTTP load should refuse unpinned remote extends")
	}
}

type mapFetcher struct {
	repos map[string]string
	cache string
}

func (f *mapFetcher) Fetch(req domains.GitFetchRequest) (domains.GitFetchResult, error) {
	src, ok := f.repos[req.Ref.URL]
	if !ok {
		return domains.GitFetchResult{}, os.ErrNotExist
	}
	repo, err := git.PlainOpen(src)
	if err != nil {
		return domains.GitFetchResult{}, err
	}
	want := req.Ref.Rev
	if req.PinnedSHA != "" {
		want = req.PinnedSHA
	}
	hash, err := repo.ResolveRevision(plumbing.Revision(want))
	if err != nil {
		return domains.GitFetchResult{}, err
	}
	commit := hash.String()
	dest := filepath.Join(f.cache, commit)
	if _, err := os.Stat(dest); err != nil {
		if !req.AllowFetch {
			return domains.GitFetchResult{}, err
		}
		if err := copyTree(src, dest); err != nil {
			return domains.GitFetchResult{}, err
		}
	}
	return domains.GitFetchResult{Dir: dest, Commit: commit}, nil
}

func initRepo(t *testing.T, dir, tag string) string {
	t.Helper()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Add("."); err != nil {
		t.Fatal(err)
	}
	hash, err := wt.Commit("base pack", &git.CommitOptions{
		Author: &object.Signature{Name: "Test", Email: "test@example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateTag(tag, hash, nil); err != nil {
		t.Fatal(err)
	}
	return hash.String()
}

func copyTree(src, dest string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
}

func findCachedSkill(t *testing.T, cache string) string {
	t.Helper()
	var found string
	_ = filepath.Walk(cache, func(path string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() && info.Name() == "SKILL.md" && strings.Contains(path, "domains") {
			found = path
		}
		return nil
	})
	if found == "" {
		t.Fatal("cached SKILL.md not found")
	}
	return found
}
