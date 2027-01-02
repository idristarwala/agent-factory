package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
)

// ProtectedResourceMetadata is RFC 9728 OAuth Protected Resource Metadata.
type ProtectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	ScopesSupported        []string `json:"scopes_supported,omitempty"`
	BearerMethodsSupported []string `json:"bearer_methods_supported,omitempty"`
}

// AuthServerMetadata is RFC 8414 authorization server metadata.
type AuthServerMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported,omitempty"`
}

// AuthorizationRequest is a started PKCE authorization-code login.
type AuthorizationRequest struct {
	URL          string
	State        string
	CodeVerifier string
	RedirectURL  string
	TokenURL     string
	ClientID     string
	Resource     string
}

func pkceVerifier() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func pkceChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomState() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	if c != nil {
		return c.Egress.Client(c.callTimeout())
	}
	return guardedClient()
}

// guardedClient is used when the caller gives no client. It refuses private addresses and has a timeout.
func guardedClient() *http.Client {
	return egress.FromEnv().Client(DefaultCallTimeout)
}

// DiscoverProtectedResource loads RFC 9728 metadata for an MCP resource URL.
func DiscoverProtectedResource(ctx context.Context, client *http.Client, resourceURL, metadataURL string) (ProtectedResourceMetadata, error) {
	candidates := []string{}
	if strings.TrimSpace(metadataURL) != "" {
		candidates = append(candidates, metadataURL)
	}
	parsed, err := url.Parse(resourceURL)
	if err == nil && parsed.Scheme != "" && parsed.Host != "" {
		base := parsed.Scheme + "://" + parsed.Host
		candidates = append(candidates,
			strings.TrimRight(resourceURL, "/")+"/.well-known/oauth-protected-resource",
			base+"/.well-known/oauth-protected-resource",
		)
		if parsed.Path != "" && parsed.Path != "/" {
			candidates = append(candidates, base+"/.well-known/oauth-protected-resource"+parsed.Path)
		}
	}
	if client == nil {
		client = guardedClient()
	}
	var last error
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidate, nil)
		if err != nil {
			last = err
			continue
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			last = err
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 {
			last = fmt.Errorf("protected resource metadata HTTP %d", resp.StatusCode)
			continue
		}
		var meta ProtectedResourceMetadata
		if err := json.Unmarshal(raw, &meta); err != nil {
			last = err
			continue
		}
		if meta.Resource == "" {
			meta.Resource = resourceURL
		}
		if len(meta.AuthorizationServers) == 0 {
			last = fmt.Errorf("protected resource metadata missing authorization_servers")
			continue
		}
		return meta, nil
	}
	if last == nil {
		last = fmt.Errorf("protected resource metadata not found")
	}
	return ProtectedResourceMetadata{}, last
}

// DiscoverAuthServer loads RFC 8414 metadata, falling back to OpenID discovery.
func DiscoverAuthServer(ctx context.Context, client *http.Client, issuer string) (AuthServerMetadata, error) {
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	if issuer == "" {
		return AuthServerMetadata{}, fmt.Errorf("authorization server issuer is required")
	}
	if client == nil {
		client = guardedClient()
	}
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+path, nil)
		if err != nil {
			return AuthServerMetadata{}, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 {
			continue
		}
		var meta AuthServerMetadata
		if err := json.Unmarshal(raw, &meta); err != nil {
			continue
		}
		if meta.AuthorizationEndpoint != "" && meta.TokenEndpoint != "" {
			if meta.Issuer == "" {
				meta.Issuer = issuer
			}
			return meta, nil
		}
	}
	return AuthServerMetadata{}, fmt.Errorf("authorization server metadata not found for %s", issuer)
}

func (c *OAuthConfig) discover(ctx context.Context, client *Client, mcpURL string) (OAuthConfig, error) {
	cfg, err := c.resolvedForAllowMissingToken(client)
	if err != nil {
		return OAuthConfig{}, err
	}
	httpClient := client.httpClient()
	resource := firstNonEmpty(cfg.Resource, mcpURL)
	if cfg.TokenURL == "" || cfg.AuthorizationURL == "" {
		meta, discErr := DiscoverProtectedResource(ctx, httpClient, resource, cfg.ResourceMetadataURL)
		if discErr != nil && (cfg.TokenURL == "" || strings.EqualFold(cfg.GrantType, "authorization_code")) {
			return OAuthConfig{}, discErr
		}
		if discErr == nil {
			if cfg.Resource == "" {
				cfg.Resource = meta.Resource
			}
			if len(cfg.Scopes) == 0 {
				cfg.Scopes = append([]string{}, meta.ScopesSupported...)
			}
			as, asErr := DiscoverAuthServer(ctx, httpClient, meta.AuthorizationServers[0])
			if asErr != nil {
				return OAuthConfig{}, asErr
			}
			if cfg.AuthorizationURL == "" {
				cfg.AuthorizationURL = as.AuthorizationEndpoint
			}
			if cfg.TokenURL == "" {
				cfg.TokenURL = as.TokenEndpoint
			}
		}
	}
	policy := egress.FromEnv()
	if client != nil {
		policy = client.Egress
	}
	if err := validateOAuthEndpoint(cfg.AuthorizationURL, policy); err != nil {
		return OAuthConfig{}, err
	}
	if err := validateOAuthEndpoint(cfg.TokenURL, policy); err != nil {
		return OAuthConfig{}, err
	}
	return cfg, nil
}

func validateOAuthEndpoint(raw string, policy egress.Policy) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("oauth endpoint is invalid")
	}
	host := parsed.Hostname()
	loopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if parsed.Scheme != "https" && !(loopback && parsed.Scheme == "http") {
		return fmt.Errorf("oauth endpoint must use https")
	}
	if err := policy.ValidateURL(parsed); err != nil {
		return fmt.Errorf("oauth endpoint is not allowed: %w", err)
	}
	return nil
}

func (c *OAuthConfig) resolvedForAllowMissingToken(client *Client) (OAuthConfig, error) {
	if c == nil {
		return OAuthConfig{}, fmt.Errorf("oauth config is required")
	}
	out := *c
	if out.ClientID == "" && out.ClientIDEnv != "" {
		if err := allowEnvName(client, out.ClientIDEnv); err != nil {
			return OAuthConfig{}, err
		}
		out.ClientID = strings.TrimSpace(getenv(out.ClientIDEnv))
	}
	if out.ClientSecret == "" && out.ClientSecretEnv != "" {
		if err := allowEnvName(client, out.ClientSecretEnv); err != nil {
			return OAuthConfig{}, err
		}
		out.ClientSecret = strings.TrimSpace(getenv(out.ClientSecretEnv))
	}
	if out.RefreshToken == "" && out.RefreshTokenEnv != "" {
		if err := allowEnvName(client, out.RefreshTokenEnv); err != nil {
			return OAuthConfig{}, err
		}
		out.RefreshToken = strings.TrimSpace(getenv(out.RefreshTokenEnv))
	}
	if strings.TrimSpace(out.ClientID) == "" {
		return OAuthConfig{}, fmt.Errorf("oauth client_id is required")
	}
	if out.TokenURL != "" {
		parsed, err := url.Parse(out.TokenURL)
		if err != nil || parsed.Host == "" {
			return OAuthConfig{}, fmt.Errorf("oauth token_url is invalid")
		}
		if parsed.Scheme != "https" && parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "localhost" && parsed.Hostname() != "::1" {
			return OAuthConfig{}, fmt.Errorf("oauth token_url must use https")
		}
	}
	return out, nil
}

// StartAuthorization begins an OAuth 2.1 authorization-code + PKCE login.
func (c *Client) StartAuthorization(ctx context.Context, redirectURL string) (AuthorizationRequest, error) {
	if c.OAuth == nil {
		return AuthorizationRequest{}, fmt.Errorf("oauth config is required")
	}
	cfg, err := c.OAuth.discover(ctx, c, c.URL)
	if err != nil {
		return AuthorizationRequest{}, err
	}
	if cfg.AuthorizationURL == "" {
		return AuthorizationRequest{}, fmt.Errorf("oauth authorization_url is required")
	}
	if err := validateOAuthEndpoint(cfg.AuthorizationURL, c.Egress); err != nil {
		return AuthorizationRequest{}, err
	}
	if err := validateOAuthEndpoint(cfg.TokenURL, c.Egress); err != nil {
		return AuthorizationRequest{}, err
	}
	if redirectURL == "" {
		redirectURL = cfg.RedirectURL
	}
	if redirectURL == "" {
		return AuthorizationRequest{}, fmt.Errorf("oauth redirect_url is required")
	}
	verifier, err := pkceVerifier()
	if err != nil {
		return AuthorizationRequest{}, err
	}
	state, err := randomState()
	if err != nil {
		return AuthorizationRequest{}, err
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", redirectURL)
	q.Set("state", state)
	q.Set("code_challenge", pkceChallengeS256(verifier))
	q.Set("code_challenge_method", "S256")
	if len(cfg.Scopes) > 0 {
		q.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	if cfg.Resource != "" {
		q.Set("resource", cfg.Resource)
	}
	if cfg.Audience != "" {
		q.Set("audience", cfg.Audience)
	}
	return AuthorizationRequest{
		URL: cfg.AuthorizationURL + "?" + q.Encode(), State: state, CodeVerifier: verifier,
		RedirectURL: redirectURL, TokenURL: cfg.TokenURL, ClientID: cfg.ClientID, Resource: cfg.Resource,
	}, nil
}

// CompleteAuthorization exchanges an authorization code using PKCE and stores tokens.
func (c *Client) CompleteAuthorization(ctx context.Context, req AuthorizationRequest, code string) error {
	if strings.TrimSpace(code) == "" {
		return fmt.Errorf("authorization code is required")
	}
	if c.OAuth == nil {
		return fmt.Errorf("oauth config is required")
	}
	cfg, err := c.OAuth.discover(ctx, c, c.URL)
	if err != nil {
		return err
	}
	tokenURL := firstNonEmpty(req.TokenURL, cfg.TokenURL)
	if tokenURL == "" {
		return fmt.Errorf("oauth token_url is required")
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", req.RedirectURL)
	form.Set("client_id", firstNonEmpty(req.ClientID, cfg.ClientID))
	form.Set("code_verifier", req.CodeVerifier)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if cfg.Resource != "" {
		form.Set("resource", cfg.Resource)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("oauth token HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return fmt.Errorf("oauth token response missing access_token")
	}
	if c.oauth == nil {
		c.oauth = &oauthState{}
	}
	c.oauth.mu.Lock()
	defer c.oauth.mu.Unlock()
	expiry := time.Now().Add(55 * time.Minute)
	if parsed.ExpiresIn > 0 {
		expiry = time.Now().Add(time.Duration(parsed.ExpiresIn) * time.Second)
	}
	c.oauth.token = oauthToken{AccessToken: parsed.AccessToken, RefreshToken: parsed.RefreshToken, Expiry: expiry}
	c.OAuth.TokenURL = tokenURL
	c.OAuth.RefreshToken = parsed.RefreshToken
	c.OAuth.GrantType = "authorization_code"
	if c.OnOAuthToken != nil {
		c.OnOAuthToken(c.oauth.token.AccessToken, c.oauth.token.RefreshToken, c.oauth.token.Expiry)
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func getenv(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}
