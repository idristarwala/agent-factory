package domains_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestPrivateGitExtendsUsesTokenEnv(t *testing.T) {
	t.Setenv("GIT_AUTH_TOKEN_ENV", "AGENT_FACTORY_GIT_TOKEN")
	t.Setenv("AGENT_FACTORY_GIT_TOKEN", "secret-token")
	if domains.GitAuthTokenForTest() != "secret-token" {
		t.Fatalf("token=%q", domains.GitAuthTokenForTest())
	}
	repoDir := t.TempDir()
	writePack(t, filepath.Join(repoDir, "domains", "base"), packSpec{
		ID: "priv-base", Goal: "Private base", Skill: "# Private base\n",
	})
	_ = initRepo(t, repoDir, "v1.0.0")
	childRoot := t.TempDir()
	child := filepath.Join(childRoot, "child")
	ref := "git+https://example.test/org/private//domains/base@v1.0.0"
	writePack(t, child, packSpec{ID: "priv-child", Goal: "Child", Extends: ref, Skill: "# Child\n"})
	cache := filepath.Join(childRoot, "cache")
	fetcher := &authFetcher{inner: &mapFetcher{repos: map[string]string{"https://example.test/org/private": repoDir}, cache: cache}}
	remote := true
	loaded, err := domains.LoadWith(child, domains.LoadOptions{
		WriteLock: true, Fetcher: fetcher, CacheDir: cache, Remote: &remote, AllowRoot: childRoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ID != "priv-child" {
		t.Fatalf("loaded=%s", loaded.ID)
	}
}

func TestGitHubAppAuthFetchesInstallationToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/installations/99/access_tokens" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") == "" {
			t.Error("missing app JWT")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "ghs_installation"})
	}))
	defer srv.Close()
	t.Setenv("AGENT_FACTORY_GITHUB_APP_ID", "123")
	t.Setenv("AGENT_FACTORY_GITHUB_APP_INSTALLATION_ID", "99")
	t.Setenv("AGENT_FACTORY_GITHUB_APP_PRIVATE_KEY", string(pemKey))
	t.Setenv("AGENT_FACTORY_GITHUB_API_URL", srv.URL)
	token := domains.GitHubAppTokenForTest()
	if token != "ghs_installation" {
		t.Fatalf("token=%q", token)
	}
}

func TestGitAuthTokenEnvRejectsUnprefixedNames(t *testing.T) {
	t.Setenv("GIT_AUTH_TOKEN_ENV", "MY_GIT_TOKEN")
	t.Setenv("MY_GIT_TOKEN", "leaked-token")
	t.Setenv("AGENT_FACTORY_GIT_AUTH_TOKEN", "")
	t.Setenv("GIT_AUTH_TOKEN", "")
	if got := domains.GitAuthTokenForTest(); got != "" {
		t.Fatalf("unprefixed env leaked token %q", got)
	}
}

func TestGitAuthMethodScopesCredentialsByHost(t *testing.T) {
	t.Setenv("AGENT_FACTORY_GIT_AUTH_TOKEN", "org-secret")
	t.Setenv("GIT_AUTH_TOKEN", "")
	t.Setenv("GIT_AUTH_TOKEN_ENV", "")
	t.Setenv("AGENT_FACTORY_GIT_AUTH_HOSTS", "")
	if domains.GitAuthMethodForHostForTest("github.com") == nil {
		t.Fatal("github.com should receive the default-scoped token")
	}
	if domains.GitAuthMethodForHostForTest("evil.example") != nil {
		t.Fatal("token must not be sent to hosts outside AGENT_FACTORY_GIT_AUTH_HOSTS")
	}
	t.Setenv("AGENT_FACTORY_GIT_AUTH_HOSTS", "git.example.test,github.com")
	if domains.GitAuthMethodForHostForTest("git.example.test") == nil {
		t.Fatal("allowlisted host should receive the token")
	}
}

func TestHTTPGitCacheMustStayInsideAllowRoot(t *testing.T) {
	childRoot := t.TempDir()
	child := filepath.Join(childRoot, "child")
	writePack(t, child, packSpec{
		ID: "escape-child", Goal: "Child", Skill: "# Child\n",
		Extends: "git+https://example.test/org/repo@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	lock := `{"version":1,"bases":[{"ref":"git+https://example.test/org/repo@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","url":"https://example.test/org/repo","requested":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","digest":"abc"}]}`
	if err := os.WriteFile(filepath.Join(child, "extends.lock.json"), []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := domains.LoadWith(child, domains.LoadOptions{
		FromHTTP: true, AllowRoot: childRoot, CacheDir: outside,
		Fetcher: &mapFetcher{repos: map[string]string{}, cache: outside},
	})
	if err == nil {
		t.Fatal("HTTP git cache outside AllowRoot should be refused")
	}
}

type authFetcher struct {
	inner *mapFetcher
}

func (f *authFetcher) Fetch(req domains.GitFetchRequest) (domains.GitFetchResult, error) {
	return f.inner.Fetch(req)
}
