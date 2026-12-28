// Package agentfactory is a typed Go client for the Agent Factory HTTP API.
package agentfactory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client calls the Agent Factory API.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// New returns a client for baseURL.
func New(baseURL, token string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		Token:      token,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) http() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) url(path string) (string, error) {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		base, err := url.Parse(c.BaseURL)
		if err != nil {
			return "", err
		}
		abs, err := url.Parse(path)
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(base.Scheme, abs.Scheme) || !strings.EqualFold(base.Host, abs.Host) {
			return "", fmt.Errorf("refusing off-origin path")
		}
		return path, nil
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return c.BaseURL + path, nil
}

func (c *Client) do(method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	target, err := c.url(path)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, target, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("agent-factory %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Health is GET /healthz.
func (c *Client) Health() (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodGet, "/healthz", nil, &out)
	return out, err
}

// Ready is GET /readyz.
func (c *Client) Ready() (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodGet, "/readyz", nil, &out)
	return out, err
}

// OpenAPI is GET /api/v1/openapi.json.
func (c *Client) OpenAPI() (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodGet, "/api/v1/openapi.json", nil, &out)
	return out, err
}

// Status is GET /api/v1/status.
func (c *Client) Status() (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodGet, "/api/v1/status", nil, &out)
	return out, err
}

// LoadDomain is POST /api/v1/domains/load.
func (c *Client) LoadDomain(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodPost, "/api/v1/domains/load", body, &out)
	return out, err
}

// Admit is POST /api/v1/cases.
func (c *Client) Admit(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodPost, "/api/v1/cases", body, &out)
	return out, err
}

// GetCase is GET /api/v1/cases/{id}.
func (c *Client) GetCase(id string) (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodGet, "/api/v1/cases/"+url.PathEscape(id), nil, &out)
	return out, err
}

// ListCases is GET /api/v1/cases.
func (c *Client) ListCases() (any, error) {
	var out any
	err := c.do(http.MethodGet, "/api/v1/cases", nil, &out)
	return out, err
}

// Decide is POST /api/v1/decide.
func (c *Client) Decide(proposalID, verdict string) (map[string]any, error) {
	var out map[string]any
	err := c.do(http.MethodPost, "/api/v1/decide", map[string]any{"proposal_id": proposalID, "verdict": verdict}, &out)
	return out, err
}

// MetricsText is GET /metrics.
func (c *Client) MetricsText() (string, error) {
	target, err := c.url("/metrics")
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("metrics HTTP %d", resp.StatusCode)
	}
	return string(raw), nil
}
