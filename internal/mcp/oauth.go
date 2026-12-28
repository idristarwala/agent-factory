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
	"sync"
	"time"
)

// OAuthConfig is OAuth 2.1 client-credentials or refresh-token acquisition
// for a Streamable HTTP MCP server.
type OAuthConfig struct {
	TokenURL        string
	ClientID        string
	ClientSecret    string
	ClientIDEnv     string
	ClientSecretEnv string
	RefreshToken    string
	RefreshTokenEnv string
	Scopes          []string
	Audience        string
	Resource        string
}

type oauthToken struct {
	AccessToken  string
	RefreshToken string
	Expiry       time.Time
}

type oauthState struct {
	mu    sync.Mutex
	token oauthToken
}

func (c *OAuthConfig) resolved() (OAuthConfig, error) {
	if c == nil {
		return OAuthConfig{}, fmt.Errorf("oauth config is required")
	}
	out := *c
	if out.ClientID == "" && out.ClientIDEnv != "" {
		out.ClientID = strings.TrimSpace(os.Getenv(out.ClientIDEnv))
	}
	if out.ClientSecret == "" && out.ClientSecretEnv != "" {
		out.ClientSecret = strings.TrimSpace(os.Getenv(out.ClientSecretEnv))
	}
	if out.RefreshToken == "" && out.RefreshTokenEnv != "" {
		out.RefreshToken = strings.TrimSpace(os.Getenv(out.RefreshTokenEnv))
	}
	if strings.TrimSpace(out.TokenURL) == "" {
		return OAuthConfig{}, fmt.Errorf("oauth token_url is required")
	}
	if strings.TrimSpace(out.ClientID) == "" {
		return OAuthConfig{}, fmt.Errorf("oauth client_id is required")
	}
	parsed, err := url.Parse(out.TokenURL)
	if err != nil || parsed.Host == "" {
		return OAuthConfig{}, fmt.Errorf("oauth token_url is invalid")
	}
	if parsed.Scheme != "https" && parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "localhost" && parsed.Hostname() != "::1" {
		return OAuthConfig{}, fmt.Errorf("oauth token_url must use https")
	}
	return out, nil
}

func (c *Client) bearerToken(ctx context.Context) (string, error) {
	if c.Token != "" {
		return c.Token, nil
	}
	if env := strings.TrimSpace(c.TokenEnv); env != "" {
		if value := strings.TrimSpace(os.Getenv(env)); value != "" {
			return value, nil
		}
	}
	if c.OAuth == nil {
		return "", nil
	}
	return c.oauthAccessToken(ctx, false)
}

func (c *Client) oauthAccessToken(ctx context.Context, force bool) (string, error) {
	if c.oauth == nil {
		c.oauth = &oauthState{}
	}
	c.oauth.mu.Lock()
	defer c.oauth.mu.Unlock()
	if !force && c.oauth.token.AccessToken != "" && time.Now().Before(c.oauth.token.Expiry.Add(-30*time.Second)) {
		return c.oauth.token.AccessToken, nil
	}
	cfg, err := c.OAuth.resolved()
	if err != nil {
		return "", err
	}
	refresh := c.oauth.token.RefreshToken
	if refresh == "" {
		refresh = cfg.RefreshToken
	}
	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if refresh != "" {
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", refresh)
	} else {
		form.Set("grant_type", "client_credentials")
	}
	if len(cfg.Scopes) > 0 {
		form.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	if cfg.Audience != "" {
		form.Set("audience", cfg.Audience)
	}
	if cfg.Resource != "" {
		form.Set("resource", cfg.Resource)
	}
	verifier, challenge, err := pkcePair()
	if err != nil {
		return "", err
	}
	form.Set("code_challenge", challenge)
	form.Set("code_challenge_method", "S256")
	form.Set("code_verifier", verifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	client := c.HTTP
	if client == nil {
		client = c.Egress.Client(c.callTimeout())
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBody))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("oauth token HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		TokenType    string `json:"token_type"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return "", fmt.Errorf("oauth token response missing access_token")
	}
	expiry := time.Now().Add(55 * time.Minute)
	if parsed.ExpiresIn > 0 {
		expiry = time.Now().Add(time.Duration(parsed.ExpiresIn) * time.Second)
	}
	c.oauth.token = oauthToken{AccessToken: parsed.AccessToken, RefreshToken: parsed.RefreshToken, Expiry: expiry}
	if c.oauth.token.RefreshToken == "" {
		c.oauth.token.RefreshToken = refresh
	}
	return parsed.AccessToken, nil
}

func pkcePair() (verifier, challenge string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func (c *Client) applyHTTPAuth(ctx context.Context, req *http.Request) error {
	token, err := c.bearerToken(ctx)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, value := range c.Headers {
		if strings.TrimSpace(key) == "" {
			continue
		}
		req.Header.Set(key, value)
	}
	for key, envName := range c.HeadersEnv {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(envName) == "" {
			continue
		}
		if value := strings.TrimSpace(os.Getenv(envName)); value != "" {
			req.Header.Set(key, value)
		}
	}
	return nil
}
