package domains

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/idristarwala/agent-factory/internal/egress"
)

func gitAuthMethod(host string) (transport.AuthMethod, error) {
	if !gitAuthHostAllowed(host) {
		return nil, nil
	}
	token, err := gitAuthToken()
	if err != nil {
		return nil, err
	}
	if token != "" {
		return &githttp.BasicAuth{Username: "x-access-token", Password: token}, nil
	}
	token, err = githubAppInstallationToken()
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, nil
	}
	return &githttp.BasicAuth{Username: "x-access-token", Password: token}, nil
}

func gitAuthHostAllowed(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	raw := strings.TrimSpace(os.Getenv("AGENT_FACTORY_GIT_AUTH_HOSTS"))
	if raw == "" {
		return host == "github.com"
	}
	for _, part := range strings.Split(raw, ",") {
		if strings.ToLower(strings.TrimSpace(part)) == host {
			return true
		}
	}
	return false
}

// GitAuthTokenForTest exposes the resolved Git token for unit tests.
func GitAuthTokenForTest() string {
	token, _ := gitAuthToken()
	return token
}

// GitAuthMethodForHostForTest reports whether credentials would be sent to host.
func GitAuthMethodForHostForTest(host string) transport.AuthMethod {
	method, err := gitAuthMethod(host)
	if err != nil {
		return nil
	}
	return method
}

// GitHubAppTokenForTest fetches a GitHub App installation token for unit tests.
func GitHubAppTokenForTest() string {
	token, err := githubAppInstallationToken()
	if err != nil {
		return ""
	}
	return token
}

func gitAuthToken() (string, error) {
	if name := strings.TrimSpace(os.Getenv("GIT_AUTH_TOKEN_ENV")); name != "" {
		if !strings.HasPrefix(name, "AGENT_FACTORY_GIT_") {
			return "", fmt.Errorf("GIT_AUTH_TOKEN_ENV must name an AGENT_FACTORY_GIT_ variable")
		}
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token, nil
		}
	}
	for _, name := range []string{"AGENT_FACTORY_GIT_AUTH_TOKEN", "GIT_AUTH_TOKEN"} {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token, nil
		}
	}
	return "", nil
}

func githubAppInstallationToken() (string, error) {
	appID := strings.TrimSpace(os.Getenv("AGENT_FACTORY_GITHUB_APP_ID"))
	installID := strings.TrimSpace(os.Getenv("AGENT_FACTORY_GITHUB_APP_INSTALLATION_ID"))
	if appID == "" || installID == "" {
		return "", nil
	}
	key, err := githubAppPrivateKey()
	if err != nil {
		return "", err
	}
	jwt, err := signGitHubAppJWT(appID, key)
	if err != nil {
		return "", err
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("AGENT_FACTORY_GITHUB_API_URL")), "/")
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequest(http.MethodPost, base+"/app/installations/"+installID+"/access_tokens", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	client := egress.FromEnv().Client(15 * time.Second)
	if host := req.URL.Hostname(); host == "127.0.0.1" || host == "localhost" || host == "::1" {
		client = egress.LoopbackForTest().Client(15 * time.Second)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("github app token HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if strings.TrimSpace(parsed.Token) == "" {
		return "", fmt.Errorf("github app token response missing token")
	}
	return parsed.Token, nil
}

func githubAppPrivateKey() (*rsa.PrivateKey, error) {
	raw := strings.TrimSpace(os.Getenv("AGENT_FACTORY_GITHUB_APP_PRIVATE_KEY"))
	if raw == "" {
		path := strings.TrimSpace(os.Getenv("AGENT_FACTORY_GITHUB_APP_PRIVATE_KEY_FILE"))
		if path == "" {
			return nil, fmt.Errorf("AGENT_FACTORY_GITHUB_APP_PRIVATE_KEY is required")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		raw = string(body)
	}
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("github app private key is not PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("github app private key must be RSA")
	}
	return key, nil
}

func signGitHubAppJWT(appID string, key *rsa.PrivateKey) (string, error) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	now := time.Now().Unix()
	payload, _ := json.Marshal(map[string]any{"iat": now - 60, "exp": now + 540, "iss": appID})
	body := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	sum := sha256.Sum256([]byte(body))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return body + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
