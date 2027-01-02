package domains

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	gitclient "github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/supply"
)

var (
	sha1RE   = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	gitRefRE = regexp.MustCompile(`^[A-Za-z0-9._/\-]+$`)
	hostRE   = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
)

// GitRef is a parsed git+https extends reference.
type GitRef struct {
	Raw     string
	URL     string
	Host    string
	Subpath string
	Rev     string
}

// GitFetchRequest asks a fetcher for one immutable checkout.
type GitFetchRequest struct {
	Ref        GitRef
	PinnedSHA  string
	CacheDir   string
	AllowFetch bool
}

// GitFetchResult is a verified local checkout of a remote base.
type GitFetchResult struct {
	Dir    string
	Commit string
	Digest string
}

// GitFetcher retrieves a remote domain pack. Tests inject a local mock.
type GitFetcher interface {
	Fetch(req GitFetchRequest) (GitFetchResult, error)
}

// Lockfile pins every remote base to a commit SHA and content digest.
type Lockfile struct {
	Version int         `json:"version"`
	Bases   []LockEntry `json:"bases"`
}

// LockEntry is one pinned remote base.
type LockEntry struct {
	Ref       string `json:"ref"`
	URL       string `json:"url"`
	Subpath   string `json:"subpath,omitempty"`
	Requested string `json:"requested"`
	Commit    string `json:"commit"`
	Digest    string `json:"digest"`
}

type defaultFetcher struct{}

// ParseGitRef validates a git+https extends reference.
func ParseGitRef(raw string) (GitRef, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return GitRef{}, fmt.Errorf("git extends ref is empty")
	}
	if hasShellMeta(raw) || strings.ContainsAny(raw, "\x00") {
		return GitRef{}, fmt.Errorf("git extends ref %q contains illegal characters", raw)
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "file:") || strings.Contains(lower, "file://") {
		return GitRef{}, fmt.Errorf("git extends ref %q uses a refused scheme; HTTPS is required", raw)
	}
	if !strings.HasPrefix(lower, "git+https://") {
		return GitRef{}, fmt.Errorf("git extends ref %q must start with git+https://", raw)
	}
	rest := raw[len("git+"):]
	at := strings.LastIndex(rest, "@")
	if at < 0 || at == len(rest)-1 {
		return GitRef{}, fmt.Errorf("git extends ref %q needs @tag, @branch, or @commit", raw)
	}
	loc := rest[:at]
	rev := rest[at+1:]
	if !gitRefRE.MatchString(rev) || strings.Contains(rev, "..") {
		return GitRef{}, fmt.Errorf("git extends revision %q is not allowed", rev)
	}
	subpath := ""
	if i := strings.Index(loc, "//"); i >= 0 {
		// loc starts with https:// so the first // is the scheme. Find the subpath separator after the host.
		schemeEnd := strings.Index(loc, "://")
		after := loc[schemeEnd+3:]
		if j := strings.Index(after, "//"); j >= 0 {
			subpath = after[j+2:]
			loc = loc[:schemeEnd+3+j]
		}
	}
	parsed, err := url.Parse(loc)
	if err != nil {
		return GitRef{}, fmt.Errorf("git extends URL is invalid: %w", err)
	}
	if parsed.Scheme != "https" {
		return GitRef{}, fmt.Errorf("git extends URL must use https")
	}
	if parsed.User != nil {
		return GitRef{}, fmt.Errorf("git extends URL must not include credentials")
	}
	if parsed.Host == "" || !hostRE.MatchString(parsed.Hostname()) {
		return GitRef{}, fmt.Errorf("git extends host is invalid")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return GitRef{}, fmt.Errorf("git extends URL must not include a query or fragment")
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil {
		return GitRef{}, fmt.Errorf("git extends host must be a DNS name, not an IP address")
	}
	if err := validateSubpath(subpath); err != nil {
		return GitRef{}, err
	}
	return GitRef{Raw: raw, URL: strings.TrimSuffix(loc, "/"), Host: parsed.Hostname(), Subpath: subpath, Rev: rev}, nil
}

func validateSubpath(subpath string) error {
	if subpath == "" {
		return nil
	}
	if strings.Contains(subpath, "\\") || strings.HasPrefix(subpath, "/") || strings.Contains(subpath, "..") {
		return fmt.Errorf("git extends subpath %q is not allowed", subpath)
	}
	clean := pathCleanSlash(subpath)
	if clean != subpath || strings.HasPrefix(clean, "../") || clean == ".." {
		return fmt.Errorf("git extends subpath %q is not allowed", subpath)
	}
	if hasShellMeta(subpath) {
		return fmt.Errorf("git extends subpath %q contains illegal characters", subpath)
	}
	return nil
}

func pathCleanSlash(p string) string {
	parts := strings.Split(p, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		out = append(out, part)
	}
	return strings.Join(out, "/")
}

func (st *resolveState) resolveGit(fromDir, ref string, depth int) (*mergedPack, error) {
	parsed, err := ParseGitRef(ref)
	if err != nil {
		return nil, err
	}
	if err := st.checkRemoteHost(parsed.Host); err != nil {
		return nil, err
	}
	entry := st.lock.Find(parsed.Raw)
	allowFetch := st.remoteEnabled() && !st.opts.FromHTTP && !st.opts.Offline
	if entry == nil && !allowFetch {
		return nil, fmt.Errorf("remote extends %s is unpinned; write extends.lock.json after an explicit fetch (set AGENT_FACTORY_EXTENDS_REMOTE=1)", ref)
	}
	if st.opts.FromHTTP && entry == nil {
		return nil, fmt.Errorf("HTTP API cannot fetch unpinned remote extends %s", ref)
	}
	fetcher := st.opts.Fetcher
	if fetcher == nil {
		fetcher = defaultFetcher{}
	}
	cacheDir := st.opts.CacheDir
	if cacheDir == "" {
		cacheDir = defaultCacheDir()
	}
	if st.opts.FromHTTP && strings.TrimSpace(st.opts.AllowRoot) != "" {
		if st.opts.CacheDir == "" {
			cacheDir = filepath.Join(st.opts.AllowRoot, ".agent-factory", "extends-cache")
		}
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			return nil, err
		}
		if err := withinRoot(cacheDir, st.opts.AllowRoot); err != nil {
			return nil, fmt.Errorf("git extends cache escaped the allowed root: %w", err)
		}
	}
	pinned := ""
	if entry != nil {
		if !sha1RE.MatchString(entry.Commit) {
			return nil, fmt.Errorf("extends.lock.json commit for %s must be a 40-character SHA", ref)
		}
		pinned = strings.ToLower(entry.Commit)
	} else if sha1RE.MatchString(parsed.Rev) {
		pinned = strings.ToLower(parsed.Rev)
	}
	result, err := fetcher.Fetch(GitFetchRequest{
		Ref: parsed, PinnedSHA: pinned, CacheDir: cacheDir, AllowFetch: allowFetch || (entry != nil && !st.opts.Offline && st.remoteEnabled() && !st.opts.FromHTTP),
	})
	if err != nil {
		return nil, err
	}
	packDir := result.Dir
	if parsed.Subpath != "" {
		packDir = filepath.Join(result.Dir, filepath.FromSlash(parsed.Subpath))
	}
	if err := withinRoot(packDir, result.Dir); err != nil {
		return nil, fmt.Errorf("git extends subpath escaped the checkout: %w", err)
	}
	if st.opts.FromHTTP && strings.TrimSpace(st.opts.AllowRoot) != "" {
		if err := withinRoot(result.Dir, st.opts.AllowRoot); err != nil {
			return nil, fmt.Errorf("git extends checkout escaped the allowed root: %w", err)
		}
	}
	prevRoot := st.root
	st.root = result.Dir
	defer func() { st.root = prevRoot }()
	digest, err := hashDir(packDir)
	if err != nil {
		return nil, fmt.Errorf("git extends %s: %w", ref, err)
	}
	if result.Digest != "" && !strings.EqualFold(result.Digest, digest) {
		return nil, fmt.Errorf("git extends %s digest mismatch", ref)
	}
	if err := supply.VerifyDir(packDir, digest); err != nil {
		return nil, fmt.Errorf("git extends %s: %w", ref, err)
	}
	if entry != nil {
		if !strings.EqualFold(entry.Commit, result.Commit) {
			return nil, fmt.Errorf("git extends %s commit %s does not match lockfile %s", ref, result.Commit, entry.Commit)
		}
		if entry.Digest != "" && !strings.EqualFold(entry.Digest, digest) {
			return nil, fmt.Errorf("git extends %s content digest does not match extends.lock.json", ref)
		}
	} else {
		st.lock.Upsert(LockEntry{
			Ref: parsed.Raw, URL: parsed.URL, Subpath: parsed.Subpath, Requested: parsed.Rev,
			Commit: result.Commit, Digest: digest,
		})
		st.lockDirty = true
	}
	merged, err := st.resolveDir(packDir, ref, depth)
	if err != nil {
		return nil, err
	}
	if n := len(merged.Provenance.Chain); n > 0 {
		merged.Provenance.Chain[n-1].Commit = result.Commit
		merged.Provenance.Chain[n-1].Digest = digest
		merged.Provenance.Chain[n-1].Remote = true
		merged.Provenance.Chain[n-1].Ref = ref
	}
	_ = fromDir
	return merged, nil
}

func (st *resolveState) remoteEnabled() bool {
	if st.opts.Remote != nil {
		return *st.opts.Remote
	}
	v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_EXTENDS_REMOTE"))
	return v == "1" || strings.EqualFold(v, "true")
}

func (st *resolveState) checkRemoteHost(host string) error {
	hosts := st.opts.AllowHosts
	if len(hosts) == 0 {
		if raw := strings.TrimSpace(os.Getenv("AGENT_FACTORY_EXTENDS_ALLOWLIST")); raw != "" {
			hosts = strings.Split(raw, ",")
		}
	}
	if len(hosts) == 0 {
		return nil
	}
	host = strings.ToLower(host)
	for _, allowed := range hosts {
		if strings.ToLower(strings.TrimSpace(allowed)) == host {
			return nil
		}
	}
	return fmt.Errorf("git extends host %s is not on AGENT_FACTORY_EXTENDS_ALLOWLIST", host)
}

func defaultCacheDir() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_EXTENDS_CACHE")); v != "" {
		return v
	}
	return filepath.Join(".agent-factory", "extends-cache")
}

// egressTransport applies the egress policy in force at each request, so the
// client can be registered once and still follow the current settings.
type egressTransport struct{}

func (egressTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	policy := egress.FromEnv()
	if err := policy.ValidateURL(req.URL); err != nil {
		return nil, err
	}
	gitTransport.Lock()
	if gitTransport.rt == nil || !reflect.DeepEqual(gitTransport.policy, policy) {
		gitTransport.policy, gitTransport.rt = policy, policy.Client(2*time.Minute).Transport
	}
	rt := gitTransport.rt
	gitTransport.Unlock()
	return rt.RoundTrip(req)
}

var gitTransport struct {
	sync.Mutex
	policy egress.Policy
	rt     http.RoundTripper
}

// installHTTPS registers the client in go-git's protocol map, which is global
// and has no lock, so it must be written once.
var installHTTPS = sync.OnceFunc(func() {
	gitclient.InstallProtocol("https", githttp.NewClient(&http.Client{
		Timeout: 2 * time.Minute, Transport: egressTransport{},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return egress.FromEnv().CheckRedirect(req, via)
		},
	}))
})

func (defaultFetcher) Fetch(req GitFetchRequest) (GitFetchResult, error) {
	if req.PinnedSHA != "" {
		if cached, ok := readCache(req.CacheDir, req.Ref, req.PinnedSHA); ok {
			return cached, nil
		}
	}
	if !req.AllowFetch {
		if req.PinnedSHA == "" {
			return GitFetchResult{}, fmt.Errorf("remote extends fetch is disabled")
		}
		return GitFetchResult{}, fmt.Errorf("cached checkout for %s@%s is missing and remote fetch is disabled", req.Ref.Raw, req.PinnedSHA)
	}
	if err := egress.FromEnv().ValidateURL(mustParseURL(req.Ref.URL)); err != nil {
		return GitFetchResult{}, fmt.Errorf("git extends host is not allowed: %w", err)
	}
	installHTTPS()
	tmp, err := os.MkdirTemp("", "af-extends-*")
	if err != nil {
		return GitFetchResult{}, err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	opts := &git.CloneOptions{
		URL:  req.Ref.URL,
		Tags: git.AllTags,
	}
	if auth, authErr := gitAuthMethod(req.Ref.Host); authErr != nil {
		return GitFetchResult{}, authErr
	} else if auth != nil {
		opts.Auth = auth
	}
	if !sha1RE.MatchString(req.Ref.Rev) && req.PinnedSHA == "" {
		opts.Depth = 1
		opts.SingleBranch = true
		opts.ReferenceName = plumbing.NewBranchReferenceName(req.Ref.Rev)
	}
	repo, err := git.PlainCloneContext(ctx, tmp, false, opts)
	if err != nil && opts.Depth == 1 {
		_ = os.RemoveAll(tmp)
		if mkErr := os.MkdirAll(tmp, 0o755); mkErr != nil {
			return GitFetchResult{}, mkErr
		}
		opts.ReferenceName = plumbing.NewTagReferenceName(req.Ref.Rev)
		repo, err = git.PlainCloneContext(ctx, tmp, false, opts)
	}
	if err != nil {
		return GitFetchResult{}, fmt.Errorf("fetch %s: %w", req.Ref.URL, err)
	}
	want := req.Ref.Rev
	if req.PinnedSHA != "" {
		want = req.PinnedSHA
	}
	hash, err := repo.ResolveRevision(plumbing.Revision(want))
	if err != nil {
		return GitFetchResult{}, fmt.Errorf("resolve %s@%s: %w", req.Ref.URL, want, err)
	}
	commit := hash.String()
	if req.PinnedSHA != "" && !strings.EqualFold(commit, req.PinnedSHA) {
		return GitFetchResult{}, fmt.Errorf("fetched commit %s does not match pinned %s", commit, req.PinnedSHA)
	}
	wt, err := repo.Worktree()
	if err != nil {
		return GitFetchResult{}, err
	}
	if err := wt.Checkout(&git.CheckoutOptions{Hash: *hash}); err != nil {
		return GitFetchResult{}, err
	}
	return storeCheckout(tmp, req.CacheDir, req.Ref, commit)
}

// cacheSwap serializes the step that puts a checkout in the shared cache.
var cacheSwap sync.Mutex

// storeCheckout copies a checkout next to its cache path and renames it into
// place, so a reader never sees a partial copy.
func storeCheckout(src, cacheDir string, ref GitRef, commit string) (GitFetchResult, error) {
	dest, err := cachePath(cacheDir, ref, commit)
	if err != nil {
		return GitFetchResult{}, err
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return GitFetchResult{}, err
	}
	work, err := os.MkdirTemp(parent, ".stage-*")
	if err != nil {
		return GitFetchResult{}, err
	}
	defer os.RemoveAll(work)
	stage := filepath.Join(work, "new")
	if err := copyDir(src, stage); err != nil {
		return GitFetchResult{}, err
	}
	digest, err := hashDir(filepath.Join(stage, filepath.FromSlash(ref.Subpath)))
	if err != nil {
		return GitFetchResult{}, err
	}
	stored := GitFetchResult{Dir: dest, Commit: commit, Digest: digest}
	cacheSwap.Lock()
	defer cacheSwap.Unlock()
	if cached, ok := readCache(cacheDir, ref, commit); ok && cached.Digest == digest {
		return stored, nil
	}
	if err := os.Rename(dest, filepath.Join(work, "old")); err != nil && !os.IsNotExist(err) {
		return GitFetchResult{}, err
	}
	if err := os.Rename(stage, dest); err != nil {
		// Another process may have stored the same commit first.
		if cached, ok := readCache(cacheDir, ref, commit); ok && cached.Digest == digest {
			return stored, nil
		}
		return GitFetchResult{}, err
	}
	return stored, nil
}

func mustParseURL(raw string) *url.URL {
	parsed, _ := url.Parse(raw)
	return parsed
}

// cachePath is the folder for one commit. Only a full SHA is accepted, so the
// result cannot leave cacheDir.
func cachePath(cacheDir string, ref GitRef, commit string) (string, error) {
	if !sha1RE.MatchString(commit) {
		return "", fmt.Errorf("git extends commit %q is not a 40-character SHA", commit)
	}
	sum := sha256.Sum256([]byte(ref.URL + "//" + ref.Subpath))
	return filepath.Join(cacheDir, hex.EncodeToString(sum[:8]), strings.ToLower(commit)), nil
}

func readCache(cacheDir string, ref GitRef, commit string) (GitFetchResult, bool) {
	dest, err := cachePath(cacheDir, ref, commit)
	if err != nil {
		return GitFetchResult{}, false
	}
	info, err := os.Stat(dest)
	if err != nil || !info.IsDir() {
		return GitFetchResult{}, false
	}
	digestDir := dest
	if ref.Subpath != "" {
		digestDir = filepath.Join(dest, filepath.FromSlash(ref.Subpath))
	}
	digest, err := hashDir(digestDir)
	if err != nil {
		return GitFetchResult{}, false
	}
	return GitFetchResult{Dir: dest, Commit: commit, Digest: digest}, true
}

func readLockfile(dir string) (*Lockfile, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "extends.lock.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return &Lockfile{Version: 1}, nil
		}
		return nil, err
	}
	var lock Lockfile
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("extends.lock.json: %w", err)
	}
	if lock.Version == 0 {
		lock.Version = 1
	}
	return &lock, nil
}

func writeLockfile(dir string, lock *Lockfile) error {
	if lock == nil {
		return nil
	}
	lock.Version = 1
	raw, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(filepath.Join(dir, "extends.lock.json"), raw, 0o644)
}

func (l *Lockfile) Find(ref string) *LockEntry {
	if l == nil {
		return nil
	}
	for i := range l.Bases {
		if l.Bases[i].Ref == ref {
			return &l.Bases[i]
		}
	}
	return nil
}

func (l *Lockfile) Upsert(entry LockEntry) {
	if l == nil {
		return
	}
	for i := range l.Bases {
		if l.Bases[i].Ref == entry.Ref {
			l.Bases[i] = entry
			return
		}
	}
	l.Bases = append(l.Bases, entry)
}

func copyDir(src, dest string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git"+string(os.PathSeparator)) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dest, rel)
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink %s in git checkout", rel)
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, info.Mode())
	})
}
