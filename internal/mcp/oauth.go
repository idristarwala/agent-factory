package mcp

import (
	"context"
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

// OAuthConfig is OAuth 2.1 client-credentials, refresh-token, or
// authorization-code + PKCE acquisition for a Streamable HTTP MCP server.
type OAuthConfig struct {
	TokenURL            string
	AuthorizationURL    string
	RedirectURL         string
	ResourceMetadataURL string
	GrantType           string
	ClientID            string
	ClientSecret        string
	ClientIDEnv         string
	ClientSecretEnv     string
	RefreshToken        string
	RefreshTokenEnv     string
	Scopes              []string
	Audience            string
	Resource            string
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
	return c.resolvedFor(nil)
}

func (c *OAuthConfig) resolvedFor(client *Client) (OAuthConfig, error) {
	if c == nil {
		return OAuthConfig{}, fmt.Errorf("oauth config is required")
	}
	out := *c
	if out.ClientID == "" && out.ClientIDEnv != "" {
		if err := allowEnvName(client, out.ClientIDEnv); err != nil {
			return OAuthConfig{}, err
		}
		out.ClientID = strings.TrimSpace(os.Getenv(out.ClientIDEnv))
	}
	if out.ClientSecret == "" && out.ClientSecretEnv != "" {
		if err := allowEnvName(client, out.ClientSecretEnv); err != nil {
			return OAuthConfig{}, err
		}
		out.ClientSecret = strings.TrimSpace(os.Getenv(out.ClientSecretEnv))
	}
	if out.RefreshToken == "" && out.RefreshTokenEnv != "" {
		if err := allowEnvName(client, out.RefreshTokenEnv); err != nil {
			return OAuthConfig{}, err
		}
		out.RefreshToken = strings.TrimSpace(os.Getenv(out.RefreshTokenEnv))
	}
	if strings.TrimSpace(out.ClientID) == "" {
		return OAuthConfig{}, fmt.Errorf("oauth client_id is required")
	}
	if strings.TrimSpace(out.TokenURL) == "" && !strings.EqualFold(out.GrantType, "authorization_code") && out.ResourceMetadataURL == "" && out.Resource == "" {
		return OAuthConfig{}, fmt.Errorf("oauth token_url is required")
	}
	if strings.TrimSpace(out.TokenURL) == "" {
		return out, nil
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

// AccessToken returns the current HTTP bearer token without exposing refresh material.
func (c *Client) AccessToken() (string, error) {
	if c == nil {
		return "", fmt.Errorf("mcp client is missing")
	}
	return c.bearerToken(context.Background())
}

func (c *Client) bearerToken(ctx context.Context) (string, error) {
	if c.Token != "" {
		return c.Token, nil
	}
	if env := strings.TrimSpace(c.TokenEnv); env != "" {
		if err := allowEnvName(c, env); err != nil {
			return "", err
		}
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
	cfg, err := c.OAuth.resolvedFor(c)
	if err != nil {
		return "", err
	}
	if cfg.TokenURL == "" {
		cfg, err = c.OAuth.discover(ctx, c, c.URL)
		if err != nil {
			return "", err
		}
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
	} else if strings.EqualFold(cfg.GrantType, "authorization_code") {
		return "", fmt.Errorf("oauth authorization_code login is required")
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
	if c.OnOAuthToken != nil {
		c.OnOAuthToken(c.oauth.token.AccessToken, c.oauth.token.RefreshToken, c.oauth.token.Expiry)
	}
	return parsed.AccessToken, nil
}

// ExportOAuthTokens returns the in-memory access and refresh tokens.
func (c *Client) ExportOAuthTokens() (access, refresh string, expiry time.Time) {
	if c == nil || c.oauth == nil {
		if c != nil && c.OAuth != nil {
			return "", c.OAuth.RefreshToken, time.Time{}
		}
		return "", "", time.Time{}
	}
	c.oauth.mu.Lock()
	defer c.oauth.mu.Unlock()
	return c.oauth.token.AccessToken, c.oauth.token.RefreshToken, c.oauth.token.Expiry
}

// ImportOAuthTokens restores previously persisted access and refresh tokens.
func (c *Client) ImportOAuthTokens(access, refresh string, expiry time.Time) {
	if c == nil {
		return
	}
	if c.oauth == nil {
		c.oauth = &oauthState{}
	}
	c.oauth.mu.Lock()
	defer c.oauth.mu.Unlock()
	c.oauth.token = oauthToken{AccessToken: access, RefreshToken: refresh, Expiry: expiry}
	if c.OAuth != nil && refresh != "" {
		c.OAuth.RefreshToken = refresh
	}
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
		if err := allowEnvName(c, envName); err != nil {
			return err
		}
		if value := strings.TrimSpace(os.Getenv(envName)); value != "" {
			req.Header.Set(key, value)
		}
	}
	return nil
}

func allowEnvName(c *Client, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || c == nil || !c.RestrictEnv {
		return nil
	}
	if strings.HasPrefix(name, "AGENT_FACTORY_SOURCE_SECRET_") && len(name) > len("AGENT_FACTORY_SOURCE_SECRET_") {
		return nil
	}
	return fmt.Errorf("HTTP-loaded MCP env %s must use AGENT_FACTORY_SOURCE_SECRET_*", name)
}
