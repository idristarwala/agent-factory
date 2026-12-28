package target

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/obs"
)

// HTTP is a webhook action target. Send POSTs the approved change. Optional
// state and lookup URLs let Preview and Settle read proof from the same system.
type HTTP struct {
	N           string
	URL         string
	StateURL    string
	LookupURL   string
	UndoURL     string
	ReadbackURL string
	Token       string
	Headers     map[string]string
	HMACSecret  string
	MaxRetries  int
	Client      *http.Client
	Timeout     time.Duration
	mu          sync.Mutex
	applied     map[string]SendResult
	state       map[string]any
}

// HTTPConfig constructs an HTTP webhook target.
type HTTPConfig struct {
	Name           string
	URL            string
	StateURL       string
	LookupURL      string
	UndoURL        string
	ReadbackURL    string
	Token          string
	Headers        map[string]string
	HMACSecret     string
	MaxRetries     int
	TimeoutSeconds float64
}

// NewHTTP validates the webhook URLs and returns a live HTTP target.
func NewHTTP(cfg HTTPConfig) (*HTTP, error) {
	if strings.TrimSpace(cfg.Name) == "" {
		return nil, fmt.Errorf("HTTP action target needs a name")
	}
	if err := validateHTTPURL(cfg.URL); err != nil {
		return nil, fmt.Errorf("HTTP action target %s: %w", cfg.Name, err)
	}
	if cfg.StateURL != "" {
		if err := validateHTTPURL(cfg.StateURL); err != nil {
			return nil, fmt.Errorf("HTTP action target %s state_url: %w", cfg.Name, err)
		}
	}
	if cfg.LookupURL != "" {
		if err := validateHTTPURL(cfg.LookupURL); err != nil {
			return nil, fmt.Errorf("HTTP action target %s lookup_url: %w", cfg.Name, err)
		}
	}
	if cfg.UndoURL != "" {
		if err := validateHTTPURL(cfg.UndoURL); err != nil {
			return nil, fmt.Errorf("HTTP action target %s undo_url: %w", cfg.Name, err)
		}
	}
	if cfg.ReadbackURL != "" {
		if err := validateHTTPURL(cfg.ReadbackURL); err != nil {
			return nil, fmt.Errorf("HTTP action target %s readback_url: %w", cfg.Name, err)
		}
	}
	timeout := 15 * time.Second
	if cfg.TimeoutSeconds > 0 {
		timeout = time.Duration(cfg.TimeoutSeconds * float64(time.Second))
	}
	retries := cfg.MaxRetries
	if retries <= 0 {
		retries = 3
	}
	return &HTTP{
		N: cfg.Name, URL: cfg.URL, StateURL: cfg.StateURL, LookupURL: cfg.LookupURL,
		UndoURL: cfg.UndoURL, ReadbackURL: cfg.ReadbackURL,
		Token: cfg.Token, Headers: cfg.Headers, HMACSecret: cfg.HMACSecret, MaxRetries: retries, Timeout: timeout,
		Client:  &http.Client{Timeout: timeout},
		applied: map[string]SendResult{}, state: map[string]any{},
	}, nil
}

func (h *HTTP) Name() string { return h.N }

func (h *HTTP) Capabilities() Capabilities {
	lookup := h.LookupURL != ""
	return Capabilities{
		RemembersKey:        lookup,
		CanLookup:           lookup,
		ConditionalOnFacts:  true,
		LongestDelaySeconds: 5,
		SupportsUndo:        h.UndoURL != "",
	}
}

func (h *HTTP) SupportsUndo() bool { return h.UndoURL != "" }

func (h *HTTP) Verify(key string, expected map[string]any) Readback {
	url := h.ReadbackURL
	if url == "" {
		url = h.StateURL
	}
	if url == "" {
		state, err := h.ReadState()
		if err != nil {
			return Readback{State: "still_waiting", Note: "target state cannot be read", Err: err.Error()}
		}
		if contentMatches(state, expected) {
			return Readback{State: "matched", Observed: state, Note: "cached state matches the delivered change"}
		}
		return Readback{State: "still_waiting", Observed: state, Note: "no readback endpoint is configured"}
	}
	parsed, err := urlpkgParse(url, key)
	if err != nil {
		return Readback{State: "still_waiting", Err: err.Error()}
	}
	req, err := http.NewRequest(http.MethodGet, parsed, nil)
	if err != nil {
		return Readback{State: "still_waiting", Err: err.Error()}
	}
	h.authorize(req)
	resp, err := h.client().Do(req)
	if err != nil {
		return Readback{State: "still_waiting", Note: "readback request failed", Err: err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNotFound {
		return Readback{State: "still_waiting", Note: fmt.Sprintf("readback HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode >= 300 {
		return Readback{State: "still_waiting", Note: fmt.Sprintf("readback HTTP %d", resp.StatusCode), Err: string(raw)}
	}
	var observed map[string]any
	if err := json.Unmarshal(raw, &observed); err != nil {
		return Readback{State: "not_matched", Note: "readback is not a JSON object", Err: err.Error()}
	}
	if nested, ok := observed["state"].(map[string]any); ok {
		observed = nested
	}
	if contentMatches(observed, expected) {
		return Readback{State: "matched", Observed: observed, Note: "readback matches the delivered change"}
	}
	return Readback{State: "not_matched", Observed: observed, Note: "readback differs from the delivered change"}
}

func (h *HTTP) Undo(key string, content, prior map[string]any) SendResult {
	if h.UndoURL == "" {
		return SendResult{Applied: Bool(false), Proof: "target does not support undo"}
	}
	body, _ := json.Marshal(map[string]any{"key": key, "content": content, "prior_state": prior})
	raw, status, err := h.postJSON(context.Background(), h.UndoURL, key+"-undo", body)
	if err != nil {
		return SendResult{Proof: "reply lost: " + err.Error(), LostReply: true}
	}
	if status >= 500 {
		return SendResult{Proof: fmt.Sprintf("reply lost: HTTP %d", status), LostReply: true}
	}
	result := parseSendResult(raw, status)
	if result.Applied != nil && *result.Applied {
		h.mu.Lock()
		delete(h.applied, key)
		if prior != nil {
			h.state = cloneMap(prior)
		} else {
			for k := range content {
				delete(h.state, k)
			}
		}
		h.mu.Unlock()
	}
	return result
}

func urlpkgParse(raw, key string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	if key != "" {
		q.Set("key", key)
	}
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func contentMatches(observed, expected map[string]any) bool {
	return valuesMatch(observed, expected)
}

func (h *HTTP) ReadState() (map[string]any, error) {
	if h.StateURL == "" {
		h.mu.Lock()
		defer h.mu.Unlock()
		return cloneMap(h.state), nil
	}
	req, err := http.NewRequest(http.MethodGet, h.StateURL, nil)
	if err != nil {
		return nil, err
	}
	obs.InjectRequest(req)
	h.authorize(req)
	resp, err := h.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("target state HTTP %d", resp.StatusCode)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("target state is not a JSON object")
	}
	h.mu.Lock()
	h.state = cloneMap(state)
	h.mu.Unlock()
	return state, nil
}

func (h *HTTP) Send(key string, content, reliedOn map[string]any) SendResult {
	return h.SendContext(context.Background(), key, content, reliedOn)
}

func (h *HTTP) SendContext(ctx context.Context, key string, content, reliedOn map[string]any) SendResult {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := obs.Start(ctx, "target.send")
	span.Set("target.name", h.N)
	defer span.End()
	h.mu.Lock()
	if prev, ok := h.applied[key]; ok {
		h.mu.Unlock()
		return prev
	}
	h.mu.Unlock()

	body, _ := json.Marshal(map[string]any{"key": key, "content": content, "relied_on": reliedOn})
	raw, status, err := h.postJSON(ctx, h.URL, key, body)
	if err != nil {
		return SendResult{Proof: "reply lost: " + err.Error(), LostReply: true}
	}
	if status >= 500 {
		return SendResult{Proof: fmt.Sprintf("reply lost: HTTP %d", status), LostReply: true}
	}
	result := parseSendResult(raw, status)
	if result.Applied != nil && *result.Applied {
		h.mu.Lock()
		h.applied[key] = result
		for k, v := range content {
			h.state[k] = v
		}
		h.mu.Unlock()
	}
	return result
}

func (h *HTTP) Lookup(key string) *SendResult {
	if h.LookupURL == "" {
		h.mu.Lock()
		defer h.mu.Unlock()
		if prev, ok := h.applied[key]; ok {
			copied := prev
			return &copied
		}
		return &SendResult{Proof: "not found"}
	}
	lookup := h.LookupURL
	parsed, err := url.Parse(h.LookupURL)
	if err == nil {
		q := parsed.Query()
		q.Set("key", key)
		parsed.RawQuery = q.Encode()
		lookup = parsed.String()
	}
	req, err := http.NewRequest(http.MethodGet, lookup, nil)
	if err != nil {
		return &SendResult{Proof: "not found"}
	}
	h.authorize(req)
	resp, err := h.client().Do(req)
	if err != nil {
		return &SendResult{Proof: "not found yet"}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		return &SendResult{Proof: "not found"}
	}
	if resp.StatusCode >= 300 {
		return &SendResult{Proof: "not found yet"}
	}
	result := parseSendResult(raw, resp.StatusCode)
	return &result
}

func (h *HTTP) Remembers(key string) bool {
	h.mu.Lock()
	_, ok := h.applied[key]
	h.mu.Unlock()
	if ok {
		return true
	}
	found := h.Lookup(key)
	return found != nil && found.Applied != nil && *found.Applied
}

func (h *HTTP) authorize(req *http.Request) {
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	for key, value := range h.Headers {
		req.Header.Set(key, value)
	}
}

func (h *HTTP) postJSON(ctx context.Context, rawURL, idempotencyKey string, body []byte) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	attempts := h.MaxRetries
	if attempts <= 0 {
		attempts = 3
	}
	var lastErr error
	var lastRaw []byte
	var lastStatus int
	for attempt := 0; attempt <= attempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		if idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey)
		}
		obs.InjectRequest(req)
		h.authorize(req)
		h.sign(req, body)
		resp, err := h.client().Do(req)
		if err != nil {
			lastErr = err
			if attempt == attempts {
				return nil, 0, err
			}
			time.Sleep(retryDelay(attempt, ""))
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		lastRaw, lastStatus, lastErr = raw, resp.StatusCode, nil
		if retryableStatus(resp.StatusCode) && attempt < attempts {
			time.Sleep(retryDelay(attempt, resp.Header.Get("Retry-After")))
			continue
		}
		return raw, resp.StatusCode, nil
	}
	if lastErr != nil {
		return nil, 0, lastErr
	}
	return lastRaw, lastStatus, nil
}

func (h *HTTP) sign(req *http.Request, body []byte) {
	if strings.TrimSpace(h.HMACSecret) == "" {
		return
	}
	timestamp := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(h.HMACSecret))
	_, _ = mac.Write([]byte(timestamp))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(body)
	req.Header.Set("X-AgentFactory-Timestamp", timestamp)
	req.Header.Set("X-AgentFactory-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func retryDelay(attempt int, retryAfter string) time.Duration {
	if retryAfter != "" {
		if seconds, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && seconds >= 0 {
			delay := time.Duration(seconds) * time.Second
			if delay > 5*time.Second {
				return 5 * time.Second
			}
			return delay
		}
	}
	delay := time.Duration(50*(1<<attempt)) * time.Millisecond
	if delay > time.Second {
		return time.Second
	}
	return delay
}

func (h *HTTP) client() *http.Client {
	if h.Client != nil {
		return h.Client
	}
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &http.Client{Timeout: timeout}
}

func parseSendResult(raw []byte, status int) SendResult {
	var parsed struct {
		Applied *bool  `json:"applied"`
		Proof   string `json:"proof"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &parsed)
	}
	if parsed.Applied != nil {
		proof := parsed.Proof
		if proof == "" {
			if *parsed.Applied {
				proof = "applied"
			} else {
				proof = "target refused"
			}
		}
		return SendResult{Applied: parsed.Applied, Proof: proof}
	}
	if status >= 400 {
		proof := parsed.Proof
		if proof == "" {
			proof = fmt.Sprintf("target refused: HTTP %d", status)
		}
		return SendResult{Applied: Bool(false), Proof: proof}
	}
	proof := parsed.Proof
	if proof == "" {
		proof = fmt.Sprintf("applied: HTTP %d", status)
	}
	return SendResult{Applied: Bool(true), Proof: proof}
}

func validateHTTPURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("URL must use http or https")
	}
	if parsed.Host == "" {
		return fmt.Errorf("URL needs a host")
	}
	return nil
}

func cloneMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}
